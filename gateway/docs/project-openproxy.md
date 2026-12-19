# OpenProxy

## Goal

Give teams one self-hosted endpoint to change model routes and credentials, limit shared spending and explain decisions without collecting conversations.

## Project ID

`openproxy`

## Domain Ownership Map

- `servers/openproxy/` owns the gateway. The `catalog/snapshot/` command refreshes the provider inventory. The `acceptance/` directory owns the two-replica SDK and CLI rehearsal.
- `cmds/openproxy/` owns the operator command.
- `apps/openproxy/` owns the web console.
- `protos/openproxy/v1/` owns the API.
- `packaging/openproxy/` owns the distribution.

The [quickstart](../README.md) and [operator guide](../OPERATIONS.md) document the public interface.

The root Go module ties the packages into one deliverable. The hosted service and live billing belong to delinoio/mono.

## Domain Contract Documents

- [Gateway](servers-openproxy-contract.md)
- [Operator command](cmds-openproxy-contract.md)
- [Web console](apps-openproxy-contract.md)
- [API](protos-openproxy-contract.md)
- [Distribution](packages-openproxy-contract.md)

## Cross-Domain Invariants

Manage all client surfaces through the same versioned Connect service. Separate authority to manage a scope from consumption within a workspace. Preserve request identity and logical key identity across retries and rotations. Keep content and credentials local. Never execute model tools. Only explicit authorization permits sharing upstream capacity.

The console ships inside the binary to support self-hosting. Providers retain original media and the gateway mediates access without R2 replication. No stored objects require migration. Expired or deleted originals cannot be recovered through the proxy.

## Change Policy

Update the owning contract and affected consumers together. Record path changes here. Change instructions only for development procedures, ownership and development rules.

## References

[Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md) · [Environment](repository-environment-contract.md) · [Licensing](repository-license-contract.md) · [Dependencies](repository-dependency-security-contract.md)
