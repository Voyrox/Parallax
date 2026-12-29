# Parallax — remaining implementation plan

This roadmap starts from the current cooperative-migration runtime. It contains only unfinished work. See [README.md](README.md) for implemented features, commands and verified migration results.

## 1. Storage hardening

- [ ] Separate storage interfaces for interchangeable durable backends; the current implementation uses SQLite metadata and local immutable blobs.
- [ ] Add explicit guest ABI and per-guest state-schema versions to the existing versioned checkpoint envelope.
- [ ] Add configurable online retention, quotas and deletion policies for retired jobs and modules; current offline GC preserves live references.
- [ ] Extend process-exit tests around SQLite commit and SQLite-full retry coverage to physical filesystem-full and power-loss tests around blob fsync, rename and directory sync.

**Acceptance:** a failed write cannot publish partial metadata, incompatible guest state versions fail safely, and interrupted physical writes are tested.

## 2. Worker lifecycle and migration resilience

Durable prepare/commit/activate, persistent maintenance drains, bounded graceful worker shutdown, opt-in automatic recovery and retry backoff are implemented. Remaining work focuses on network and process failure coverage.

- [ ] Add runtime compatibility fingerprints.
- [ ] Run the SSH transport partition scenario across independent hosts. Destination process termination at preparation, ownership transfer, activation, and first resumed checkpoint is covered locally.

**Acceptance:** maintenance can drain a worker safely, and failures recover with fenced ownership.

## 3. Guest ABI and execution resilience

- [ ] Add a reusable compiled-Wasm guest SDK or shim for a high-level language and realistic examples with state beyond a counter and accumulator.
- [ ] Version the script JSON checkpoint contract and validate guest runtime compatibility across nodes (interpreter and dependency versions).
- [ ] Validate versioned script dependency archives across different host architectures and specify deterministic execution constraints.
- [ ] Enforce aggregate cross-worker admission limits and OS-level process-tree CPU, memory, filesystem and network isolation. Per-runtime concurrency, step deadlines, Wasm memory/cache bounds, Node heap and Python address-space limits are implemented.
- [ ] Investigate optional warm instance reuse between checkpoints without weakening the ability to restore on a different node.

**Acceptance:** incompatible or malicious guest inputs fail safely, capacity exhaustion is bounded, and supported SDK guests preserve equivalent results across checkpoints.

## 4. Resource-aware scheduling

The coordinator supports least-jobs, round-robin and resource-aware placement, opt-in automatic relocation, timestamped CPU/memory telemetry, reservation accounting, overload hysteresis, dwell time, durable job cooldown and a bounded migration budget.

- [ ] Record per-job progress rate, serialization and transfer bandwidth, step duration and estimated remaining work; migration phase timing is now durable.
- [ ] Estimate whether a migration is beneficial using expected source completion time minus expected destination completion time minus migration cost, rather than the current load-score heuristic.
- [ ] Add per-guest capacity requirements, CPU affinity and runtime compatibility fingerprints; extend telemetry to restrictive CPU sets and cgroup v1.
- [ ] Extend the implemented local manual, round-robin, capacity and automatic benchmark comparisons under controlled CPU load, network latency, packet loss and changing availability.

**Acceptance:** automatic relocation is demonstrably beneficial in reproducible workloads and remains stable when capacities fluctuate.

## 5. Observability and developer experience

- [ ] Extend coordinator readiness diagnostics, add alerting and measure actual transfer bandwidth. Detailed worker metrics, checkpoint bytes/latency, migration phase duration/outcomes, commit conflicts and scheduler decisions are implemented.
- [ ] Record structured migration events with request IDs, job IDs and ownership generations.
- [ ] Document all API requests, response codes, body limits, retries and failure behavior in `docs/API.md`.
- [ ] Add a standalone Go backend example that submits work, polls results, decodes the binary result and handles migration status.
- [ ] Add explicit configuration for resource limits, storage, scheduling thresholds, timeouts and authentication. Preserve sensible local defaults.

**Acceptance:** operators can identify the active owner, migration state and reason for a failed placement without inspecting internal state files.

## 6. Authentication and operational security

- [ ] Add stronger operator scopes and durable audit records. Renewable JWT sessions and signing-key rotation are implemented.
- [ ] Exercise public ACME issuance and renewal against a real DNS name, and add optional mTLS. Managed CA rotation, private leaf renewal and external certificate hot-reload are implemented.
- [ ] Implement per-client resource and submission quotas, rate limits, and total module/input/checkpoint storage limits.
- [ ] Define trusted publisher/signature policies for modules if needed. A content checksum detects corruption but is not proof of publisher identity.
- [ ] Validate replay handling and audit ownership changes; avoid leaking job input or checkpoint payloads through logs and public-facing status endpoints.
- [ ] Validate the rootless Podman sandbox on deployment hosts and expand resource-limit tests. Untrusted multi-tenant execution remains outside the release scope.
- [ ] Expand disk-full, exhausted-capacity and abrupt coordinator shutdown tests; validate recovery under network partitions and concurrent operational failures.

**Acceptance:** credentials can be revoked and rotated without disrupting unrelated nodes, certificate lifecycle is manageable, and quotas and audit logs are enforced.

## 7. Reliability testing across hosts

- [ ] Extend local duplicate-request, expired-heartbeat, corrupt-checkpoint, restart, source-process termination and HTTP dropped-message tests to destination process crashes at each transition and independent-host network partitions.
- [ ] Extend existing injected write failures and orphan cleanup tests to interrupted physical writes and abrupt power-loss boundaries.
- [ ] Exercise stale ownership fencing under real network partitions, delayed and replayed requests.
- [ ] Execute the SSH validation suite on independent authorized Linux hosts and different architectures where available; publish the generated report.
- [ ] Test network degradation using controlled latency/loss; record how long recovery takes under intermittent communication.
- [ ] Expand the [documented failure matrix](docs/OPERATIONS.md) as independent-host tests are performed.

**Acceptance:** each tested failure either recovers to the correct final result or terminates explicitly without duplicate authorised completion.

## 8. Performance evaluation

The [benchmark suite](benchmarks/README.md) includes local Wasm execution/restore, interpreter startup, durable checkpoint writes at three sizes, restart-from-zero and multiple placement policies, graceful drain and forced-crash recovery. It records phase timestamps, completion latency, throughput, migration counts and discarded committed work; preliminary raw data is published.

- [ ] Instrument actual module/input/checkpoint transfer bytes, serialization latency, bandwidth and guest execution timing.
- [ ] Vary guest workload, checkpoint interval, checkpoint size, CPU pressure, node count and network conditions across independent hosts.
- [ ] Collect substantially more repetitions, uncertainty and statistical comparisons; report negative results and migration overhead honestly.

**Acceptance:** benchmark results reproduce on a documented setup and establish where migration offers a meaningful benefit over restarting.

## 9. Deployment and release

- [ ] Add documented systemd and versioned registry releases; Linux amd64 and arm64 runtime archives are built and checksummed in CI.
- [ ] Validate Docker Compose and Kubernetes deployments on independent hosts; add production public certificate provisioning, automatic credential rotation, and a persistent-volume recovery drill.
- [ ] Add a Kubernetes operator or controller for distinct worker identities, safe draining, scaling and recovery.
- [ ] Add scoped edge client credentials and rate limits for the Cloudflare Worker gateway; validate against a deployed edge instance.
- [ ] Exercise backup and restore on a separate host and automate a versioned upgrade drill. Compose verifies offline volume restore and the single-coordinator upgrade procedure is documented.
- [ ] Collect the evidence required by [RELEASE.md](RELEASE.md) and validate a versioned release.

## Deferred research

These are not required for the next release: transparent instruction-level Wasm migration; native/JIT stack transfer; migration of open sockets or arbitrary external side effects; replicated consensus-based coordinator; public multi-tenant hosting; dashboard; and transparent execution of native Parallax workers inside edge isolates.

Preserve cooperative safe-point semantics and fenced commits until the broader capabilities have their own tested correctness model. Arbitrary third-party effects require idempotency or transactional integration; the runtime does not guarantee exactly-once execution.

## Implementation order

1. Storage fault injection and operational resilience.
2. Guest compatibility, isolation and fault injection.
3. Cross-host scheduler performance evaluation and transfer-cost estimation.
4. Token lifecycle, guest isolation and operational hardening before publicly exposed deployment.
5. Cross-host validation, benchmark evaluation and release packaging.

References: [wazero documentation](https://wazero.io/docs/), [WebAssembly specification](https://webassembly.github.io/spec/core/), [Wasm live migration research](https://doi.org/10.1016/j.sysarc.2025.103532).
