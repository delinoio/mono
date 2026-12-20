# Project: delino-auth

## Goal

Give the hosted web apps the same sign-in behavior when someone opens a link.

## Project ID

`delino-auth`

## Domain Ownership Map

`packages/delino-auth/` owns the private React package and its tests.

## Domain Contract Documents

- [Browser sign-in](packages-delino-auth-foundation.md)

## Cross-Domain Invariants

[Accounts](project-delino-accounts.md), [OwnSand](project-ownsand.md), [SandRun](project-sandrun.md) and [SandCrew](project-sandcrew.md) use the package with their existing Logto providers. The package ships TypeScript source for the React apps. Each app owns its routes, Logto registration, error messages and callback destinations.

## Change Policy

Update the package contract and affected app contracts together when sign-in behavior changes.

## References

- [Authentication](repository-auth-contract.md)
- [Repository defaults](repository-defaults.md)
