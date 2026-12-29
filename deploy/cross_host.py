import argparse
import base64
import datetime
import hashlib
import json
import shlex
import ssl
import struct
import subprocess
import tempfile
import time
import urllib.request
import uuid
from pathlib import Path
from urllib.parse import urlparse


def args():
    p = argparse.ArgumentParser(description="Validate an authenticated Parallax handoff across two SSH hosts")
    p.add_argument("--url", required=True)
    p.add_argument("--operator-token-file", required=True, type=Path)
    p.add_argument("--ca", type=Path)
    p.add_argument("--source-ssh", required=True)
    p.add_argument("--destination-ssh", required=True)
    p.add_argument("--source-id", required=True)
    p.add_argument("--destination-id", required=True)
    p.add_argument("--source-token-file", required=True, type=Path)
    p.add_argument("--destination-token-file", required=True, type=Path)
    p.add_argument("--remote-ca", help="Existing CA path on both remote hosts")
    p.add_argument("--binary", default="parallax-runtime")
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


def read_token(path):
    raw = path.read_text().strip()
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
    fingerprints = [machine(cfg.source_ssh), machine(cfg.destination_ssh)]
    if fingerprints[0] == fingerprints[1]:
        raise RuntimeError("SSH targets have the same machine identity; refusing to claim cross-host validation")
    tls = ssl.create_default_context(cafile=str(cfg.ca) if cfg.ca else None)
    operator = read_token(cfg.operator_token_file)

    def request(method, path, payload=None):
        body = None if payload is None else json.dumps(payload).encode()
        req = urllib.request.Request(cfg.url.rstrip("/") + path, data=body, method=method,
                                     headers={"Authorization": "Bearer " + operator, "Content-Type": "application/json"})
        with urllib.request.urlopen(req, context=tls, timeout=10) as response:
            return json.load(response)

    def active_nodes():
        now = datetime.datetime.now(datetime.timezone.utc)
        return {n["id"] for n in request("GET", "/v1/nodes")
                if (now - datetime.datetime.fromisoformat(n["last_seen"].replace("Z", "+00:00"))).total_seconds() < 30}

    if active_nodes() & {cfg.source_id, cfg.destination_id}:
        raise RuntimeError("Use fresh, dedicated worker IDs not already active on the coordinator")

    def start(host, node, token, log):
        ca = "export SSL_CERT_FILE=" + shlex.quote(cfg.remote_ca) + "; " if cfg.remote_ca else ""
        remote = (
            'set -eu; umask 077; d=$(mktemp -d); child=""; '
            'cleanup(){ if [ -n "$child" ]; then kill "$child" 2>/dev/null || :; wait "$child" 2>/dev/null || :; fi; rm -rf "$d"; }; '
            'trap cleanup EXIT; trap "exit 1" HUP INT TERM; '
            'IFS= read -r credential; printf "%s\\n" "$credential" > "$d/token"; unset credential; '
            + ca + 'export PARALLAX_TOKEN_FILE="$d/token"; unset PARALLAX_TOKEN; '
            + 'timeout --signal=TERM 300s ' + shlex.quote(cfg.binary) + ' worker --id ' + shlex.quote(node)
            + ' --url ' + shlex.quote(cfg.url) + ' --interval 100ms & child=$!; wait "$child"'
        )
        process = subprocess.Popen(ssh(host, remote), stdin=subprocess.PIPE, stdout=log, stderr=log, text=True)
        process.stdin.write(token + "\n")
        process.stdin.close()
        return process

    children = []
    started = time.monotonic()

    def wait(predicate, seconds):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if any(p.poll() is not None for p in children):
                raise RuntimeError("A remote worker exited during validation")
            result = predicate()
            if result:
                return result
            time.sleep(0.1)
        raise TimeoutError("Cross-host validation timed out")

    with tempfile.TemporaryDirectory() as d:
        with open(Path(d) / "worker-a.log", "w+") as log_a, open(Path(d) / "worker-b.log", "w+") as log_b:
            try:
                children.append(start(cfg.source_ssh, cfg.source_id, read_token(cfg.source_token_file), log_a))
                children.append(start(cfg.destination_ssh, cfg.destination_id, read_token(cfg.destination_token_file), log_b))
                wait(lambda: {cfg.source_id, cfg.destination_id} <= active_nodes(), 45)
                code = (Path(__file__).resolve().parent.parent / "examples/batch/batch.wasm").read_bytes()
                module = request("POST", "/v1/modules", {"name": "cross-host-validation-" + uuid.uuid4().hex, "language": "wasm", "code": base64.b64encode(code).decode()})
                job = request("POST", "/v1/jobs", {"module": module["digest"], "node": cfg.source_id, "input": base64.b64encode(struct.pack("<I", 20000)).decode()})
                job_id = job["id"]

                def inspect():
                    job = request("GET", "/v1/jobs/" + job_id)
                    if job["status"] == "failed":
                        raise RuntimeError("Workload failed: " + job.get("error", "unknown"))
                    return job

                def progressed():
                    current = inspect()
                    return current if current["owner"] == cfg.source_id and current["sequence"] > 0 and current["status"] == "running" else None

                before = wait(progressed, 30)
                requested = time.monotonic()
                request("POST", "/v1/jobs/" + job_id + "/migrations", {"target": cfg.destination_id})

                def moved():
                    current = inspect()
                    return current if current["owner"] == cfg.destination_id and current["generation"] == 2 and current["sequence"] > before["sequence"] else None

                after = wait(moved, 30)
                observed_handoff = time.monotonic() - requested

                def completed():
                    current = inspect()
                    return current if current["status"] == "completed" else None

                final = wait(completed, 180)
                value = struct.unpack("<Q", base64.b64decode(final["result"]))[0]
                if final["owner"] != cfg.destination_id or final["generation"] != 2 or final["sequence"] != 200 or value != 200010000:
                    raise RuntimeError("Incorrect migration result")
                report = {"status": "passed", "source": cfg.source_id, "destination": cfg.destination_id,
                          "source_machine_fingerprint": fingerprints[0], "destination_machine_fingerprint": fingerprints[1],
                          "job_id": job_id, "source_checkpoint": before["sequence"], "destination_checkpoint": after["sequence"],
                          "generation": final["generation"], "checkpoints": final["sequence"], "result": value,
                          "handoff_observation_seconds": round(observed_handoff, 3),
                          "elapsed_seconds": round(time.monotonic() - started, 3)}
                cfg.report.write_text(json.dumps(report, indent=2) + "\n")
                print(json.dumps(report, indent=2))
            except Exception:
                for log in (log_a, log_b):
                    log.seek(0)
                    print(log.read()[-4000:])
                raise
            finally:
                for process in children:
                    if process.poll() is None:
                        process.terminate()
                for process in children:
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()


if __name__ == "__main__":
    run()
