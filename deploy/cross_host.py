import argparse
import base64
import datetime
import hashlib
import io
import json
import math
import queue
import shlex
import ssl
import statistics
import struct
import subprocess
import tempfile
import threading
import time
import urllib.request
import uuid
import zipfile
from pathlib import Path
from urllib.parse import urlparse


def args():
    p = argparse.ArgumentParser(description="Validate an authenticated Parallax handoff across two SSH hosts")
    p.add_argument("--url", required=True)
    p.add_argument("--operator-token-file", required=True, type=Path)
    p.add_argument("--ca", type=Path)
    p.add_argument("--source-ssh", required=True)
    p.add_argument("--destination-ssh", required=True)
    p.add_argument("--coordinator-ssh", help="Verify that the coordinator host is distinct from both workers")
    p.add_argument("--source-id", required=True)
    p.add_argument("--destination-id", required=True)
    p.add_argument("--source-token-file", required=True, type=Path)
    p.add_argument("--destination-token-file", required=True, type=Path)
    p.add_argument("--remote-ca", help="Existing CA path on both remote hosts")
    p.add_argument("--binary", default="parallax-runtime")
    native = p.add_mutually_exclusive_group()
    native.add_argument("--allow-native-guest", action="store_true", help="Run repository-owned scripts with worker privileges")
    native.add_argument("--native-sandbox-image", help="Local Podman image ID present on both worker hosts")
    p.add_argument("--workload", action="append", choices=("wasm", "javascript", "typescript", "python", "python-bundle"))
    p.add_argument("--mode", action="append", choices=("handoff", "uninterrupted"))
    p.add_argument("--repetitions", type=int, default=1)
    p.add_argument("--limit", type=int, default=20000)
    p.add_argument("--step-items", type=int, default=100)
    p.add_argument("--checkpoint-padding", type=int, default=0, help="Extra bytes in script checkpoint state")
    p.add_argument("--python-version", help="Exact python3 --version output for python-bundle")
    p.add_argument("--interval-ms", type=int, default=100)
    p.add_argument("--poll-ms", type=int, default=100)
    p.add_argument("--trial-timeout", type=int, default=180)
    p.add_argument("--network-profile", default="unspecified", help="Record the externally configured link conditions")
    p.add_argument("--partition-ms", type=int, default=0, help="Disconnect the destination link during preparation")
    p.add_argument("--measure-worker-links", action="store_true", help="Measure aggregate TLS stream bytes through per-worker relays")
    p.add_argument("--report", type=Path, default=Path("cross-host-report.json"))
    return p.parse_args()


def ssh(host, command):
    if not host or host.startswith("-") or any(c.isspace() for c in host):
        raise ValueError("Invalid SSH host")
    return ["ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10", host, command]


def machine(host):
    result = subprocess.check_output(ssh(host, "cat /etc/machine-id"), timeout=15, text=True).strip()
    if len(result) != 32 or any(c not in "0123456789abcdef" for c in result):
        raise RuntimeError("Remote host does not expose a valid machine ID")
    return hashlib.sha256(result.encode()).hexdigest()


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class WorkerRelay:
    def __init__(self, host, upstream, log):
        proxy = Path(__file__).with_name("partition_proxy.py").read_text(encoding="utf-8")
        command = shlex.join(["python3", "-u", "-c", proxy, upstream.hostname, str(upstream.port or 443)])
        self.process = subprocess.Popen(ssh(host, command), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log, text=True)
        self.responses = queue.Queue()
        threading.Thread(target=self._read, daemon=True).start()
        try:
            port = int(self._response())
            if not 1 <= port <= 65535:
                raise RuntimeError("Invalid worker relay port")
        except Exception:
            self.close()
            raise
        self.url = f"http://127.0.0.1:{port}"

    def _read(self):
        with self.process.stdout as stdout:
            for line in stdout:
                self.responses.put(line.strip())
        self.responses.put(None)

    def _response(self):
        try:
            result = self.responses.get(timeout=15)
        except queue.Empty as error:
            raise TimeoutError("Worker relay did not respond") from error
        if result is None:
            raise RuntimeError("Worker relay exited")
        return result

    def control(self, command):
        if self._exchange(command) != "ok":
            raise RuntimeError("Worker relay did not acknowledge the partition command")

    def stats(self):
        return json.loads(self._exchange("stats"))

    def _exchange(self, command):
        self.process.stdin.write(command + "\n")
        self.process.stdin.flush()
        return self._response()

    def close(self):
        try:
            self.process.stdin.close()
        except BrokenPipeError:
            pass
        try:
            self.process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()


def host_details(host, binary):
    platform = subprocess.check_output(ssh(host, "uname -smr"), timeout=15, text=True).strip()
    command = 'sha256sum -- "$(command -v ' + shlex.quote(binary) + ')"'
    sha256 = subprocess.check_output(ssh(host, command), timeout=15, text=True).split()[0]
    return {"machine_fingerprint": machine(host), "platform": platform, "binary_sha256": sha256}


def workload(name, cfg):
    root = Path(__file__).resolve().parent.parent / "examples"
    if name == "wasm":
        return name, (root / "batch/batch.wasm").read_bytes(), struct.pack("<I", cfg.limit)
    language = "python" if name == "python-bundle" else name
    suffix = {"javascript": "js", "typescript": "ts", "python": "py"}[language]
    source = (root / language / ("batch." + suffix)).read_text()
    if language == "python":
        source = source.replace('+ 100', '+ input["step_items"]').replace(
            '    end = ', '    next_state["padding"] = "x" * input["padding"]\n    end = ')
    else:
        source = source.replace("+ 100", "+ input.step_items").replace(
            "    const end = ", '    Object.assign(next, {padding: "x".repeat(input.padding)});\n    const end = ')
        source = source.replace("type Input = { limit: number }", "type Input = { limit: number; padding: number; step_items: number }")
    if name == "python-bundle":
        bundle = io.BytesIO()
        with zipfile.ZipFile(bundle, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            archive.writestr("parallax.json", json.dumps({"version": 1, "runtime": cfg.python_version}))
            archive.writestr("guest.py", "from batch import step\n")
            archive.writestr("deps/batch.py", source)
        code = bundle.getvalue()
    else:
        code = source.encode()
    data = json.dumps({"limit": cfg.limit, "step_items": cfg.step_items, "padding": cfg.checkpoint_padding}).encode()
    return language, code, data


def summarize(trials):
    groups = {}
    for sample in trials:
        groups.setdefault((sample["workload"], sample["mode"]), []).append(sample)
    summary = []
    for (name, mode), samples in groups.items():
        row = {"workload": name, "mode": mode, "samples": len(samples)}
        for field in ("elapsed_seconds", "handoff_observation_seconds"):
            values = sorted(sample[field] for sample in samples if field in sample)
            if values:
                row[field] = {"median": statistics.median(values), "p95": values[math.ceil(len(values) * 0.95) - 1],
                              "min": values[0], "max": values[-1]}
        summary.append(row)
    return summary


def read_token(path):
    with path.open(encoding="ascii") as token_file:
        raw = token_file.read(4097).strip()
    if not raw or len(raw) > 4096 or "\n" in raw:
        raise ValueError("Invalid token file")
    return raw


def run():
    cfg = args()
    url = urlparse(cfg.url)
    if url.scheme != "https" or not url.hostname or url.username or url.password or url.path not in ("", "/") or url.query or url.fragment:
        raise ValueError("Use an HTTPS coordinator origin")
    if cfg.source_id == cfg.destination_id:
        raise ValueError("Worker IDs must be different")
    workloads = cfg.workload or ["wasm"]
    modes = cfg.mode or ["handoff"]
    if not (1 <= cfg.repetitions <= 100 and 1 <= cfg.step_items <= cfg.limit <= 10_000_000
            and 0 <= cfg.checkpoint_padding <= 1_000_000 and 10 <= cfg.interval_ms <= 1000
            and 10 <= cfg.poll_ms <= 1000 and 10 <= cfg.trial_timeout <= 3600 and 0 <= cfg.partition_ms <= 10000):
        raise ValueError("Trial counts, sizes or timeouts out of range")
    if "wasm" in workloads and (cfg.step_items != 100 or cfg.checkpoint_padding):
        raise ValueError("The compiled Wasm guest uses fixed 100-item steps and a 12-byte checkpoint")
    if "handoff" in modes and cfg.limit <= 3 * cfg.step_items:
        raise ValueError("Use a workload long enough to observe a handoff")
    if cfg.partition_ms and "handoff" not in modes:
        raise ValueError("--partition-ms requires a handoff trial")
    if any(name != "wasm" for name in workloads) and not (cfg.allow_native_guest or cfg.native_sandbox_image):
        raise ValueError("Script workloads require --native-sandbox-image or --allow-native-guest")
    if "python-bundle" in workloads and not cfg.python_version:
        raise ValueError("python-bundle requires --python-version")
    hosts = {"source": host_details(cfg.source_ssh, cfg.binary),
             "destination": host_details(cfg.destination_ssh, cfg.binary)}
    if cfg.coordinator_ssh:
        hosts["coordinator"] = host_details(cfg.coordinator_ssh, cfg.binary)
    if len({host["machine_fingerprint"] for host in hosts.values()}) != len(hosts):
        raise RuntimeError("SSH targets have the same machine identity")
    tls = ssl.create_default_context(cafile=str(cfg.ca) if cfg.ca else None)
    operator = read_token(cfg.operator_token_file)
    opener = urllib.request.build_opener(NoRedirect(), urllib.request.HTTPSHandler(context=tls))

    def request(method, path, payload=None, decode=json.load):
        body = None if payload is None else json.dumps(payload).encode()
        req = urllib.request.Request(cfg.url.rstrip("/") + path, data=body, method=method,
                                     headers={"Authorization": "Bearer " + operator, "Content-Type": "application/json"})
        with opener.open(req, timeout=10) as response:
            return decode(response)

    def commit_metrics():
        names = {
            "parallax_commit_duration_seconds_count": ("attempts", int),
            "parallax_commit_duration_seconds_sum": ("total_seconds", float),
            "parallax_checkpoint_written_bytes_total": ("logical_checkpoint_bytes", int),
        }
        raw = request("GET", "/metrics", decode=lambda response: response.read().decode())
        counts = {}
        for line in raw.splitlines():
            name, _, value = line.partition(" ")
            if name in names:
                field, convert = names[name]
                counts[field] = convert(value)
        if len(counts) != len(names):
            raise RuntimeError("Coordinator does not expose commit metrics")
        return counts

    def active_nodes():
        return {n["id"] for n in request("GET", "/v1/nodes") if n["online"]}

    if active_nodes() & {cfg.source_id, cfg.destination_id}:
        raise RuntimeError("Use fresh, dedicated worker IDs not already active on the coordinator")

    def start(host, node, token, log, proxy=""):
        ca = "export SSL_CERT_FILE=" + shlex.quote(cfg.remote_ca) + "; " if cfg.remote_ca else ""
        native = []
        if cfg.allow_native_guest:
            native = ["--allow-native-guest"]
        elif cfg.native_sandbox_image:
            native = ["--native-sandbox-image", cfg.native_sandbox_image]
        if proxy:
            ca += "export HTTPS_PROXY=" + shlex.quote(proxy) + "; unset NO_PROXY no_proxy; "
        lease = cfg.trial_timeout * cfg.repetitions * len(workloads) * len(modes) + 120
        command = shlex.join(["timeout", "--signal=TERM", f"{lease}s", cfg.binary, "worker",
                              "--id", node, "--url", cfg.url, "--interval", f"{cfg.interval_ms}ms",
                              "--drain-timeout", "0s", *native])
        remote = (
            'set -eu; umask 077; d=$(mktemp -d); child=""; guard=""; '
            'cleanup(){ if [ -n "$guard" ]; then kill "$guard" 2>/dev/null || :; fi; '
            'if [ -n "$child" ]; then kill "$child" 2>/dev/null || :; wait "$child" 2>/dev/null || :; fi; rm -rf "$d"; }; '
            'trap cleanup EXIT; trap "exit 1" HUP INT TERM; '
            'IFS= read -r credential; printf "%s\\n" "$credential" > "$d/token"; unset credential; '
            + ca + 'export PARALLAX_TOKEN_FILE="$d/token"; unset PARALLAX_TOKEN PARALLAX_REFRESH_TOKEN PARALLAX_REFRESH_TOKEN_FILE; '
            + 'exec 3<&0; ' + command + ' 3<&- & child=$!; '
            + '(IFS= read -r command || :; kill "$child" 2>/dev/null || :) <&3 & guard=$!; '
            + 'exec 3<&-; wait "$child"'
        )
        process = subprocess.Popen(ssh(host, remote), stdin=subprocess.PIPE, stdout=log, stderr=log, text=True)
        try:
            process.stdin.write(token + "\n")
            process.stdin.flush()
        except OSError:
            process.terminate()
            process.wait(timeout=10)
            raise
        return process

    children = []

    def wait(predicate, seconds):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if any(p.poll() is not None for p in children):
                raise RuntimeError("A remote worker exited during validation")
            result = predicate()
            if result:
                return result
            time.sleep(cfg.poll_ms / 1000)
        raise TimeoutError("Cross-host validation timed out")

    def trial(name, mode, module, data, relays):
        metrics_start = commit_metrics()
        link_start = {node: relay.stats() for node, relay in relays.items()} if cfg.measure_worker_links else {}
        partition = relays.get("destination") if cfg.partition_ms else None
        start_time = time.monotonic()
        job = request("POST", "/v1/jobs", {"module": module, "node": cfg.source_id,
                                        "input": base64.b64encode(data).decode()})
        job_id = job["id"]
        path = "/v1/jobs/" + job_id
        deadline = start_time + cfg.trial_timeout

        def inspect():
            current = request("GET", path)
            if current["status"] == "failed":
                raise RuntimeError("Workload failed: " + current.get("error", "unknown"))
            return current

        def finished():
            current = inspect()
            return current if current["status"] == "completed" else None

        result = {"workload": name, "mode": mode, "job_id": job_id}
        owner, generation = cfg.source_id, 1
        if mode == "handoff":
            def progressed():
                current = inspect()
                if current["status"] == "completed":
                    raise RuntimeError("Job completed before handoff; increase --limit or --interval-ms")
                return current if current["owner"] == cfg.source_id and current["sequence"] > 0 else None

            before = wait(progressed, deadline - time.monotonic())
            requested = time.monotonic()
            if partition:
                partition.control("block")
            request("POST", path + "/migrations", {"target": cfg.destination_id})
            owner, generation = cfg.destination_id, 2
            if partition:
                def preparing():
                    migration = request("GET", path + "/migration")
                    if migration["status"] == "aborted":
                        raise RuntimeError("Migration aborted before the destination partition was lifted")
                    return migration["status"] == "preparing"

                wait(preparing, deadline - time.monotonic())
                time.sleep(cfg.partition_ms / 1000)
                partition.control("resume")
                result["preparation_partition_ms"] = cfg.partition_ms

            def moved():
                current = inspect()
                return current if current["owner"] == owner and current["generation"] == generation and current["sequence"] > before["sequence"] else None

            after = wait(moved, deadline - time.monotonic())
            result.update(source_checkpoint=before["sequence"], destination_checkpoint=after["sequence"],
                          handoff_observation_seconds=round(time.monotonic() - requested, 3))
        final = wait(finished, deadline - time.monotonic())
        elapsed = time.monotonic() - start_time
        raw = base64.b64decode(final["result"])
        value = struct.unpack("<Q", raw)[0] if name == "wasm" else json.loads(raw)
        checkpoints = (cfg.limit + cfg.step_items - 1) // cfg.step_items
        if (final["owner"] != owner or final["generation"] != generation or final["sequence"] != checkpoints
                or value != cfg.limit * (cfg.limit + 1) // 2):
            raise RuntimeError(f"Incorrect final state for {name}/{mode}: {job_id}")
        if mode == "handoff":
            migration = request("GET", path + "/migration")
            if migration["status"] != "completed" or not migration.get("resumed_at"):
                raise RuntimeError(f"Missing completed migration evidence for {job_id}")
            result["migration"] = {field: migration[field] for field in (
                "preparing_at", "committed_at", "activated_at", "resumed_at")}
            phases = {k: datetime.datetime.fromisoformat(v.replace("Z", "+00:00")) for k, v in result["migration"].items()}
            result["prepare_to_ownership_seconds"] = (phases["committed_at"] - phases["preparing_at"]).total_seconds()
            result["prepare_to_first_destination_commit_seconds"] = (phases["resumed_at"] - phases["preparing_at"]).total_seconds()
            result["checkpoint_bytes"] = len(base64.b64decode(final["state"]))
        if link_start:
            result["worker_link_tls_bytes"] = {
                node: {direction: count - link_start[node][direction] for direction, count in relays[node].stats().items()}
                for node in link_start
            }
        metrics_end = commit_metrics()
        result["coordinator_commit_metrics"] = {key: metrics_end[key] - metrics_start[key] for key in metrics_start}
        result.update(generation=generation, checkpoints=checkpoints, result=value, elapsed_seconds=round(elapsed, 3))
        return result

    with tempfile.TemporaryDirectory() as d:
        with (open(Path(d) / "worker-a.log", "w+") as log_a,
              open(Path(d) / "worker-b.log", "w+") as log_b,
              open(Path(d) / "relay.log", "w+") as relay_log):
            relays = {}
            try:
                if cfg.measure_worker_links:
                    relays["source"] = WorkerRelay(cfg.source_ssh, url, relay_log)
                if cfg.partition_ms or cfg.measure_worker_links:
                    relays["destination"] = WorkerRelay(cfg.destination_ssh, url, relay_log)
                children.append(start(cfg.source_ssh, cfg.source_id, read_token(cfg.source_token_file), log_a,
                                      relays["source"].url if "source" in relays else ""))
                children.append(start(cfg.destination_ssh, cfg.destination_id, read_token(cfg.destination_token_file), log_b,
                                      relays["destination"].url if "destination" in relays else ""))
                wait(lambda: {cfg.source_id, cfg.destination_id} <= active_nodes(), 45)
                trials = []
                for name in workloads:
                    language, code, data = workload(name, cfg)
                    module = request("POST", "/v1/modules", {
                        "name": "cross-host-" + uuid.uuid4().hex, "language": language,
                        "code": base64.b64encode(code).decode()})
                    for _ in range(cfg.repetitions):
                        for mode in modes:
                            trials.append(trial(name, mode, module["digest"], data, relays))
                report = {"status": "passed", "source": cfg.source_id, "destination": cfg.destination_id,
                          "hosts": hosts, "coordinator_origin": cfg.url, "network_profile": cfg.network_profile,
                          "limit": cfg.limit, "step_items": cfg.step_items, "interval_ms": cfg.interval_ms,
                          "poll_ms": cfg.poll_ms, "checkpoint_padding": cfg.checkpoint_padding,
                          "partition_ms": cfg.partition_ms, "trials": trials, "summary": summarize(trials)}
                cfg.report.write_text(json.dumps(report, indent=2) + "\n")
                print(json.dumps(report, indent=2))
            except Exception:
                for log in (log_a, log_b, relay_log):
                    log.seek(0)
                    print(log.read()[-4000:])
                raise
            finally:
                for process in children:
                    process.stdin.close()
                for process in children:
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()
                for relay in relays.values():
                    relay.close()


if __name__ == "__main__":
    run()
