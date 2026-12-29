# Parallax — implementation plan

## Current implementation

The first milestone is implemented: a Go CLI, coordinator, worker, HTTP client SDK, wazero runtime, cooperative guest ABI, durable checkpoint and ownership records, manual safe-point migration, explicit recovery of an expired owner, and tests. The executable provides coordinator and worker subcommands rather than separate daemons. Code lives under `src/`.

The current architecture uses atomic JSON replacement and a Linux directory lock rather than SQLite; checkpoints and module bytes live in authoritative coordinator state. Workers fetch assignments and restore a fresh instance on each bounded step. This deliberately small protocol transfers ownership atomically with the next completed checkpoint; it does not yet pre-stage a destination or have distinct migration records. No autonomous migration, mTLS, public tenant support, or replicated coordinator is implemented. Treat the remaining sections as a roadmap; interfaces may evolve to match the running implementation.

## 0. Project objective and constraints

Build a real, self-hosted Go runtime that transfers a compatible running workload from one machine to another at a cooperative safe point. Start with a deterministic batch guest, two worker processes and one durable coordinator. Demonstrate a final result identical to uninterrupted execution, with no committed progress duplicated during ownership transfer.

Do not begin by writing a Wasm interpreter, building a dashboard, cloning a serverless platform or implementing arbitrary instruction-level snapshots. Use wazero for execution. The detailed interfaces below are design targets unless explicitly marked implemented above.

## 1. Bootstrap the repository

Create the Go module and executable layout:

```text
parallax/
  cmd/
    parallax/                 # CLI
    parallaxd/            # worker daemon
    parallax-coordinator/      # scheduling, job ownership
  src/
    wasm/                # wazero host and ABI
    job/                 # state machine and records
    checkpoint/          # envelope, verification, storage
    migration/           # handoff protocol
    coordinator/         # durable ownership and command API
    scheduler/           # placement and migration policy
    worker/              # execution loop, heartbeat
    transport/           # HTTP server/client and streaming
    storage/             # SQLite transactions
    observability/       # metrics and structured logs
  sdk/go/                # public Go client
  guest/                 # ABI spec and guest shim
  examples/batch/        # deterministic checkpoint-aware guest
  integration/
  benchmarks/
  docs/
  go.mod
  README.md
  plan.md
```

- [ ] Initialise with `go mod init github.com/Voyrox/Parallax`; pin a supported Go version and module dependencies.
- [ ] Use standard library net/http, context, log/slog, crypto/sha256 and testing initially. Add wazero, and choose a maintained SQLite driver.
- [ ] Set up CI: gofmt check, go vet ./..., go test ./..., go test -race ./... on Linux.
- [ ] Separate daemon commands from core packages; keep the Go client as the supported public API and treat packages under src/ as implementation details (Go does not enforce package privacy for src/).
- [ ] Document config, data directories, bind addresses and timeouts. Default to loopback until authentication is implemented.

Acceptance: three commands build, tests run in CI, no service needs cloud infrastructure.

## 2. Freeze the guest ABI before implementing migration

Design this as a state machine, not a magical memory snapshot. A guest computes one bounded unit of work, returns a status and exports a state blob; its call stack has unwound at the checkpoint boundary.

Proposed core Wasm exports using i32 values and a linear-memory buffer ABI:

| Export | Signature | Contract |
|---|---|---|
| memory | Wasm memory | Guest buffers validated by host |
| alloc | (size i32) -> ptr i32 | Allocate guest memory |
| dealloc | (ptr i32, size i32) -> void | Release a host-requested buffer |
| init | (ptr i32, len i32) -> status i32 | Initialise with immutable job input |
| step | () -> status i32 | Execute bounded work, yield or finish |
| state_size | () -> size i32 | Size of serialised logical state |
| save | (ptr i32, cap i32) -> len i32 | Copy state into a host-allocated guest buffer; must not mutate logical progress |
| restore | (ptr i32, len i32) -> status i32 | Reconstruct guest state on a fresh instance |
| result_size | () -> size i32 | Size of final result when complete |
| result | (ptr i32, cap i32) -> len i32 | Copy final result |

Define enum values, errors, max size, ABI version, memory bounds, allocation ownership and guest determinism assumptions in guest/ABI.md. Guest must encode all necessary mutable state, version its schema and avoid storing process-local pointers in checkpoint bytes. No sockets, threads, direct filesystem access or native subprocesses in v1.

- [ ] Implement tiny guest in a Wasm-targeting language (e.g. TinyGo) that iterates over a fixed set of values, stores cursor + accumulator, and yields every batch.
- [ ] Verify toolchain and actual exported signatures; commit guest source and reproducible build instructions, optionally a generated fixture.
- [ ] Add malformed exports, buffer bounds, oversized state and invalid status tests.

Acceptance: uninterrupted result equals fresh-instance restore + completion at every tested step boundary.

## 3. Embed wazero and implement local execution

- [ ] Build Runtime type wrapping wazero.Runtime, compile cache and module instantiation. Reuse compiled modules by content digest; isolate jobs in separate module instances.
- [ ] Implement Load, NewInstance, Init, Step, Snapshot, Restore, Result, Close with explicit errors and context deadlines.
- [ ] Pass input/state through checked guest-memory access; copy bytes out immediately before the guest mutates memory. Validate every offset and length; reject integer overflow.
- [ ] Limit memory pages, module/input size, checkpoint size and concurrent jobs. Use supported wazero context cancellation configuration to terminate non-cooperative calls; a terminated call is not a safe checkpoint.
- [ ] Only expose minimum host functions needed for this ABI. Avoid automatically granting WASI filesystem/network capabilities; restrict guest I/O in v1.
- [ ] Keep state transitions per job serialized; cancel gracefully between steps. Run untrusted-workload hardening later and enforce process-level limits if needed.

Acceptance: deterministic jobs execute, timeouts terminate a runaway guest, limits and malformed ABI inputs fail safely. go test -race passes.

## 4. Persistent jobs and checkpoints

Define immutable module SHA-256 digest, input digest, JobID, NodeID, ownership generation, checkpoint sequence, ABI/state schema version and job status. State machine:

```text
queued -> running -> quiescing -> checkpointed -> transferring
       -> prepared -> running (new owner) -> completed
                       \
                        -> failed / recovery required
```

Store checkpoint payload and envelope (version, job ID, module/input digests, schema version, generation, sequence, payload size, SHA-256, created time). Generation may change on transfer; checkpoint records the generation that produced it.

- [ ] Implement atomic local blob writes using temporary file, fsync, rename and directory fsync; persist metadata only after the blob is durable. Clean orphaned blobs on startup; never expose a partial checkpoint.
- [ ] Track latest committed checkpoint monotonically by sequence. Reject stale generations, corrupted payloads and module/schema mismatches.
- [ ] Store modules by content hash and input blobs durably. Verify digests before restoring.
- [ ] Define CheckpointStore interface (Put/Get/List/Delete) and use local durable storage first; coordinator-backed shared storage or replicated copy is needed for recovery after source disk loss.
- [ ] Add SQLite migrations, transactions and recovery tests. Reconstruct work from durable metadata after daemon restart.

Acceptance: kill the worker after a persisted checkpoint; restart with module, original input and checkpoint; continue to the same final result. Corrupt checkpoints rejected.

## 5. Control plane, daemon, CLI and client

Build an HTTP/JSON control plane with stable /v1 routes. Bind locally by default. Use opaque IDs and structured error responses. Do not expose workload submission publicly until auth and isolation are reviewed.

| Route | Meaning |
|---|---|
| POST /v1/modules | Upload Wasm bytes + name; return digest |
| POST /v1/jobs | Submit immutable module digest + input; return job ID |
| GET /v1/jobs/{id} | Status, progress, owner, generation |
| POST /v1/jobs/{id}/migrations | Request destination; return migration ID (202) |
| GET /v1/migrations/{id} | Durable migration progress/result |
| GET /v1/nodes | Registered workers, capacity and heartbeat |
| GET /healthz | Process health |
| GET /readyz | Can accept relevant traffic |
| GET /metrics | Prometheus metrics |

Internal endpoints: node register/heartbeat, assignment polling, checkpoint upload/download, prepare/ack, ownership query, commit/progress. Specify request schema, size limits, context deadlines, retryable status codes and idempotency keys in docs/API.md.

- [ ] Coordinator keeps authoritative job/ownership records in SQLite; all mutations in transactions.
- [ ] Worker heartbeats report capacity, active job IDs, current generations and queue depth; status information is advisory.
- [ ] CLI wraps API: deploy, run, jobs inspect/migrate, nodes list. Use clear non-zero errors.
- [ ] Build sdk/go with NewClient, Submit, Job, Migrate, Migration and context-aware calls. Migration is asynchronous; a request acknowledgement is not success.
- [ ] Add application example that submits a batch job using Go or curl; the application may run outside the cluster.

Acceptance: two locally started worker processes register; client uploads a real module, submits a job and retrieves a result.

## 6. Cross-node migration protocol (core contribution)

Use one durable coordinator as the ownership authority for v1. Do not rely on timeouts, heartbeat loss or a source ACK alone to establish a new owner. A monotonically increasing generation fences stale owners at commit time.

Protocol (every command carries a migration ID and expected generation):
1. Request: coordinator verifies source owner, target availability and no in-flight migration; persist request and prevent conflicting ownership changes.
2. Quiesce: source reaches the next safe point, stops scheduling steps, persists a final checkpoint and reports its sequence/digest. Source remains paused. A timeout before quiesce aborts; do not take a mid-call snapshot.
3. Transfer: stream the immutable module, input and checkpoint to durable shared/coordinator storage or destination; verify digests and bounds. Keep a recoverable authoritative copy before declaring prepare complete.
4. Prepare: target instantiates a fresh module, restores the state and validates readiness, but executes no steps and commits no effects. Persist prepared acknowledgement.
5. Commit: coordinator transaction conditionally updates owner, increments generation, records checkpoint and marks migration committed. This is the point of no return; source generation is stale.
6. Activate: destination checks durable ownership/generation and begins bounded execution. Source closes its paused instance only once ownership transfer is known. Retry lost acknowledgements idempotently.
7. Cleanup: remove only obsolete staging blobs after retention; keep a recoverable latest checkpoint.

Failure policy:
- Transfer fails / destination rejects before commit: discard target staging; resume source only after coordinator records abort and confirms old ownership.
- Target crashes after commit: source cannot simply resume. Recover from durable checkpoint with a newly issued generation and verified authority; retried work since the last checkpoint may repeat.
- Source crashes before final checkpoint: use prior durable checkpoint, with possible lost uncommitted progress. If none exists, restart or fail explicitly.
- Coordinator unreachable: no new ownership changes and no protected effect commits. Workers pause at boundaries; recovery queries the durable record.
- Commit response lost: read migration state; never guess whether ownership changed.
- Network split: stale executions may still compute locally, but every result/progress/effect commit must validate current generation in the authoritative transaction or a sink that enforces fencing.

Define safety invariants: at most one authorised generation for committing a job; checkpoint sequence cannot move backwards; a target cannot activate before durable commit; a stale generation cannot publish results. This does not guarantee exactly-once arbitrary third-party API calls. For v1 use pure computations plus fenced result commits; later add idempotency keys/outbox or transactional integrations.

- [ ] Implement migration state machine and durable transitions first; unit-test invalid transitions.
- [ ] Build binary streaming transfer with temp files, bounded bodies, SHA-256 and retry-safe IDs.
- [ ] Implement prepare/commit/activate and ownership fencing, including cancellation and idempotency.
- [ ] Add fault injection at every transition: dropped reply, duplicate message, corrupted blob, source/target/coordinator crash, timeout, restart, partition.
- [ ] Run integration using two OS processes with separate data directories, then two real hosts.

Acceptance: a running batch job migrates at a non-zero cursor, source stops authorised commits, destination completes correctly, and all tested crash boundaries recover or fail explicitly without duplicate authorised completion.

## 7. Automatic placement and migration

Keep manual migration first. Add automatic decisions only after the protocol passes failure tests.

- [ ] Record CPU utilisation, memory availability, queue depth, active jobs, checkpoint size, checkpoint duration, transfer bandwidth and estimated remaining work.
- [ ] Implement baseline round-robin and capacity-aware placement; use observed behaviour, not just CPU percentage.
- [ ] Estimate benefit: predicted completion time on source minus predicted completion time on target and the pause/transfer/restore cost. Migrate only if expected gain exceeds a configurable margin.
- [ ] Add hysteresis, cooldown, minimum dwell time, consecutive overload samples, stale telemetry rejection, capacity reservation and a migration budget to prevent thrashing.
- [ ] Use simulated policy tests for decision logic; validate it with real workloads and Linux network shaping. Never migrate tasks lacking compatible checkpoints.

Acceptance: under induced load, the policy makes a justified placement decision and does not ping-pong jobs. Compare with no migration and manual migration.

## 8. Security and operational hardening

- [ ] TLS/mTLS or authenticated control plane and per-node identity, authorisation for submit/inspect/migrate, tenant scoping if introduced.
- [ ] Immutable module digest validation; restrict module upload, inputs, checkpoints, logs and result sizes. Content hashes detect corruption, not publisher identity; add signed modules if necessary.
- [ ] Audit ownership transfers and reject replayed or conflicting control commands; use stable request IDs.
- [ ] Sandbox guest capabilities; no arbitrary host I/O. Add Linux process-level memory/CPU limits as defence in depth.
- [ ] Handle disk full, quota exhaustion, cancellation, worker draining and shutdown.
- [ ] State documented trust boundaries: a malicious worker or compromised coordinator is outside the v1 threat model; no claims of production-grade isolation.
- [ ] Package binaries, example configuration and systemd or containers only after integration tests pass.

## 9. Benchmarks and demonstration

Measure real executions, not solely simulation. Record hardware, Go/runtime versions, module size, workload, repetitions and network conditions.

| Metric | How to measure |
|---|---|
| Migration downtime | Time from source final safe-point pause to destination first resumed step |
| Checkpoint size/latency | Serialized bytes and elapsed durable write |
| Transfer latency | Verified blob transfer time, including retries |
| Recovery time | Failure detection to resumed valid owner |
| Runtime overhead | Same workload without/with periodic checkpoints |
| Throughput / latency | Jobs per second and p50/p95/p99 completion times |
| Correctness | Result digest and progress sequence vs uninterrupted run |
| Policy effectiveness | Completion time, migration count, network bytes vs baseline |

- [ ] Baselines: uninterrupted execution, restart-from-zero on relocation, local checkpoint/restore, cross-node handoff.
- [ ] Vary step interval, checkpoint size, CPU pressure, worker count, latency and packet loss.
- [ ] Show trade-off between checkpoint frequency, lost work and overhead; report negative outcomes honestly.
- [ ] Publish reproducible scripts, raw benchmark data, failure matrix and engineering write-up.

## 10. Release gates and deferred ideas

MVP is complete when a developer can deploy a real compatible module, submit a non-trivial job via API, observe progress, manually migrate it between two hosts, and verify identical output and fenced completion. Automatic scheduling is a second milestone.

Defer: arbitrary transparent Wasm call-stack capture, cross-engine native/JIT state transfer, open socket migration, general-purpose HTTP request migration, multi-tenant public cloud, peer-to-peer consensus, replicated coordinator, complex dashboard and Kubernetes integration. Research those only once the cooperative model is demonstrably correct.

## Suggested implementation order

1. ABI and deterministic guest; local step execution.
2. Checkpoint storage and fresh-instance restore.
3. Durable coordinator and two worker processes.
4. Manual safe-point migration and fencing.
5. Integration fault matrix and benchmarks.
6. Automatic migration, security and deployment polish.

References: [wazero docs](https://wazero.io/docs/), [Wasm specification](https://webassembly.github.io/spec/core/), [Wasm live migration research](https://doi.org/10.1016/j.sysarc.2025.103532). Verify exact runtime APIs against the pinned version during development.
