# servers working instructions

- Follow the root instruction-update policy and the nearest parent instructions.
- This file covers `servers/` and its descendants unless a more specific instruction file applies.
- Read the owning contracts below before changing behavior, including affected cross-domain consumers.

## Development and validation

- Follow root `AGENTS.md` and the owning project/domain contracts.

- Write Go code and comments in English; use `log/slog` structured logging and never log secrets or sensitive payloads.

## Owning contracts

- [Repository defaults](../docs/repository-defaults.md)
- [Repository workflow](../docs/repository-workflow-contract.md)
- Register each new project and its domain contracts in [the documentation catalog](../docs/README.md) before implementation.

- For `servers/delino-gateway/`, read the [Delino Gateway index](../docs/project-delino-gateway.md) and [Gateway contract](../docs/servers-delino-gateway-contract.md).
