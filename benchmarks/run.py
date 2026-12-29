import argparse
import base64
import datetime as dt
import hashlib
import json
import math
import os
from pathlib import Path
import platform
import socket
import ssl
import statistics
import struct
import subprocess
import tempfile
import time
import urllib.error
import urllib.request


ROOT = Path(__file__).resolve().parents[1]
SCENARIOS = ("local", "manual", "restart", "round-robin", "capacity", "auto", "drain", "recovery")


def percentile(values, fraction):
    ordered = sorted(values)
    return ordered[max(0, math.ceil(len(ordered) * fraction) - 1)]


def milliseconds(start, end):
    return (dt.datetime.fromisoformat(end.replace("Z", "+00:00")) -
            dt.datetime.fromisoformat(start.replace("Z", "+00:00"))).total_seconds() * 1000


def trial(args, scenario):
    with tempfile.TemporaryDirectory(prefix="parallax-bench-") as directory:
        root = Path(directory)
        data = root / "data"
        children = {}
        logs = {}
        expected_exit = set()

        def command(*arguments):
            return subprocess.check_output([args.runtime, *map(str, arguments)], text=True).strip()

        def spawn(name, *arguments, env=None):
            log = root / (name + ".log")
            logs[name] = log
            with log.open("w") as stream:
                children[name] = subprocess.Popen([args.runtime, *map(str, arguments)], env=env, stdout=stream, stderr=stream)

        def check_children():
            for name, child in children.items():
                if child.poll() is not None and name not in expected_exit:
                    raise RuntimeError(f"{name} exited with code {child.returncode}")

        def wait(predicate, timeout=None):
            deadline = time.monotonic() + (args.timeout if timeout is None else timeout)
            while time.monotonic() < deadline:
                check_children()
                try:
                    result = predicate()
                    if result:
                        return result
                except urllib.error.HTTPError:
                    raise
                except (OSError, urllib.error.URLError):
                    pass
                time.sleep(args.poll_ms / 1000)
            raise TimeoutError(f"{scenario} timed out")

        try:
            command("cert", "init", "--data", data, "--hosts", "127.0.0.1")
            admin = command("token", "--data", data, "--role", "operator", "--subject", "benchmark")
            tokens = {node: command("token", "--data", data, "--role", "worker", "--subject", node) for node in ("a", "b")}
            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                port = sock.getsockname()[1]
            url = f"https://127.0.0.1:{port}"
            ca = data / "managed-tls" / "ca.crt"
            context = ssl.create_default_context(cafile=str(ca))

            def call(method, path, body=None):
                request = urllib.request.Request(
                    url + path, None if body is None else json.dumps(body).encode(),
                    method=method, headers={"Authorization": "Bearer " + admin, "Content-Type": "application/json"},
                )
                with urllib.request.urlopen(request, context=context, timeout=5) as response:
                    return json.load(response)

            policy = "round-robin" if scenario == "round-robin" else "capacity" if scenario in ("capacity", "auto") else "least-jobs"
            flags = ["--placement", policy, "--scheduler-interval", "250ms", "--migration-dwell", "500ms",
                     "--migration-samples", "2"]
            if scenario == "auto":
                flags.append("--auto-migrate")
            if scenario == "recovery":
                flags.append("--auto-recover")
            spawn("coordinator", "coordinator", "--data", data, "--listen", f"127.0.0.1:{port}", "--managed-tls", *flags)
            wait(lambda: call("GET", "/v1/auth/me"))
            for node, token in tokens.items():
                spawn(node, "worker", "--id", node, "--url", url, "--interval", f"{args.interval_ms}ms",
                      "--drain-timeout", "30s", env={**os.environ, "PARALLAX_TOKEN": token, "SSL_CERT_FILE": str(ca)})

            def ready():
                nodes = call("GET", "/v1/nodes")
                return nodes if len(nodes) == 2 and all(node.get("resources") and node.get("online") for node in nodes) else None

            initial_nodes = wait(ready)
            raw = (ROOT / "examples" / "batch" / "batch.wasm").read_bytes()
            call("POST", "/v1/modules", {"name": "batch", "code": base64.b64encode(raw).decode()})
            payload = base64.b64encode(struct.pack("<I", args.limit)).decode()
            jobs = []
            submitted = {}
            completion = {}
            abandoned = []
            action_at = None
            action_wall = None
            start = time.monotonic()

            def submit(node="", original=None):
                body = {"module": "batch", "input": payload}
                if node:
                    body["node"] = node
                before = time.monotonic()
                job = call("POST", "/v1/jobs", body)
                submitted[job["id"]] = original if original is not None else before
                return job

            def current():
                values = [call("GET", "/v1/jobs/" + job["id"]) for job in jobs]
                for job in values:
                    if job["status"] == "failed":
                        raise RuntimeError("guest failed: " + str(job.get("error")))
                    if job["status"] == "completed":
                        completion.setdefault(job["id"], time.monotonic())
                return values

            jobs = [submit("" if scenario in ("round-robin", "capacity") else "a") for _ in range(args.jobs)]
            if scenario in ("manual", "restart", "drain", "recovery"):
                checkpoint = max(1, math.ceil(args.limit / 100) // 5)

                def progressed():
                    values = current()
                    if any(job["status"] == "completed" for job in values):
                        raise RuntimeError("workload finished before requested intervention; increase --limit")
                    return values if all(job["sequence"] >= checkpoint for job in values) else None

                before = wait(progressed)
                action_at = time.monotonic()
                action_wall = dt.datetime.now(dt.timezone.utc).isoformat()
                if scenario == "manual":
                    for job in before[:max(1, args.jobs // 2)]:
                        call("POST", "/v1/jobs/" + job["id"] + "/migrations", {"target": "b"})
                else:
                    expected_exit.add("a")
                    if scenario == "drain":
                        children["a"].terminate()
                    else:
                        children["a"].kill()
                        children["a"].wait(timeout=5)
                        if scenario == "restart":
                            abandoned = [call("GET", "/v1/jobs/" + job["id"]) for job in jobs]
                            jobs = [submit("b", submitted[job["id"]]) for job in jobs]

            def finished():
                values = current()
                return values if all(job["status"] == "completed" for job in values) else None

            final = wait(finished)
            elapsed = time.monotonic() - start
            expected = args.limit * (args.limit + 1) // 2
            if any(struct.unpack("<Q", base64.b64decode(job["result"]))[0] != expected for job in final):
                raise RuntimeError("incorrect workload result")
            migrations = []
            for job in final:
                if job["generation"] <= 1:
                    continue
                m = call("GET", "/v1/jobs/" + job["id"] + "/migration")
                if m["status"] != "completed":
                    raise RuntimeError("unfinished migration record")
                sample = {"source": m["source"], "target": m["destination"], "recovery": m["recovery"],
                          "sequence": m["sequence"], "state_bytes": 12}
                if m.get("preparing_at") and m.get("activated_at") and m.get("resumed_at"):
                    sample["prepare_to_dispatch_ms"] = milliseconds(m["preparing_at"], m["activated_at"])
                    sample["prepare_to_commit_ms"] = milliseconds(m["preparing_at"], m["resumed_at"])
                    sample["destination_prepare_ms"] = milliseconds(m["preparing_at"], m["committed_at"])
                if scenario == "recovery":
                    sample["failure_to_commit_ms"] = milliseconds(action_wall, m["resumed_at"])
                migrations.append(sample)

            if scenario in ("manual", "auto", "drain", "recovery") and not migrations:
                raise RuntimeError("expected migration was not observed; check CPU headroom or increase --limit")
            if scenario in ("drain", "recovery") and any(job["owner"] != "b" for job in final):
                raise RuntimeError("worker evacuation incomplete")
            if scenario == "drain":
                children["a"].wait(timeout=35)
                if children["a"].returncode != 0:
                    raise RuntimeError("worker did not shut down gracefully")

            latency = [(completion[job["id"]] - submitted[job["id"]]) * 1000 for job in final]
            result = {"scenario": scenario, "elapsed_ms": elapsed * 1000, "jobs_per_second": len(final) / elapsed,
                      "completion_ms": latency, "p50_ms": percentile(latency, .5),
                      "p95_ms": percentile(latency, .95), "p99_ms": percentile(latency, .99),
                      "checkpoints": sum(job["sequence"] for job in final),
                      "wasted_committed_steps": sum(job["sequence"] for job in abandoned),
                      "migrations": migrations,
                      "owners": {node: sum(job["owner"] == node for job in final) for node in ("a", "b")},
                      "initial_telemetry": {node["id"]: node["resources"] for node in initial_nodes}}
            if action_at is not None:
                result["action_after_ms"] = (action_at - start) * 1000
            return result
        except Exception:
            for name, log in logs.items():
                print(name, log.read_text()[-2000:], file=os.sys.stderr)
            raise
        finally:
            for child in children.values():
                if child.poll() is None:
                    child.kill()
            for child in children.values():
                child.wait()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--runtime", required=True, type=Path)
    parser.add_argument("--scenario", choices=SCENARIOS, action="append")
    parser.add_argument("--repetitions", type=int, default=3)
    parser.add_argument("--jobs", type=int, default=3)
    parser.add_argument("--limit", type=int, default=20000)
    parser.add_argument("--interval-ms", type=int, default=15)
    parser.add_argument("--poll-ms", type=int, default=25)
    parser.add_argument("--timeout", type=int, default=90)
    parser.add_argument("--out", type=Path)
    args = parser.parse_args()
    if not (1 <= args.repetitions <= 100 and 1 <= args.jobs <= 100 and 100 <= args.limit <= 10000000
            and 1 <= args.interval_ms <= 10000 and 1 <= args.poll_ms <= 1000 and args.timeout > 0):
        parser.error("invalid benchmark parameters")
    args.runtime = str(args.runtime.resolve())
    scenarios = args.scenario or ["local", "manual", "restart", "round-robin", "capacity"]
    runs = []
    for repetition in range(args.repetitions):
        for scenario in scenarios:
            sample = trial(args, scenario)
            sample["repetition"] = repetition + 1
            runs.append(sample)
            print(f"{scenario} {repetition + 1}: {sample['elapsed_ms']:.0f} ms, {len(sample['migrations'])} migrations", file=os.sys.stderr)
    summary = {}
    for scenario in dict.fromkeys(scenarios):
        values = [run for run in runs if run["scenario"] == scenario]
        elapsed = [run["elapsed_ms"] for run in values]
        summary[scenario] = {"median_elapsed_ms": statistics.median(elapsed), "min_elapsed_ms": min(elapsed),
                             "max_elapsed_ms": max(elapsed), "median_jobs_per_second": statistics.median(run["jobs_per_second"] for run in values)}
    report = {"environment": {"platform": platform.system(), "architecture": platform.machine(),
                               "kernel": platform.release(), "cpu_count": os.cpu_count(),
                               "python": platform.python_version(), "runtime_sha256": hashlib.sha256(Path(args.runtime).read_bytes()).hexdigest(),
                               "topology": "two worker processes and one coordinator on one host, loopback TLS"},
              "parameters": {"jobs": args.jobs, "limit": args.limit, "interval_ms": args.interval_ms,
                             "poll_ms": args.poll_ms, "repetitions": args.repetitions},
              "summary": summary, "runs": runs}
    raw = json.dumps(report, indent=2) + "\n"
    if args.out:
        args.out.parent.mkdir(parents=True, exist_ok=True)
        args.out.write_text(raw)
    else:
        print(raw, end="")


if __name__ == "__main__":
    main()
