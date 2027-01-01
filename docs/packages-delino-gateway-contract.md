# Delino Gateway Distribution

## Scope

The distribution lives in `oss-servers/gateway/packaging/`. The release-only workspace package `delino-gateway` in `cmds/delino-gateway/` owns the version and release metadata.

## Runtime and Language

Go cross-builds and Docker for Linux amd64 and arm64.

## Users and Operators

Self-hosting operators and release maintainers.

## Interfaces and Contracts

Select `delino-gateway` in a changeset for the [Deploy workflow](repository-workflow-contract.md#binary-releases). A version bump publishes the GitHub Release `delino-gateway@<version>` with both Linux archives, the Gateway license and notice, and checksums. Each archive includes the executable with its console and CLI, Apache-2.0 terms and required notices. The executable reports `v<version>`.

Publish the same archives as Linux amd64 and arm64 images at `ghcr.io/delinoio/mono/delino-gateway:v<version>`. `delino-gateway init` refers to this image name and tag, so change them together. Keep installations, credentials and databases under operator control.

## Storage

Use external PostgreSQL, or the PostgreSQL service of a Compose installation from `delino-gateway init`, and separately protected backup and encryption keys. Retain revocations, unresolved usage and deduplication state across rollback.

## Security

Never embed installation or publishing credentials. Build locally without registry writes. Only the publication jobs use the workflow token for GitHub Releases and GHCR.

## Logging

Report version, platform, checksums and image smoke test results without private configuration.

## Build and Test

Verify both archive checksums and the source revision before building images. Run each image without networking and check that the executable reports the requested version.

## Dependencies and Integrations

Build the command with the core, bindings and console from one Git revision. Archive only these source trees, the shared device sign-in client in `internal/logto/`, the shared credential store in `cmds/internal/credstore/`, the shared file writer in `internal/atomicfile/`, the shared backoff sleep helper in `internal/backoff/` that the connect checks use to wait, the shared file lock in `internal/filelock/`, the shared directory helper in `internal/fsutil/` that creates missing credential store directories with owner access, the console dependencies in `packages/delino-i18n/` and `packages/delino-ui/`, the root Go module files and the workspace manifests, lockfile and patches required for a frozen console install. Install only the dependencies of the console and its workspace packages with lifecycle scripts disabled. Build the console once in the archive and use `gateway_console` for both cross-builds and their dependency checks. Never copy a local `dist/` into the release. Check both Linux dependency graphs against the FSL directories before release. Include the Gateway license and notice from that revision and include the console runtime licenses from `dist/console/notices.txt` in `THIRD_PARTY_NOTICES` alongside the Go dependencies of each target. Follow the [local build instructions](../oss-servers/gateway/packaging/README.md).

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
