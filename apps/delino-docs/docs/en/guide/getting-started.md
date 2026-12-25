# Getting started

Select the product for your task, and then prepare your account and your hardware.

## Select a product

| Task                                                  | Product                                                             |
| ----------------------------------------------------- | ------------------------------------------------------------------- |
| Send model requests through one endpoint              | [Delino Gateway](/guide/gateway)                                    |
| Create isolated sandboxes on your devices             | [OwnSand](/guide/ownsand)                                           |
| Run CI jobs, coding agents or dev sessions on devices | [OwnSand](/guide/ownsand) first, and then [SandRun](/guide/sandrun) |

## Check the requirements

| Product        | Delino account | Billing account | Other requirements                               |
| -------------- | -------------- | --------------- | ------------------------------------------------ |
| Delino Gateway | No             | No              | A Linux host and a PostgreSQL database           |
| OwnSand        | Yes            | Yes             | A device that supports hardware virtualization   |
| SandRun        | Yes            | Through OwnSand | An OwnSand organization with at least one device |

[Accounts and billing](/guide/accounts-billing) describes the billing account and the prices.

## Sign in

1. Open the [OwnSand console](https://ownsand.delino.io) or the [SandRun console](https://sandrun.delino.io).
2. Select **Sign in with Delino**. The same account works in both consoles.
3. Create an organization. If an admin invited you, open the invitation link instead.

## Download the command-line tools

Each tool has its own releases on GitHub:

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [OwnSand device agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

Download the file for your operating system and `SHA256SUMS` from the same release. On Linux, check the download before you use it:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## Get help

To report a problem, [open a GitHub issue](https://github.com/delinoio/mono/issues/new). Include the version, the expected result and the actual result. Do not include credentials or private data.
