# Introduction

Use Delino to connect model providers, run builds and coding agents on your hardware, or keep personal notes and follow up on tasks. Start with the product that fits your task.

## Products

| Product                                         | Purpose                                                                                           |
| ----------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/guide/gateway)                | Give applications one endpoint for your model providers. You manage the routes, keys and budgets. |
| [OwnSand](/guide/ownsand)                       | Turn your Linux, macOS and Windows devices into a private sandbox cloud.                          |
| [SandRun](/guide/sandrun)                       | Run GitHub Actions jobs and dev sessions on your OwnSand organization's devices.                  |
| [SandCrew](/guide/sandcrew)                     | Work with a coding agent in a sandbox and review changes in chat.                                 |
| [SandFlow](/guide/sandflow)                     | Combine commands, agents and approvals in a repeatable workflow.                                  |
| [DeliDev](/guide/delidev)                       | Manage sessions, runs and environments from your desktop.                                         |
| [Lino](/guide/lino)                             | Store memories and track tasks (for users with Lino access).                                      |
| [BYOA](/guide/byoa)                             | Add a coding agent to a desktop application. It runs with the user's login and plan.              |
| [Accounts and billing](/guide/accounts-billing) | Use one account for the hosted services and pay for usage from prepaid credit.                    |

### Delino Gateway

Use Delino Gateway when several applications or teams call model providers. Each application gets a workspace key and calls a model alias. You can change the provider, the model or the credentials behind an alias without changing the applications. You can also set budgets and see each request.

Delino Gateway is a development preview. You host it on a Linux server with a PostgreSQL database. Delino also offers a hosted preview, [Gateway Cloud](/guide/gateway/cloud), which needs a Delino account.

### OwnSand

Use OwnSand when people or programs need isolated machines for a short time and you have computers with spare capacity. Each sandbox is a virtual machine on one of your devices. You create, use and delete sandboxes in the console, with the command-line tool or with an SDK.

Delino hosts the control plane, which selects a device for each sandbox and controls access. The sandboxes themselves always run on your devices.

### SandRun

Use SandRun when your devices need to work through a queue of CI jobs and builds on another operating system. SandRun creates one OwnSand sandbox for each job or session and deletes it when the work ends.

### SandCrew and SandFlow

Use SandCrew for a conversation with one agent. Use SandFlow for a process that may need several agents, commands or decisions. For example, schedule a workflow to run a check, then ask for approval before an agent investigates a failure.

### DeliDev and Lino

Use DeliDev to manage your team's work from a desktop app. Lino is a separate personal assistant. It can save material without acting on it. Set up a computer when you want Lino to run tasks.

### BYOA

Use BYOA by Delino ("Bring Your Own Agent") when you develop a desktop application that needs to run a coding agent, such as Codex or Claude Code. BYOA finds the agent on the user's computer, starts it and shows its permission requests. It has a command-line tool, a Tauri plugin and React components.

## How the products work together

- Delino Gateway works on its own. A gateway that you host does not need a Delino account.
- OwnSand also works on its own. You need a Delino account, an organization, a billing account and at least one device.
- SandRun uses OwnSand. It keeps one queue for all its work, so a CI job and a dev session can use the same devices.
- SandCrew runs on OwnSand sandboxes or SandRun dev sessions. SandFlow can run commands and scripts on OwnSand or through SandRun, and request SandCrew agents. Open the product that started the work to see its progress.
- [Delino Console](/guide/getting-started/console) manages team access. The [Delino CLI](/guide/getting-started/cli) gives scripts access to OwnSand, SandRun, SandCrew, SandFlow and the shared MCP server.
- BYOA works on its own. It does not need a Delino account.

### Example: one Linux server and two Macs

A team has a Linux server and two Macs. It wants to use them for CI, coding agents and testing a desktop app.

1. The owner creates a team in Delino Console, [links a billing account](/guide/accounts-billing#set-up-billing) for OwnSand and SandRun, and adds the three computers with limits for each one.
2. The owner grants a team member admin access to SandRun. The admin connects GitHub in the same organization.
3. The admin creates runner profiles, for example `linux-build` with a high priority and `mac-test` with a lower priority.
4. A developer pushes a commit. The workflow uses the label `sandrun-linux-build`, so SandRun creates a sandbox on the Linux server and runs the job in it.
5. A coding agent on a laptop needs to test a change on macOS. It creates a dev session, copies the project into the sandbox and runs the tests on one of the Macs.
6. The Macs are busy, so the next requests wait in the same queue. SandRun starts the request with the highest priority first.
7. The team also runs a Delino Gateway on its own server. The coding agents call one model alias, and the admin sets a budget for them. SandRun and OwnSand do not need the gateway, and the gateway does not need them.

At the end of the month, the billing account shows the OwnSand usage for all this work and the SandRun charges for CI jobs. OwnSand does not charge for devices, members or sandbox running time. See [Prices and usage](/guide/accounts-billing/prices).

## Where your data stays

| Data                                                       | Location                                                                                                                                        |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| Self-hosted Gateway database, identities and provider keys | Your Delino Gateway installation. See [Gateway Cloud](/guide/gateway/cloud) for hosted and hybrid modes.                                        |
| Prompts and sessions of a BYOA agent                       | The user's computer and the agent's model provider. Delino receives nothing.                                                                    |
| Sandbox disks and local snapshots                          | The device that runs the sandbox.                                                                                                               |
| Exported snapshots                                         | Storage that Delino manages. A snapshot leaves a device only when you export it.                                                                |
| Interactive OwnSand command output and files               | Sent directly between your computer and the device when the network allows it. Otherwise, a Delino relay forwards them and does not store them. |
| SandCrew conversations and file changes shown in chat      | SandCrew keeps the [transcript](/guide/sandcrew/sessions) after the sandbox ends. The agent also sends context to the model provider.           |
| SandFlow workflow definitions, memory and step results     | SandFlow keeps [run history](/guide/sandflow/runs) for the workflow owner.                                                                      |
| Lino originals and generated documents                     | Lino stores them in your account. A model request can send [excerpts](/guide/lino/memories) to the provider.                                    |
| Organizations, members, devices and sandbox list           | Delino Accounts and the product services you use (OwnSand, SandRun, SandCrew, SandFlow, Gateway Cloud)                                          |
| Billing accounts, usage, credit and invoices               | Delino Accounts. Paddle processes payments and keeps the payment details.                                                                       |

## Source code and licenses

The source code is in the [delinoio/mono](https://github.com/delinoio/mono) repository.

| Component                                                | License                                    |
| -------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                           | Apache License 2.0                         |
| Delino CLI and the SDKs                                  | Apache License 2.0                         |
| BYOA                                                     | Apache License 2.0                         |
| Web consoles, DeliDev and Lino apps                      | Apache License 2.0                         |
| Hosted servers                                           | Functional Source License (`FSL-1.1-ALv2`) |
| OwnSand device agent and its helper program in a sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Each version under the Functional Source License changes to the Apache License 2.0 two years after Delino makes that version available. The license file in each release contains the full terms.

## Next steps

- Go to [Getting started](/guide/getting-started) to select a product and prepare your account.
- To report a problem or ask for help, email [support@delino.io](mailto:support@delino.io) or see [Get help](/guide/getting-started#get-help).
