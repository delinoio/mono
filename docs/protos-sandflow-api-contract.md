# SandFlow API contract

## Scope

`protos/delino/sandflow/v1/` owns the Connect RPC schema and generated Go and TypeScript bindings.

## Runtime and Language

The Go service and TypeScript application use protobuf v3 and the shared buf generation toolchain. The Rust worker generates prost messages at build time from the same schema to read definitions and write run summaries.

## Users and Operators

Signed-in users manage their own SandFlow data. The hosted service authenticates every request.

## Interfaces and Contracts

The package is `delino.sandflow.v1`. The application imports `@delino/sandflow-protos`. Retain existing field numbers and add new fields compatibly. The [service contract](servers-sandflow-api-foundation.md) defines each operation's authorization and state transitions.

## Storage

Send one `Delino-Organization-Id` header with the selected organization UUID v7 on every request. Workflow saves and runner profile queries must specify the same organization in the message. Discover available organizations through Accounts. `ListRunnerProfiles` returns Linux profiles for the selected organization. The deprecated `organizations` field stays empty. Use a unique lowercase UUID v7 as the `StartRun` request ID and reuse it only for retries of that delivery.

The client cannot select a storage namespace. The service scopes persisted identifiers to the authenticated subject.

## Security

Use Logto access tokens for the SandFlow resource. A resource ID never grants access. Never send machine credentials to clients.

## Logging

Log procedure, request ID and status. Omit private content and credentials.

## Build and Test

Run `scripts/protos.sh generate`, `scripts/protos.sh check` and the package type check.

## Dependencies and Integrations

The service and application share the generated contracts. The server owns calls to downstream services.

## Change Triggers

Update the schema, service contract, clients and generated bindings in the same change.

## References

- [SandFlow](project-sandflow.md)
- [Repository defaults](repository-defaults.md)
