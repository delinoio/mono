# ownsand-api

OwnSand control plane served at <https://ownsand.api.delino.io>.

First, set the [required Accounts and machine settings](../../docs/repository-environment-contract.md#required-hosted-product-settings) in the service's Infisical folder for development.

```sh
pnpm --filter @servers/ownsand-api dev
OWNSAND_TEST_DATABASE_URL=... pnpm exec turbo run test --filter=@servers/ownsand-api
```

Configuration: [`.env.example`](.env.example). Contract:
[`docs/servers-ownsand-api-foundation.md`](../../docs/servers-ownsand-api-foundation.md).

Licensed under [FSL-1.1-ALv2](../LICENSE).
