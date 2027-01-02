[![Delino logo](assets/delino-logo-96.png)](assets/delino-logo.png)

# Delino

This is the monorepo for Delino services. It contains web apps, desktop and mobile apps, Go servers, SDKs, command-line tools, Connect RPC schemas and shared tooling.

[Delino Gateway](oss-servers/gateway/README.md) is a self-hosted AI gateway. Its Apache-2.0 executable includes the operator command and web console. See the [operator guide](oss-servers/gateway/OPERATIONS.md) for installation settings and compatibility.

## Releases

All products share one GitHub Releases list, and each release is tagged `<name>@<version>`. Use these links to see one product's releases:

| Product              | Releases                                                                                     | Changelog                                     |
| -------------------- | -------------------------------------------------------------------------------------------- | --------------------------------------------- |
| Delino Gateway       | [`delino-gateway`](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | [Changelog](cmds/delino-gateway/CHANGELOG.md) |
| Delino CLI           | [`delino-cli`](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | [Changelog](cmds/delino/CHANGELOG.md)         |
| OwnSand device agent | [`ownsand-agent`](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | [Changelog](cmds/ownsand-agent/CHANGELOG.md)  |
| DeliDev              | [`delidev`](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)               | [Changelog](apps/delidev/CHANGELOG.md)        |
| BYOA                 | [`byoa`](https://github.com/delinoio/mono/releases?q=byoa&expanded=true)                     | [Changelog](cmds/byoa/CHANGELOG.md)           |

## Support

To report an issue or ask for help, email [support@delino.io](mailto:support@delino.io). Include the product and version, the steps to reproduce, the expected and actual results, and any error messages or request IDs. Do not include API keys, tokens, credentials or private data. See [Delino Docs](https://docs.delino.io) for guides and troubleshooting.

For a security vulnerability, [send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new) instead of emailing support.

## Repository contents

| Path                               | Contents                                                                 |
| ---------------------------------- | ------------------------------------------------------------------------ |
| [`apps/`](apps/)                   | Web apps and the DeliDev and Lino desktop and mobile apps                |
| [`cmds/`](cmds/)                   | Command-line tools, agents and helpers                                   |
| [`crates/`](crates/)               | Rust crates: the BYOA Tauri plugin and native desktop and mobile sign-in |
| [`go/`](go/)                       | Public Go packages and SDKs                                              |
| [`oss-servers/`](oss-servers/)     | Self-hosted Gateway                                                      |
| [`packages/`](packages/)           | Shared libraries and TypeScript SDKs                                     |
| [`protos/delino/`](protos/delino/) | Protocol definitions and generated Go and TypeScript bindings            |
| [`servers/`](servers/)             | Go API servers                                                           |

## License

The license for repository-owned content depends on its path.

| Path                               | License                                                                                           |
| ---------------------------------- | ------------------------------------------------------------------------------------------------- |
| `servers/`                         | [Functional Source License 1.1, ALv2 Future License](servers/LICENSE) (`FSL-1.1-ALv2`)            |
| `cmds/ownsand-agent/`              | [Functional Source License 1.1, ALv2 Future License](cmds/ownsand-agent/LICENSE) (`FSL-1.1-ALv2`) |
| `cmds/ownsand-guest/`              | [Functional Source License 1.1, ALv2 Future License](cmds/ownsand-guest/LICENSE) (`FSL-1.1-ALv2`) |
| All other repository-owned content | [Apache License 2.0](LICENSE-APACHE) (`Apache-2.0`)                                               |

The `FSL-1.1-ALv2` directories contain the backend services (`servers/`), the OwnSand device agent (`cmds/ownsand-agent/`) and the OwnSand guest helper (`cmds/ownsand-guest/`). This code is source-available, not Apache-2.0:

- You can use, change and redistribute it for any purpose other than a Competing Use, as defined in [servers/LICENSE](servers/LICENSE).
- Each version becomes available under Apache-2.0 two years after its release.

The `delino` command in `cmds/delino/`, the SDKs and the Connect RPC schemas use Apache-2.0.

[LICENSE-FSL](LICENSE-FSL) is a root copy of the FSL-1.1-ALv2 license files. It exists so that the GitHub license summary shows both licenses. Its terms apply only to `servers/`, `cmds/ownsand-agent/` and `cmds/ownsand-guest/`.

Vendored source, imported skills and bundled fonts retain their original licenses and notices in their respective directories. See [NOTICE](NOTICE).

## Setup

### Requirements

- Node.js 24.8.0 or newer. If you use nvm, run `nvm install` and `nvm use` from the repository root to select the release pinned in `.nvmrc`.
- pnpm 10.34.10
- The Go toolchain that the root `go.mod` selects (Go 1.26.1 or later)
- Git 2.32 or newer. The tooling tests that `pnpm test` runs isolate their fixture repositories with `GIT_CONFIG_GLOBAL`, which older Git ignores. See [Installation](docs/repository-workflow-contract.md#installation).
- Git LFS for the Delino site and documentation. If you cloned the repository without Git LFS, install it, then run `git lfs install` and `git lfs pull` from the repository root.

The root `pnpm build`, `pnpm dev`, `pnpm lint` and `pnpm test` tasks also run the Go server scripts in `servers/accounts-api`, `servers/gateway-api`, `servers/lino-api`, `servers/ownsand-api`, `servers/sandcrew-api`, `servers/sandflow-api` and `servers/sandrun-api`. These scripts call `go`. The `build` script of `servers/sandflow-api`, and its `dev` script when `DATABASE_URL` is set, also call `cargo`, so those tasks need [rustup](https://rustup.rs), which installs the toolchain that `rust-toolchain` names.

To start the self-hosted Delino Gateway and its embedded console with `pnpm dev`, set `DATABASE_URL` and `MASTER_KEY` for a [local installation](oss-servers/gateway/README.md#start-a-local-installation). Use the `/gateway` folder in the Infisical `dev` environment or export the settings in your shell. If the checkout has `.infisical.yaml`, Infisical values take precedence. Open <https://gateway.oss.localhost> or, with `PORTLESS=0`, <http://127.0.0.1:13800>. If either setting is missing or blank, `pnpm dev` skips the Gateway and starts the other apps.

For [Gateway Cloud](docs/servers-gateway-api-contract.md#build-and-test), set `DATABASE_URL`, `MASTER_KEY`, `LOGTO_ISSUER`, `ACCOUNTS_API_URL`, `LOGTO_M2M_CLIENT_ID` and `LOGTO_M2M_CLIENT_SECRET` in `/servers/gateway-api` or in your shell. Run `pnpm --filter @servers/gateway-api dev` to serve the API at <http://127.0.0.1:18800>. For the [web console](docs/apps-delino-gateway-cloud-foundation.md#build-and-test), set the Logto values in `/apps/console` or in your shell. Run `pnpm --filter @apps/console dev` and open <https://console.delino.localhost> or, with `PORTLESS=0`, <http://127.0.0.1:14100>.

### Install and check

Install the dependencies, run the tests and check the formatting:

```sh
pnpm install --frozen-lockfile
pnpm test
pnpm format:check --all
```

### Development variables (optional)

`pnpm dev` works without a secret provider.

Maintainers with access to the team's Infisical development project can get the development variables from Infisical:

1. Run `infisical login`.
2. Run `infisical init` in the repository root.

After setup, `pnpm dev` checks your Infisical session and prompts you to sign in once if needed. It then starts the development servers with their variables from Infisical. See [the environment contract](docs/repository-environment-contract.md#local-development-injection).

## Add a project

1. Read [the documentation catalog](docs/README.md) and [the repository instructions](AGENTS.md).
2. Before runtime implementation, create a project index and at least one domain contract.
3. Add language workspaces and build, test and release workflows when the first project that owns them is introduced.
