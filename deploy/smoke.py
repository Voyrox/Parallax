import base64
import json
import os
import ssl
import struct
import time
import urllib.request
from pathlib import Path

url = os.environ["PARALLAX_URL"].rstrip("/")
token = os.environ["PARALLAX_TOKEN"]
ca = os.environ["SSL_CERT_FILE"]
context = ssl.create_default_context(cafile=ca)


def call(method, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(
        url + path,
        method=method,
        data=data,
        headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, context=context, timeout=5) as response:
        return json.load(response)


def wait(predicate, seconds=90):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(0.1)
    raise TimeoutError("Parallax smoke test timed out")


def nodes_ready():
    try:
        nodes = call("GET", "/v1/nodes")
        return {"node-a", "node-b"} <= {node["id"] for node in nodes}
    except OSError:
        return False


wait(nodes_ready)
root = Path(__file__).resolve().parent.parent
source = (root / "examples/batch/batch.wasm").read_bytes()
call("POST", "/v1/modules", {
    "name": "smoke-batch",
    "language": "wasm",
    "code": base64.b64encode(source).decode(),
})
job = call("POST", "/v1/jobs", {
    "module": "smoke-batch",
    "node": "node-a",
    "input": base64.b64encode(struct.pack("<I", 20000)).decode(),
})
job_id = job["id"]


def inspect():
    return call("GET", "/v1/jobs/" + job_id)


def progressed():
    state = inspect()
    if state["status"] == "failed":
        raise RuntimeError(state.get("error"))
    return state if state["sequence"] > 0 else None


wait(progressed)
call("POST", "/v1/jobs/" + job_id + "/migrations", {"target": "node-b"})


def finished():
    state = inspect()
    if state["status"] == "failed":
        raise RuntimeError(state.get("error"))
    return state if state["status"] == "completed" else None


job = wait(finished)
result = struct.unpack("<Q", base64.b64decode(job["result"]))[0]
assert job["owner"] == "node-b", job
assert job["generation"] == 2, job
assert job["sequence"] == 200, job
assert result == 200010000, result
print("Migration verified:", job["owner"], job["generation"], job["sequence"], result)
