# Project: delino-auth

## Goal

Give the hosted web apps the same browser auth context, the same sign-in behavior when someone opens a link, the same reading of a pending sign-in session, the same check for a denied session store, the same handling of a failed access token refresh, the same rules for sending the access token to their API, and the same validation of the configured origins.

## Project ID

`delino-auth`

## Domain Ownership Map

`packages/delino-auth/` owns the private React package and its tests.

## Domain Contract Documents

- [Browser sign-in](packages-delino-auth-foundation.md)

## Cross-Domain Invariants

[Accounts](project-accounts.md), [OwnSand](project-ownsand.md), [SandRun](project-sandrun.md), [SandCrew](project-sandcrew.md) and [Gateway Cloud](project-delino-gateway-cloud.md) use the package with their existing Logto providers. The package ships TypeScript source for the React apps. Each app owns its routes, Logto registration, error messages and callback destinations.

## Change Policy

Update the package contract and affected app contracts together when sign-in, callback, token refresh or token sending behavior changes.

## References

- [Authentication](repository-auth-contract.md)
- [Repository defaults](repository-defaults.md)
