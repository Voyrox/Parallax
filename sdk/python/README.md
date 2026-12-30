# Parallax Python SDK

Typed Python client for the Parallax coordinator. Requires Python 3.10+ and has no dependencies.

```sh
pip install parallax-runtime
```

To install from a checkout of the repository instead, run `pip install ./sdk/python`.

```python
import os
from parallax_runtime import Parallax

client = Parallax("http://127.0.0.1:8080", os.environ["PARALLAX_TOKEN"])
client.deploy_file("batch-py", "examples/python/batch.py")

job = client.submit("batch-py", {"limit": 20_000}, node="node-a")
client.migrate(job.id, "node-b")
print(client.wait(job.id, timeout=120).json())
```

Script guests need a worker with a native runtime enabled. For Wasm guests, use `submit_bytes` and read the raw `job.result` bytes.

## Connection options

- Remote coordinators require HTTPS; plain HTTP is accepted only for loopback addresses. Redirects are refused.
- `ca_file="ca.crt"` trusts a private CA bundle. The file is re-read on each request, so you can replace it atomically during CA rotation.
- `refresh_token=secret` replaces the static token and renews short-lived access tokens automatically.
- `timeout=15.0` bounds each blocking network operation.

A client can be shared between threads. In async code, wrap calls with `asyncio.to_thread`.

## Errors

| Exception | Meaning |
| --- | --- |
| `APIError` | The coordinator rejected the request; see `status` and `message` |
| `TransportError` | No usable response; the request may still have taken effect |
| `JobFailedError` | `wait` observed a failed job, available as `job` |
| `TimeoutError` | `wait` gave up; the job keeps running |

The first three inherit from `ParallaxError`. The client does not retry requests. Pass a `request_id` to `migrate` or `recover` so that you can safely repeat them.

## Test and build

```sh
cd sdk/python
python3 -m unittest discover -s tests
pip wheel . --no-deps -w dist
```

## Publish to PyPI

The [publish workflow](../../.github/workflows/publish-python-sdk.yml) uses trusted publishing, so no API token is stored. Once, on PyPI under **Your account > Publishing**, add a pending GitHub publisher with project `parallax-runtime`, owner `Voyrox`, repository `Parallax`, workflow `publish-python-sdk.yml` and environment `pypi`.

For each release, raise `version` in `pyproject.toml`, merge to `main`, and run **Publish Python SDK** from the Actions tab. PyPI does not allow a version to be uploaded twice.
