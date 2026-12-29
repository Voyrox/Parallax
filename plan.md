# Parallax — remaining implementation plan

This roadmap starts from the current cooperative-migration runtime. It contains only unfinished work. See [README.md](README.md) for implemented features, commands and verified migration results.

## 1. Storage hardening

- [ ] Separate storage interfaces for interchangeable durable backends; the current implementation uses SQLite metadata and local immutable blobs.
- [ ] Add explicit guest ABI and per-guest state-schema versions to the existing versioned checkpoint envelope.
- [ ] Add configurable online retention, quotas and deletion policies for retired jobs and modules; current offline GC preserves live references.
- [ ] Exercise crash/disk-full fault injection at each fsync and commit boundary.

**Acceptance:** a failed write cannot publish partial metadata, incompatible guest state versions fail safely, and interrupted physical writes are tested.

## 2. Worker lifecycle and migration resilience

The durable prepare/commit/activate protocol is implemented. Remaining work focuses on operational failures.

- [ ] Improve worker draining and graceful shutdown so a healthy source can relinquish its jobs safely during maintenance.
- [ ] Add configurable preparation deadlines, runtime compatibility fingerprints and retry backoff.
- [ ] Expand migration fault injection to transport partitions and abrupt process termination.

**Acceptance:** maintenance can drain a worker safely, and failures recover with fenced ownership.

## 3. Guest ABI and execution resilience

- [ ] Add a reusable compiled-Wasm guest SDK or shim for a high-level language and realistic examples with state beyond a counter and accumulator.
- [ ] Version the script JSON checkpoint contract and validate guest runtime compatibility across nodes (interpreter and dependency versions).
- [ ] Define dependency packaging, deterministic execution constraints and optional warm interpreter reuse for script guests.
- [ ] Enforce aggregate cross-worker admission limits and OS-level process-tree CPU, memory, filesystem and network isolation. Per-runtime concurrency, step deadlines, Wasm memory/cache bounds, Node heap and Python address-space limits are implemented.
- [ ] Investigate optional warm instance reuse between checkpoints without weakening the ability to restore on a different node.

**Acceptance:** incompatible or malicious guest inputs fail safely, capacity exhaustion is bounded, and supported SDK guests preserve equivalent results across checkpoints.

## 4. Resource-aware scheduling

The coordinator supports least-jobs, round-robin and resource-aware placement, opt-in automatic relocation, timestamped CPU/memory telemetry, reservation accounting, overload hysteresis, dwell time, durable job cooldown and a bounded migration budget.

- [ ] Record per-job progress rate, checkpoint duration/size, transfer bandwidth, restoration latency and estimated remaining work.
- [ ] Estimate whether a migration is beneficial using expected source completion time minus expected destination completion time minus migration cost, rather than the current load-score heuristic.
- [ ] Add per-guest capacity requirements, CPU affinity and runtime compatibility fingerprints; extend telemetry to restrictive CPU sets and cgroup v1.
- [ ] Exercise the policy under load, network latency, packet loss and changing availability. Verify that jobs do not repeatedly migrate between workers and compare against manual and round-robin baselines.

**Acceptance:** automatic relocation is demonstrably beneficial in reproducible workloads and remains stable when capacities fluctuate.

## 5. Observability and developer experience

- [ ] Extend coordinator readiness diagnostics and add detailed worker metrics.
- [ ] Extend existing job/checkpoint/active-worker gauges with checkpoint bytes/latency, migration duration/outcomes, fenced commit errors, and scheduler decisions.
- [ ] Record structured migration events with request IDs, job IDs and ownership generations.
- [ ] Document all API requests, response codes, body limits, retries and failure behavior in `docs/API.md`.
- [ ] Add a standalone Go backend example that submits work, polls results, decodes the binary result and handles migration status.
- [ ] Add explicit configuration for resource limits, storage, scheduling thresholds, timeouts and authentication. Preserve sensible local defaults.

**Acceptance:** operators can identify the active owner, migration state and reason for a failed placement without inspecting internal state files.

## 6. Authentication and operational security

- [ ] Add automatic JWT renewal, signing-key rotation, stronger operator scopes and durable audit records.
- [ ] Add optional mTLS, automated CA rotation and public ACME certificate provisioning; private leaf renewal and external certificate hot-reload are implemented.
- [ ] Implement per-client resource and submission quotas, rate limits, and total module/input/checkpoint storage limits.
- [ ] Define trusted publisher/signature policies for modules if needed. A content checksum detects corruption but is not proof of publisher identity.
- [ ] Validate replay handling and audit ownership changes; avoid leaking job input or checkpoint payloads through logs and public-facing status endpoints.
- [ ] Harden guest process isolation and document the threat model, especially the trust assumptions about coordinator and workers. Isolate native JS/TS/Python with per-guest filesystem, network, CPU and memory restrictions before allowing untrusted scripts.
- [ ] Handle disk-full conditions, cancellation, heartbeat expiration, worker restart, coordinator shutdown and exhausted capacity safely.

**Acceptance:** credentials can be revoked and rotated without disrupting unrelated nodes, certificate lifecycle is manageable, and quotas and audit logs are enforced.

## 7. Reliability testing across hosts

- [ ] Extend fault-injection tests to each migration transition: dropped acknowledgement, duplicated request, expired heartbeat, corrupt transfer, source crash, destination crash, coordinator restart and network partition.
- [ ] Extend existing injected write failures and orphan cleanup tests to interrupted physical writes and abrupt power-loss boundaries.
- [ ] Exercise stale ownership fencing under real network partitions, delayed and replayed requests.
- [ ] Execute the SSH cross-host validation harness on two independent authorized Linux hosts and different architectures where available; publish the generated report.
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
- [ ] Validate Docker Compose and Kubernetes deployments on independent hosts; add production public certificate provisioning, automatic credential rotation, and a persistent-volume recovery drill.
- [ ] Add a Kubernetes operator or controller for distinct worker identities, safe draining, scaling and recovery.
- [ ] Add scoped edge client credentials and rate limits for the Cloudflare Worker gateway; validate against a deployed edge instance.
- [ ] Exercise the documented backup and restore on a separate host; add versioned upgrade tests and a reproducible release workflow.
- [ ] Collect the evidence required by [RELEASE.md](RELEASE.md) and validate a versioned release.

## Deferred research

These are not required for the next release: transparent instruction-level Wasm migration; native/JIT stack transfer; migration of open sockets or arbitrary external side effects; replicated consensus-based coordinator; public multi-tenant hosting; dashboard; and transparent execution of native Parallax workers inside edge isolates.

Preserve cooperative safe-point semantics and fenced commits until the broader capabilities have their own tested correctness model. Arbitrary third-party effects require idempotency or transactional integration; the runtime does not guarantee exactly-once execution.

## Implementation order

1. Storage fault injection and worker draining.
2. Guest compatibility, isolation and fault injection.
3. Scheduler performance evaluation and transfer-cost estimation.
4. Token lifecycle, guest isolation and operational hardening before publicly exposed deployment.
5. Cross-host validation, benchmark evaluation and release packaging.

References: [wazero documentation](https://wazero.io/docs/), [WebAssembly specification](https://webassembly.github.io/spec/core/), [Wasm live migration research](https://doi.org/10.1016/j.sysarc.2025.103532).
