import argparse
import base64
import json
import os
from pathlib import Path
import socket
import ssl
import struct
import subprocess
import tempfile
import time
import urllib.request


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--runtime", required=True, type=Path)
    args = parser.parse_args()
    binary = str(args.runtime.resolve())
    with tempfile.TemporaryDirectory(prefix="parallax-scheduler-") as directory:
        data = Path(directory) / "data"
        children = []

        def command(*arguments):
            return subprocess.check_output([binary, *map(str, arguments)], text=True).strip()

        def spawn(name, *arguments, env=None):
            log = Path(directory) / (name + ".log")
            with log.open("w") as stream:
                child = subprocess.Popen([binary, *map(str, arguments)], env=env, stdout=stream, stderr=stream)
            children.append((child, log))

        def wait(predicate, timeout=30):
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline:
                if any(child.poll() is not None for child, _ in children):
                    raise RuntimeError("runtime process exited")
                try:
                    result = predicate()
                    if result:
                        return result
                except OSError:
                    pass
                time.sleep(0.1)
            raise TimeoutError("scheduler smoke test timed out")

        try:
            command("cert", "init", "--data", data, "--hosts", "127.0.0.1")
            admin = command("token", "--data", data, "--role", "operator", "--subject", "smoke")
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
                with urllib.request.urlopen(request, context=context, timeout=3) as response:
                    return json.load(response)

            spawn("coordinator", "coordinator", "--data", data, "--listen", f"127.0.0.1:{port}", "--managed-tls",
                  "--placement", "capacity", "--auto-migrate", "--migration-dwell", "1s",
                  "--migration-samples", "2", "--scheduler-interval", "500ms")
            wait(lambda: call("GET", "/v1/auth/me"))
            for node, token in tokens.items():
                spawn(node, "worker", "--id", node, "--url", url, "--interval", "25ms",
                      env={**os.environ, "PARALLAX_TOKEN": token, "SSL_CERT_FILE": str(ca)})

            def telemetry():
                nodes = call("GET", "/v1/nodes")
                return nodes if len(nodes) == 2 and all(node.get("resources") for node in nodes) else None

            initial_nodes = wait(telemetry)
            source = (Path(__file__).resolve().parent.parent / "examples" / "batch" / "batch.wasm").read_bytes()
            call("POST", "/v1/modules", {"name": "batch", "code": base64.b64encode(source).decode()})
            limit = 20000
            payload = base64.b64encode(struct.pack("<I", limit)).decode()
            jobs = [call("POST", "/v1/jobs", {"module": "batch", "node": "a", "input": payload}) for _ in range(3)]

            def inspect_all():
                current = [call("GET", "/v1/jobs/" + job["id"]) for job in jobs]
                if any(job["status"] == "failed" for job in current):
                    raise RuntimeError("a workload failed")
                return current

            def finished():
                current = inspect_all()
                return current if all(job["status"] == "completed" for job in current) else None

            final = wait(finished)
            migrated = [job for job in final if job["owner"] == "b" and job["generation"] == 2]
            if not migrated:
                raise RuntimeError("no automatic relocation observed; check host CPU/RAM pressure and scheduler logs")
            for job in final:
                assert struct.unpack("<Q", base64.b64decode(job["result"]))[0] == limit * (limit + 1) // 2
            migrations = [call("GET", "/v1/jobs/" + job["id"] + "/migration") for job in migrated]
            assert all(m["status"] == "completed" and m["request_id"].startswith("auto-") for m in migrations)
            print(json.dumps({"jobs": len(final), "migrated": len(migrated), "checkpoints": sum(job["sequence"] for job in final),
                              "initial_telemetry": [{"id": n["id"], **n["resources"]} for n in initial_nodes],
                              "migration_ids": [m["id"] for m in migrations]}, indent=2))
        except Exception:
            for _, log in children:
                print(log.name, log.read_text()[-3000:])
            raise
        finally:
            for child, _ in reversed(children):
                if child.poll() is None:
                    child.terminate()
            for child, _ in reversed(children):
                try:
                    child.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()


if __name__ == "__main__":
    main()
