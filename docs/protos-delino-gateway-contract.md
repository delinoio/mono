# Delino Gateway API

## Scope

The API lives in `protos/delino/gateway/v1/`. `management.proto` defines management commands, grants and errors. `hybrid.proto` defines configuration exchange and event delivery.

## Runtime and Language

Use proto3 and Connect RPC. Commit Go messages (`*.pb.go`), Connect handlers and clients (`gatewayv1connect/*.connect.go`) and TypeScript bindings (`*_pb.ts`) next to the schemas.

The Go package is `github.com/delinoio/mono/protos/delino/gateway/v1`.

The private workspace package `@delino/gateway-protos` exports `v1/management_pb` and `v1/hybrid_pb`. Browser bundlers and TypeScript use the generated source. Node.js loads the compiled modules from `dist/v1/`. The embedded console continues to use JSON directly.

## Users and Operators

Console, command line, third-party management clients and the Hybrid contract peer.

## Interfaces and Contracts

Use `delino.gateway.v1` for authenticated operations and error details. Preserve existing field numbers. Keep native inference protocols outside management RPCs. Require actor, permission and audit checks at the server boundary for all clients.

The management service exposes `Execute` at `/delino.gateway.v1.ManagementService/Execute`. The `ManagementAction` enum owns the command names and minimum grants. Set exactly one selector, either the typed `operation` or its `action_spec.name` in `action`. Supply the workspace and one JSON object encoded in `input_json`. Action handlers decode the object into concrete types. Keep the [operation reference](../oss-servers/gateway/OPERATIONS.md), server permission table, CLI examples and console inputs synchronized. Return `Failure` details on application errors. The Hybrid service uses independent messages and installation credentials.

`request.get`, `request.list` and `usage.list` return `ReconciliationEligible` on each request or usage record. It is true only when that request is unsettled and retains an uncertain hold in the workspace. It describes the request, not the caller's grant. `usage.reconcile` rechecks both the grant and the request's eligibility when called.

### Action descriptions

`action.describe` needs only an authenticated identity. The input `{}` returns an array of all actions, ordered by name. `{"Action":"alias.set"}` returns one object. Each action has these fields:

- `Name`, `Grant` and `Description`. `Grant` is the minimum grant in lower case, such as `manage_keys`.
- `InputSchema`, a JSON Schema (draft 2020-12), and `Example`, one input that the schema accepts. The `YAML` field of `config.preview` and `config.apply` has the schema of the document in `contentSchema`.
- `ReadOnly` for an action that changes nothing except the audit log. `Destructive` for an action that removes access, settings or data, that stops work, or that replaces the complete configuration.
- `SecretFields`, the inputs that carry a secret, and `SecretResults`, the result fields that disclose a secret once.
- `Available`, whether this deployment supports the action. It does not describe the rights of the caller. For example, `service.create` is available and always refuses a service account.

Derive each schema from the type that the handler decodes. An optional list, map or pointer also accepts `null`, which means that it has no value. For a policy list, `null` sets no restriction and an empty list denies everything. A required field does not accept `null`. The settings that `config.get` returns are valid for the document schema. Add an action with one entry in `actionDocs`. Tests fail for a missing entry, a field that the handler does not decode or an example that is not valid.

`team.create` takes `Name` and `Organization`. `workspace.create` takes `Name` and `Team`. The server generates the ID for each created scope; callers do not supply a child ID.

### Input problems

An error for an input that the caller can correct also sets `message`, `field` and `hint` in `Failure`. The three fields are empty when the server cannot explain the failure or must not. The error code and the Connect code do not depend on them.

- `field` is a JSON Pointer (RFC 6901) into the input, such as `/Routes/0/Provider`. It continues into a YAML document, such as `/YAML/Aliases/coding/Routes/0/Provider`. An empty value means the complete input.
- `message` and `hint` are fixed English text. Never include an input value, because it can be a misplaced secret.
- Check the grants first. Explain a denial only with facts about the input or the deployment. Never state whether an object exists to a caller who may not see it. Give the same answer for an absent object and for an object of another owner.

The `catalog.search` JSON result keeps `ID`, `Name`, `Listings` and `References` for every provider. Entries with a setup guide in `References.Setup` also return `BaseURL`, `RequiresKey` and `Operations` together as editable `provider.set` defaults. They also name `Kind` (`metered` or `subscription`), and when known `ModelsDevID`, `KeyURL` and the `Service` that joins presets for one key. `Auth`, `SessionHeader` and `ForwardUserAgent` are additional `provider.set` defaults that are present only when a vendor requires them. Omit all these fields for manual entries.

`model.review` returns rows with `Provider`, `Model`, `Current`, `Proposed`, `Source`, `At`, `Proposal` and `Kept`. `model.resolve` takes `Provider`, `ID`, `Proposal` and a `Decision` of `accept` or `keep`, and returns the model. A decision on a replaced proposal fails with `conflict`.

### Account pools

`account.connect` takes `Service`, `Name`, `Pool`, `OwnAccount: true`, one of `Secret` and `Ref`, and an optional `Tier`. It returns the credential without its secret in `Account`, the `Providers` with `Name` and `Created`, the `Pool`, and `Replaced` when the call gave an existing account a new key.

`pool.set` takes `Name`, `Strategy`, `Members` (`Key`, `Tier`) and `Models`, and returns the pool with its `Owner`. `pool.delete` takes `Name`. `pool.list` adds `Accounts`, `Available`, `Total` and `RetryAt` to each pool. An entry of `Accounts` has `Key`, `Tier`, `Providers`, `Available` and, when known, `Reason`, `RetryAt` and `LastUsed`.

`account.usage` returns `Accounts` and `Pools`. An account has `Key`, `Owner`, `Providers`, `Pools`, `Status` (`active`, `waiting_for_reset`, `reconnect_needed`, `exhausted` or `unknown`), `Until`, `LastUsed`, `IdleDays` and `Details`. `Details` is null for the account of another person. Otherwise it has `Plan`, `Windows`, `FeeUSD`, `RenewsAt`, `ExpiresAt`, `Since`, `ListValueUSD`, `UnpricedRequests`, `Ratio` and `ModelListAt`, the last time that a provider listed its models for the present key. An entry of `Windows` has `Kind`, `PercentUsed`, `ResetsAt`, `Source` (`official` or `estimated`), `ObservedAt` and, if the vendor refuses all requests, `Blocks`. A pool has `Name`, `Owner`, `Strategy`, `Available`, `Total`, `NextReset` and `DepletedAt`. For a pool owned by another person, `NextReset` and `DepletedAt` are null. Unknown values are null.

`credential.set` and `account.connect` accept `Plan` and `ExpiresAt` for an owned account. `catalog.search` returns the documented `Plans` of a subscription and links the usage API in `References.Usage`.

`credential.list` returns `Block` with `Reason` and `Until` for a blocked key and null otherwise. The remaining counters are `Quota.Requests` and `Quota.Tokens`. It reports `Owner`, `AttestedAt` and `Endpoints` of an owned account. Its `AccountStatus` is always equal to the `Status` in `account.usage`. Each entry of `Versions` in `key.list` reports in `Holder` the person who received its token. A denied route reports its `Pool`. `simulate` and `estimate` explain the order of the accounts in `Choices`. Only the pool owner and that person's service accounts can see `ResetsAt`, `Spent` and the reasons `reset_soonest` and `allowance_used` on those accounts.

### Cloud management

`cloud.proto` defines `delino.gateway.v1.CloudService`. The TypeScript package exports `v1/cloud_pb`. This service is available on [Gateway Cloud](servers-gateway-api-contract.md) only. Register, list, inspect, rotate and revoke installations as their Logto owner. Publish a complete installation configuration with the expected version. Credentials are returned only on registration and rotation. Installations use the existing `HybridService` for Fetch and Deliver.

## Storage

Do not use transport messages as a plaintext credential store.

## Security

The embedded console sends `X-Delino-Gateway-Console: login` on a same-origin local login to receive an HttpOnly cookie in place of the bearer token. It sends the returned session ID in that header on later calls. Other clients continue to use bearer authentication. A password sign-in, invitation acceptance or password recovery request refused by the attempt limit returns Connect `resource_exhausted` (HTTP 429) with `Failure.code` set to `rate_limited`, `Failure.retryable` set to true and a `Retry-After` header in seconds.

Authenticate installations separately. Restrict outbound exchanges to operational status and usage aggregates.

## Logging

Use request IDs, common codes and retryability without raw payloads. Do not log `field`, because it can contain names from a workspace.

## Build and Test

Run `pnpm install`, `scripts/protos.sh generate` and `scripts/protos.sh check` from the repository root. The [shared generation script](protos-ownsand-api-contract.md#build-and-test) uses the Gateway package's Buf template and pinned `protoc-gen-es`. Run `scripts/protos.sh breaking origin/main` to check compatibility. Keep the existing Hybrid message names for client compatibility.

Run `go test ./protos/delino/gateway/...` to check that each nonzero action has a matching command name and a defined grant. Run `pnpm exec turbo run build typecheck --filter=@delino/gateway-protos` before importing the bindings in Node.js.

## Dependencies and Integrations

The gateway implements the service. Command and console consume it.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
