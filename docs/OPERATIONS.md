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
| Independent-machine network partition, destination process crash at all phases, physical disk/power loss | Not validated exhaustively | Remaining release gates |

These tests validate fenced committed progress, not exactly-once execution or arbitrary external side effects. The disconnect tests use actual local HTTP connections and selectively drop requests or responses; they do not simulate arbitrary WAN behavior or verify independent machines.
