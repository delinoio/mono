# Delino

Delino is the monorepo for Delino services. It contains web apps, a desktop and mobile app, Go servers, SDKs, command-line tools, Connect RPC schemas and shared tooling.

[Delino Gateway](oss/gateway/README.md) is a self-hosted AI gateway. Its Apache-2.0 executable includes the operator command and web console. See the [operator guide](oss/gateway/OPERATIONS.md) for installation settings and compatibility.

## Releases

All products share one GitHub Releases list, and each release is tagged `<name>@<version>`. Use these links to see one product's releases:

| Product              | Releases                                                                                     | Changelog                                     |
| -------------------- | -------------------------------------------------------------------------------------------- | --------------------------------------------- |
| Delino Gateway       | [`delino-gateway`](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | [Changelog](cmds/delino-gateway/CHANGELOG.md) |
| OwnSand CLI          | [`ownsand-cli`](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | [Changelog](cmds/ownsand/CHANGELOG.md)        |
| OwnSand device agent | [`ownsand-agent`](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | [Changelog](cmds/ownsand-agent/CHANGELOG.md)  |
| SandRun CLI          | [`sandrun-cli`](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | [Changelog](cmds/sandrun/CHANGELOG.md)        |

## Repository contents

| Path             | Contents                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `apps/`          | The `delino-site`, `delino-docs`, `accounts` and `ownsand` web apps, the SandRun web console in `apps/sandrun` (package `sandrun-console`), the SandCrew web console in `apps/sandcrew` (package `sandcrew-console`), the self-hosted Gateway web console in `apps/gateway`, the Gateway Cloud web console in `apps/gateway-cloud` and the `delidev` desktop and mobile app                                                                                                                                  |
| `oss/`           | `oss/gateway/` contains the self-hosted Gateway core and Linux packaging tools. `oss/delidev/` contains the [DeliDev push relay](oss/delidev/README.md) and its [Firebase functions](oss/delidev/firebase/README.md).                                                                                                                                                                                                                                                                                        |
| `servers/`       | The `gateway-api`, `accounts-api`, `delidev-api`, `ownsand-api` and `sandrun-api` Go servers                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `packages/`      | The shared React UI component package `delino-ui`, the React sign-in package `delino-auth`, the localization package `delino-i18n`, the BYOA packages `byoa-react` and `byoa-tauri` and the TypeScript SDKs `ownsand-sdk` and `sandrun-sdk`                                                                                                                                                                                                                                                                  |
| `go/`            | The public Go package tree, including the Go SDKs `ownsand-sdk-go` in `go/ownsand` and `sandrun-sdk-go` in `go/sandrun`, and the BYOA packages in `go/byoa`                                                                                                                                                                                                                                                                                                                                                  |
| `cmds/`          | The Go command-line tools `cmds/delino-gateway`, `cmds/ownsand`, `cmds/ownsand-agent`, `cmds/ownsand-guest`, `cmds/sandcrew-bridge`, `cmds/sandrun` and `cmds/byoa`. [BYOA](cmds/byoa/README.md) runs an installed coding agent with its user's login                                                                                                                                                                                                                                                        |
| `protos/delino/` | Connect RPC schemas in `protos/delino/ownsand/v1`, `protos/delino/accounts/v1`, `protos/delino/gateway/v1`, `protos/delino/sandrun/v1`, `protos/delino/sandcrew/v1` and `protos/delino/delidev/v1` and the BYOA protocol in `protos/delino/byoa/v1`, with committed Go bindings and the TypeScript binding packages `@delino/ownsand-protos`, `@delino/accounts-protos`, `@delino/gateway-protos`, `@delino/sandrun-protos`, `@delino/sandcrew-protos`, `@delino/delidev-protos` and `@delino/byoa-protocol` |
| `crates/`        | The Rust crate `tauri-plugin-byoa`, which connects a Tauri app to the `byoa` command                                                                                                                                                                                                                                                                                                                                                                                                                         |

The repository also contains shared instructions, skills, documentation and formatting tooling.

The root Cargo workspace has two members: `apps/delidev/src-tauri` and `crates/tauri-plugin-byoa`.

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

The OwnSand CLI in `cmds/ownsand/`, the SDKs and the Connect RPC schemas use Apache-2.0.

[LICENSE-FSL](LICENSE-FSL) is a root copy of the FSL-1.1-ALv2 license files. It exists so that the GitHub license summary shows both licenses. Its terms apply only to `servers/`, `cmds/ownsand-agent/` and `cmds/ownsand-guest/`.

Vendored source, imported skills and bundled fonts retain their original licenses and notices in their respective directories. See [NOTICE](NOTICE).

## Setup

### Requirements

- Node.js 24.8.0 or newer. If you use nvm, run `nvm install` and `nvm use` from the repository root to select the release pinned in `.nvmrc`.
- pnpm 10.26.2
- The Go toolchain that the root `go.mod` selects (Go 1.26.1 or later)
- Git 2.32 or newer. The tooling tests that `pnpm test` runs isolate their fixture repositories with `GIT_CONFIG_GLOBAL`, which older Git ignores. See [Installation](docs/repository-workflow-contract.md#installation).

The root `pnpm build`, `pnpm dev`, `pnpm lint` and `pnpm test` tasks also run the Go server scripts in `servers/accounts-api`, `servers/ownsand-api` and `servers/sandrun-api`. These scripts call `go`.

To start the self-hosted Delino Gateway and its embedded console with `pnpm dev`, set `DATABASE_URL` and `MASTER_KEY` for a [local installation](oss/gateway/README.md#start-a-local-installation). Use the `/gateway` folder in the Infisical `dev` environment or export the settings in your shell. If the checkout has `.infisical.yaml`, Infisical values take precedence. Open <https://gateway.oss.localhost> or, with `PORTLESS=0`, <http://127.0.0.1:13800>. If either setting is missing or blank, `pnpm dev` skips the Gateway and starts the other apps.

For [Gateway Cloud](docs/servers-gateway-api-contract.md#build-and-test), set `DATABASE_URL`, `MASTER_KEY` and `LOGTO_ISSUER` in `/servers/gateway-api` or in your shell. Run `pnpm --filter @servers/gateway-api dev` to serve the API at <http://127.0.0.1:18800>. For the [web console](docs/apps-delino-gateway-cloud-foundation.md#build-and-test), set the Logto values in `/apps/delino-gateway-cloud` or in your shell. Run `pnpm --filter @apps/gateway-cloud dev` and open <https://gateway.delino.localhost> or, with `PORTLESS=0`, <http://127.0.0.1:13900>.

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
