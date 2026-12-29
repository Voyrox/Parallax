# Parallax contributor instructions

Parallax is a distributed execution runtime. Treat changes to its networking, storage, and worker lifecycle as production-critical: code quality, security, and reliability are paramount.

## 🚫 Never Do

- Ignore errors without explicit handling (for example, `_ = err`). If an error is intentionally non-fatal, make that decision explicit.
- Use generic package names such as `util`, `helper`, or `common`.
- Commit code that fails `make test lint` where that target exists, or the equivalent repository CI checks otherwise.
- Use `fmt.Print*` for logs instead of structured logging. Keep intended CLI output separate from logs.
- Commit secrets, credentials, or sensitive data.
- Use deprecated or unsafe Go patterns.
- Skip testing new functionality.
- Remove existing tests unless they are genuinely invalid.

## Dependency Management

- Use Go modules (`go.mod`) exclusively. Resolve dependencies from the locked module graph with `go mod download`; do not vendor dependencies.
- The `go` directive in `go.mod` must include the patch version (`major.minor.patch`). It is the exact Go version for builds and tests. A Makefile that exports `GOTOOLCHAIN=go<version>` must derive the version from `go.mod` and preserve `GOTOOLCHAIN=local`. Cloudflare's internal Go distribution uses `GOTOOLCHAIN=local` to retain its patches (RFC-028); never override it. Do not add a `toolchain` directive.
- When bumping Go, align version references in CI, Docker images, and documentation, including the Linux CI builder image and its digest where pinned. Follow the README's **Updating Go** section if present.
- Use `-mod=readonly` for Go builds, tests, vet, and lint. CI must catch drift in `go.mod` and `go.sum`.
- When configuring CI dependency resolution, use Athens before the public proxy and direct sources on Linux where Athens is available. Use the public Go module proxy directly on macOS and Windows. For Go-running jobs, cache modules and compiled packages under `.cache/go/` via `GOMODCACHE` and `GOCACHE`.
- Keep dependencies up to date and secure. Prefer the standard library when possible.
- Cloudflared uses a fork of `quic-go`. If changing that dependency in a Cloudflared integration, check the upstream and fork release notes before bumping it.

## Security Considerations

- Keep credentials out of source, logs, and build artifacts. Use the project's credential handling and follow least-privilege practices.
- Integrate vulnerability scanning into CI and review findings regularly. Keep dependencies and deployment images updated and review security-sensitive changes.
- Use established libraries and secure defaults for TLS and, where applicable, QUIC.
- Preserve FIPS-capable configurations and post-quantum options where supported by the deployed toolchain and libraries. Verify support before claiming compliance or post-quantum protection.

## Common Patterns to Follow

- **Graceful shutdown:** Implement cleanup for interrupted or stopped operations.
- **Resource management:** Defer resource cleanup after successful acquisition; handle close or flush errors when they affect correctness.
- **Error propagation:** Wrap errors with meaningful context while preserving the underlying error where callers need to inspect it.
- **Configuration validation:** Validate inputs early.
- **Logging:** Use structured logging consistently.
- **Testing:** Cover successful behavior, errors, and relevant edge cases.
- **Documentation:** Comment exported functions and types.

## Key Architectural Patterns

### Context Usage

- Accept `context.Context` as the first parameter of long-running operations.
- Respect cancellation in loops and blocking operations.
- Pass the caller's context through call chains.

### Concurrency

- Use channels for goroutine communication and mutexes to protect shared state. Prefer `sync.RWMutex` for read-heavy workloads where appropriate.
- Clone shared `*tls.Config` values before mutating per-connection fields such as `CurvePreferences` or `NextProtos`. A config read from a shared map (for example, Cloudflared's `TunnelConfig.EdgeTLSConfigs`) must not be mutated through the shared pointer; doing so races with concurrent connection attempts.

## Project Knowledge

### Package Structure

- Choose package names that describe their responsibility.
- Use lowercase, single-word package names where possible.
- Avoid generic names such as `util`, `common`, and `helper`.
