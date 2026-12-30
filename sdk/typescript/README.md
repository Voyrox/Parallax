# @voyrox/parallax-sdk

JavaScript/TypeScript SDK for the Parallax coordinator.

It is built on `fetch`, so it works in Node 24+ and in server-side or edge runtimes with `fetch` and standard WebCrypto.

## Install

```sh
npm install @voyrox/parallax-sdk
# or
bun add @voyrox/parallax-sdk
```

## Quick start

```ts
import { Parallax } from "@voyrox/parallax-sdk";

const parallax = await Parallax.connect({
  origin: "https://parallax.example.com",
  token: process.env.PARALLAX_TOKEN!,
});

const job = await parallax.run("batch-ts", { limit: 20_000 }, { target: "node-a" });
const completed = await job.wait();

console.log(completed.status);           // "completed"
console.log(completed.result<number>()); // 200010000
```

## Migrate a running job

```ts
const job = await parallax.run("batch-ts", { limit: 20_000 }, { target: "node-a" });

job.on("update", (snapshot) => {
  console.log(snapshot.status, snapshot.owner, snapshot.generation);
});

await job.migrate("node-b");
const completed = await job.wait();

console.log(completed.owner);      // "node-b"
console.log(completed.generation); // 2
```

## API surface

- `Parallax.connect({ origin, token?, refreshToken?, fetch? })` - create a client.
- `client.run(module, input, { target? })` - submit and get a `Job` handle.
- `client.jobs.get(id)` / `client.jobs.submit(...)` / `client.jobs.submitBytes(...)`
- `job.refresh()` / `job.wait({ intervalMs?, signal? })`
- `job.migrate(target)` / `job.recover(target)` / `job.migration()` / `job.cancelMigration()`
- `job.result<T>()` - decode a JSON result. Use `job.resultBytes()` for binary Wasm results.
- `client.modules.deploy(name, language, source)` / `client.workers.*` / `client.whoami()`

Notes:
- Pass a server-side operator token. Do not expose coordinator credentials in browser code.
- `origin` must be an HTTPS coordinator origin (or localhost/loopback HTTP for local dev via the Go SDK; this TS SDK enforces HTTPS origin form).
- `wait()` polls; it does not open a streaming socket.

## Build/test locally

```sh
npm ci --prefix sdk/typescript
npm --prefix sdk/typescript run build
node --test sdk/typescript/client.test.mjs
```

Or with Bun using the checked-in `bun.lock`:

```sh
bun install --cwd sdk/typescript --frozen-lockfile
bun run --cwd sdk/typescript build
bun run --cwd sdk/typescript test
```
