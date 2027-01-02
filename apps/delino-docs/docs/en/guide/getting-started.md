# Getting started

Select the product for your task, prepare your account and hardware, and then continue with that product's guide.

## Select a product

| Task                                        | Product                                                         |
| ------------------------------------------- | --------------------------------------------------------------- |
| Send model requests through one endpoint    | [Delino Gateway](/guide/gateway)                                |
| Use a hosted gateway or manage a hybrid one | [Gateway Cloud](/guide/gateway/cloud)                           |
| Create isolated sandboxes on your devices   | [OwnSand](/guide/ownsand)                                       |
| Run CI jobs or dev sessions on devices      | [OwnSand](/guide/ownsand) first, then [SandRun](/guide/sandrun) |
| Ask a coding agent to work in a sandbox     | [SandCrew](/guide/sandcrew)                                     |
| Schedule work or wait for approval          | [SandFlow](/guide/sandflow)                                     |
| Manage agents and devices from a desktop    | [DeliDev](/guide/delidev)                                       |
| Save personal notes and track reminders     | [Lino](/guide/lino) for users with access                       |
| Add a coding agent to a desktop application | [BYOA](/guide/byoa)                                             |

## Check the requirements

| Product        | Delino account | Billing account      | Other requirements                                                                                                                                                                                                     |
| -------------- | -------------- | -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | No             | No                   | A Linux host and a PostgreSQL database                                                                                                                                                                                 |
| Gateway Cloud  | Yes            | For hosted inference | Your own provider credentials for hosted inference, or a local gateway for hybrid mode                                                                                                                                 |
| OwnSand        | Yes            | Yes                  | A Linux, macOS or Windows computer that supports hardware virtualization                                                                                                                                               |
| SandRun        | Yes            | Through OwnSand      | An OwnSand organization with at least one device. GitHub Actions jobs also need a GitHub organization and [linked services](/guide/accounts-billing#set-up-billing).                                                   |
| SandCrew       | Yes            | Through OwnSand      | A vendor credential, plus either an allowed SandRun dev session profile or an OwnSand sandbox (via the CLI or MCP)                                                                                                     |
| SandFlow       | Yes            | Through OwnSand      | [Linked services](/guide/accounts-billing#set-up-billing), a Linux runner profile (with the SJE JavaScript runtime in the Linux image for TypeScript workflows) or OwnSand directly, and SandCrew setup for agent work |
| DeliDev        | Yes            | By product           | A desktop installer and access to the products you use                                                                                                                                                                 |
| Lino           | Yes            | For AI tasks         | A Lino build. Setting up a computer for AI tasks requires OwnSand billing.                                                                                                                                             |
| BYOA           | No             | No                   | An installed coding agent. Building an application also requires Rust, Node.js and Tauri 3.                                                                                                                            |

A billing account needs a subscription that costs $10 per month. [Accounts and billing](/guide/accounts-billing) describes the billing account, and [Prices and usage](/guide/accounts-billing/prices) lists the prices.

For self-hosted Gateway or BYOA, go directly to the product guide. For hosted products, check [Delino Console access](/guide/getting-started/console). Only follow the billing steps if your organization uses OwnSand, SandRun, SandFlow or Gateway Cloud hosted inference.

## Sign in {#sign-in}

Sign in to [Delino Console](https://console.delino.io). Delino creates your personal organization automatically.

After you sign in, the console opens your personal organization. See [Delino account](/guide/accounts-billing/account) for the sign-in methods.

## Create or join an organization {#organization}

An organization has one member list across products. OwnSand manages devices and sandboxes. SandRun manages runner profiles and integrations. Product links open your personal organization. To work with a team, select its organization in Delino Console first, then open the product there.

- For a team, select **Create organization** and enter a name and URL. You become the owner.
- In **Settings** → **Members**, a team owner or admin enters the member’s email address and shares the invitation link. The recipient must sign in with that verified primary email address and accept within 7 days.
- The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.

An OwnSand organization needs a billing account from the start. Without one, OwnSand rejects new devices, sandboxes and snapshots. To prepare it:

1. In [Delino Accounts](https://accounts.delino.io), create a billing account and start the subscription.
2. In Delino Accounts, open **Organizations** in the billing account. Enter the organization slug and select **Link services**.

See [Accounts and billing](/guide/accounts-billing#set-up-billing) for the full procedure.

## Install the command-line tools

You can do most tasks in Delino Console. Download these tools when you need them.

- **OwnSand device agent:** On each computer that runs sandboxes.
- **[Delino CLI](/guide/getting-started/cli):** For scripts, file transfers, dev sessions, SandCrew sessions, SandFlow workflows and the Delino MCP server.
- **Delino Gateway:** On the server that runs the gateway.

[Downloads](/guide/getting-started/downloads) lists the files and explains how to check, install, update and remove them.

## Continue with a product

1. **OwnSand:** [Add a device and create a sandbox](/guide/ownsand).
2. **SandRun:** [Create a runner profile](/guide/sandrun).
3. **Delino Gateway:** [Start the gateway and send a test request](/guide/gateway).
4. **BYOA:** [Build a small application that runs an agent](/guide/byoa/quickstart).
5. **SandCrew:** [Allow a profile and connect a coding agent](/guide/sandcrew/setup).
6. **SandFlow:** [Run a workflow](/guide/sandflow).
7. **DeliDev:** [Install the desktop app](/guide/delidev/installation).
8. **Lino:** [Save your first note](/guide/lino).
9. **Gateway Cloud:** [Set up hosted inference or hybrid mode](/guide/gateway/cloud).

## Get help {#get-help}

To report a problem, [open a GitHub issue](https://github.com/delinoio/mono/issues/new). GitHub issues are public. Include this information:

- The product and its version, or the name of the console.
- The operating system and the processor architecture, if you use a command-line tool or an agent.
- The steps, the expected result and the actual result.
- The full error message.

Do not include API keys, tokens, invitation links, invoices or other private data.

Do not open a public issue for a security problem. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new) instead.
