# Release readiness

Parallax targets a reliable first release for **trusted, checkpoint-aware workloads on self-hosted infrastructure**. It does not promise migration of arbitrary native process state, untrusted multi-tenant isolation or high availability from a single coordinator.

A release requires evidence, not a status badge. The following gates track the remaining work.

| Gate | Current evidence | Required before a stable release |
| --- | --- | --- |
| Durable metadata and blobs | SQLite transactions, fsync, corrupt-blob checks, failed-write injection, legacy import, restart, offline GC, checksummed offline backup/restore | Crash/disk-full boundary tests; independent-host recovery drill |
| Ownership and recovery | Fenced checkpoints, durable prepare/commit/activate, destination preparation, timeout/cancel, durable drain, SIGTERM evacuation, local SIGKILL automatic recovery, configurable durable deadlines and local HTTP lost-message recovery verified | Network partitions, destination crash matrix and independent-host recovery |
| Authentication | JWT identity, persistent credential revocation, private TLS renewal and external reload verified | Signing-key/CA rotation, operator scopes, quotas, security review |
| Workload boundary | Documented ABI, malformed Wasm tests, LRU cache, configurable Wasm memory/step limits, native heap/address-space bounds | Explicit version negotiation, process-tree isolation, adversarial resource tests |
| Deployment | Docker Compose and Kubernetes integration CI configured | Successful real deployment smoke tests, independent-host report, upgrade procedure |
| Operations | CLI and SDK inspection, CPU/memory heartbeats, coordinator health/readiness, structured scheduler decisions, worker lifecycle commands, detailed Prometheus metrics and documented drain/recovery | Alerts, transfer instrumentation and independent-host operations drills |
| Performance | Correctness tests, capacity-aware placement, automatic relocation with tested hysteresis/cooldown, local workload comparisons, durable phase timings and runtime/storage microbenchmarks | Independent-host reproducibility, transfer measurements and statistically robust evaluation |

## Local verification

```sh
go test -race ./...
go vet ./...
go build ./...
npm ci --prefix cli
npm test --prefix cli
node --test sdk/typescript/client.test.mjs examples/cloudflare-worker/src/index.test.mjs
go build -o ./parallax-runtime .
python3 deploy/scheduler_smoke.py --runtime ./parallax-runtime
python3 benchmarks/run.py --runtime ./parallax-runtime --scenario drain --scenario recovery --repetitions 1
```

The local scheduler smoke test requires host resource headroom; it is not a cross-host benchmark. Run the deployment workflow and the cross-host harness documented in the README. Save the output alongside environment details. Record limitations and regressions. Do not mark a gate passed based only on local simulation.

No stable release is claimed until the mandatory gates have been exercised. See [plan.md](plan.md) for remaining engineering work.
