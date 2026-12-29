# Parallax

**A distributed WebAssembly runtime for workloads that can move between machines without restarting their completed work.**

Parallax is a planned Go-based execution platform for long-running, checkpoint-aware functions. Developers submit work to the runtime instead of managing individual worker machines. Parallax runs the function, persists its progress, and can move it to another node during maintenance, resource pressure or load imbalance.

> Status: design and planning. No runtime, CLI, API or migration capability has been implemented yet. All commands and interfaces below are proposed.

## Why Parallax?

Normally, a failed or rescheduled worker may have to restart a computation from the beginning unless the application manages recovery itself. Parallax makes checkpointing, execution ownership and cross-node migration part of the runtime lifecycle.

Target workloads include media processing in independently checkpointable chunks, batch analytics, scientific computation, document processing and long-running data transformations. Short-lived HTTP handlers are not the primary target.

The initial implementation uses **cooperative migration at explicit safe points**. It does not transfer a native call stack, an arbitrary suspended WebAssembly instruction, open sockets or external processes. A compatible guest yields, serialises its logical state, and resumes from that state on another node.

## Design

```mermaid
flowchart TD
    App[Developer application] --> API[HTTP API / Go SDK]
    CLI[parallax CLI] --> API
    API --> C[Coordinator: job ownership and scheduling]
    C --> A[Node A: parallaxd + wazero]
    C --> B[Node B: parallaxd + wazero]
    A --> CP[(Durable checkpoints)]
    B --> CP
    A -. checkpoint transfer .-> B
    A --> M[Metrics]
    B --> M
```

- **parallaxd**: daemon that hosts sandboxed WebAssembly modules and runs bounded execution steps.
- **parallax**: CLI for deploying modules, submitting jobs, inspecting progress and requesting migration.
- **Coordinator**: authoritative job ownership, scheduling and fencing generations.
- **Go client SDK**: optional typed wrapper around the HTTP API; clients in other languages can use HTTP directly.
- **Guest ABI**: versioned, language-neutral contract for initialisation, bounded steps and state save/restore.
- **Checkpoint store**: durable, versioned state associated with an immutable module digest.
- **Migration manager**: coordinates safe-point handoff and handles retries and incomplete transfers.

## Example integration

A document-services backend needs to transform a large batch of documents. It packages the transformation as a compatible Wasm module and submits jobs using the API. The backend does not need to run inside Parallax.

Proposed commands:

```sh
parallax deploy --name transformer ./transformer.wasm
parallax run transformer --input batch.json
parallax jobs inspect <job-id>
parallax jobs migrate <job-id> --to node-b
parallax nodes list
```

Proposed Go client:

```go
client := parallax.NewClient("http://coordinator:8080")
job, err := client.Submit(ctx, parallax.SubmitRequest{
    Module: "transformer",
    Input:  input,
})
if err != nil {
    return err
}

// Optional: an operator or another orchestration system can request migration.
// Normally the scheduler handles placement and migration automatically.
err = client.Migrate(ctx, job.ID, "node-b")
```

A guest implements bounded steps and explicit serialisable state. For example, a batch transform stores its cursor, accumulator and deterministic progress sequence rather than retaining an uncheckpointable call stack.

```text
Node A starts job 42
    -> step completes items 0–499
    -> safe point reached; checkpoint 5 saved
    -> destination verifies module and checkpoint
    -> coordinator transfers ownership (generation 2)
Node B restores checkpoint 5
    -> step begins at item 500
    -> Node A cannot commit work using generation 1
```

Checkpointing cannot make arbitrary external effects exactly-once. Guests must use idempotency keys, or a transactional sink/outbox, for effects that can be retried after a crash.

## Planned technology

| Layer | Choice |
|---|---|
| Runtime and tooling | Go |
| Wasm host | [wazero](https://wazero.io/) |
| API and transport | net/http, JSON; streaming binary checkpoint bodies |
| Persistence | SQLite for coordinator and node metadata; durable checkpoint blobs |
| Observability | structured slog logs, Prometheus-compatible metrics |
| Verification | Go tests, race detector, fault injection, benchmarks |

Start with one authoritative coordinator and two Linux worker nodes. A replicated coordinator and stronger availability guarantees are future work.

## Development milestones

- [ ] Run a deterministic Wasm guest and enforce resource boundaries.
- [ ] Save and restore guest state locally with repeatable results.
- [ ] Deploy a module and submit a job through the daemon and CLI.
- [ ] Transfer verified checkpoints between two real processes.
- [ ] Implement durable ownership transfer, generation fencing and crash recovery.
- [ ] Add capacity-aware scheduling and migration hysteresis.
- [ ] Benchmark migration downtime, throughput, checkpoint overhead and failure recovery.

See [plan.md](plan.md) for the detailed build sequence, contracts, failure cases and test criteria.

## Scope and limitations

- Compatible guests only; not a replacement for Docker, a general VM hypervisor, or transparent process migration.
- A checkpoint contains guest-defined state and runtime metadata, not arbitrary host handles or native frames.
- During network partitions, workers may retain uncommitted local computation, but stale owners must not commit protected effects.
- The initial single coordinator is a deliberate availability limitation.
- Security isolation must be tested and hardened before handling untrusted public workloads.

## References

- [wazero](https://wazero.io/docs/) — Go WebAssembly runtime documentation.
- [WebAssembly specification](https://webassembly.github.io/spec/core/) — module semantics.
- [Live migration of compiled Wasm modules across the Compute Continuum](https://doi.org/10.1016/j.sysarc.2025.103532) — research background; Parallax initially targets a narrower cooperative contract.
