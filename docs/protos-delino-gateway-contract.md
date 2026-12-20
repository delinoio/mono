# Delino Gateway API

## Scope

The API lives in `protos/delino/gateway/v1/`.

## Runtime and Language

Protobuf with committed Go and Connect bindings.

## Users and Operators

Console, command line, third-party management clients and the Hybrid contract peer.

## Interfaces and Contracts

Use `delino.gateway.v1` for authenticated operations and error details. Preserve existing field numbers. Keep native inference protocols outside management RPCs. Require actor, permission and audit checks at the server boundary for all clients.

The management service exposes `Execute` at `/delino.gateway.v1.ManagementService/Execute`. The `ManagementAction` enum owns the command names and minimum grants. Set exactly one selector, either the typed `operation` or its `action_spec.name` in `action`. Supply the workspace and one JSON object encoded in `input_json`. Action handlers decode the object into concrete types. Keep the [operation reference](../gateway/OPERATIONS.md), server permission table, CLI examples and console inputs synchronized. Return `Failure` details on application errors. The Hybrid service uses independent messages and installation credentials.

## Storage

Do not use transport messages as a plaintext credential store.

## Security

Authenticate installations separately. Restrict outbound exchanges to operational status and usage aggregates.

## Logging

Use request IDs, common codes and retryability without raw payloads.

## Build and Test

Run `scripts/protos.sh generate` and `scripts/protos.sh check` from the repository root. Buf generates Go and Connect bindings. The embedded console uses JSON directly. Keep the existing Hybrid message names for client compatibility.

## Dependencies and Integrations

The gateway implements the service. Command and console consume it.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
