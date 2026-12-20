# Linux release candidates

Use a clean checkout, Git, tar, Node.js 24, pnpm 10.26.2, the Go toolchain selected by the module and a Docker builder that can run Linux amd64 and arm64 images. Run these commands at the repository root. Pick a new output directory and an unused local version tag.

```sh
version=v0.1.0-rc.1
out="$TMPDIR/delino-gateway-$version"
go run ./gateway/packaging build "$version" "$out"
go run ./gateway/packaging images "$out"
```

The build reads the committed source at HEAD. It installs the locked console dependencies in a temporary directory and runs Rsbuild once for both architectures. Each archive contains the static executable, Apache-2.0 license, project notice and third-party notices. Keep the candidate manifest and SHA256SUMS with the archives. Rebuild with the same toolchain and compare checksums before signing.

Each image uses the corresponding archive as its only build input besides the Dockerfile and pinned base. Local tags follow `delino-gateway:<version>-<arch>`. The container runs as UID 65532 and listens on port 8080. Supply installation settings at runtime. Protect the listener with TLS and limit network access. The image check runs `delino-gateway version --json` without networking. Record native tests separately on each architecture, including startup with PostgreSQL, management access and an SDK call.

## Acceptance

Copy `evidence-template.json` to `evidence.json` in the output directory. Keep the recorded revision, archive hashes and local image IDs. For each check, enter the sanitized command or manual procedure, the observed result with an evidence reference, and the result code. Use `pass` only on success. Record skipped work in `Unperformed`.

- Test every normalized preset and API contract, including each supported operation. Record schema and SDK pins. Use separate authorized accounts for representative live calls per external API family. Never report mock or replayed calls as live evidence.
- Record each method and path under `operation/`, including each Gemini method on both API versions. For Realtime, verify the WebSocket upgrade, framing and close behavior. For each `management/` action, compare permitted and denied calls over Connect, the CLI and the console. Check audit entries and error details. Use one evidence reference for several entries only when it covers each named operation.
- Record each `hybrid/` method against the contract peer. Check refresh, expiry, delivery, deduplication and replay. Record each `secret-store/` backend separately, including rotation and failed refresh.
- Check the Hybrid peer, restore and rollback, revocation, duplicate admission across replicas, pending charges after restart, data isolation and accessibility. Include evidence for each supported secret store.
- Describe the workload, duration, hardware, software and replica count. Enter measured p95 latency in milliseconds, sustained requests per second and concurrent request capacity. Record error rate and saturation behavior in the load observation.
- Inspect licenses and notices, including any bundled material outside Go modules. Check upgrade instructions, compatibility constraints and release notes. Exclude credentials, private configuration and customer content from every report.

```sh
go run ./gateway/packaging verify "$out" "$out/evidence.json"
```

Verification rejects missing results, changed artifacts, failed checks and incomplete measurements. A maintainer must review the underlying evidence for accuracy before publication. Keep the candidate private until all checks pass. These commands do not publish artifacts or require registry write credentials.
