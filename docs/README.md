# Documentation Catalog

`docs/` is the source of truth for repository contracts.

## Repository contracts

- [Technology defaults](repository-defaults.md)
- [Development and CI](repository-workflow-contract.md)
- [Agent skills](repository-skills-contract.md)
- [Configuration and secrets](repository-environment-contract.md)
- [Licensing](repository-license-contract.md)
- [Dependency security](repository-dependency-security-contract.md)
- [Issue tracking](repository-issue-tracker-contract.md)
- [Authentication](repository-auth-contract.md)
- [Billing currency, precision and shared billing accounts](repository-billing-contract.md)
- [End-to-end testing](repository-e2e-contract.md)
- [Local Console and mobile Bug Bash](repository-qa-contract.md)
- [Localization](repository-localization-contract.md)

## Templates

- [Project index](project-template.md)
- [Domain contract](domain-template.md)

## Project catalog

### console

- [Project index](project-console.md)
- [Shared console](apps-console-foundation.md)

### delino-cli

- [Project index](project-delino-cli.md)
- [Command and sign-in foundation](cmds-delino-cli-foundation.md)
- [Shared Code Mode operations](cmds-delino-mcp-foundation.md)

### delino-gateway

- [Project index](project-delino-gateway.md)
- [Self-hosted gateway](servers-delino-gateway-contract.md)
- [Operator command](cmds-delino-gateway-contract.md)
- [Embedded console](apps-delino-gateway-contract.md)
- [Connect RPC API](protos-delino-gateway-contract.md)
- [Distribution](packages-delino-gateway-contract.md)

### delino-gateway-cloud

- [Project index](project-delino-gateway-cloud.md)
- [Hosted Gateway API](servers-gateway-api-contract.md)
- [Web console foundation](apps-delino-gateway-cloud-foundation.md)

### delino-site

- [Project index](project-delino-site.md)
- [Marketing site foundation](apps-delino-site-foundation.md)

### delino-docs

- [Project index](project-delino-docs.md)
- [Documentation site foundation](apps-delino-docs-foundation.md)

### accounts

- [Project index](project-accounts.md)
- [Web app foundation](apps-accounts-foundation.md)
- [API server foundation](servers-accounts-api-foundation.md)
- [Connect RPC API contract](protos-accounts-api-contract.md)

### delino-auth

- [Project index](project-delino-auth.md)
- [Browser sign-in](packages-delino-auth-foundation.md)

### delino-ui

- [Project index](project-delino-ui.md)
- [Shared UI component package foundation](packages-delino-ui-foundation.md)

### delino-i18n

- [Project index](project-delino-i18n.md)
- [Localization package foundation](packages-delino-i18n-foundation.md)

### delidev

- [Project index](project-delidev.md)
- [Desktop and mobile app foundation](apps-delidev-foundation.md)

### ownsand

- [Project index](project-ownsand.md)
- [Control plane foundation](servers-ownsand-api-foundation.md)
- [Billing contract](servers-ownsand-billing-contract.md)
- [R2 clean-up](servers-ownsand-r2-cleanup.md)
- [Device agent and guest helper foundation](cmds-ownsand-agent-foundation.md)
- [Local device management](cmds-ownsand-local-management.md)
- [Independent service installers](cmds-ownsand-packaging.md)
- [Signed Linux images](cmds-ownsand-linux-image.md)
- [Hyper-V disk snapshots](cmds-ownsand-hyperv-snapshots.md)
- [Command-line interface foundation](cmds-ownsand-cli-foundation.md)
- [Web console foundation](apps-ownsand-console-foundation.md)
- [Connect RPC API contract](protos-ownsand-api-contract.md)
- [TypeScript and Go SDK foundation](packages-ownsand-sdk-foundation.md)

### sandrun

- [Project index](project-sandrun.md)
- [Control plane foundation](servers-sandrun-api-foundation.md)
- [Connect RPC API contract](protos-sandrun-api-contract.md)
- [Web console foundation](apps-sandrun-console-foundation.md)
- [Command-line interface foundation](cmds-sandrun-cli-foundation.md)
- [TypeScript and Go SDK foundation](packages-sandrun-sdk-foundation.md)

### sandcrew

- [Project index](project-sandcrew.md)
- [Control plane foundation](servers-sandcrew-api-foundation.md)
- [Web console foundation](apps-sandcrew-console-foundation.md)
- [Guest bridge foundation](cmds-sandcrew-bridge-foundation.md)
- [Connect RPC API and bridge event contract](protos-sandcrew-api-contract.md)

### sandflow

- [Project index](project-sandflow.md)
- [protos-sandflow-api-contract](protos-sandflow-api-contract.md)
- [servers-sandflow-api-foundation](servers-sandflow-api-foundation.md)
- [servers-sandflow-engine](servers-sandflow-engine.md)
- [servers-sandflow-executor](servers-sandflow-executor.md)
- [apps-sandflow-console](apps-sandflow-console.md)
- [packages-sandflow-sdk](packages-sandflow-sdk.md)

### lino

- [Project index](project-lino.md)
- [protos-lino-api-contract](protos-lino-api-contract.md)
- [servers-lino-api-foundation](servers-lino-api-foundation.md)
- [servers-lino-assistant](servers-lino-assistant.md)
- [servers-lino-memory](servers-lino-memory.md)
- [apps-lino-foundation](apps-lino-foundation.md)
- [apps-lino-desktop](apps-lino-desktop.md)
- [apps-lino-onboarding](apps-lino-onboarding.md)

### byoa

- [Project index](project-byoa.md)
- [Protocol contract](protos-byoa-contract.md)
- [Command and drivers](cmds-byoa-foundation.md)
- [Tauri plugin](crates-tauri-plugin-byoa-foundation.md)
- [React package](packages-byoa-react-foundation.md)

Before implementing a new project, add `project-<id>.md`, at least one `<domain>-<project-or-component>-<contract>.md`, and their links here. Use lowercase kebab-case IDs and domain prefixes `apps`, `cmds`, `servers`, `crates`, `protos`, or `packages`.

## Instruction update policy

Keep feature behavior and repeatable procedures in the owning contract. File pending work in [Linear PLAN](https://linear.app/delinoio/team/PLAN) under the [issue tracker contract](repository-issue-tracker-contract.md). Keep task lists and progress reports out of repository documentation. Update `AGENTS.md` only when development procedures, directory ownership or development rules change. Keep validation evidence and issue or pull request traceability in pull requests, Linear issues and CI logs, rather than instruction files or documentation. See [root instructions](../AGENTS.md).
