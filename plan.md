# Parallax — remaining implementation plan

This roadmap starts from the current cooperative-migration runtime. It contains only unfinished work. See [README.md](README.md) for implemented features, commands and verified migration results.

## 1. Versioned checkpoint storage

Replace whole-state JSON persistence with transactional metadata and independent immutable checkpoint/module blobs. Preserve the current ownership-generation and checkpoint-sequence invariants.

- [ ] Define a versioned checkpoint envelope: job ID, module SHA-256, input SHA-256, guest ABI and state schema versions, producing generation, sequence, size, checksum and creation time.
- [ ] Introduce storage interfaces under `src/store/` for job metadata and checkpoint/module blobs. Keep the existing coordinator-facing behavior stable.
- [ ] Choose a maintained SQLite driver, create schema migrations and implement transactional job and ownership updates.
- [ ] Implement independent content-addressed blob storage with bounded, streaming reads/writes, temporary files, fsync, rename and directory fsync. Publish metadata only after the blob is durable.
- [ ] Add retention and garbage collection for checkpoints, orphaned files and unreferenced module/input blobs. Preserve the latest recoverable checkpoint.
- [ ] Add a migration/import path from the existing JSON store, or explicitly document and enforce a clean-store upgrade policy.

**Acceptance:** durable checkpoint data survives coordinator restart, a failed database/blob write cannot publish partial data, and incompatible checkpoint versions are rejected.

## 2. Migration protocol hardening

Extend the current safe-point handoff into an explicit prepare/commit/activate protocol. A recent heartbeat by itself must not be treated as proof that the destination can restore a guest.

### Proposed additions

```mermaid
stateDiagram-v2
    [*] --> Requested
    Requested --> Quiescing
    Quiescing --> Checkpointed
    Checkpointed --> Preparing
    Preparing --> Prepared
    Prepared --> Committed
    Committed --> Activated
    Activated --> Completed
    Requested --> Aborted
    Quiescing --> Aborted
    Checkpointed --> Aborted
    Preparing --> Aborted
    Prepared --> Aborted
    Committed --> RecoveryRequired
    Activated --> RecoveryRequired
```

- [ ] Add durable migration records with unique IDs, source, destination, expected generation, checkpoint sequence, state, timestamps and error details.
- [ ] Introduce a quiesce operation that stops source execution at a safe point and holds ownership while the destination prepares.
- [ ] Implement explicit destination preparation: verify module/input/checkpoint digests, instantiate and restore the appropriate guest runtime, and acknowledge readiness without executing steps.
- [ ] Commit ownership transfer transactionally only after the prepared acknowledgement; route activation to the new owner using its generation.
- [ ] Add idempotent request IDs, retries, pre-commit cancellation, timeout handling and post-commit recovery. A lost response must be resolved from durable state, not guessed.
- [ ] Expose migration status and cancellation through the HTTP API, SDK and CLI. Keep existing endpoint compatibility where practical.
- [ ] Improve worker draining and graceful shutdown so a healthy source can relinquish its jobs safely during maintenance.

**Acceptance:** an incompatible or unavailable target cannot take ownership. A pre-commit failure allows a verified source to resume; a post-commit failure requires fenced recovery rather than reverting ownership.

## 3. Guest ABI and execution resilience

- [ ] Publish `guest/ABI.md` describing exact exports, status codes, pointer/length types, memory ownership, error semantics, version compatibility and determinism requirements.
- [ ] Add a reusable compiled-Wasm guest SDK or shim for a high-level language and realistic examples with state beyond a counter and accumulator.
- [ ] Version the script JSON checkpoint contract and validate guest runtime compatibility across nodes (interpreter and dependency versions).
- [ ] Define dependency packaging, deterministic execution constraints and optional warm interpreter reuse for script guests.
- [ ] Expand malformed-module tests: missing or incorrectly typed exports, invalid pointers, oversized checkpoint/result buffers, invalid status and non-cooperative execution timeouts.
- [ ] Implement a bounded compiled-module cache eviction policy and test recovery after reaching its capacity.
- [ ] Add global and per-worker concurrency limits and process-level CPU/memory isolation as defence in depth.
- [ ] Investigate optional warm instance reuse between checkpoints without weakening the ability to restore on a different node.

**Acceptance:** incompatible or malicious guest inputs fail safely, capacity exhaustion is bounded, and supported SDK guests preserve equivalent results across checkpoints.

## 4. Resource-aware scheduling

Create `src/scheduler/` and use the hardened migration protocol rather than bypassing it. Initial placement currently uses assigned-job counts; capacity-aware decisions and autonomous migration remain unfinished.

- [ ] Extend heartbeats with worker CPU/memory availability, active and queued work, resource limits and telemetry timestamp.
- [ ] Record per-job progress rate, checkpoint duration/size, transfer bandwidth, restoration latency and estimated remaining work.
- [ ] Implement configurable round-robin and capacity-aware placement policies as comparison baselines.
- [ ] Estimate whether a migration is beneficial:

  `benefit = expected source completion time - expected destination completion time - migration cost`

  Require positive benefit above a configured margin; defer decisions when telemetry is stale or unreliable.
- [ ] Implement cooldowns, hysteresis, minimum dwell time, consecutive overload samples, capacity reservations and a migration budget.
- [ ] Add autonomous scheduling and trigger migrations through the same authoritative API/state machine as manual requests.
- [ ] Exercise the policy under load, network latency, packet loss and changing availability. Verify that jobs do not repeatedly migrate between workers.

**Acceptance:** automatic relocation is demonstrably beneficial in a reproducible workload and remains stable when capacities fluctuate.

## 5. Observability and developer experience

- [ ] Add `GET /readyz` and Prometheus-compatible `GET /metrics` endpoints to the coordinator and appropriate worker metrics.
- [ ] Report active jobs, checkpoint counts/bytes/latency, migration duration/outcomes, fenced commit errors, worker availability and scheduler decisions.
- [ ] Record structured migration events with request IDs, job IDs and ownership generations.
- [ ] Document all API requests, response codes, body limits, retries and failure behavior in `docs/API.md`.
- [ ] Add a standalone Go backend example that submits work, polls results, decodes the binary result and handles migration status.
- [ ] Add explicit configuration for resource limits, storage, scheduling thresholds, timeouts and authentication. Preserve sensible local defaults.

**Acceptance:** operators can identify the active owner, migration state and reason for a failed placement without inspecting internal state files.

## 6. Authentication and operational security

- [ ] Add individual JWT revocation, automatic credential renewal, signing key rotation, stronger operator scopes and audit records.
- [ ] Support optional mTLS and automated certificate lifecycle management.
- [ ] Implement per-client resource and submission quotas, rate limits, and total module/input/checkpoint storage limits.
- [ ] Define trusted publisher/signature policies for modules if needed. A content checksum detects corruption but is not proof of publisher identity.
- [ ] Validate replay handling and audit ownership changes; avoid leaking job input or checkpoint payloads through logs and public-facing status endpoints.
- [ ] Harden guest process isolation and document the threat model, especially the trust assumptions about coordinator and workers. Isolate native JS/TS/Python with per-guest filesystem, network, CPU and memory restrictions before allowing untrusted scripts.
- [ ] Handle disk-full conditions, cancellation, heartbeat expiration, worker restart, coordinator shutdown and exhausted capacity safely.

**Acceptance:** credentials can be revoked and rotated without disrupting unrelated nodes, certificate lifecycle is manageable, and quotas and audit logs are enforced.

## 7. Reliability testing across hosts

- [ ] Extend fault-injection tests to each migration transition: dropped acknowledgement, duplicated request, expired heartbeat, corrupt transfer, source crash, destination crash, coordinator restart and network partition.
- [ ] Test atomic storage boundaries with failed writes, interrupted blob uploads and orphan cleanup.
- [ ] Verify stale ownership generations cannot publish a result or advance a checkpoint after recovery, including delayed or replayed requests.
- [ ] Run integration tests with two independent Linux hosts and different architectures where available. The existing validated demonstration uses separate local processes.
- [ ] Test network degradation using controlled latency/loss; record how long recovery takes under intermittent communication.
- [ ] Document the failure matrix and known limits; distinguish at-least-once computation from fenced committed progress.

**Acceptance:** each tested failure either recovers to the correct final result or terminates explicitly without duplicate authorised completion.

## 8. Performance evaluation

The existing integration benchmark measures a Wasm step. Measure interpreter startup and checkpoint overhead for native JS/TS/Python guests as well. Extend it into reproducible end-to-end workload and migration measurements on real infrastructure.

| Metric | Measurement |
| --- | --- |
| Migration downtime | Source final safe-point pause to destination first resumed step |
| Checkpoint overhead | Serialization time, durable write latency and checkpoint bytes |
| Network overhead | Module/input/checkpoint transfer time and total bytes |
| Recovery latency | Failure detection to resumed valid owner |
| Runtime overhead | Execution with checkpointing compared with uninterrupted execution |
| Throughput | Completed jobs per second |
| Completion latency | p50, p95 and p99 job completion times |
| Scheduler effectiveness | Completion time, migrations and wasted work compared with baseline |

- [ ] Add baselines for uninterrupted execution, relocation by restarting from zero, local restore and cross-node migration.
- [ ] Compare manual, round-robin and capacity-aware policies across controlled load scenarios.
- [ ] Vary guest workload, checkpoint interval, checkpoint size, CPU pressure, node count and network conditions.
- [ ] Publish benchmark scripts, raw data, environment configuration, repetitions, uncertainty and conclusions. Report negative results and migration overhead honestly.

**Acceptance:** benchmark results reproduce on a documented setup and establish where migration offers a meaningful benefit over restarting.

## 9. Deployment and release

- [ ] Package coordinator/worker binaries with documented systemd and versioned registry releases.
- [ ] Validate Docker Compose and Kubernetes deployments on independent hosts; add production certificate provisioning, credential rotation, and backup/restore for persistent volumes.
- [ ] Add a Kubernetes operator or controller for distinct worker identities, safe draining, scaling and recovery.
- [ ] Add scoped edge client credentials and rate limits for the Cloudflare Worker gateway; validate against a deployed edge instance.
- [ ] Add an upgrade/backup/restore procedure and release workflow with reproducible build artifacts.
- [ ] Publish a release-gate checklist covering guest compatibility, fault recovery, security limitations, migration correctness and benchmark reproducibility.

## Deferred research

These are not required for the next release: transparent instruction-level Wasm migration; native/JIT stack transfer; migration of open sockets or arbitrary external side effects; replicated consensus-based coordinator; public multi-tenant hosting; dashboard; and transparent execution of native Parallax workers inside edge isolates.

Preserve cooperative safe-point semantics and fenced commits until the broader capabilities have their own tested correctness model. Arbitrary third-party effects require idempotency or transactional integration; the runtime does not guarantee exactly-once execution.

## Implementation order

1. Versioned checkpoint storage and durable migration protocol.
2. ABI resilience and fault injection.
3. Telemetry and resource-aware automatic scheduling.
4. Token lifecycle, guest isolation and operational hardening before publicly exposed deployment.
5. Cross-host validation, benchmark evaluation and release packaging.

References: [wazero documentation](https://wazero.io/docs/), [WebAssembly specification](https://webassembly.github.io/spec/core/), [Wasm live migration research](https://doi.org/10.1016/j.sysarc.2025.103532).
