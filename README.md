<div align="center">

# PARALLAX

**Move the workload. Keep the progress.**

A self-hosted, distributed runtime for checkpointable computation.

[![Go](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![WebAssembly](https://img.shields.io/badge/WebAssembly-wazero-654FF0?style=flat-square&logo=webassembly&logoColor=white)](https://wazero.io/)
[![Platform](https://img.shields.io/badge/Platform-Linux-222222?style=flat-square&logo=linux&logoColor=white)](https://www.kernel.org/)
[![Status](https://img.shields.io/badge/Status-Experimental-FF9E44?style=flat-square)](#current-status)

[Quick start](#quick-start) · [JavaScript / TypeScript / Python](#script-guests) · [Go SDK](#use-parallax-from-go) · [Architecture](#how-it-works) · [Roadmap](plan.md)

</div>

---

Parallax runs checkpoint-aware WebAssembly, JavaScript, TypeScript and Python functions across a pool of worker nodes. Instead of binding a computation to one machine, it persists completed steps and allows an operator to move the remaining work to another node.

Parallax is a standalone runtime with a Go control plane and worker binary, an Ink-based TypeScript CLI, and an optional Go SDK for existing applications.

```go
client := parallax.NewClient("http://127.0.0.1:8080", parallax.WithToken(os.Getenv("PARALLAX_TOKEN")))

job, err := client.Submit(ctx, parallax.SubmitRequest{
    Module: "batch",
    Input:  binary.LittleEndian.AppendUint32(nil, 10000),
    Node:   "node-a",
})
if err != nil {
    return err
}

_, err = client.Migrate(ctx, job.ID, "node-b")
if err != nil {
    return err
}
```

The caller submits a job and can request a handoff without implementing its own checkpoint transport or ownership protocol. Migration takes effect at the next accepted checkpoint; it is not an instantaneous or transparent process snapshot.

> [!IMPORTANT]
> Parallax is an experimental runtime for trusted Linux infrastructure. It supports cooperative safe-point migration today. JWT authentication and TLS transport are supported. Automatic migration, individual token revocation and production-grade guest isolation are not implemented. Native script execution is opt-in and is **not sandboxed**.

## Quick start

### 1. Install the runtime and CLI

Requires Go 1.24+, Node.js 24+ and Linux. Python 3 is needed only for Python guests.

```sh
git clone https://github.com/Voyrox/Parallax.git
cd Parallax

mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/parallax-runtime" .
export PATH="$HOME/.local/bin:$PATH"

cd cli
npm ci
npm run build
npm link
cd ..
```

The `parallax` command uses Ink and `@inkjs/ui` for its terminal interface. The underlying Go binary is `parallax-runtime`; set `PARALLAX_RUNTIME` if it is installed elsewhere. The CLI is currently installed from source, not a published npm package.

### 2. Start the coordinator and authenticate

In a coordinator terminal:

```sh
parallax coordinator --data data
```

In a second terminal on the coordinator host:

```sh
parallax token --data data --role operator --subject local
parallax login http://127.0.0.1:8080
parallax whoami
```

Paste the generated operator token into the masked login prompt. The CLI stores credentials in a private local file and binds them to the coordinator's URL. The coordinator holds its randomly generated signing key in `data/auth.key`; never distribute this key.

Start two workers in separate terminals on the same host. Each gets a dedicated worker token:

```sh
PARALLAX_TOKEN="$(parallax token --data data --role worker --subject node-a)" parallax worker --id node-a
```

```sh
PARALLAX_TOKEN="$(parallax token --data data --role worker --subject node-b)" parallax worker --id node-b
```

Back in the operator terminal:

```sh
parallax nodes
```

### 3. Deploy and run a WebAssembly function

The included [batch guest](examples/batch/batch.wat) calculates the sum of the integers from 1 to N, yielding every 100 items and serialising its cursor and accumulator.

```sh
python3 -c 'import struct; open("input.bin","wb").write(struct.pack("<I",10000))'

parallax deploy batch examples/batch/batch.wasm
parallax run batch input.bin node-a
```

The second command displays the job ID. Add `--json` to any client command for machine-readable output.

### 4. Migrate the job

While it is running, request a transfer to the second worker and inspect its state:

```sh
parallax migrate JOB_ID node-b
parallax inspect JOB_ID
```

Replace JOB_ID with the id from the submission response. Once a checkpoint has been accepted, the owner changes to node-b and the generation increases. The migration request itself is asynchronous; poll the job until the owner changes.

The example finishes with a result of **50,005,000**. The JSON API serialises binary state and results as base64; the Go SDK returns decoded bytes.

## Script guests

Write a function that processes a bounded batch and returns its next checkpoint. Parallax starts it with `state = null` (Python: `None`) on the first step, then restores the previously committed JSON state on subsequent steps, even on a different machine.

### JavaScript

```js
export function step(state, input) {
    const next = state ?? { cursor: 0, sum: 0 };
    const end = Math.min(next.cursor + 100, input.limit);
    while (next.cursor < end) {
        next.cursor++;
        next.sum += next.cursor;
    }
    return { state: next, done: next.cursor === input.limit, result: next.sum };
}
```

### TypeScript

```ts
type State = { cursor: number; sum: number };
type Input = { limit: number };

export function step(state: State | null, input: Input) {
    const next: State = state ?? { cursor: 0, sum: 0 };
    const end = Math.min(next.cursor + 100, input.limit);
    while (next.cursor < end) {
        next.cursor++;
        next.sum += next.cursor;
    }
    return { state: next, done: next.cursor === input.limit, result: next.sum };
}
```

### Python

```python
def step(state, input):
    next_state = state if state is not None else {"cursor": 0, "sum": 0}
    end = min(next_state["cursor"] + 100, input["limit"])
    while next_state["cursor"] < end:
        next_state["cursor"] += 1
        next_state["sum"] += next_state["cursor"]

    return {
        "state": next_state,
        "done": next_state["cursor"] == input["limit"],
        "result": next_state["sum"],
    }
```

Start the authenticated coordinator as above. If you already have workers running, stop them first, then enable native guests on both workers:

```sh
PARALLAX_TOKEN="$(parallax token --data data --role worker --subject node-a)" parallax worker --id node-a --allow-native-guest
PARALLAX_TOKEN="$(parallax token --data data --role worker --subject node-b)" parallax worker --id node-b --allow-native-guest
```

Run the worker commands in separate terminals. Workers advertise the runtimes they have installed. JavaScript requires Node.js, TypeScript requires Node.js 24+ (erasable type syntax; no type checking), and Python requires Python 3. Install Node.js 24+ to run both JS and TS.

```sh
parallax deploy batch-js examples/javascript/batch.js
parallax deploy batch-ts examples/typescript/batch.ts
parallax deploy batch-py examples/python/batch.py

printf '{"limit":10000}' > input.json
parallax run batch-ts input.json node-a
parallax migrate JOB_ID node-b
parallax inspect JOB_ID
```

Use the returned job ID and substitute `batch-js` or `batch-py` to run the other examples. All three return the JSON number `50005000` for this input (the HTTP API encodes the result bytes as base64).

| Field | Contract |
| --- | --- |
| `input` | Immutable JSON input |
| `state` | JSON checkpoint, initially null |
| `done` | Boolean indicating completion |
| `result` | Final JSON value, required when done |

The Go SDK also exposes `DeployLanguage(ctx, name, language, code)` for script source; submit JSON bytes using the existing `Submit` method.

> [!WARNING]
> Native scripts run in fresh interpreter processes with the worker's OS privileges, not inside a security sandbox. Only run trusted single-file workloads and enable native execution on trusted infrastructure. Dependency packaging and isolation are not implemented. Globals, processes, sockets and interpreter stacks do not migrate.

## Use Parallax from Go

You do not need to run your entire application inside Parallax. Import the [Go SDK](sdk/go/) and submit suitable computation from an existing API server, CLI or backend.

The SDK offers `Connect(url, token)`, `DeployFile`, `SubmitJSON`, `Migrate` and `Wait` to handle script workloads without manually constructing HTTP requests. For example:

```go
client, err := parallax.Connect("https://runtime.example.com", os.Getenv("PARALLAX_TOKEN"))
if err != nil {
    return err
}
if _, err := client.DeployFile(ctx, "batch", "examples/typescript/batch.ts"); err != nil {
    return err
}
job, err := client.SubmitJSON(ctx, "batch", map[string]int{"limit": 10000}, "node-a")
if err != nil {
    return err
}
_, err = client.Migrate(ctx, job.ID, "node-b")
if err != nil {
    return err
}
job, err = client.Wait(ctx, job.ID, 250*time.Millisecond)
```

The following is a complete Wasm example. Save it as `/tmp/parallax-example.go` and run it from the repository root after starting the coordinator and both workers.

```go
package main

import (
    "context"
    "encoding/binary"
    "fmt"
    "log"
    "os"
    "time"

    parallax "github.com/Voyrox/Parallax/sdk/go"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
    defer cancel()

    client := parallax.NewClient("http://127.0.0.1:8080", parallax.WithToken(os.Getenv("PARALLAX_TOKEN")))

    module, err := os.ReadFile("examples/batch/batch.wasm")
    if err != nil {
        log.Fatal(err)
    }

    if _, err := client.Deploy(ctx, "batch", module); err != nil {
        log.Fatal(err)
    }

    input := binary.LittleEndian.AppendUint32(nil, 10000)

    job, err := client.Submit(ctx, parallax.SubmitRequest{
        Module: "batch",
        Input:  input,
        Node:   "node-a",
    })
    if err != nil {
        log.Fatal(err)
    }

    ticker := time.NewTicker(200 * time.Millisecond)
    defer ticker.Stop()

    requested := false
    for {
        job, err = client.Job(ctx, job.ID)
        if err != nil {
            log.Fatal(err)
        }

        switch job.Status {
        case "completed":
            if len(job.Result) != 8 {
                log.Fatal("invalid batch result")
            }
            fmt.Println("owner:", job.Owner)
            fmt.Println("generation:", job.Generation)
            fmt.Println("result:", binary.LittleEndian.Uint64(job.Result))
            return
        case "failed":
            log.Fatal(job.Error)
        }

        if !requested && job.Sequence > 0 {
            if _, err := client.Migrate(ctx, job.ID, "node-b"); err != nil {
                log.Fatal(err)
            }
            requested = true
        }

        select {
        case <-ctx.Done():
            log.Fatal(ctx.Err())
        case <-ticker.C:
        }
    }
}
```

```sh
PARALLAX_TOKEN="$(parallax token --data data --role operator --subject sdk)" go run /tmp/parallax-example.go
```

Expected output with the default worker timing and a successful handoff:

```text
owner: node-b
generation: 2
result: 50005000
```

## How it works

```mermaid
flowchart LR
    App["Application / CLI"] -->|"Submit job"| C["Coordinator"]
    C <--> S[("Durable checkpoints")]
    C <-->|"Assign / commit"| A["Node A · guest runtime"]
    C <-->|"Restore / commit"| B["Node B · guest runtime"]
    A -. "Ownership handoff via coordinator" .-> B
```

A compatible guest executes one bounded step at a time. At the end of each step it exports a portable state blob. The coordinator accepts the state only if the worker still owns the current job generation and expected checkpoint sequence.

```mermaid
sequenceDiagram
    participant A as Node A
    participant C as Coordinator
    participant B as Node B
    A->>C: Commit checkpoint N, generation 1
    C->>C: Request migration to B
    A->>C: Commit checkpoint N+1, generation 1
    C->>C: Persist checkpoint and transfer owner (generation 2)
    B->>C: Request assignment
    C-->>B: Module, input, checkpoint N+1
    B->>B: Restore state and execute next step
    B->>C: Commit checkpoint N+2, generation 2
```

Any subsequent attempt to commit with the old generation is rejected. The destination restores a fresh Wasm instance or script interpreter from the last durable state. That allows the computation to continue without replaying already committed steps.

## Capabilities

| Capability | Current status |
| --- | --- |
| Sandbox-compatible WebAssembly execution | Implemented |
| JavaScript, TypeScript and Python execution (trusted native scripts) | Implemented |
| Language-aware worker placement and migration | Implemented |
| HTTP API, CLI and Go SDK | Implemented |
| Worker registration and initial placement | Implemented |
| Checkpoint save, restore and persistence | Implemented |
| Manual cooperative migration | Implemented |
| Generation fencing and stale commit rejection | Implemented |
| Explicit recovery after worker expiry | Implemented |
| SQLite and durable migration records | Planned |
| Autonomous capacity-aware migration | Planned |
| JWT role and worker identity authentication | Implemented |
| TLS transport | Implemented |
| Cross-host validation, token revocation and automated certificate management | Planned |

## CLI reference

| Command | Purpose |
| --- | --- |
| `login URL` | Save an operator or worker token for a coordinator |
| `whoami` | Verify the active identity |
| `logout` | Remove local saved credentials |
| `token --role ROLE --subject ID` | Issue a JWT on the coordinator host |
| `coordinator --data data` | Start the control plane |
| `worker --id NODE` | Register and execute assigned jobs |
| `deploy NAME FILE` | Upload a Wasm or script module (`.wasm`, `.js`, `.mjs`, `.ts`, `.mts`, `.py`) |
| `run MODULE INPUT_FILE [NODE]` | Submit a job |
| `inspect JOB_ID` | View status, ownership, checkpoints and result |
| `migrate JOB_ID TARGET_NODE` | Request a safe-point migration |
| `recover JOB_ID TARGET_NODE` | Transfer a job after its worker heartbeat expires |
| `nodes` | List registered worker nodes |

Workers accept `--url`, `--interval` and `--step-timeout` and `--allow-native-guest`. Set `PARALLAX_URL` and `PARALLAX_TOKEN` to override saved credentials for automation. The CLI saves one profile per configuration directory. Recovery is available after the current owner's 30-second heartbeat window expires.

## Connect servers across regions

Run the coordinator on one host with a DNS name and a valid TLS certificate. For example:

```sh
parallax coordinator --data data --listen 0.0.0.0:8443 \
  --tls-cert /path/to/fullchain.pem --tls-key /path/to/privkey.pem
```

On the coordinator host, issue one token for each worker (default lifetime 24h, configurable up to 720h):

```sh
parallax token --data data --role worker --subject sydney --ttl 168h
parallax token --data data --role worker --subject los-angeles --ttl 168h
```

Securely transfer each token to its intended host, install the runtime/CLI there, then connect:

```sh
parallax login https://runtime.example.com:8443
parallax worker --id sydney
```

On the second host, use its own token and ID:

```sh
parallax login https://runtime.example.com:8443
parallax worker --id los-angeles
```

On your workstation, log in with a separately generated operator token, run `parallax nodes`, and deploy, inspect or migrate workloads. Workers connect outbound to the coordinator; they do not need to accept inbound connections or communicate directly with one another.

Authentication uses [golang-jwt/jwt](https://github.com/golang-jwt/jwt) v5 with HS256, issuer/audience/expiry validation and node-bound worker identities. Remote HTTP is rejected. Operators may submit and manage jobs; workers may only register, fetch assignments and commit as their own node ID. Tokens expire and can be reissued locally; individual revocation and automatic renewal are not implemented. Protect the operator token and signing key, and run native guests only on trusted infrastructure. For local development only, `coordinator --insecure-local` explicitly disables authentication on loopback.

## HTTP API

All public client operations are also available over HTTP using `Authorization: Bearer TOKEN` (except the public health check):

| Method | Endpoint |
| --- | --- |
| GET | `/v1/auth/me` |
| POST | `/v1/modules` |
| POST | `/v1/jobs` |
| GET | `/v1/jobs/{id}` |
| POST | `/v1/jobs/{id}/migrations` |
| POST | `/v1/jobs/{id}/recover` |
| GET | `/v1/nodes` |
| GET | `/healthz` |

## Write a WebAssembly guest

The Wasm guest ABI is intentionally explicit. A module must export its memory, allocator functions and the following execution functions.

| Export | Purpose |
| --- | --- |
| `init` | Initialise from immutable input bytes |
| `step` | Perform bounded work (0 = yield, 1 = complete) |
| `state_size`, `save` | Export portable logical state |
| `restore` | Restore that state in a fresh instance |
| `result_size`, `result` | Export the final result |

The memory buffer ABI uses i32 pointers and lengths. Init and restore return 0 on success. The full example in [batch.wat](examples/batch/batch.wat) exports the required allocator and deallocator.

```sh
wat2wasm examples/batch/batch.wat -o examples/batch/batch.wasm
```

Guest input must be immutable, and all required mutable state must be serialisable. Host imports, native sockets, external subprocesses and arbitrary third-party effects are not supported by the current ABI.

## Current status

The MVP was validated with one coordinator and two separate local worker processes. A running batch of 20,000 integers moved between nodes and completed with the correct result.

| Observation | Value |
| --- | ---: |
| Source checkpoint observed before request | 3 |
| Destination checkpoint observed after handoff | 6 |
| Final ownership generation | 2 |
| Completed checkpoints | 200 |
| Expected result | 200,010,000 |
| Actual result | 200,010,000 |

Native JavaScript, TypeScript and Python guests were also verified with the CLI, one coordinator and two local workers. Each moved from node-a to node-b, finished at generation 2 with 20 checkpoints, and returned 2,001,000 (the sum of 1 to 2,000).

The authenticated Ink CLI flow was also tested with two individually authenticated local workers: a TypeScript job finished on node-b at generation 2 with 50 checkpoints and the correct result of 12,502,500. Masked interactive login was verified against a TLS-enabled coordinator.

These are correctness demonstrations, not throughput claims or proof of migration between separate physical hosts.

### Development

```sh
go test ./...
go test -race ./...
go vet ./...
npm ci --prefix cli
npm test --prefix cli
go test ./integration -bench=. -run='^$'
```

The existing tests cover JavaScript, TypeScript and Python checkpoint handoffs, language-aware placement, native interpreter timeout and output limits, real Wasm execution, checkpoint handoff, stale generation rejection, duplicate checkpoint fencing, coordinator restart, expired-owner recovery and corrupt state rejection. Authentication tests cover expired, tampered and wrong-key tokens, worker impersonation and authenticated checkpoint ownership transfers. Build, vet and race tests passed locally.

### Limitations

- Script guests require explicit native execution opt-in; native execution has no security sandbox or package isolation.
- One authoritative coordinator persists its full state in atomically replaced JSON. SQLite and independent checkpoint storage are planned.
- Migration is cooperative, not transparent instruction-level suspension. Each step currently restores a fresh instance.
- A recent heartbeat is the basis of destination availability; the durable prepare/commit/activate protocol is planned.
- Work between committed checkpoints may be repeated after failure; arbitrary external effects are not exactly-once.
- The default coordinator listen address is loopback. Non-loopback binds require TLS and authentication. The current implementation is experimental and should only be used on trusted, restricted infrastructure.

See [plan.md](plan.md) for remaining implementation milestones.

## License

See [LICENSE](LICENSE).

---

<div align="center">

**Parallax** · [Source](src/) · [Go SDK](sdk/go/) · [Development plan](plan.md)

</div>
