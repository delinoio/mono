# OpenProxy API

## Scope

The api lives in `protos/openproxy/v1/`.

## Runtime and Language

Protobuf with committed Go and Connect bindings.

## Users and Operators

Console, command line, third-party management clients and the Hybrid contract peer.

## Interfaces and Contracts

Use openproxy.v1 for authenticated operations and error details. Preserve existing field numbers. Keep native inference protocols outside management RPCs. Require actor, permission and audit checks at the server boundary for all clients.

## Storage

Do not use transport messages as a plaintext credential store.

## Security

Authenticate installations separately. Restrict outbound exchanges to operational status and usage aggregates.

## Logging

Use request IDs, common codes and retryability without raw payloads.

## Build and Test

Regenerate with protoc and the Go and Connect plugins. Compare generated bindings in CI and run go test ./... from the root.

## Dependencies and Integrations

The gateway implements the service. Command and console consume it.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-openproxy.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
