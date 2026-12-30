# Operations

## Handoff timeouts

```sh
parallax coordinator --data data --auto-recover \
    --migration-request-timeout 30s --migration-prepare-timeout 30s
```

Both deadlines accept positive durations up to one hour. A requested migration waits for the next source checkpoint; once the checkpoint is committed it receives a separate preparation deadline. Recovery enters preparation directly. The timestamps are persisted in SQLite, so a coordinator restart does not reset an existing deadline. Configure longer deadlines for slow workloads or links; a worker's step timeout and polling interval also affect whether the destination can prepare in time.

Before ownership commit, cancellation or timeout clears the reservation and allows the source to resume at the same generation. After commit, the source must not resume: wait for the new owner to rejoin or recover through heartbeat expiry. Workers and callers should re-read assignment or job status after ambiguous transport errors.

## Metrics

Scrape the coordinator's `/metrics` with an operator bearer token and the appropriate TLS CA. The endpoint does not expose guest input, checkpoint contents, result data or job IDs. It includes worker identifiers, so restrict access to operators. No authentication is required in explicit insecure-local mode.

| Metric | Meaning |
| --- | --- |
| `parallax_jobs{status}` | Current job counts |
| `parallax_checkpoints` | Retained checkpoint records |
| `parallax_checkpoint_retained_bytes` | Sum of logical retained checkpoint sizes, not physical deduplicated disk usage |
| `parallax_active_workers` | Workers with valid heartbeat leases |
| `parallax_migrations{status}` | Retained handoff records by state |
| `parallax_migration_phase_count{phase}` | Retained records with valid start/end phase timestamps |
| `parallax_migration_phase_seconds{phase}` | Sum of those phase durations |
| `parallax_commit_requests_total{outcome}` | Store commit attempts since startup, including conflicts, invalid requests, storage errors and guest failures |
| `parallax_commit_duration_seconds` | Summary count and sum of store commit latency, including failures; not client round-trip time |
| `parallax_checkpoint_written_bytes_total` | Logical bytes accepted by successful checkpoint commits, not physical I/O |
| `parallax_scheduler_ticks_total{outcome}` | Scheduler decisions (idle, auto, drain, recovery, error) |
| `parallax_worker_online{node}` | Valid heartbeat lease |
| `parallax_worker_draining{node}` | Maintenance or shutdown drain |
| `parallax_worker_running_jobs{node}` | Assigned running workloads |
| `parallax_worker_reserved_jobs{node}` | Incoming reservations |
| `parallax_worker_heartbeat_age_seconds{node}` | Age of last heartbeat |
| `parallax_worker_resource_age_seconds{node}` | Age of last resource sample |
| `parallax_worker_cpu_percent{node}` | Most recently reported CPU usage |
| `parallax_worker_memory_available_bytes{node}` | Most recently reported available memory |
| `parallax_worker_memory_total_bytes{node}` | Most recently reported total memory |

Unavailable heartbeat/resource samples are omitted. Resource values can be stale; use the sample age and online status. Worker observations and process counters reset on coordinator restart; offline owners and reserved targets with running jobs remain visible until their workers re-register; retained job, checkpoint and migration gauges survive. The phase count and total duration are gauges rather than lifetime counters because retained history can be deleted. They are not per-invocation downtime measures. Scrapes aggregate retained records, so tune the scrape interval as history grows.

Example PromQL for diagnostics:

```promql
sum(rate(parallax_commit_requests_total{outcome="conflict"}[5m]))
rate(parallax_commit_duration_seconds_sum[5m]) / rate(parallax_commit_duration_seconds_count[5m])
parallax_migration_phase_seconds / (parallax_migration_phase_count > 0)
parallax_worker_running_jobs and on(node) (parallax_worker_online == 0)
```

Use alerts for sustained scheduler errors, offline workers with running jobs, prolonged preparation, and unexpected conflict rates. A conflict may also be a harmless duplicate or expired request, not necessarily an attack. `/healthz` reports process liveness and `/readyz` checks access to metadata and the blob directory; neither guarantees a live destination.

## Failure matrix

| Failure | Expected result | Verified evidence |
| --- | --- | --- |
| Source SIGTERM | Drain existing jobs or finish locally | Local separate worker processes |
| Source SIGKILL | Recover committed progress after lease expiration | Local separate worker processes |
| Destination refuses preparation | Abort and resume source | Store and integration tests |
| Destination acknowledgement cannot reach coordinator | Timeout, resume source; reject late acknowledgement | Local HTTP socket disconnect test |
| Prepared response lost after ownership commit | Repeated acknowledgement returns committed handoff | Local HTTP socket disconnect test |
| Activation response lost | Destination can request the same assignment again | Local HTTP socket disconnect test |
| Checkpoint response lost | Retry cannot commit the same sequence twice | Local HTTP socket disconnect test |
| Coordinator restart during handoff | Recover durable phase and ownership | Store and integration tests |
| Destination lease expires after ownership commit | Recover to another node, reject old-generation commits | Store tests with injected expired heartbeat |
| Destination process killed after preparation delivery, ownership commit, activation dispatch, or first destination checkpoint | The restarted destination resumes the durable handoff and returns the correct result | Local worker subprocesses killed before receiving the corresponding HTTP response |
| Coordinator process exits before or after SQLite checkpoint commit | Restart exposes either the previous job and no new checkpoint, or the completed transaction and usable checkpoint | Separate store subprocesses that exit without closing SQLite |
| SQLite reaches its page limit during checkpoint commit | Job and checkpoint roll back together; the same request succeeds after the limit is lifted | SQLite `SQLITE_FULL` exercised with `max_page_count` |
| SQLite reaches its page limit during any migration transition | No partial owner, checkpoint, or migration change; the transaction succeeds when retried after space is available | `SQLITE_FULL` injection at request, prepare, ownership transfer, activation, and destination commit |
| Compose volume backup and offline restore | Restored store passes verification with the original module, job and checkpoint counts | Compose smoke workload followed by an offline restore |
| Independent-machine partition or physical disk/power loss | Pending validation | The SSH harness can interrupt the destination link during prepare without changing host network settings |

These tests validate fenced committed progress, not exactly-once execution or arbitrary external side effects. The disconnect tests use actual local HTTP connections and selectively drop requests or responses; they do not simulate arbitrary WAN behavior or verify independent machines.

## Renewable sessions and signing keys

Static JWTs remain supported. On the coordinator, issue a renewable credential with an absolute session lifetime and a shorter access lifetime:

```sh
umask 077
parallax-runtime token --data data --role worker --subject node-a --ttl 168h --access-ttl 15m > node-a.session.json
```

The command returns `token`, `expires_at` (Unix seconds) and `refresh_token`. Put only the refresh secret in a private file and set `PARALLAX_REFRESH_TOKEN_FILE` on the worker, or use `PARALLAX_REFRESH_TOKEN`. The Ink CLI supports masked `parallax login https://runtime.example.com --refresh`. The Go SDK accepts `parallax.WithRefreshToken(secret)`; the TypeScript SDK accepts `{refreshToken: secret}` as its fourth constructor argument (pass `undefined` for the default transport and `''` for the static token); the Python SDK accepts `refresh_token=secret`.

Clients exchange the secret via `POST /v1/auth/renew` and renew the access JWT before expiry. The coordinator stores a hash of the secret; it cannot reissue it. A renewal retains the same credential ID, role, and subject, and cannot extend the session's absolute expiry. Revoke that ID with `token revoke --id` to invalidate both the refresh secret and all access JWTs for the session. Treat the refresh secret as a long-lived bearer credential.

Run `parallax-runtime token rotate --data data --overlap 168h` to switch signing keys while the coordinator is running. Choose an overlap that covers outstanding static JWTs and access JWTs that need to survive the change. The retired key expires at the end of the overlap even if a JWT has a later expiry. An overlap of `0s` invalidates the immediately previous key as soon as rotation commits. Existing sessions can obtain new access tokens as long as they remain valid. Deploy rotation-aware coordinators before using this command; previous binaries do not understand rotated signing keys.

## Rotate the managed CA

1. Run `parallax-runtime cert stage-ca --data data`. It writes both roots to `data/managed-tls/ca.crt` while the coordinator continues to serve the existing leaf.
2. Securely distribute the bundle and verify that all clients trust both roots. For running workers and Go SDK clients, set `PARALLAX_CA_FILE` or use `parallax.WithCAFile`, respectively, and atomically replace that file on each host. Python SDK clients created with `ca_file` reload it the same way. Other clients must reload their trust configuration before the next step.
3. Run `parallax-runtime cert activate-ca --data data`. Verify that new TLS connections succeed from every worker with the new leaf and the staged trust bundle. Activation keeps the existing hostnames.
4. Run `parallax-runtime cert retire-ca --data data` once the rollout is verified. Redistribute the pruned bundle so clients cease to trust the old root.

## Public TLS

On the coordinator host, start `parallax-runtime coordinator --data data --listen 127.0.0.1:8080` with authentication enabled. Point a public DNS name at that host and allow inbound ports 80 and 443 to Caddy. Run Caddy as a service with persistent certificate storage, using [`deploy/Caddyfile`](../deploy/Caddyfile), `PARALLAX_PUBLIC_HOST` set to the DNS name, and `PARALLAX_ACME_EMAIL` set to the operator's contact address. Caddy obtains and renews the public certificate and forwards authenticated requests to the loopback coordinator.

Clients use `https://` and their normal trust stores. Verify provisioning by requesting `/readyz` from a separate client that has no private Parallax CA installed, then verify `whoami` with a test credential. Keep Caddy's data across service restarts. Caddy issuance and renewal require public DNS and reachable challenge ports; the repository configuration has no live issuance evidence.

## Native guest sandbox and dependencies

For a Linux worker with rootless Podman and delegated cgroup v2 controls, provision a trusted local image with the desired interpreters at `/usr/bin/node` and/or `/usr/bin/python3`. Start the worker with `--native-sandbox-image sha256:IMAGE_ID`; it does not pull the image or fall back to host interpreters. Use the same runtime image on compatible worker hosts. After loading the image, run it once as the worker account with `podman run --rm --network=none --userns=keep-id --entrypoint /usr/bin/python3 sha256:IMAGE_ID --version` (or `/usr/bin/node`): the first `keep-id` start copies the image layers for the ID mapping, which can exceed the worker's 30-second startup probe on slow storage. The root filesystem and guest payload are read-only, temporary storage is limited, and the container has its own network and process namespaces, no added capabilities, and CPU, memory and task limits. Use a dedicated rootless runtime account without operator-configured host volume or secret mounts. This mode is not a multi-tenant security guarantee. `--allow-native-guest` still executes trusted code directly on the worker.

To package dependencies, build an ordinary ZIP outside the worker, with regular files only:

| Archive suffix | Root entry | Vendored files |
| --- | --- | --- |
| `.js.zip` | `guest.mjs` | `lib/` and `node_modules/` |
| `.ts.zip` | `guest.mts` | `lib/` and `node_modules/` |
| `.py.zip` | `guest.py` | `deps/` on Python's import path |

Include `parallax.json` with `{"version":1,"runtime":"Python 3.12.3"}` for Python or the exact `node --version` value (for example `"v24.11.1"`) for JS/TS. Vendor files from a pinned dependency lock outside Parallax. The archive must contain at most 512 files, be at most 4 MiB compressed and 16 MiB unpacked, and include no symlinks or directory entries (`zip -D` omits directory entries). Deploy the archive with `parallax deploy NAME FILE`. The whole archive is content-addressed and sent with the assignment. Import required dependencies at module load so destination preparation can catch missing imports before ownership transfers. Use portable dependencies or supply the same compatible OS and architecture on both ends.

Run `PARALLAX_TEST_SANDBOX_IMAGE=sha256:IMAGE_ID go test -mod=readonly ./src/script -run TestSandboxRestrictions` on a provisioned host to verify the restriction test. The default local test suite exercises packaging and restores with a fresh interpreter runtime.

## Single-coordinator upgrades

1. Record the running version with `parallax-runtime version` (or the image digest), the current configuration, and any external TLS files. Obtain and verify the new package before starting maintenance.
2. Pause submissions and migration requests. Let in-flight handoffs settle. Stop workers while the coordinator is still up so their shutdown drains can reach it, then stop the coordinator. Ensure no credential or certificate writers are active.
3. Run `parallax storage verify --data data` and create an offline backup with `parallax storage backup --data data --backup PATH`. Keep the backup outside the data directory and copy it off the coordinator. Use the current binary for the backup.
4. Upgrade the coordinator first. Once `/readyz` responds successfully, start the matching workers using their existing identities and ensure they re-register. Inspect representative existing jobs and run a test handoff before reopening submissions.
5. If an upgrade fails after opening the store, stop the new coordinator before rolling back. Restore the pre-upgrade backup to a **new** directory with the previous binary. A restore invalidates old credentials, so reissue worker and operator tokens before restarting. Work after the backup is not present in the restored store.

For Compose, stop the workers and coordinator without removing the data volume. For Kubernetes, stop the workload that mounts the coordinator PVC before running offline maintenance against it. Keep exactly one coordinator attached to the active store.
