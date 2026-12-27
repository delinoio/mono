# Project: console

## Goal

Let users switch between independent Delino products without selecting the organization again. A team registers a device once and uses it for jobs and agent sessions without exchanging an organization API key between consoles.

## Project ID

`console`

## Domain Ownership Map

- `apps/console/` (`@apps/console`): the authenticated shell and product entry points at `https://console.delino.io`.
- `packages/console-*`: private product modules. They have no independent site, deployment or Logto application. Product teams maintain their pages and tests.
- [Accounts](project-accounts.md) owns the organization directory, membership, product roles, activation history and billing. Logto owns identity. Neither the shell nor Accounts proxies product traffic.
- [OwnSand](project-ownsand.md), [SandRun](project-sandrun.md), [SandCrew](project-sandcrew.md), [SandFlow](project-sandflow.md) and [Gateway Cloud](project-delino-gateway-cloud.md) retain their own services, storage, resource authorization, pricing, commands and client APIs. Self-hosted Gateway does not participate.

## Domain Contract Documents

- [Console foundation](apps-console-foundation.md)
- [Accounts API](protos-accounts-api-contract.md#shared-organizations)

## Cross-Domain Invariants

One Logto subject has one personal organization and can join multiple team organizations. A stable UUID v7 identifies an organization in every product. Slugs are for navigation, never authorization. No product can grant membership in another product by delegating a task to it.

Product access, product use and resource ownership are independent. For example, a SandCrew user can start an agent without permission to browse OwnSand. Even an infrastructure administrator cannot use a managed sandbox to read someone else's private session. Personal credentials and transcripts remain private. A workflow's execution organization does not make its private definition or memory public. Gateway Cloud retains its team and workspace boundaries within the Delino organization.

## Change Policy

Register a product in Accounts and in the console catalog. Specify its activation operation, delegated operations, resource policy, deletion behavior, API audience, route and tests. Do not change existing product modules to register a peer.

Until a product switches to the common directory its existing contract remains authoritative. Switch all entry points for that product together. Do not infer membership from equal names or combine roles from old organizations. For the internal reset, stop new work, drain active work, revoke old access and back up the affected stores before starting with empty product data. Keep Logto identities and retained billing records. Do not run a destructive reset at service startup or on rollback.

## References

- [Authentication](repository-auth-contract.md)
- [Billing](repository-billing-contract.md)
- [Repository defaults](repository-defaults.md)
