# Documentation Catalog

`docs/` is the source of truth for repository contracts.

## Repository contracts

- [Technology defaults](repository-defaults.md)
- [Development and CI](repository-workflow-contract.md)
- [Configuration and secrets](repository-environment-contract.md)
- [Licensing](repository-license-contract.md)
- [Dependency security](repository-dependency-security-contract.md)

## Templates

- [Project index](project-template.md)
- [Domain contract](domain-template.md)

## Project catalog

### [OpenProxy](project-openproxy.md)

- [Gateway](servers-openproxy-contract.md)
- [Operator command](cmds-openproxy-contract.md)
- [Web console](apps-openproxy-contract.md)
- [API](protos-openproxy-contract.md)
- [Distribution](packages-openproxy-contract.md)

## Instruction update policy

Keep feature behavior in its owning contract. Update `AGENTS.md` only when development procedures, directory ownership or development rules change. Keep validation evidence and issue or pull request traceability in GitHub records and CI logs, rather than instruction files or documentation. See [root instructions](../AGENTS.md).
