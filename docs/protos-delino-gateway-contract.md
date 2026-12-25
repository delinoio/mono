# Delino Gateway API

## Scope

The API lives in `oss/gateway/proto/v1/`. `management.proto` defines management commands, grants and errors. `hybrid.proto` defines configuration exchange and event delivery.

## Runtime and Language

Use proto3 and Connect RPC. Commit Go messages (`*.pb.go`), Connect handlers and clients (`gatewayv1connect/*.connect.go`) and TypeScript bindings (`*_pb.ts`) next to the schemas.

The Go package is `github.com/delinoio/mono/oss/gateway/proto/v1`. Buf uses the logical schema path `delino/gateway/v1/` so existing protobuf imports and service names stay valid.

The private workspace package `@delino/gateway-protos` exports `v1/management_pb` and `v1/hybrid_pb`. Browser bundlers and TypeScript use the generated source. Node.js loads the compiled modules from `dist/v1/`. The embedded console continues to use JSON directly.

## Users and Operators

Console, command line, third-party management clients and the Hybrid contract peer.

## Interfaces and Contracts

Use `delino.gateway.v1` for authenticated operations and error details. Preserve existing field numbers. Keep native inference protocols outside management RPCs. Require actor, permission and audit checks at the server boundary for all clients.

The management service exposes `Execute` at `/delino.gateway.v1.ManagementService/Execute`. The `ManagementAction` enum owns the command names and minimum grants. Set exactly one selector, either the typed `operation` or its `action_spec.name` in `action`. Supply the workspace and one JSON object encoded in `input_json`. Action handlers decode the object into concrete types. Keep the [operation reference](../oss/gateway/OPERATIONS.md), server permission table, CLI examples and console inputs synchronized. Return `Failure` details on application errors. The Hybrid service uses independent messages and installation credentials.

The `catalog.search` JSON result keeps `ID`, `Name`, `Listings` and `References` for every provider. Entries with a setup guide in `References.Setup` also return `BaseURL`, `RequiresKey` and `Operations` together as editable `provider.set` defaults. They also name `Kind` (`metered` or `subscription`), and when known `ModelsDevID`, `KeyURL` and the `Service` that joins presets for one key. `Auth`, `SessionHeader` and `ForwardUserAgent` are additional `provider.set` defaults that are present only when a vendor requires them. Omit all these fields for manual entries.

`model.review` returns rows with `Provider`, `Model`, `Current`, `Proposed`, `Source`, `At`, `Proposal` and `Kept`. `model.resolve` takes `Provider`, `ID`, `Proposal` and a `Decision` of `accept` or `keep`, and returns the model. A decision on a replaced proposal fails with `conflict`.

### Cloud management

`cloud.proto` defines `delino.gateway.v1.CloudService`. The TypeScript package exports `v1/cloud_pb`. This service is available on [Gateway Cloud](servers-gateway-api-contract.md) only. Register, list, inspect, rotate and revoke installations as their Logto owner. Publish a complete installation configuration with the expected version. Credentials are returned only on registration and rotation. Installations use the existing `HybridService` for Fetch and Deliver.

## Storage

Do not use transport messages as a plaintext credential store.

## Security

The embedded console sends `X-Delino-Gateway-Console: login` on a same-origin local login to receive an HttpOnly cookie in place of the bearer token. It sends the returned session ID in that header on later calls. Other clients continue to use bearer authentication.

Authenticate installations separately. Restrict outbound exchanges to operational status and usage aggregates.

## Logging

Use request IDs, common codes and retryability without raw payloads.

## Build and Test

Run `pnpm install`, `scripts/protos.sh generate` and `scripts/protos.sh check` from the repository root. The [shared generation script](protos-ownsand-api-contract.md#build-and-test) uses the Gateway package's Buf template and pinned `protoc-gen-es`. Run `scripts/protos.sh breaking origin/main` to check compatibility. Keep the existing Hybrid message names for client compatibility.

Run `go test ./oss/gateway/proto/...` to check that each nonzero action has a matching command name and a defined grant. Run `pnpm exec turbo run build typecheck --filter=@delino/gateway-protos` before importing the bindings in Node.js.

## Dependencies and Integrations

The gateway implements the service. Command and console consume it.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
