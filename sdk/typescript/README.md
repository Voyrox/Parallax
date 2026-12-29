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

[Quick start](#quick-start) · [Write a guest](docs/REFERENCE.md#write-a-guest) · [SDKs](#sdks) · [Deployments](#deploy) · [Architecture](docs/REFERENCE.md#architecture) · [Benchmarks](benchmarks/README.md) · [Roadmap](plan.md)

</div>

---

Run jobs across your own Linux workers. Move a running job to another worker, or pick up from its last saved checkpoint after a failure.

**Guest runtimes:** WebAssembly · JavaScript · TypeScript · Python

## Quick start

### Install

**Requires:** Linux or WSL · Go 1.26.12 (pinned in `go.mod`) · Node.js 24+ · GNU Make

```sh
git clone https://github.com/Voyrox/Parallax.git
cd Parallax
make install
export PATH="$HOME/.local/bin:$PATH"
make run
```

<details>
<summary><strong>Connect two workers and migrate your first job</strong></summary>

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

## SDKs

Expand an example below. The Go, TypeScript, and HTTP examples assume `batch-ts` has been deployed from `examples/typescript/batch.ts` and a trusted native worker is available.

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

    parallax "github.com/Voyrox/Parallax/sdk/go"
)

func main() {
    client, err := parallax.Connect("http://127.0.0.1:8080", os.Getenv("PARALLAX_TOKEN"))
    if err != nil {
        log.Fatal(err)
    }
    job, err := client.SubmitJSON(context.Background(), "batch-ts", map[string]int{"limit": 20000}, "")
    if err != nil {
        log.Fatal(err)
    }
    log.Printf("submitted job %s", job.ID)
}
```

[SDK source](sdk/go/) · [Full deploy, migrate, and wait example](docs/REFERENCE.md#go-sdk)

</details>

<details>
<summary><strong>TypeScript SDK</strong> -use a Fetch-compatible server or edge runtime</summary>

The SDK is packaged as `@voyrox/parallax-sdk`. Install it with `npm install @voyrox/parallax-sdk` once published, or use the [local tarball or source instructions](sdk/typescript/README.md).

```ts
import { Parallax, decodeResult } from "@voyrox/parallax-sdk";

const client = new Parallax("https://parallax.example.com", token);
const submitted = await client.submit("batch-ts", { limit: 20_000 });
const job = await client.job(submitted.id);

console.log(job.status, decodeResult(job));
```

Pass a server-side operator token and an HTTPS coordinator origin. [SDK source](sdk/typescript/client.ts) · [npm publishing instructions](sdk/typescript/README.md#publish-to-npm)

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

## Deploy

| Environment | Start here |
| --- | --- |
| Linux or WSL | `make install` and `make run` |
| Docker Compose | [Coordinator and two Wasm workers over TLS](docs/REFERENCE.md#docker-compose) |
| Kubernetes | [Persistent coordinator and individually authenticated workers](docs/REFERENCE.md#kubernetes) |
| Cloudflare Workers | [HTTPS gateway to a Parallax cluster](examples/cloudflare-worker/) |

## Documentation

- [Guest ABI](guest/ABI.md) and examples: [Wasm](examples/batch/), [JavaScript](examples/javascript/), [TypeScript](examples/typescript/), [Python](examples/python/)
- [Architecture, scheduling, and CLI](docs/REFERENCE.md) · [Operations and recovery](docs/OPERATIONS.md)
- [Benchmarks](benchmarks/README.md) · [Linux runtime downloads](RELEASE.md#linux-runtime-archives) · [Roadmap](plan.md)

### Cross-host validation

Use the [SSH harness setup](docs/REFERENCE.md#cross-host-validation) to verify checkpoint handoff between independent Linux hosts.

```sh
make test lint    # Tests and static checks
make bench        # Go microbenchmarks
make benchmark    # End-to-end workloads
```

[License](LICENSE)
