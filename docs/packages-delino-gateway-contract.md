# Delino Gateway Distribution

## Scope

The distribution lives in `gateway/packaging/`.

## Runtime and Language

Go cross-builds and Docker for Linux amd64 and arm64.

## Users and Operators

Self-hosting operators and release maintainers.

## Interfaces and Contracts

Ship the versioned binary with the console, CLI, Apache-2.0 terms and required notices. Gate release on protocol and preset tests, live API-family evidence, Hybrid peer validation, accessibility, recovery and load results.

Derive the release checklist from the native operation patterns, management action descriptors and Hybrid methods. Require evidence for every method, each operational endpoint and each secret backend in addition to API-family and live-account checks. Keep prior validation records when generating a new checklist.

## Storage

Use external PostgreSQL and separately protected backup and encryption keys. Retain revocations, unresolved usage and deduplication state across rollback.

## Security

Never embed installation or publishing credentials. Build locally without registry writes. Require explicit release credentials for publication.

## Logging

Report version, platform, checksums, commands and acceptance limits without private configuration.

## Build and Test

Check both architecture archives and Docker images, verify contents, run native smoke tests and rehearse restore before release.

## Dependencies and Integrations

Build the command with the core, bindings and console from one Git revision. Archive only these source trees, the root Go module files and the workspace manifests, lockfile and patches required for a frozen console install. Install only the console dependencies with lifecycle scripts disabled. Build the console once in the archive and use `gateway_console` for both cross-builds and their dependency checks. Never copy a local `dist/` into the release. Check both Linux dependency graphs against the FSL directories before release. Include the Gateway license and notice from that revision and include the console runtime licenses from `dist/console/notices.txt` in `THIRD_PARTY_NOTICES` alongside the Go dependencies of each target. Follow the [local build instructions](../gateway/packaging/README.md).

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
