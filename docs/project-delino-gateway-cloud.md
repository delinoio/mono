# Delino Gateway Cloud

## Goal

Let people run model requests through a Delino-hosted endpoint with their own provider credentials, routing policies and workspace budgets.

## Project ID

`delino-gateway-cloud`

## Domain Ownership Map

- `packages/console-gateway-cloud/` owns the Apache-2.0 web console at `https://console.delino.io/{slug}/gateway`. It embeds the pages of the [self-hosted console](apps-delino-gateway-contract.md#hosted-use).
- `servers/gateway-api/` owns the FSL-1.1-ALv2 service at `gateway.api.delino.io`.
- The [Gateway project](project-delino-gateway.md) owns the shared Apache-2.0 engine, operator command and v1 Connect API.
- [Cloud commands](cmds-delino-gateway-contract.md) use the shared Logto device flow for both hosted workspaces and customer installations.

## Domain Contract Documents

- [Hosted Gateway API](servers-gateway-api-contract.md)
- [Web console](apps-delino-gateway-cloud-foundation.md)

## Cross-Domain Invariants

The hosted `gateway-api` runs on [Fly Machines](repository-workflow-contract.md#fly-machines) in Ashburn. This exception to the shared VPS default isolates its deployment from the OwnSand relay.

Only a verified Logto user can provision hosted workspaces and delegate access to them. That user can issue a service token so that a program, such as an AI agent, manages one of the user's teams or workspaces without a new sign-in. The token has only the permissions that the user selected and only while the user has them. It works only on `ManagementService/Execute`. It cannot manage services, roles, teams or sessions, register Hybrid installations or run inference. The server retains only its digest and supports an optional expiry of at most 365 days and revocation.

A manager can issue a virtual key for programs. It grants inference in one workspace, subject to current owner permissions, key restrictions, expiry and revocation. The server retains only the digest of the bearer credential. The key grants no management access. The self-hosted command runs independently of this service.

This preview uses customer-paid provider accounts. The service tracks provider costs in micro-USD for workspace budgets. In shared directory mode each successful hosted inference request costs 0.1 credit. Model provider costs stay separate. Legacy installations without a shared directory have no Delino fees. Account settings and billing belong to [Delino Accounts](project-accounts.md).

Customers can also keep inference on a self-hosted installation. Its owner registers it with Cloud after Logto authentication. An installation-specific token authorizes only policy fetch and signed event submission for that ID. An independent signing key authenticates status and aggregate usage. Neither credential grants management or inference access. Keep provider secrets and inference data local.

The console offers every language of the [localization contract](repository-localization-contract.md). It shares its pages and their message catalogs with the self-hosted console.

## Change Policy

Update the API contract with changes to authorization, persistence and provider handling. Update the console with each change to the permitted management actions. Keep hosted dependencies out of the standalone command.

## References

[Defaults](repository-defaults.md) · [Authentication](repository-auth-contract.md) · [Billing](repository-billing-contract.md) · [Environment](repository-environment-contract.md)
