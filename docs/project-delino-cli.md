# Project: delino-cli

## Goal

`delino` is the one command-line interface of the hosted Delino services. A person installs one program, signs in once and then uses each service as a command group, including `delino ownsand`, `delino sandcrew`, `delino sandflow` and `delino sandrun`.

## Project ID

`delino-cli`

## Domain Ownership Map

- `cmds/delino/`: Go command `delino`. It owns the shared sign-in and one internal package for each service.

A service project owns the behavior of its command group. This project owns the program: the command layout, the sign-in, the shared flags, the configuration directory and the distribution.

## Domain Contract Documents

- [cmds-delino-cli-foundation.md](cmds-delino-cli-foundation.md): command layout, sign-in, credential storage, distribution and commands for [SandCrew](project-sandcrew.md) and [SandFlow](project-sandflow.md).
- [Shared Code Mode operations](cmds-delino-mcp-foundation.md) for OwnSand, SandCrew and SandFlow in `delino mcp`.
- [cmds-ownsand-cli-foundation.md](cmds-ownsand-cli-foundation.md): `delino ownsand`, owned by [`ownsand`](project-ownsand.md).
- [cmds-sandrun-cli-foundation.md](cmds-sandrun-cli-foundation.md): `delino sandrun` and its MCP operations, owned by [`sandrun`](project-sandrun.md).
- [Gateway operations](cmds-delino-gateway-contract.md#mcp-server) in the [shared MCP server](cmds-delino-cli-foundation.md#shared-mcp-server).

## Cross-Domain Invariants

- Component ID: `delino-cli`, path `cmds/delino/`, binary name `delino`.
- A hosted service adds its commands to `delino`. It does not ship another command-line interface for its users. These programs are not part of `delino`, because they are not clients of a hosted service: the device agent and the guest helpers, the [self-hosted Gateway command](cmds-delino-gateway-contract.md) and the [BYOA command](cmds-byoa-foundation.md).
- The first argument of `delino` is a shared command or a service ID. A service ID is the [project ID](README.md#project-catalog) of the service or its short product name.
- One Logto native application serves the whole program. The [sign-in contract](cmds-delino-cli-foundation.md#sign-in) lists the scope of each service.
- Organizations belong to their service. The program does not map an organization of one service to another service.

## Change Policy

Update the [command contract](cmds-delino-cli-foundation.md) with each change of the shared parts. Update the command contract of a service with each change of its command group. Follow the [repository defaults](repository-defaults.md).

## References

- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Development and CI](repository-workflow-contract.md)
- [Licensing](repository-license-contract.md)
