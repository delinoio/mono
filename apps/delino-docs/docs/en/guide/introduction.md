# Introduction

Delino builds developer tools for teams that run AI workloads, sandboxes and CI jobs on hardware that they own. Delino Gateway, OwnSand and BYOA each work on their own. SandRun uses OwnSand to run its work.

## Products

| Product                                         | Purpose                                                                                                      |
| ----------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| [Delino Gateway](/guide/gateway)                | Give applications one endpoint for your model providers. You manage the routes, keys and budgets.            |
| [OwnSand](/guide/ownsand)                       | Turn your Linux, macOS and Windows devices into a private sandbox cloud.                                     |
| [SandRun](/guide/sandrun)                       | Run GitHub Actions jobs, coding-agent sessions and dev sessions on the devices of your OwnSand organization. |
| [BYOA](/guide/byoa)                             | Add a coding agent to a desktop application, with the login and the plan of the user.                        |
| [Accounts and billing](/guide/accounts-billing) | Use one account for the hosted services, and pay for their usage from prepaid credit.                        |

### Delino Gateway

Use Delino Gateway when several applications or teams call model providers. Each application gets a workspace key and calls a model alias. You can change the provider, the model or the credentials behind an alias without a change to the applications. You can also set budgets and see each request.

Delino Gateway is a development preview. You host it on a Linux server with a PostgreSQL database. Delino also offers a hosted preview, [Gateway Cloud](/guide/gateway), which needs a Delino account.

### OwnSand

Use OwnSand when people or programs need isolated machines for a short time, and you have computers with free capacity. Each sandbox is a virtual machine on one of your devices. You create, use and delete sandboxes in the console, with the command-line tool or with an SDK.

Delino hosts the control plane. It selects a device for each sandbox and controls the access. The sandboxes themselves always run on your devices.

### SandRun

Use SandRun when the devices must do a queue of work: CI jobs, coding agents and builds on another operating system. SandRun creates one OwnSand sandbox for each job or session and deletes it when the work ends.

### BYOA

Use BYOA by Delino ("Bring Your Own Agent") when you develop a desktop application that must run a coding agent, such as Codex or Claude Code. BYOA finds the agent on the computer of the user, starts it and shows its permission requests. It has a command-line tool, a Tauri plugin and React components.

## How the products work together

- Delino Gateway works on its own. A gateway that you host does not need a Delino account.
- OwnSand also works on its own. You need a Delino account, an organization, a billing account and at least one device.
- SandRun uses OwnSand. It keeps one queue for all its work, so a CI job and an agent session can use the same devices.
- BYOA works on its own. It needs no Delino account.

### Example: one Linux server and two Macs

A team has a Linux server and two Mac computers. The team wants to use them for CI, for coding agents and for the tests of a desktop app.

1. An admin creates an OwnSand organization, links a billing account and adds the three computers as devices. The admin sets how much of each computer the sandboxes can use.
2. The admin creates a SandRun organization, links it to the OwnSand organization and connects GitHub.
3. The admin creates runner profiles, for example `linux-build` with a high priority and `mac-test` with a lower priority.
4. A developer pushes a commit. The workflow uses the label `sandrun-linux-build`, so SandRun creates a sandbox on the Linux server and runs the job in it.
5. A coding agent on a laptop must test a change on macOS. It creates a dev session, copies the project into the sandbox and runs the tests on one of the Macs.
6. The Macs are busy. The next requests wait in the same queue, and SandRun starts the request with the highest priority first.
7. The team also runs a Delino Gateway on its own server. The coding agents call one model alias, and the admin sets a budget for them. SandRun and OwnSand do not need the gateway, and the gateway does not need them.

At the end of the month, the billing account shows the OwnSand usage of all this work. OwnSand does not charge for devices, members or the running time of sandboxes. See [Prices and usage](/guide/accounts-billing/prices).

## Where your data stays

| Data                                             | Location                                                                                                                                         |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| Gateway database, identities, provider keys      | Your Delino Gateway installation.                                                                                                                |
| Prompts and sessions of an agent in BYOA         | The computer of the user, and the model provider of the agent. Delino receives nothing.                                                          |
| Sandbox disks and local snapshots                | The device that runs the sandbox.                                                                                                                |
| Exported snapshots                               | Storage that Delino manages. A snapshot leaves a device only when you export it.                                                                 |
| Command output and file contents                 | Sent directly between your computer and the device when the network permits it. Otherwise, a Delino relay forwards them and does not store them. |
| Organizations, members, devices and sandbox list | The control planes of OwnSand and SandRun, which Delino hosts.                                                                                   |
| Billing accounts, usage, credit and invoices     | Delino Accounts. Paddle processes the payments and keeps the payment details.                                                                    |

## Source code and licenses

The source code is in the [delinoio/mono](https://github.com/delinoio/mono) repository.

| Component                                                | License                                    |
| -------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                           | Apache License 2.0                         |
| OwnSand CLI, SandRun CLI and the SDKs                    | Apache License 2.0                         |
| BYOA                                                     | Apache License 2.0                         |
| Web consoles                                             | Apache License 2.0                         |
| Hosted servers                                           | Functional Source License (`FSL-1.1-ALv2`) |
| OwnSand device agent and its helper program in a sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Each version under the Functional Source License changes to the Apache License 2.0 two years after Delino makes that version available. The license file in each release contains the full terms.

## Next steps

- Go to [Getting started](/guide/getting-started) to select a product and prepare your account.
