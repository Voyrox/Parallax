# Parallax guest ABI

The current guest ABI is v1. The coordinator stores version-1 checkpoint envelopes containing the module digest, input digest, producing ownership generation, sequence, payload digest and size. A job remains associated with the exact deployed module bytes, even if an alias is redeployed.

## WebAssembly

A guest must export a linear memory named `memory` and the following functions. All parameters and return values are WebAssembly `i32`; sizes and pointers are interpreted as unsigned values.

| Export | Parameters | Result |
| --- | --- | --- |
| alloc | size | writable pointer |
| dealloc | pointer, size | no result |
| init | pointer, size | 0 on success |
| step | none | 0 to yield, 1 to complete |
| state_size | none | state byte count |
| save | pointer, size | bytes written (must equal size) |
| restore | pointer, size | 0 on success |
| result_size | none | result byte count |
| result | pointer, size | bytes written (must equal size) |

The host compiles the module and checks its export signatures before instantiation. Imports are unsupported; guests must not depend on host functions, files, sockets or WASI. The host may instantiate a guest repeatedly and does not retain its memory between steps.

For input and restore buffers, the host allocates guest memory, writes the immutable bytes, calls init or restore, and frees the buffer when the call succeeds. The guest must not retain that pointer. For state and result buffers the host queries the size, allocates, verifies the bounds, calls save or result, copies the bytes, and frees the buffer. State is saved after every successful step, including a completed step.

At sequence zero, a guest receives init only. On later steps it receives init followed by restore. A destination preparation performs the same initialization and restore without executing step. The guest must not rely on a prepared instance remaining alive until activation.

Init and restore return nonzero to reject a buffer. Traps, missing or incorrectly typed exports, out-of-bounds pointers, mismatched output sizes, unexpected step statuses and timeout are failures. A failed preparation prevents ownership transfer. A failed execution step fails the job instead of committing partial progress.

The ABI does not prescribe an application-level payload format. The guest must encode all portable mutable state; a new module version is a distinct digest and cannot silently substitute for an existing job. Applications that need state format evolution should include a schema version within their payload and explicitly reject unsupported versions.

## JavaScript, TypeScript and Python

JavaScript and TypeScript export a `step(state, input)` function; it may return a promise. Python defines a synchronous `step(state, input)` function. Both arguments are decoded JSON values. The initial state is JSON null / Python None.

The function returns an object/dict containing:

- `state`: any JSON-serialisable value, required on every successful step.
- `done`: a boolean.
- `result`: a JSON-serialisable value, required when done is true.

The runtime executes single-file modules in fresh interpreter processes. The coordinator verifies that script state and completed results are valid JSON before recording them. Preparation imports or loads the guest and validates state and the callable entrypoint without invoking step. Top-level guest code still executes when loaded. Interpreter versions and dependencies must be compatible across workers; no dependency bundler or explicit interpreter version negotiation is implemented.

## Resource boundaries

| Limit | Default |
| --- | --- |
| Module bytes | 4 MiB |
| Input, checkpoint, result | 1 MiB each |
| Wasm linear memory | 256 pages (16 MiB) |
| Cached compiled modules per worker | 64, least-recently-used eviction |
| Node.js old-space heap | 128 MiB |
| Python process virtual address space | 256 MiB (Linux RLIMIT_AS) |
| Step/preparation deadline | 2 seconds |
| Execution concurrency | One guest operation per runtime instance / worker loop |

The worker flags `--wasm-memory-pages`, `--wasm-cache`, `--node-heap-mb`, `--python-memory-mb` and `--step-timeout` configure these runtime limits. The cache bounds the number of compiled modules, not their total machine-code size. Node's heap limit does not cap native memory; Python's address-space limit is per process, not a process tree. Native guests are trusted code running with worker privileges, not isolated tenants.

Steps must be bounded and should be deterministic with respect to their input and restored state. A guest may execute the same step more than once after network failure. The coordinator fences committed state; it cannot undo effects outside the runtime. Use idempotent or transactional external integrations where necessary.
