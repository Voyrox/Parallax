<div align="center">

# Parallax

**Checkpoint. Migrate. Resume.**

A distributed execution runtime for workloads that don't have to stay on one machine.

[![Go](https://img.shields.io/badge/Go-1.26.12-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![TypeScript](https://img.shields.io/badge/CLI-TypeScript-3178C6?style=flat-square&logo=typescript&logoColor=white)](cli/)
[![WebAssembly](https://img.shields.io/badge/WebAssembly-wazero-654FF0?style=flat-square&logo=webassembly&logoColor=white)](https://wazero.io/)
[![Cloudflare Workers](https://img.shields.io/badge/Cloudflare-Workers-F38020?style=flat-square&logo=cloudflare&logoColor=white)](examples/cloudflare-worker/)
[![Platform](https://img.shields.io/badge/Platform-Linux-222222?style=flat-square&logo=linux&logoColor=white)](https://www.kernel.org/)
[![Downloads](https://img.shields.io/npm/dt/%40voyrox%2Fparallax-sdk?style=flat-square&label=Downloads&color=F38020&logo=npm&logoColor=white)](https://www.npmjs.com/package/@voyrox/parallax-sdk)

[Demo](#try-the-demo) · [Quick start](#quick-start) · [Write a guest](docs/REFERENCE.md#write-a-guest) · [SDKs](#sdks) · [Deployments](#deploy) · [Architecture](docs/REFERENCE.md#architecture) · [Benchmarks](benchmarks/README.md) · [Roadmap](plan.md) · [Development](#development)

</div>

---

<div align="center">

Parallax runs long-lived jobs across your own Linux machines and saves a checkpoint as they go.<br>
Move a running job to another worker without losing its saved progress, or resume it from the last checkpoint when a machine fails.<br>
Control it all from the CLI, the HTTP API, or the Go, TypeScript, and Python SDKs.

</div>

<div align="center">

![A terminal shows three workers rendering an image. The rendering worker is killed again and again, another one continues from the last saved row each time, and the finished image is identical to an uninterrupted run.](docs/images/demo.gif)

**Kill the worker. Keep the job.** A real recording, played at 2.5× speed.

</div>

### Try the demo

On Linux or WSL with [Go](https://go.dev/dl/) installed:

```sh
git clone https://github.com/Voyrox/Parallax.git
cd Parallax
go run . demo
```

Press `1`, `2` or `3` to kill a worker, `x` to kill all of them, or `c` for chaos mode, which keeps killing whichever worker is rendering. You can also run `kill -9` from another terminal, using the process IDs on screen.

The demo starts a coordinator and three worker processes on your computer, and removes everything when you press `q`. It treats a silent worker as dead after 3 seconds so you don't have to wait; the normal setting is 30. To watch in a browser instead, add `--web`.

## Quick start

Use Parallax from your own project. You don't need to clone this repository.

### 1. Install an SDK

```sh
pip install parallax-runtime                         # Python 3.10+
npm install @voyrox/parallax-sdk                     # TypeScript or JavaScript
go get github.com/Voyrox/Parallax/sdk/go@latest      # Go
```

### 2. Connect to a cluster

Set the coordinator's address and an operator token. If someone else runs your cluster, ask them for both.

```sh
export PARALLAX_URL=https://parallax.example.com
export PARALLAX_TOKEN=your-operator-token
```

<details>
<summary><strong>No cluster yet? Start one on your machine</strong></summary>

You need Linux or WSL and Python 3. Download the prebuilt runtime (on ARM, replace `amd64` with `arm64`) and start a coordinator:

```sh
curl -fsSL https://github.com/Voyrox/Parallax/releases/download/v1.1.0/parallax-runtime-1.1.0-linux-amd64.tar.gz | tar -xz
./parallax-runtime coordinator --data ./parallax-data
```

In a second terminal, in the same folder, start a worker:

```sh
export PARALLAX_TOKEN="$(./parallax-runtime token --data ./parallax-data --role worker --subject node-a)"
./parallax-runtime worker --id node-a --allow-native-guest
```

In a third terminal, in the same folder, set your connection details:

```sh
export PARALLAX_URL=http://127.0.0.1:8080
export PARALLAX_TOKEN="$(./parallax-runtime token --data ./parallax-data --subject me)"
```

`--allow-native-guest` runs job code directly on your machine with your permissions, so only run code you trust. This local setup uses plain HTTP, which the Python and Go SDKs accept on localhost. The TypeScript SDK needs [HTTPS](docs/REFERENCE.md#certificate-management).

</details>

### 3. Run your first job

Save this as `hello.py` and run `python hello.py`:

```python
import os
from parallax_runtime import Parallax

# This function runs on a worker. Parallax saves `state` after every step.
SOURCE = """
def step(state, input):
    state = state or {"n": 0, "sum": 0}
    for _ in range(min(100, input["limit"] - state["n"])):
        state["n"] += 1
        state["sum"] += state["n"]
    return {"state": state, "done": state["n"] == input["limit"], "result": state["sum"]}
"""

client = Parallax(os.environ["PARALLAX_URL"], os.environ["PARALLAX_TOKEN"])
client.deploy("sum", "python", SOURCE)

job = client.submit("sum", {"limit": 5_000})
print("Running on", job.owner)
print("Result:", client.wait(job.id, timeout=120).json())
```

```text
Running on node-a
Result: 12502500
```

If a worker stops partway through, the job can continue from its last saved step on another one. Next, see the [Go and TypeScript SDKs](#sdks), try the [example projects](#example-projects), or [write your own guest](docs/REFERENCE.md#write-a-guest).

## SDKs

Expand an example below. The Go, TypeScript, Python, and HTTP examples assume `batch-ts` has been deployed from `examples/typescript/batch.ts` and a trusted native worker is available.

<details>
<summary><strong>Go SDK</strong> -submit, migrate, and wait from a Go service</summary>

From your Go application's module:

```sh
go get github.com/Voyrox/Parallax/sdk/go@latest
```

Go resolves the SDK from this repository's root module. Pin a Git tag or commit for repeatable builds.

```go
package main

import (
    "context"
    "log"
    "os"
    "time"

    parallax "github.com/Voyrox/Parallax/sdk/go"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
    defer cancel()

    client, err := parallax.Connect(ctx, "https://parallax.example.com",
        parallax.WithToken(os.Getenv("PARALLAX_TOKEN")),
    )
    if err != nil {
        log.Fatal(err)
    }

    job, err := client.Run(ctx, "batch-ts", map[string]any{"limit": 20000})
    if err != nil {
        log.Fatal(err)
    }

    completed, err := job.Wait(ctx)
    if err != nil {
        log.Fatal(err)
    }

    log.Printf("job=%s status=%s owner=%s", completed.ID, completed.Status, completed.Owner)
}
```

[SDK source](sdk/go/) · [Full deploy, migrate, and wait example](docs/REFERENCE.md#go-sdk)

</details>

<details>
<summary><strong>TypeScript/JavaScript SDK</strong> -use a Fetch-compatible server or edge runtime</summary>

```sh
npm i @voyrox/parallax-sdk
# or
bun i @voyrox/parallax-sdk
```

Or use the [local tarball or source instructions](sdk/typescript/README.md).

```ts
import { Parallax } from "@voyrox/parallax-sdk";

const parallax = await Parallax.connect({
  origin: "https://parallax.example.com",
  token: process.env.PARALLAX_TOKEN!,
});

const job = await parallax.run("batch-ts", { limit: 20_000 });
const completed = await job.wait();

console.log(completed.status);           // "completed"
console.log(completed.result<number>()); // 200010000
```

Pass a server-side operator token and an HTTPS coordinator origin. [SDK source](sdk/typescript/client.ts) · [SDK reference](sdk/typescript/README.md)

</details>

<details>
<summary><strong>Python SDK</strong> -submit, migrate, and wait from Python 3.10+</summary>

```sh
pip install parallax-runtime
```

The client has no dependencies.

```python
import os
from parallax_runtime import Parallax

client = Parallax("http://127.0.0.1:8080", os.environ["PARALLAX_TOKEN"])
job = client.submit("batch-ts", {"limit": 20_000})
print(client.wait(job.id, timeout=120).json())
```

[SDK source](sdk/python/parallax_runtime/) · [Options, errors, and migration example](sdk/python/README.md)

</details>

<details>
<summary><strong>Cloudflare Workers</strong> -expose an authenticated edge gateway</summary>

Use the TypeScript SDK from a Cloudflare Worker to submit or inspect jobs. The gateway returns a job ID immediately; guest code executes on your Parallax workers. Follow the [gateway example](examples/cloudflare-worker/README.md) for Wrangler, secrets, and request examples.

</details>

<details>
<summary><strong>HTTP API</strong> -integrate from any language</summary>

```sh
input=$(printf '%s' '{"limit":20000}' | base64 | tr -d '\n')
curl -fsS https://parallax.example.com/v1/jobs \
  -H "Authorization: Bearer $PARALLAX_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"module\":\"batch-ts\",\"input\":\"$input\"}"
```

Poll `GET /v1/jobs/{id}` to inspect the job. The API represents byte fields as base64. [Endpoint reference](docs/REFERENCE.md#http-api)

</details>

## Example projects

| Project | Language | What it does |
| --- | --- | --- |
| [Logwatch](examples/logwatch/) | Python | Turns access logs into an incident report |
| [Routes](examples/routes/) | TypeScript | Finds short delivery routes, even when moved mid-search |
| [Fractal](examples/fractal/) | JavaScript | Renders the Mandelbrot set to a PNG |
| [Forecast](examples/forecast/) | Go | Simulates a project plan across workers to predict when it will finish |

Run them all on your machine with the [example cluster](examples/README.md#start-a-local-cluster).

## Deploy

| Environment | Start here |
| --- | --- |
| Linux or WSL | [Prebuilt runtime](#2-connect-to-a-cluster) or [build from source](#build-from-source) |
| Docker Compose | [Coordinator and two Wasm workers over TLS](docs/REFERENCE.md#docker-compose) |
| Kubernetes | [Persistent coordinator and individually authenticated workers](docs/REFERENCE.md#kubernetes) |
| Cloudflare Workers | [HTTPS gateway to a Parallax cluster](examples/cloudflare-worker/) |

## Documentation

- [Guest ABI](guest/ABI.md) and examples: [Wasm](examples/batch/), [JavaScript](examples/javascript/), [TypeScript](examples/typescript/), [Python](examples/python/) · [All examples](examples/README.md)
- [Architecture, scheduling, and CLI](docs/REFERENCE.md) · [Operations and recovery](docs/OPERATIONS.md)
- [Benchmarks](benchmarks/README.md) · [Linux runtime downloads](https://github.com/Voyrox/Parallax/releases/latest) · [Roadmap](plan.md)

## Development

This section is for working on Parallax itself. To use it in your project, follow the [quick start](#quick-start).

### Build from source

**Requires:** Linux or WSL · Go 1.26.12 (pinned in `go.mod`) · Node.js 24+ · GNU Make

```sh
git clone https://github.com/Voyrox/Parallax.git
cd Parallax
make install
export PATH="$HOME/.local/bin:$PATH"
make run
```

Bun 1.5+ works as an alternative to npm for all JavaScript targets:

```sh
make install JS=bun
```

<details>
<summary><strong>Connect two workers and migrate a job</strong></summary>

With the coordinator running, start each worker in its own terminal from the repository root:

```sh
# Worker A
PARALLAX_TOKEN="$(make token ROLE=worker SUBJECT=node-a)" make worker NODE=node-a

# Worker B
PARALLAX_TOKEN="$(make token ROLE=worker SUBJECT=node-b)" make worker NODE=node-b
```

In an operator terminal, run `make token`, then `parallax login http://127.0.0.1:8080` and paste the token. The sample uses Python 3 to generate its input:

```sh
python3 -c 'import struct; open("input.bin", "wb").write(struct.pack("<I", 20000))'
parallax nodes
parallax deploy batch-wasm examples/batch/batch.wasm
parallax run batch-wasm input.bin node-a
parallax migrate JOB_ID node-b
parallax inspect JOB_ID
```

Replace `JOB_ID` with the ID printed by `parallax run` and request migration while the job is running. A successful handoff moves ownership to `node-b` at generation 2. The completed Wasm job returns `200010000` as a binary integer.

</details>

Run `parallax` to search commands in the terminal dashboard, or `parallax --help` for the full list.

### Test

```sh
make test lint    # Tests and static checks
make bench        # Go microbenchmarks
make benchmark    # End-to-end workloads
```

### Cross-host validation

Use the [SSH harness setup](docs/REFERENCE.md#cross-host-validation) to verify checkpoint handoff between independent Linux hosts.

[License](LICENSE)
