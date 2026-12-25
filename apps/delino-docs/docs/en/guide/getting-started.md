# Getting started

Select the product for your task, prepare your account and your hardware, and then continue with the guide of the product.

## Select a product

| Task                                                  | Product                                                             |
| ----------------------------------------------------- | ------------------------------------------------------------------- |
| Send model requests through one endpoint              | [Delino Gateway](/guide/gateway)                                    |
| Create isolated sandboxes on your devices             | [OwnSand](/guide/ownsand)                                           |
| Run CI jobs, coding agents or dev sessions on devices | [OwnSand](/guide/ownsand) first, and then [SandRun](/guide/sandrun) |
| Add a coding agent to a desktop application           | [BYOA](/guide/byoa)                                                 |

## Check the requirements

| Product        | Delino account | Billing account | Other requirements                                                                                    |
| -------------- | -------------- | --------------- | ----------------------------------------------------------------------------------------------------- |
| Delino Gateway | No             | No              | A Linux host and a PostgreSQL database                                                                |
| OwnSand        | Yes            | Yes             | A Linux, macOS or Windows computer that supports hardware virtualization                              |
| SandRun        | Yes            | Through OwnSand | An OwnSand organization with at least one device. For GitHub Actions jobs, a GitHub organization too. |
| BYOA           | No             | No              | An installed coding agent. For an application, Rust, Node.js and Tauri 3                              |

A billing account needs a subscription of $10 per month. [Accounts and billing](/guide/accounts-billing) describes the billing account, and [Prices and usage](/guide/accounts-billing/prices) lists the prices.

If you selected Delino Gateway or BYOA, go to the [Delino Gateway guide](/guide/gateway) or the [BYOA guide](/guide/byoa) now. The next sections apply to OwnSand and SandRun.

## Sign in {#sign-in}

1. Open the [OwnSand console](https://ownsand.delino.io) or the [SandRun console](https://sandrun.delino.io).
2. If the sign-in page does not open, select **Sign in with Delino**.
3. Sign in, or create an account. The same account works in both consoles and in [Delino Accounts](https://accounts.delino.io).

After you sign in, the console shows your organizations. See [Delino account](/guide/accounts-billing/account) for the sign-in methods.

## Create or join an organization {#organization}

An organization holds the devices or the runners and their members. OwnSand and SandRun have separate organizations and separate member lists.

- **To create an organization:** Select **Create organization** and enter a name. You become its owner.
- **To join an organization:** Open the invitation link from an admin, and accept the invitation. You can also paste the link in the organization list of the console.

For OwnSand, the organization needs a billing account immediately. Without one, OwnSand rejects new devices, sandboxes and snapshots. To prepare it:

1. In [Delino Accounts](https://accounts.delino.io), create a billing account and start the subscription.
2. In the OwnSand console, open **Settings**, and then **Billing & Usage**. Select **Link a billing account**.

[Accounts and billing](/guide/accounts-billing#set-up-billing) gives the full procedure.

## Install the command-line tools

The consoles do most tasks without a command-line tool. You need a download in these cases:

- **OwnSand device agent:** On each computer that runs sandboxes.
- **OwnSand CLI and SandRun CLI:** For scripts, file transfers, dev sessions and the MCP server of SandRun.
- **Delino Gateway:** On the server that runs the gateway.

[Downloads](/guide/getting-started/downloads) lists the files and gives the steps to check, install, update and remove them.

## Continue with a product

1. **OwnSand:** [Add a device and create a sandbox](/guide/ownsand).
2. **SandRun:** [Link OwnSand and create a runner profile](/guide/sandrun).
3. **Delino Gateway:** [Start the gateway and send a test request](/guide/gateway).
4. **BYOA:** [Build a small application that runs an agent](/guide/byoa/quickstart).

## Get help {#get-help}

To report a problem, [open a GitHub issue](https://github.com/delinoio/mono/issues/new). GitHub issues are public. Include this information:

- The product and its version, or the name of the console.
- The operating system and the processor architecture, if you use a command-line tool or an agent.
- The steps, the expected result and the actual result.
- The full error message.

Do not include API keys, tokens, invitation links, invoices or other private data.

Do not open a public issue for a security problem. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new) instead.
