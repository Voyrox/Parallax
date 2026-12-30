# Parallax reference

[Overview](../README.md) · [Deployments](#deployments) · [Architecture](#architecture) · [CLI](#cli-reference) · [HTTP API](#http-api) · [Operations](OPERATIONS.md)

Parallax is a self-hosted execution runtime written in Go for checkpoint-aware workloads. Deploy a function, submit a job, and move its remaining computation to another compatible worker without discarding previously committed progress.

~~~typescript
type State = { cursor: number; sum: number };
type Input = { limit: number };

export function step(state: State | null, input: Input) {
    const next: State = state ?? { cursor: 0, sum: 0 };
    const end = Math.min(next.cursor + 100, input.limit);

    while (next.cursor < end) {
        next.cursor++;
        next.sum += next.cursor;
    }

    return { state: next, done: next.cursor === input.limit, result: next.sum };
}
~~~

~~~sh
parallax deploy batch batch.ts
parallax run batch input.json sydney
parallax migrate JOB_ID los-angeles
~~~

Parallax persists logical state between bounded steps and coordinates ownership transfer. A destination worker resumes from the last accepted checkpoint rather than starting the job over.

## Why Parallax?

Long-running computations are often coupled to the worker that started them. Moving work during maintenance, changes in capacity, or worker failure can mean losing progress and recomputing everything.

Parallax makes workload state portable and transfers execution at a checkpoint while the coordinator keeps track of the authorized owner.

| Component | Responsibility |
| --- | --- |
| Coordinator | Job placement, persistent checkpoints, generation fencing and ownership |
| Worker | Execute steps in a compatible guest runtime and submit progress |
| CLI | Authenticate, deploy, submit, inspect, migrate and recover |
| Go, TypeScript and Python SDKs | Integrate the runtime into an existing service or edge function |

## Quick start

### Install

The runtime supports Linux. Use a [Linux runtime archive](../RELEASE.md#linux-runtime-archives) or build from source with the version pinned in [`go.mod`](../go.mod). The interactive CLI requires Node.js 24+, and Python guests require Python 3.

~~~sh
git clone https://github.com/Voyrox/Parallax.git
cd Parallax
make install
export PATH="$HOME/.local/bin:$PATH"
~~~

Run `make help` for build, test, and benchmark commands. Use `JS=bun` with Make targets to install and run JavaScript tooling with Bun instead of npm. On Windows, run the Make targets in WSL with Linux versions of Go, Node.js, and npm or Bun.

### Start a coordinator

~~~sh
parallax coordinator --data data
~~~

In another terminal on the coordinator host, create an operator token and log in:

~~~sh
parallax token --data data --role operator --subject local
parallax login http://127.0.0.1:8080
parallax whoami
~~~

Paste the generated token into the masked prompt. Login credentials are stored locally for the selected coordinator.

### Connect two workers

Run the following in two separate terminals on the same host, in the repository directory:

~~~sh
PARALLAX_TOKEN="$(parallax token --data data --role worker --subject node-a)" \
  parallax worker --id node-a --allow-native-guest
~~~

~~~sh
PARALLAX_TOKEN="$(parallax token --data data --role worker --subject node-b)" \
  parallax worker --id node-b --allow-native-guest
~~~

In the operator terminal:

~~~sh
parallax nodes
~~~

### Deploy and migrate

~~~sh
printf '{"limit":10000}' > input.json
parallax deploy batch examples/typescript/batch.ts
parallax run batch input.json node-a
~~~

Copy the returned job ID. While the job is still running:

~~~sh
parallax migrate JOB_ID node-b
parallax inspect JOB_ID
~~~

A successful handoff advances the ownership generation from 1 to 2. Inspect repeatedly until the owner changes to node-b. The example returns 50,005,000 when complete.

Use `--json` with client commands for machine-readable output. The HTTP API represents byte fields such as result and state in base64.

## Write a guest

A script guest takes immutable JSON input and its last committed checkpoint. On the first step, state is null (None in Python). Return a JSON-compatible state, a boolean done, and a result when done.

| Language | Guest format | Execution |
| --- | --- | --- |
| WebAssembly | .wasm | wazero |
| JavaScript | .js / .mjs | Node.js |
| TypeScript | .ts / .mts | Node.js 24+, erasable type syntax |
| Python | .py | Python 3 |

<details>
<summary>JavaScript</summary>

~~~js
export function step(state, input) {
    const next = state ?? { cursor: 0, sum: 0 };
    const end = Math.min(next.cursor + 100, input.limit);

    while (next.cursor < end) {
        next.cursor++;
        next.sum += next.cursor;
    }

    return { state: next, done: next.cursor === input.limit, result: next.sum };
}
~~~

</details>

<details>
<summary>Python</summary>

~~~python
def step(state, input):
    next_state = state if state is not None else {"cursor": 0, "sum": 0}
    end = min(next_state["cursor"] + 100, input["limit"])

    while next_state["cursor"] < end:
        next_state["cursor"] += 1
        next_state["sum"] += next_state["cursor"]

    return {
        "state": next_state,
        "done": next_state["cursor"] == input["limit"],
        "result": next_state["sum"],
    }
~~~

</details>

~~~sh
parallax deploy batch-js examples/javascript/batch.js
parallax deploy batch-py examples/python/batch.py
parallax run batch-js input.json node-a
parallax run batch-py input.json node-b
~~~

The worker advertises installed runtimes and the coordinator chooses compatible nodes. Native guests use fresh interpreter processes, and must be single-file workloads with serialisable state. Dependency bundling, native stack transfer and arbitrary external side-effect recovery are not implemented.

WebAssembly guests have an explicit binary checkpoint ABI. See [batch.wat](../examples/batch/batch.wat) and [the ABI reference below](#write-a-webassembly-guest).

~~~sh
python3 -c 'import struct; open("input.bin","wb").write(struct.pack("<I",10000))'
parallax deploy batch-wasm examples/batch/batch.wasm
parallax run batch-wasm input.bin node-a
~~~

## Go SDK

The SDK is optional. Your application can submit jobs without operating a runtime inside its own process.

~~~go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "time"

    parallax "github.com/Voyrox/Parallax/sdk/go"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
    defer cancel()

    client, err := parallax.Connect(ctx, "http://127.0.0.1:8080",
        parallax.WithToken(os.Getenv("PARALLAX_TOKEN")),
    )
    if err != nil {
        log.Fatal(err)
    }

    if _, err := client.DeployFile(ctx, "batch", "examples/typescript/batch.ts"); err != nil {
        log.Fatal(err)
    }

    job, err := client.Run(ctx, "batch", map[string]int{"limit": 10000}, parallax.Target("node-a"))
    if err != nil {
        log.Fatal(err)
    }

    if _, err := job.Migrate(ctx, "node-b"); err != nil {
        log.Fatal(err)
    }

    completed, err := job.Wait(ctx, parallax.WithInterval(250*time.Millisecond))
    if err != nil {
        log.Fatal(err)
    }

    fmt.Printf("owner=%s generation=%d result=%s\n", completed.Owner, completed.Generation, completed.Result)
}
~~~

Save the example as `/tmp/parallax-example.go` and run from the repository root with the two workers running:

~~~sh
PARALLAX_TOKEN="$(parallax token --data data --role operator --subject sdk)" \
  go run /tmp/parallax-example.go
~~~

The migration request is asynchronous; `Wait` polls for job completion.

## Deployments

| Platform | Role | Quick start |
| --- | --- | --- |
| Docker | Self-hosted coordinator + workers | docker compose up --build -d |
| Kubernetes | Persistent coordinator + individually authenticated worker pods | sh deploy/kubernetes/up.sh |
| Cloudflare Workers | HTTPS client / edge gateway to Parallax | See [Worker example](../examples/cloudflare-worker/) |

### Docker Compose

~~~sh
docker compose up --build -d
docker compose ps
~~~

The local stack starts a coordinator, two Wasm-capable workers and a one-shot credential bootstrap service. The coordinator is bound to host loopback on port 8443, and the workers communicate over TLS with individual tokens. SQLite metadata, independent checkpoint blobs, signing key and managed private CA persist in the data volume. Worker tokens and the public CA certificate live in separate volumes. The managed leaf certificate is automatically renewed before expiration.

Enable trusted native guests explicitly with both Compose files:

~~~sh
docker compose -f compose.yaml -f compose.native.yaml up --build -d
~~~

On your host, install the CLI as described above, then export the local certificate and issue an operator token:

~~~sh
docker compose cp coordinator:/data/managed-tls/ca.crt /tmp/parallax-ca.crt
export SSL_CERT_FILE=/tmp/parallax-ca.crt
docker compose exec coordinator parallax-runtime token --data /data --role operator --subject local
parallax login https://localhost:8443
parallax nodes
~~~

For the default Wasm-only configuration, deploy the included batch.wasm and binary input as shown above. For the native overlay, the script examples also work. The image includes Go runtime binaries, Node.js and Python, but native execution remains opt-in.

To recreate expired worker credentials, stop the stack with docker compose down and start it again. Do not use down -v unless you intend to delete persistent checkpoints and keys. The generated private CA is for trusted local development, not a publicly trusted certificate. On upgrade from the older Compose stack, export the new CA certificate again and log in against it.

### Kubernetes

Build the image and make it available to your cluster. For a local kind cluster:

~~~sh
docker build -t parallax:local .
kind load docker-image parallax:local
sh deploy/kubernetes/up.sh
~~~

For another cluster, publish your own image to an authorized registry and set PARALLAX_IMAGE to its accessible image reference before running the script. Kubernetes needs a default storage class or a provisioned matching persistent volume.

The installer creates a namespace, persistent volume claim, single coordinator, ClusterIP service, local TLS certificate, per-worker Secrets and two one-replica worker Deployments. Workers use separate identities rather than sharing one token or scaling replicas with the same node ID. Recreate strategy avoids ordinary rolling-update overlap. This is a Kubernetes deployment, not yet a Kubernetes operator. Parallax scheduling is configured on the coordinator; the deployment defaults to manual migration.

Set PARALLAX_NAMESPACE to select a different namespace; PARALLAX_NATIVE_GUESTS=1 explicitly enables native guests. Use a separate terminal for port-forwarding:

~~~sh
kubectl -n parallax port-forward svc/parallax-coordinator 8443:8443
~~~

Then configure your workstation:

~~~sh
kubectl -n parallax get configmap parallax-trust -o jsonpath='{.data.ca\.crt}' > /tmp/parallax-ca.crt
export SSL_CERT_FILE=/tmp/parallax-ca.crt
kubectl -n parallax exec deployment/parallax-coordinator -- parallax-runtime token --data /data --role operator --subject local
parallax login https://localhost:8443
parallax nodes
~~~

The script generates development TLS credentials and initial worker tokens. For production, provision a stable CA and a TLS Secret named parallax-tls that includes the service DNS name and localhost. Pass PARALLAX_CA_FILE pointing at the trusted CA bundle when running the installer. The coordinator reloads renewed TLS files without a restart; the workers must trust the stable issuer. Restrict Kubernetes Secret access and rotate worker tokens; the current example uses 30-day worker tokens. Drain workers through the CLI before maintenance. Each worker identity must retain a single replica; automatic recovery and scheduling are coordinator options.

### Cloudflare Workers

A Cloudflare Worker can act as an edge API that submits long-running work to Parallax and returns a job ID immediately. The computation executes on your own Parallax worker nodes, not inside Cloudflare's isolates.

~~~ts
import { Parallax } from './sdk/typescript/client.ts';

export default {
    async fetch(request, env) {
        const client = await Parallax.connect({
            origin: env.PARALLAX_URL,
            token: env.PARALLAX_TOKEN,
        });
        const job = await client.run("batch", { limit: 10000 });
        return Response.json({ id: job.id, status: job.status }, { status: 202 });
    },
};
~~~

The example above illustrates the SDK interface; do not publish an unprotected submission endpoint. The complete [Cloudflare Worker gateway](../examples/cloudflare-worker/) uses a separate caller token, a fixed deployed module digest, input validation and restricted output. API credentials remain server-side in Worker secrets.

The coordinator must have a publicly reachable HTTPS endpoint with a certificate accepted by Cloudflare; the local development certificates from Docker and Kubernetes are not suitable for this. See the [example instructions](../examples/cloudflare-worker/README.md) for deployment, authentication and polling.

## Architecture

~~~mermaid
flowchart LR
    Client["CLI / SDKs / HTTP"] --> Coordinator["Coordinator"]
    Coordinator <--> Store[("Checkpoint store")]
    Coordinator <-->|"Assign / commit"| A["Worker A"]
    Coordinator <-->|"Restore / commit"| B["Worker B"]
    A -. "Ownership transfers through coordinator" .-> B
~~~

~~~mermaid
sequenceDiagram
    participant A as Worker A
    participant C as Coordinator
    participant B as Worker B
    A->>C: Commit checkpoint N, generation 1
    C->>C: Record migration request
    A->>C: Commit checkpoint N+1, generation 1
    C->>C: Persist checkpoint and pause A
    B->>C: Request preparation
    C-->>B: Module, input, checkpoint N+1, generation 1
    B->>B: Validate and restore without stepping
    B->>C: Acknowledge matching checkpoint
    C->>C: Atomically transfer ownership to B
    B->>C: Request assignment
    C-->>B: Module, input, checkpoint N+1, generation 2
    B->>B: Restore and execute next step
    B->>C: Commit checkpoint N+2, generation 2
    A->>C: Delayed stale commit
    C-->>A: Reject
~~~

The coordinator accepts a checkpoint only when the worker identity, ownership generation, and expected checkpoint sequence match the active job. This prevents an obsolete owner from overwriting later committed progress.

A destination must be eligible and acknowledge the exact checkpoint before ownership transfers. Wasm preparation instantiates the module and restores its state; native preparation validates the JSON state and loads the guest entrypoint without stepping. These checks rely on trusted workers, and activation creates a fresh runtime instance. A failed or timed-out preparation resumes the source at its committed checkpoint. After ownership transfers, recovery requires the new owner's heartbeat to expire; it never rolls ownership back. Work after the last committed checkpoint may be repeated on recovery.

```sh
parallax migrate JOB_ID sydney request-1
parallax migration JOB_ID
parallax cancel-migration JOB_ID
```

Migration records survive coordinator restart. The optional request ID makes retries idempotent per job; the request endpoint returns the current job, and the status endpoint returns the latest migration record. Statuses are `requested`, `preparing`, `committed`, `activated`, `completed`, `aborted` and `recovery_required`. The source has up to 30 seconds to checkpoint and the destination a further 30 seconds to prepare by default. Configure these independently with `--migration-request-timeout` and `--migration-prepare-timeout`. Deadlines survive coordinator restart; expiry is processed by requests and the scheduler. Cancellation is allowed only before commit. External effects are not guaranteed exactly once.

## Automatic scheduling

Parallax can place workloads based on available resources and relocate checkpointed jobs as worker pressure changes. Manual migration remains the default; opt in to automatic relocation when starting the coordinator:

```sh
parallax coordinator --data data --placement capacity --auto-migrate
parallax nodes
```

The placement policies are:

| Policy | Behaviour |
| --- | --- |
| `least-jobs` (default) | Fewest assigned and reserved jobs, deterministic ID tie-break |
| `round-robin` | Rotate among live, language-compatible workers |
| `capacity` | Select a fresh, compatible worker with CPU and memory headroom; fall back to least-jobs when no compatible telemetry is fresh |

Workers sample Linux CPU utilization and available memory from procfs and visible cgroup v2 CPU quotas/memory limits where present. The coordinator timestamps samples at receipt and counts assigned jobs and pending migration reservations from SQLite. Missing telemetry never triggers automatic migration. If compatible fresh telemetry exists but all measured workers are saturated, capacity placement rejects the request rather than silently placing it on an unmeasured worker. Explicit node submissions still override placement and may be relocated by an enabled scheduler.

The scheduler estimates relative load, not remaining completion time:

```text
score = assigned + reserved + 2 × CPU_fraction + memory_used_fraction
improvement = source_score - max(source_score - 1, target_score + 1)
              - 0.25 × checkpoint_bytes / 1 MiB
```

It requires three distinct overload observations (CPU ≥ 80%, available RAM ≤ 20%, or at least two assigned jobs), fresh samples on both workers, compatible target runtime, target CPU ≤ 65% and available RAM ≥ 25%, and improvement ≥ 0.75. Automatic migration uses the same durable prepare/commit/activate protocol as manual migration.

| Coordinator flag | Default |
| --- | --- |
| `--placement` | least-jobs |
| `--auto-migrate` | false |
| `--scheduler-interval` | 2s |
| `--migration-dwell` | 10s since first retained checkpoint |
| `--migration-cooldown` | 60s since latest migration update |
| `--migration-samples` | 3 |
| `--migration-budget` | 1 total active migration |
| `--migration-request-timeout` | 30s |
| `--migration-prepare-timeout` | 30s |
| `--migration-margin` | 0.75 |

Telemetry older than eight seconds is ignored for autonomous decisions. Successful scheduling resets the source's overload observation counter. Automatic requests have an auto-prefixed durable request ID and a structured scheduler log with the estimated score improvement. The per-job cooldown survives coordinator restart; observations and round-robin position do not. A committed handoff waiting for recovery consumes the migration budget until resolved. The current policy is a conservative heuristic, not a validated execution-time prediction; it does not yet model transfer bandwidth, per-guest memory demand, CPU affinity or dependency compatibility.

Run the local authenticated scheduler smoke test on a Linux host with CPU and memory headroom:

```sh
go build -o ./parallax-runtime .
python3 deploy/scheduler_smoke.py --runtime ./parallax-runtime
```

In a local run, three jobs initially assigned to worker A completed 600 total checkpoints; two jobs automatically migrated to worker B, with correct final results and completed durable handoffs. Both workers were separate processes on one host. This verifies automatic relocation and correctness, not a cross-host performance improvement.

## Worker lifecycle

To evacuate a worker before maintenance, use an operator token:

```sh
parallax drain sydney
parallax node sydney
parallax resume sydney
```

Drain state survives a coordinator restart. Draining workers are excluded from new placement and destination selection, including explicitly targeted submissions. Inbound migrations that have not committed are cancelled. Existing workloads continue to checkpoint while the coordinator requests fenced handoffs to available compatible workers; when no destination is available, existing jobs may finish locally. Drain does not require automatic load balancing to be enabled.

By default a worker receiving SIGTERM or SIGINT finishes its in-flight bounded operation, marks itself draining, continues heartbeats and relinquishes work for up to 30 seconds. Once assigned and reserved jobs reach zero, it exits successfully. Set `--drain-timeout 0` to disable this behaviour or configure a longer duration. If the deadline expires, it exits with an error and the last durable checkpoints remain available. A restarted worker clears its own shutdown drain, but cannot clear an operator's maintenance drain. Use one process per identity; do not run duplicate worker IDs simultaneously.

Enable automatic recovery for failed workers:

```sh
parallax coordinator --data data --auto-recover
```

After a 30-second heartbeat expiry and a 30-second startup grace, the coordinator can recover a job to an available compatible non-draining worker. It uses the last committed checkpoint (or immutable input before any checkpoint), preserves generation fencing, prioritises failed-owner recovery over draining and load balancing, and can supersede an active migration without increasing the migration budget. The retry backoff defaults to five seconds; recently failed destinations are temporarily avoided. Recovery does not require fresh CPU telemetry because restoring progress is more important than optimizing load. Automatic recovery is opt-in; manual recovery remains available.

## CLI reference

Run `parallax` in a terminal to open the dashboard. Type to search commands, press Tab to switch sections, or press Esc to exit. Use `parallax --help` for the full command list.

| Command | Purpose |
| --- | --- |
| `version` | Report the installed runtime version |
| `demo` | Kill workers while a job runs, in the terminal; add `--web` for a local page |
| `login URL` | Save an operator or worker token for a coordinator |
| `whoami` | Verify the active identity |
| `logout` | Remove local saved credentials |
| `token --role ROLE --subject ID` | Issue a JWT on the coordinator host |
| `token list --data data` | List credential IDs, expiry and revocation metadata |
| `token revoke --data data --id ID` | Revoke a credential locally |
| `cert init / renew / status / stage-ca / activate-ca / retire-ca` | Manage private TLS certificates and trust rotation |
| `storage gc --data data --retain N` | Prune checkpoint history while stopped |
| `storage verify --data data` | Verify SQLite and referenced blob integrity offline |
| `storage backup --data data --backup backup-dir` | Create an offline checksummed snapshot |
| `storage restore --data restored --backup backup-dir` | Restore into a new directory and invalidate old JWTs |
| `coordinator --data data` | Start the control plane |
| `worker --id NODE` | Register and execute assigned jobs |
| `deploy NAME FILE` | Upload a Wasm or script module (`.wasm`, `.js`, `.mjs`, `.ts`, `.mts`, `.py`) |
| `run MODULE INPUT_FILE [NODE]` | Submit a job |
| `inspect JOB_ID` | View status, ownership, checkpoints and result |
| `migrate JOB_ID TARGET_NODE [REQUEST_ID]` | Request a safe-point migration |
| `migration JOB_ID` | Inspect the latest durable migration record |
| `cancel-migration JOB_ID` | Abort before ownership transfer |
| `recover JOB_ID TARGET_NODE` | Transfer a job after its worker heartbeat expires |
| `nodes` | List registered worker nodes |
| `node NODE` | Inspect worker status and remaining assignments |
| `drain NODE` | Stop new work and evacuate existing jobs |
| `resume NODE` | Clear a maintenance drain |

Workers accept `--url`, `--interval`, `--step-timeout` and `--allow-native-guest`. Runtime limits include `--wasm-memory-pages`, `--wasm-cache`, `--node-heap-mb` and `--python-memory-mb`. See [guest ABI](../guest/ABI.md) for exact limits and semantics. Set `PARALLAX_URL` and `PARALLAX_TOKEN` to override saved credentials for automation. The CLI saves one profile per configuration directory. Recovery is available after the current owner's 30-second heartbeat window expires.

## Connect servers across regions

Run the coordinator on one host with a DNS name and a valid TLS certificate. For example:

```sh
parallax coordinator --data data --listen 0.0.0.0:8443 \
  --tls-cert /path/to/fullchain.pem --tls-key /path/to/privkey.pem
```

On the coordinator host, issue one token for each worker (default lifetime 24h, configurable up to 720h):

```sh
parallax token --data data --role worker --subject sydney --ttl 168h
parallax token --data data --role worker --subject los-angeles --ttl 168h
```

Securely transfer each token to its intended host, install the runtime/CLI there, then connect:

```sh
parallax login https://runtime.example.com:8443
parallax worker --id sydney
```

On the second host, use its own token and ID:

```sh
parallax login https://runtime.example.com:8443
parallax worker --id los-angeles
```

On your workstation, log in with a separately generated operator token, run `parallax nodes`, and deploy, inspect or migrate workloads. Workers connect outbound to the coordinator; they do not need to accept inbound connections or communicate directly with one another.

Authentication uses [golang-jwt/jwt](https://github.com/golang-jwt/jwt) v5 with HS256, issuer/audience/expiry validation and node-bound worker identities. Remote HTTP is rejected. Operators may submit and manage jobs; workers may only register, fetch assignments and commit as their own node ID. Individual revocation is durable and checked on every authenticated API request. See [renewable sessions and signing-key rotation](OPERATIONS.md#renewable-sessions-and-signing-keys) for clients that need to run beyond an access token's expiration. For local development only, `coordinator --insecure-local` explicitly disables authentication on loopback.

## HTTP API

All public client operations are also available over HTTP using `Authorization: Bearer TOKEN` (except the public health and readiness checks):

| Method | Endpoint |
| --- | --- |
| GET | `/v1/auth/me` |
| POST | `/v1/modules` |
| POST | `/v1/jobs` |
| GET | `/v1/jobs/{id}` |
| POST | `/v1/jobs/{id}/migrations` |
| POST | `/v1/jobs/{id}/recover` |
| GET | `/v1/jobs/{id}/migration` |
| POST | `/v1/jobs/{id}/migration/cancel` |
| GET | `/v1/nodes/{node}/preparation` (worker) |
| POST | `/v1/migrations/{id}/prepared` (destination worker) |
| GET | `/v1/nodes` |
| GET | `/v1/nodes/{node}/status` |
| POST | `/v1/nodes/{node}/drain` |
| POST | `/v1/nodes/{node}/resume` (operator) |
| POST | `/v1/nodes/{node}/leave` (worker) |
| POST | `/v1/nodes/{node}/join` (worker) |
| GET | `/healthz` |
| GET | `/readyz` |
| GET | `/metrics` (operator token) |

## Write a WebAssembly guest

The Wasm guest ABI is intentionally explicit. A module must export its memory, allocator functions and the following execution functions.

| Export | Purpose |
| --- | --- |
| `init` | Initialise from immutable input bytes |
| `step` | Perform bounded work (0 = yield, 1 = complete) |
| `state_size`, `save` | Export portable logical state |
| `restore` | Restore that state in a fresh instance |
| `result_size`, `result` | Export the final result |

The memory buffer ABI uses i32 pointers and lengths. Init and restore return 0 on success. The full example in [batch.wat](../examples/batch/batch.wat) exports the required allocator and deallocator. See [guest/ABI.md](../guest/ABI.md) for export signatures, validation, buffer ownership, native runtime contracts and configurable resource limits.

```sh
wat2wasm examples/batch/batch.wat -o examples/batch/batch.wasm
```

Guest input must be immutable, and all required mutable state must be serialisable. Host imports, native sockets, external subprocesses and arbitrary third-party effects are not supported by the current ABI.

## Durable storage

The coordinator uses [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) with SQLite WAL, FULL synchronous writes, foreign keys and transactional ownership changes. Payloads are stored separately as immutable SHA-256-addressed files.

```text
data/
  metadata.sqlite        job, module, alias, checkpoint and migration metadata
  blobs/                 immutable module, input, state and result files
  credentials.sqlite     issued and revoked JWT identifiers
  auth.key               private JWT signing key
  managed-tls/           optional private CA and server certificate
```

A blob is bounded, written to a temporary file, synchronised, renamed and the directory synchronised before the SQLite transaction references it. A failed transaction can leave an orphan blob, but not a committed reference to an incomplete write. Restore validates checkpoint envelope version, digest, size and association with the module/input. Ownership, checkpoint sequence and handoff generation update together in one transaction.

A version-zero database automatically imports an existing legacy state.json in one transaction. The old file is retained as a backup; never delete the new database to roll back. Legacy imports preserve the latest committed state, not unrecorded historical checkpoints. The producing generation for imported checkpoints is inferred from the saved job generation. Nodes re-register after startup.

The coordinator retains checkpoints until explicitly pruned. Stop it before running garbage collection:

```sh
parallax storage verify --data data
parallax storage gc --data data --retain 10
parallax storage verify --data data
```

GC keeps the latest recoverable checkpoint for every job and all referenced module/input/result blobs. It removes older checkpoint records and unreachable files after committing metadata changes. The verify command runs SQLite integrity_check and validates all referenced module, input, checkpoint and result blobs.

### Backup and disaster recovery

Stop the coordinator and credential/certificate writers before backing up. The command takes an exclusive maintenance lock, verifies live state, snapshots both SQLite databases and includes referenced immutable blobs and managed TLS material. It publishes a private directory with a SHA-256 manifest only after staging and syncing all files.

```sh
parallax storage backup --data data --backup ./parallax-backup
parallax storage restore --backup ./parallax-backup --data ./restored
parallax storage verify --data ./restored
parallax token --data ./restored --role operator --subject admin
```

Restore refuses existing destination directories and verifies checksums and referenced state before publication. All old JWTs are invalidated by signing-key replacement and revocation of restored credentials; issue new worker and operator tokens. Managed CA material is preserved. Store snapshots off-host and encrypted at rest; they contain private keys and job data. The manifest detects accidental corruption, not deliberate modification. External TLS certificates and configuration require a separate backup. Keep the original coordinator offline when bringing a restored deployment online to avoid split brain. Recovery starts from the snapshot, so progress after backup can be lost.

For upgrades from metadata schema v1, unfinished legacy migration targets are cleared so they can be requested again under the new protocol. Schema v3 adds durable draining metadata and migration phase timestamps. Historical migrations from older schemas have unavailable phase timestamps.

Readiness checks verify metadata access and blob-directory presence. Operator-authenticated Prometheus metrics expose job and migration states, retained checkpoint sizes, checkpoint commit latency and outcomes, scheduler decisions, phase durations, and worker heartbeats, resource utilization and reservations. See the [operations guide](OPERATIONS.md) for metric semantics, diagnostic queries and the verified failure matrix.

## Credential management

Issue and inspect tokens on the coordinator host:

```sh
parallax token --data data --role worker --subject sydney --ttl 168h
parallax token list --data data
parallax token revoke --data data --id CREDENTIAL_ID
```

List returns identity, expiration and revocation metadata, not bearer tokens. The active credential ID is also visible through whoami. Tokens minted before the upgrade can be revoked by their ID even though their issuance was not recorded. A revoked token is rejected on subsequent authentication attempts, including after coordinator restart. In-flight operations already authenticated may finish; a worker's last heartbeat expires normally before recovery. A replacement token for the same identity is independent.

## Certificate management

For a private cluster, initialise an internal CA and a 90-day server certificate:

```sh
parallax cert init --data data --hosts localhost,127.0.0.1,runtime.example.com
parallax coordinator --data data --listen 0.0.0.0:8443 --managed-tls
```

Securely distribute only `data/managed-tls/ca.crt` to clients and workers. Set `PARALLAX_CA_FILE` to the trusted bundle for Parallax commands and workers that should reload it during [CA rotation](OPERATIONS.md#rotate-the-managed-ca). Other clients can install the CA in their trust store.

```sh
parallax cert status --data data
parallax cert renew --data data
```

The coordinator checks renewal hourly, renews when less than 30 days remain, and hot-reloads the leaf certificate. Manual renewal preserves the existing trusted CA and DNS/IP SANs unless replacement hosts are explicitly supplied. The private CA lasts five years; replacing the CA requires distributing new trust. Managed private certificates are not publicly trusted.

For a public endpoint, the [Caddy configuration](../deploy/Caddyfile) provisions and renews publicly trusted certificates through ACME. To terminate TLS directly at the coordinator, supply external certificate files using `--tls-cert` and `--tls-key`; the coordinator reloads updated valid files during TLS handshakes. See [public TLS](OPERATIONS.md#public-tls).

## Cross-host validation

The [SSH validation harness](../deploy/cross_host.py) launches two separately authenticated workers on distinct authorized SSH hosts, verifies different machine-identity fingerprints, requests migration after a source checkpoint, observes destination progress and verifies the final result. It produces a JSON report. Install the runtime on both Linux hosts and use fresh worker IDs. The hosts must already trust the coordinator certificate, and SSH known-host verification must succeed.

On the coordinator host issue three separate credentials (one operator and two workers) and transfer them into private files on the validation machine:

```sh
umask 077
parallax token --data data --role operator --subject validation > operator.token
parallax token --data data --role worker --subject validation-a > source.token
parallax token --data data --role worker --subject validation-b > destination.token
```

```sh
python3 deploy/cross_host.py \
  --url https://runtime.example.com:8443 \
  --network-profile 'unshaped links' \
  --operator-token-file operator.token \
  --source-ssh user@sydney --source-id validation-a --source-token-file source.token \
  --destination-ssh user@los-angeles --destination-id validation-b --destination-token-file destination.token
```

For private TLS add --ca PATH on the validation machine and --remote-ca PATH pointing to an installed CA file on both SSH hosts. The harness uses noninteractive key-based SSH, requires GNU timeout and /etc/machine-id, and terminates workers it launched. Use disposable worker IDs and revoke the three credentials after the test.

Use `--coordinator-ssh` to compare all three machine identities. [Cross-host benchmarks](../benchmarks/README.md#independent-host-runs) describe repeated baselines, script workloads, traffic measurements and the isolated destination network partition scenario. No independent-host report has been produced. Machine identity fingerprints distinguish OS installations; they do not establish separate physical hardware.

## Project status

### Verified migration results

| Workload | Checkpoints | Final generation | Result |
| --- | ---: | ---: | ---: |
| WebAssembly | 200 | 2 | 200,010,000 |
| JavaScript | 20 | 2 | 2,001,000 |
| TypeScript | 20 | 2 | 2,001,000 |
| Python | 20 | 2 | 2,001,000 |
| TypeScript with JWT authentication | 50 | 2 | 12,502,500 |

All five workloads completed with the expected sum after a handoff between two local worker processes. The authenticated CLI and masked login were additionally tested against a TLS-enabled coordinator. The new SQLite store was verified with failed database writes, failed blob writes, corrupt blobs, legacy import, restart and garbage collection. A live managed TLS renewal, a 200-checkpoint migration and revocation surviving coordinator restart also passed. These are correctness demonstrations, not performance benchmarks or separate physical-host validation.

### Development milestones

- [Runtime and durable checkpoint ownership](https://github.com/Voyrox/Parallax/commit/78353da2ddf8f4007160f7b0f77ed0a6a8efcbbc)
- [JavaScript, TypeScript and Python guest adapters](https://github.com/Voyrox/Parallax/commit/9ded642887339c59c5de4928889d171d20f0f900)
- [Ink CLI, JWT authentication and SDK](https://github.com/Voyrox/Parallax/commit/adf1cf9b144af1c2cbcc5fa7a19aebf0f6518735)

### Remaining work

- Run the cross-host correctness and benchmark matrix, including partition cases and controlled latency, loss and bandwidth profiles.
- Exercise actual filesystem-full and power-loss boundaries on a dedicated volume.
- Exercise public ACME issuance and renewal against a real DNS name.
- Validate the [native guest sandbox](OPERATIONS.md#native-guest-sandbox-and-dependencies) on the deployment hosts and expand resource-limit coverage.

Docker Compose and Kubernetes manifests include authenticated migration smoke tests in CI; the Cloudflare gateway can be bundled with Wrangler. These integrations are not proof of production cluster operation.

The current single coordinator is authoritative and persists transactional metadata in SQLite with immutable content-addressed blobs. The runtime does not yet support arbitrary process snapshots, completion-time prediction, or untrusted native guests. See [plan.md](../plan.md) for the full roadmap.

## Benchmarks

The [benchmark suite](../benchmarks/README.md) measures batch execution, native interpreter cost, durable checkpoint writes, migration timing, graceful shutdown, failed-owner recovery and placement strategies. It validates workload results and emits raw per-run JSON with environment details.

```sh
make bench
make benchmark
make benchmark BENCH_ARGS='--scenario local --repetitions 1'
```

Local preliminary placement results (median of two runs, three jobs, two worker processes):

| Placement | Elapsed |
| --- | ---: |
| Single worker | 7.09 s |
| Manual migration | 5.23 s |
| Restart from zero | 8.86 s |
| Round-robin | 4.78 s |
| Resource-aware initial placement | 4.74 s |
| Automatic migration | 4.26 s |

See the [raw data and methodology](../benchmarks/README.md) for setup, limitations and lifecycle results. These are local process measurements, not independent-host or production benchmarks.

## Development

Open the repository root in VS Code with the recommended Go extension (Linux or WSL). The standard Go tests appear in the Testing view and offer Run Test / Debug Test CodeLens. The workspace also includes short Test, Race, Bench, CLI and SDK tasks and a package test debug configuration.

~~~sh
make build
make test lint
~~~

To run a local coordinator and worker directly from the checkout, use the Make targets. They store coordinator data in `${XDG_DATA_HOME:-$HOME/.local/share}/parallax` by default; override it with `DATA_DIR`. When using WSL, keep that directory on the Linux filesystem so private credential files retain their Unix permissions.

~~~sh
make run
~~~

In another terminal, issue a worker token and start the worker:

~~~sh
PARALLAX_TOKEN="$(make token ROLE=worker SUBJECT=node-a)" make worker NODE=node-a
~~~

The individual checks can also be run directly:

~~~sh
go test ./...
go test -race ./...
go vet ./...
npm ci --prefix cli
npm test --prefix cli
# or: bun install --cwd cli --frozen-lockfile && bun run --cwd cli test
node --test sdk/typescript/client.test.mjs examples/cloudflare-worker/src/index.test.mjs
(cd sdk/python && python3 -m unittest discover -s tests)
go test ./integration -bench=. -run='^$'
~~~

| Path | Purpose |
| --- | --- |
| src/ | Coordinator API, storage, worker, authentication and guest runtimes |
| sdk/go/ | Go client |
| sdk/typescript/ | Fetch-based TypeScript client for edge runtimes |
| sdk/python/ | Dependency-free Python client |
| deploy/ | Docker and Kubernetes bootstrap configuration and smoke tests |
| cli/ | TypeScript terminal interface |
| examples/ | Example projects, minimal guests and a local cluster script |
| integration/ | Runtime, recovery, migration and authorization tests |
| benchmarks/ | Workload harness, methodology and raw results |

## License

See [LICENSE](../LICENSE).
