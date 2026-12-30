# Examples

## Projects

Small, complete programs that use Parallax the way a real project would. Each one deploys its own guest, submits work, and prints or saves something useful.

| Project | Client | Guest | Shows |
| --- | --- | --- | --- |
| [Logwatch](logwatch/) | Python | Python | Turning access logs into an incident report |
| [Routes](routes/) | TypeScript | TypeScript | A long search that continues exactly where it left off after moving |
| [Fractal](fractal/) | JavaScript | JavaScript | Rendering an image a few rows at a time |
| [Forecast](forecast/) | Go | JavaScript | Fanning out jobs across workers and merging the results |

### Start a local cluster

You need Linux or WSL, Node.js 24+, and Python 3.10+. From the repository root:

```sh
make runtime
sh examples/cluster.sh
```

This starts a coordinator with TLS and two workers, `node-a` and `node-b`. In a second terminal, load the connection settings:

```sh
set -a; . examples/.env; set +a
```

Now follow any project's README. Press Ctrl+C in the first terminal to stop the cluster and delete its data. Set `PARALLAX_PORT` if port 8443 is taken.

The workers run the example guests directly on your machine with your permissions, so only use this script with code you trust.

### Use your own cluster

Set `PARALLAX_URL` and an operator `PARALLAX_TOKEN` instead of loading `.env`. The projects need workers with native guests enabled. For a private CA, set `PARALLAX_CA_FILE` for Go and Python and `NODE_EXTRA_CA_CERTS` for Node.js. The TypeScript SDK requires an HTTPS coordinator.

## Minimal guests

The same batch sum in every guest language: [WebAssembly](batch/), [JavaScript](javascript/), [TypeScript](typescript/), and [Python](python/). Start here to [write your own guest](../docs/REFERENCE.md#write-a-guest).

## Deployments

[Cloudflare Workers gateway](cloudflare-worker/): an authenticated edge API in front of a Parallax cluster.
