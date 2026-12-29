# Parallax on the edge

Use a Cloudflare Worker as an authenticated HTTPS gateway for a Parallax-hosted TypeScript batch workload. This integration does not run the Parallax coordinator or execution runtime inside Cloudflare Workers.

## Prerequisites

- A reachable Parallax HTTPS coordinator with a trusted certificate.
- At least one worker with native guests explicitly enabled.
- A Cloudflare account and Wrangler.

On your authenticated Parallax operator workstation, deploy the sample module:

```sh
parallax deploy batch examples/typescript/batch.ts --json
```

Copy the resulting module digest into PARALLAX_MODULE in wrangler.toml. Set PARALLAX_URL to your own trusted HTTPS coordinator origin. The gateway binds submissions and inspected jobs to this digest.

Generate a separate operator token on the coordinator host, then store it as a Worker secret. Generate a strong unrelated gateway token for callers.

```sh
cd examples/cloudflare-worker
npx wrangler@4 secret put PARALLAX_TOKEN
npx wrangler@4 secret put GATEWAY_TOKEN
npx wrangler@4 deploy
```

Paste the corresponding token into each prompt. GATEWAY_TOKEN must be at least 32 characters; a random 32-byte hex token is suitable. Keep both tokens private and never put them in wrangler.toml. Wrangler will prompt for account authentication if needed. The example is not a multi-tenant service; anyone holding the gateway token can submit jobs and inspect known job IDs for this module.

## Submit and inspect

With the gateway token securely exported locally:

```sh
curl -X POST https://parallax-gateway.YOUR_SUBDOMAIN.workers.dev/jobs \
  -H "Authorization: Bearer $GATEWAY_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"limit":10000}'
```

The response contains an ID and status. Poll that job:

```sh
curl https://parallax-gateway.YOUR_SUBDOMAIN.workers.dev/jobs/JOB_ID \
  -H "Authorization: Bearer $GATEWAY_TOKEN"
```

A completed job returns its JSON result. Migration can be requested independently using the Parallax CLI while it runs. The gateway deliberately does not offer module deployment, migration, arbitrary API proxying, or access to raw job input and checkpoints.

## Verify without deployment

```sh
node --test src/index.test.mjs
npx wrangler@4 deploy --dry-run
```

The operator credential currently has broad coordinator permissions; use a trusted secret binding and rotate it when expired. Do not use this sample as a public multi-tenant API without additional authorization, rate limits and token lifecycle management.

References: [Workers Fetch API](https://developers.cloudflare.com/workers/runtime-apis/fetch/) and [Workers secrets](https://developers.cloudflare.com/workers/configuration/secrets/).
