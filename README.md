# Parallax

A distributed WebAssembly runtime for checkpointable workloads that can move between machines without restarting completed work.

Parallax executes bounded Wasm steps using Go and wazero. A coordinator persists each checkpoint, tracks ownership, and can transfer a job to another worker at its next safe point. Developers submit jobs via HTTP or the Go SDK; workers handle execution and operators can request migration without restarting the computation.

**Status:** working experimental MVP for trusted Linux infrastructure. Cooperative checkpoint migration has been validated using a coordinator and two separate worker processes. Full infrastructure automation and production hardening remain in development.

## Features

- Real WebAssembly execution through wazero, with memory limits, step timeouts and guest ABI validation.
- CLI, HTTP control plane and Go client SDK.
- Named worker nodes, heartbeat registration and least-assigned-job initial placement.
- Durable checkpoints, module and input digests, and restart recovery.
- Manual migration at the next committed safe point, with ownership generations and sequence-based fencing.
- Explicit recovery of a worker whose heartbeat expires.
- Integration tests, race detection, CI and a reproducible example Wasm module.

## Architecture

```mermaid
flowchart LR
    Client[CLI / Go SDK] --> C[Coordinator]
    C --> DB[(Durable state)]
    A[Worker A / wazero] --> C
    B[Worker B / wazero] --> C
```

Each worker retrieves its assignment, runs one bounded step in a sandboxed module, exports guest state and submits it with the expected job generation and sequence. A manual migration request marks the destination. The next accepted step commits the checkpoint and changes the owner atomically; the previous generation cannot commit again. The destination restores from the durable checkpoint on its next poll.

## Verified migration

A batch Wasm workload was migrated between two separate worker processes in a local end-to-end demonstration. The destination resumed from the committed checkpoint rather than restarting the computation.

| Observation | Result |
| --- | --- |
| Input | 20,000 integers |
| Source checkpoint observed before request | 3 |
| Destination checkpoint observed after handoff | 6 |
| Final ownership generation | 2 |
| Completed checkpoints | 200 |
| Expected result | 200,010,000 |
| Actual result | 200,010,000 |

This verifies checkpoint continuity and result correctness for the example workload. It is not a throughput benchmark or proof of transparent migration on arbitrary workloads. Distributed deployment across separate physical hosts is still to be validated.

## Quick start

Requires Go 1.24+ on Linux.

```sh
go build -o parallax .
./parallax coordinator --data data
```

In two other terminals:

```sh
./parallax worker --id node-a
./parallax worker --id node-b
```

Deploy the provided deterministic guest. It adds the integers 1 through N in steps of 100, saving its cursor and sum. The input is a four-byte unsigned little-endian integer, and result is an eight-byte unsigned little-endian sum.

```sh
python3 -c 'import struct; open("input.bin","wb").write(struct.pack("<I",10000))'
./parallax deploy batch examples/batch/batch.wasm
./parallax run batch input.bin node-a
./parallax inspect JOB_ID
./parallax migrate JOB_ID node-b
./parallax inspect JOB_ID
```

Replace JOB_ID with the ID from the run output. Watch owner, generation and sequence in JSON. A successful migration request is pending until the next checkpoint. The 10,000-item example should produce 50,005,000; state and result buffers in the JSON API are base64 encoded. If the source becomes unavailable, an operator can recover the job from its most recently committed checkpoint after the 30-second heartbeat window:

```sh
./parallax recover JOB_ID node-b
```

Use `PARALLAX_URL` to point client commands at another coordinator. Workers also accept `--url`. Default binding is loopback; a non-loopback bind requires the explicit `--allow-insecure-remote` flag. Do not expose this unauthenticated MVP on the Internet.

## Application integration

A backend can submit a job after deploying a compatible module. Import the SDK as `parallax "github.com/Voyrox/Parallax/sdk/go"`:

```go
client := parallax.NewClient("http://127.0.0.1:8080")
job, err := client.Submit(ctx, parallax.SubmitRequest{
    Module: "batch",
    Input:  input,
})
if err != nil {
    return err
}
_, err = client.Migrate(ctx, job.ID, "node-b")
```

The optional migration call is an operator action; autonomous scheduling is planned. Any language can call the HTTP API.

| Method | Path |
| --- | --- |
| POST | /v1/modules |
| POST | /v1/jobs |
| GET | /v1/jobs/{id} |
| POST | /v1/jobs/{id}/migrations |
| POST | /v1/jobs/{id}/recover |
| GET | /v1/nodes |
| GET | /healthz |

## Guest ABI

A compatible module exports memory, alloc, dealloc, init, step, state_size, save, restore, result_size and result. Step returns 0 to yield and 1 to complete. Init/restore return 0 on success. Byte buffers use i32 pointers and sizes; guest-defined state must be complete and portable, and input must be immutable. The host checks signatures, memory bounds, limits and digests. Modules cannot import host functions in this MVP. The supplied WAT guest is reproducible via `wat2wasm examples/batch/batch.wat -o examples/batch/batch.wasm`.

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
go test ./integration -bench=. -run='^$'
```

Tests exercise actual Wasm execution, safe-point migration, stale generation rejection, duplicate checkpoint fencing, coordinator restart, expired-owner recovery and corrupted state rejection. `go test ./...`, `go test -race ./...`, `go vet ./...` and binary compilation passed during MVP development. GitHub Actions is configured to check formatting, vet, race tests and compilation.

## What's next

1. Versioned checkpoint schema, SQLite persistence and independent blob storage.
2. Durable migration requests, destination preparation and cancellation/retry logic.
3. Resource telemetry, automatic placement and migration policies.
4. Authentication, TLS, observability and failure testing across actual hosts.
5. Reproducible benchmarks and deployment packaging.

See [plan.md](plan.md) for the remaining implementation tasks.

## Limitations

- Single trusted coordinator with atomic JSON persistence, not replicated storage or SQLite yet.
- Cooperative safe points; each step restores a fresh Wasm instance. No arbitrary instruction-level suspension.
- Destination readiness is based on recent heartbeat, not a prepared instance. Failed targets require explicit recovery.
- At-least-once computation between committed checkpoints; only accepted result/checkpoint commits are fenced. Arbitrary external effects are unsupported.
- No authentication, TLS, public multi-tenancy, autonomous migration, resource telemetry or production-grade isolation yet.
- Coordinator state is persisted as a whole; this is a correctness-focused prototype rather than a high-throughput production runtime.

[Implementation plan](plan.md) · [wazero](https://wazero.io/) · [WebAssembly specification](https://webassembly.github.io/spec/core/)
