# Release readiness

Parallax targets a reliable first release for **trusted, checkpoint-aware workloads on self-hosted infrastructure**. It does not promise migration of arbitrary native process state, untrusted multi-tenant isolation or high availability from a single coordinator.

The Linux release preview is for evaluation on trusted infrastructure. The following gates track the work required for a stable release.

| Gate | Current evidence | Required before a stable release |
| --- | --- | --- |
| Durable metadata and blobs | SQLite transactions, fsync, corrupt-blob checks, failed-write injection, legacy import, restart, offline GC, checksummed offline backup/restore; subprocess exits before and after checkpoint commit; SQLite database-full rollback and retry | Physical filesystem-full and power-loss boundaries; independent-host recovery drill |
| Ownership and recovery | Fenced checkpoints, durable prepare/commit/activate, timeout/cancel, durable drain, local process crashes at handoff boundaries, SQLite-full rollback across transitions and local HTTP lost-message recovery | Independent-host partition and recovery runs |
| Authentication | Durable revocation, private TLS renewal, authenticated session renewal, live signing-key rotation and staged CA rotation tested locally; public ACME deployment configuration | Live public issuance and renewal, operator scopes, quotas, security review |
| Workload boundary | Configurable Wasm bounds, native heap/address-space bounds, versioned dependency bundles tested across interpreter restarts, optional rootless Podman sandbox | Runtime compatibility negotiation beyond interpreter version, sandbox validation on deployment hosts, adversarial resource tests |
| Deployment | Authenticated Docker Compose and kind migration smoke tests; local Compose volume backup and restore; Linux archives built in CI; documented single-coordinator upgrade | Upgrade and restore drill on separate hosts; independent-host deployment report |
| Operations | CLI and SDK inspection, CPU/memory heartbeats, coordinator health/readiness, structured scheduler decisions, worker lifecycle commands, detailed Prometheus metrics and documented drain/recovery | Alerts, transfer instrumentation and independent-host operations drills |
| Performance | Correctness tests, capacity-aware placement, automatic relocation with tested hysteresis/cooldown, local workload comparisons, durable phase timings and runtime/storage microbenchmarks | Independent-host reproducibility, transfer measurements and statistically robust evaluation |

## Linux runtime archives

Download tagged versions from [GitHub Releases](https://github.com/Voyrox/Parallax/releases). For unreleased builds, download the `parallax-release` artifact from a successful [Go workflow run](https://github.com/Voyrox/Parallax/actions/workflows/go.yml) on the upstream default branch or a release tag. The artifact contains separate `linux-amd64` and `linux-arm64` archives and a `SHA256SUMS` file. The archive version is the commit SHA for branch builds and the tag for tagged builds. Use the archive for your host architecture.

```sh
sha256sum -c SHA256SUMS
tar -xzf parallax-runtime-VERSION-linux-amd64.tar.gz
install -Dm755 parallax-runtime "$HOME/.local/bin/parallax-runtime"
"$HOME/.local/bin/parallax-runtime" version
```

The archives contain the Go runtime and license. Install the interactive CLI [from source](README.md#build-from-source) if you need its login/profile UI.

To reproduce the archives on Linux with GNU tar and the same Go toolchain:

```sh
sh deploy/package-release.sh VERSION ./release-output
(cd release-output && sha256sum -c SHA256SUMS)
```

Use a clean checkout of the same source revision and the same version string. The packager normalizes archive timestamps and ownership and omits host source paths and VCS metadata from the binary.

## Local verification

```sh
go test -mod=readonly -race ./...
go vet -mod=readonly ./...
go build -mod=readonly ./...
npm ci --prefix cli
npm test --prefix cli
# or: bun install --cwd cli --frozen-lockfile && bun run --cwd cli test
node --test sdk/typescript/client.test.mjs examples/cloudflare-worker/src/index.test.mjs
(cd sdk/python && python3 -m unittest discover -s tests)
go build -mod=readonly -o ./parallax-runtime .
python3 deploy/scheduler_smoke.py --runtime ./parallax-runtime
python3 benchmarks/run.py --runtime ./parallax-runtime --scenario drain --scenario recovery --repetitions 1
```

The local scheduler smoke test requires host resource headroom; it is not a cross-host benchmark. Run the deployment workflow and the cross-host harness documented in the README. Save the output alongside environment details. Record limitations and regressions. Do not mark a gate passed based only on local simulation.

See the [upgrade procedure](docs/OPERATIONS.md#single-coordinator-upgrades) and [plan.md](plan.md) for remaining engineering work.
