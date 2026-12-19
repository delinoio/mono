# Delino Gateway Distribution

## Scope

The distribution lives in `packaging/delino-gateway/`.

## Runtime and Language

Go cross-builds and Docker for Linux amd64 and arm64.

## Users and Operators

Self-hosting operators and release maintainers.

## Interfaces and Contracts

Ship the versioned binary with the console, CLI, Apache-2.0 terms and required notices. Gate release on protocol and preset tests, live API-family evidence, Hybrid peer validation, accessibility, recovery and load results.

## Storage

Use external PostgreSQL and separately protected backup and encryption keys. Retain revocations, unresolved usage and deduplication state across rollback.

## Security

Never embed installation or publishing credentials. Build locally without registry writes. Require explicit release credentials for publication.

## Logging

Report version, platform, checksums, commands and acceptance limits without private configuration.

## Build and Test

Check both architecture archives and Docker images, verify contents, run native smoke tests and rehearse restore before release.

## Dependencies and Integrations

Build the command with server, bindings and console from one revision.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
