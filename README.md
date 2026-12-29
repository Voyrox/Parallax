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

Parallax is a standalone application: one binary runs the coordinator, workers and command-line client. Existing applications can optionally use the Go SDK or HTTP API to submit and migrate their workloads.

```go
client := parallax.NewClient("http://127.0.0.1:8080")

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
> Parallax is an experimental runtime for trusted Linux infrastructure. It supports cooperative safe-point migration today. Automatic migration, remote authentication and production-grade isolation are not implemented. Native script execution is opt-in and is **not sandboxed**.

## Quick start

### 1. Build Parallax

Requires Go 1.24 or later on Linux.

```sh
git clone https://github.com/Voyrox/Parallax.git
cd Parallax
go build -o parallax .
```

### 2. Start a coordinator and two workers

Open three terminals in the project directory:

**Coordinator**

```sh
./parallax coordinator --data data
```

**Worker A**

```sh
./parallax worker --id node-a
```

**Worker B**

```sh
./parallax worker --id node-b
```

### 3. Deploy and run a WebAssembly function

The included [batch guest](examples/batch/batch.wat) calculates the sum of the integers from 1 to N, yielding every 100 items and serialising its cursor and accumulator.

```sh
python3 -c 'import struct; open("input.bin","wb").write(struct.pack("<I",10000))'

./parallax deploy batch examples/batch/batch.wasm
./parallax run batch input.bin node-a
```

The second command returns a JSON job record. Copy its id.

### 4. Migrate the job

While it is running, request a transfer to the second worker and inspect its state:

```sh
./parallax migrate JOB_ID node-b
./parallax inspect JOB_ID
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

Start the coordinator as above and enable native guests on both workers:

```sh
./parallax worker --id node-a --allow-native-guest
./parallax worker --id node-b --allow-native-guest
```

Run the worker commands in separate terminals. Workers advertise the runtimes they have installed. JavaScript requires Node.js, TypeScript requires Node.js 24+ (erasable type syntax; no type checking), and Python requires Python 3. Install Node.js 24+ to run both JS and TS.

```sh
./parallax deploy batch-js examples/javascript/batch.js
./parallax deploy batch-ts examples/typescript/batch.ts
./parallax deploy batch-py examples/python/batch.py

printf '{"limit":10000}' > input.json
./parallax run batch-ts input.json node-a
./parallax migrate JOB_ID node-b
./parallax inspect JOB_ID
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

The following is a complete example. Save it as `/tmp/parallax-example.go` and run it from the repository root after starting the coordinator and both workers.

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

    client := parallax.NewClient("http://127.0.0.1:8080")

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
go run /tmp/parallax-example.go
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
| Authenticated multi-host deployment | Planned |

## CLI reference

| Command | Purpose |
| --- | --- |
| `coordinator --data data` | Start the control plane |
| `worker --id NODE` | Register and execute assigned jobs |
| `deploy NAME FILE` | Upload a Wasm or script module (`.wasm`, `.js`, `.mjs`, `.ts`, `.mts`, `.py`) |
| `run MODULE INPUT_FILE [NODE]` | Submit a job |
| `inspect JOB_ID` | View status, ownership, checkpoints and result |
| `migrate JOB_ID TARGET_NODE` | Request a safe-point migration |
| `recover JOB_ID TARGET_NODE` | Transfer a job after its worker heartbeat expires |
| `nodes` | List registered worker nodes |

Workers accept `--url`, `--interval` and `--step-timeout` and `--allow-native-guest`. Set `PARALLAX_URL` for client commands. Recovery is available after the current owner's 30-second heartbeat window expires.

## HTTP API

All public client operations are also available over HTTP:

| Method | Endpoint |
| --- | --- |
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

These are correctness demonstrations, not throughput claims or proof of migration between separate physical hosts.

### Development

```sh
go test ./...
go test -race ./...
go vet ./...
go test ./integration -bench=. -run='^$'
```

The existing tests cover JavaScript, TypeScript and Python checkpoint handoffs, language-aware placement, native interpreter timeout and output limits, real Wasm execution, checkpoint handoff, stale generation rejection, duplicate checkpoint fencing, coordinator restart, expired-owner recovery and corrupt state rejection. Build, vet and race tests passed locally during MVP development.

### Limitations

- Script guests require explicit native execution opt-in; native execution has no security sandbox or package isolation.
- One authoritative coordinator persists its full state in atomically replaced JSON. SQLite and independent checkpoint storage are planned.
- Migration is cooperative, not transparent instruction-level suspension. Each step currently restores a fresh instance.
- A recent heartbeat is the basis of destination availability; the durable prepare/commit/activate protocol is planned.
- Work between committed checkpoints may be repeated after failure; arbitrary external effects are not exactly-once.
- The default coordinator listen address is loopback. A non-loopback bind requires `--allow-insecure-remote`. Do not expose this unauthenticated runtime to the Internet.

See [plan.md](plan.md) for remaining implementation milestones.

## License

See [LICENSE](LICENSE).

---

<div align="center">

**Parallax** · [Source](src/) · [Go SDK](sdk/go/) · [Development plan](plan.md)

</div>
