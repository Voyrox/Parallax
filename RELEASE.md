# Release readiness

Parallax targets a reliable first release for **trusted, checkpoint-aware workloads on self-hosted infrastructure**. It does not promise migration of arbitrary native process state, untrusted multi-tenant isolation or high availability from a single coordinator.

A release requires evidence, not a status badge. The following gates track the remaining work.

| Gate | Current evidence | Required before a stable release |
| --- | --- | --- |
| Durable metadata and blobs | SQLite transactions, fsync, corrupt-blob checks, failed-write injection, legacy import, restart, offline GC, checksummed offline backup/restore | Crash/disk-full boundary tests; independent-host recovery drill |
| Ownership and recovery | Fenced checkpoints, durable prepare/commit/activate, destination preparation, timeout/cancel and local handoff tests | Network partitions, abrupt process termination and full failure matrix |
| Authentication | JWT identity, persistent credential revocation, private TLS renewal and external reload verified | Signing-key/CA rotation, operator scopes, quotas, security review |
| Workload boundary | Explicitly trusted native guests; Wasm bounded execution | Define stable isolation/resource policy, validate guest limits and reject unsupported inputs |
| Deployment | Docker Compose and Kubernetes integration CI configured | Successful real deployment smoke tests, independent-host report, upgrade procedure |
| Operations | CLI and SDK inspection, coordinator health/readiness and basic Prometheus gauges | Detailed telemetry, alerts, drain/recovery runbooks |
| Performance | Correctness tests and Wasm microbenchmark | Reproducible migration latency and overhead measurements |

## Local verification

```sh
go test -race ./...
go vet ./...
go build ./...
npm ci --prefix cli
npm test --prefix cli
node --test sdk/typescript/client.test.mjs examples/cloudflare-worker/src/index.test.mjs
```

Run the deployment workflow and the cross-host harness documented in the README. Save the output alongside environment details. Record limitations and regressions. Do not mark a gate passed based only on local simulation.

No stable release is claimed until the mandatory gates have been exercised. See [plan.md](plan.md) for remaining engineering work.
