# SandFlow API contract

## Scope

`protos/delino/sandflow/v1/` owns the Connect RPC schema and generated Go and TypeScript bindings.

## Runtime and Language

The Go service and TypeScript application use protobuf v3 and the shared buf generation toolchain. The Rust worker generates prost messages at build time from the same schema to read definitions and write run summaries.

## Users and Operators

Signed-in users manage their own SandFlow data. The hosted service authenticates every request.

## Interfaces and Contracts

The package is `delino.sandflow.v1`. The application imports `@delino/sandflow-protos`. Retain existing field numbers and add new fields compatibly. The [service contract](servers-sandflow-api-foundation.md) defines each operation's authorization and state transitions.

`Workflow.last_skipped_at` and `Workflow.skipped_count` are output-only fields returned by ListWorkflows and SaveWorkflow. The timestamp is absent and the count is zero until a scheduled start is skipped because a run of the workflow is unfinished. Edits retain both values. SaveWorkflow ignores values supplied by the client for these fields.

## Storage

In shared-directory mode send one `Delino-Organization-Id` header with the selected organization UUID v7 on every request. Workflow saves and runner profile queries must specify the same organization in the message. The standalone mode rejects that header. A client cannot switch modes.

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
