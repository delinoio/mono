# Delino Gateway

## Goal

Give teams one self-hosted endpoint to change model routes and credentials, limit shared spending and explain decisions without collecting conversations.

## Project ID

`delino-gateway`

## Domain Ownership Map

- `oss-servers/gateway/` owns the gateway. The `dev/` workspace package runs local development and checks the embedded build. The `catalog/snapshot/` command refreshes the provider inventory. The `acceptance/` directory owns the two-replica SDK and CLI rehearsal.
- `cmds/delino-gateway/` owns the operator command. Its entry point supplies the release version to the reusable command package in `cmds/delino-gateway/operator/`. `cmds/delino-gateway/internal/connect/` owns its flow for upstream accounts, `cmds/delino-gateway/internal/login/` owns the saved logins and `cmds/delino-gateway/internal/mcpserver/` owns the Gateway operations in the [shared MCP server](cmds-delino-cli-foundation.md#shared-mcp-server).
- `oss-servers/gateway/skills/` owns the agent skill that the command contains. The [operator command contract](cmds-delino-gateway-contract.md#mcp-server) covers it.
- `apps/gateway/` owns the private Rsbuild package `@apps/gateway` and the Go HTTP handler. The React components and TypeScript management client live in `src/`. Rsbuild generates `dist/` for the embedded build.
- `protos/delino/gateway/` owns the API schemas and the Go and TypeScript bindings in `v1/`.
- `oss-servers/gateway/packaging/` owns the distribution.

The [quickstart](../oss-servers/gateway/README.md) and [operator guide](../oss-servers/gateway/OPERATIONS.md) document the public interface.

The command uses the shared device authorization client in `internal/logto/`. The root Go module `github.com/delinoio/mono` ties the packages into one deliverable. The self-hosted installation owns its database, identities, provider costs and budgets. It can run without a Delino account or a hosted service. Its optional Hybrid connection uses the versioned API. Any Delino-hosted service and customer billing remain separate from this executable.

All five components use Apache-2.0. Keep the core outside the FSL-licensed `servers/` tree. Hosted code can depend on the gateway. The gateway must build without any hosted code.

## Domain Contract Documents

- [Gateway](servers-delino-gateway-contract.md)
- [Operator command](cmds-delino-gateway-contract.md)
- [Web console](apps-delino-gateway-contract.md)
- [API](protos-delino-gateway-contract.md)
- [Distribution](packages-delino-gateway-contract.md)

## Cross-Domain Invariants

Use unprefixed server settings such as `DATABASE_URL` and `MASTER_KEY`. Keep the `DELINO_GATEWAY_` prefix for CLI and test variables.

Use `delino-gateway` for the executable and distribution, `delino.gateway.v1` for Connect services and `X-Delino-Gateway-` for gateway-specific HTTP headers. Update the console, CLI, Hybrid peer and webhook consumers together.

Manage all client surfaces through the same versioned Connect service. Separate authority to manage a scope from consumption within a workspace. Preserve request identity and logical key identity across retries and rotations. Keep content and credentials local. Never execute model tools. Only explicit authorization permits sharing upstream capacity.

The console ships inside the release binary to support self-hosting. Providers retain original media and the gateway mediates access without R2 replication. No stored objects require migration. Expired or deleted originals cannot be recovered through the proxy.

## Change Policy

Update the owning contract and affected consumers together. Record path changes here. Change instructions only for development procedures, ownership and development rules.

## References

[Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md) · [Environment](repository-environment-contract.md) · [Licensing](repository-license-contract.md) · [Dependencies](repository-dependency-security-contract.md)
