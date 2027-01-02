---
title: Developers
description: Choose a model gateway, run CI and coding agents in private sandboxes, or automate a workflow with SandFlow.
sidebar: false
outline: false
---

# Run AI workloads, sandboxes, and CI on your own hardware

Start with a machine you control. Register it once, then use it for a CI job, a conversation with a coding agent, or a scheduled workflow. You can also use Delino Gateway or BYOA without registering a machine.

[Open Delino Console](https://console.delino.io) · [Read the docs](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Products

### Delino Gateway

Give your applications one endpoint for your model providers. Manage model aliases, virtual keys, credential rotation, budgets, and request logs without modifying application code. Available as a self-hosted development preview under Apache 2.0 and as a hosted preview (Gateway Cloud).

[Read the Delino Gateway guide](https://docs.delino.io/guide/gateway) · [Open Gateway Cloud](https://console.delino.io/products/gateway)

### OwnSand

Turn your Linux, macOS, and Windows machines into a private sandbox cloud. Each sandbox runs as an isolated virtual machine whose disk stays on your device. Manage devices in the web console and work with sandboxes from the console, the Delino CLI, or the Go SDK.

[Read the OwnSand guide](https://docs.delino.io/guide/ownsand) · [Open OwnSand](https://console.delino.io/products/ownsand)

### SandRun

Run GitHub Actions jobs on your OwnSand devices from a prioritized queue. Each job gets a fresh virtual machine sandbox that is deleted automatically when the work ends.

[Read the SandRun guide](https://docs.delino.io/guide/sandrun) · [Open SandRun](https://console.delino.io/products/sandrun)

### SandCrew

Start a coding session with Claude Code or OpenAI Codex using your own or your organization’s provider credentials. Ask the agent to investigate a failing test, inspect the diff, and answer permission requests in chat. Pause the session and resume it later without opening a pull request.

[Open SandCrew](https://console.delino.io/products/sandcrew)

### SandFlow

Describe a goal and its constraints in plain language or write a TypeScript workflow. Start it yourself, on a schedule, or in response to an event. For example, run a test command, ask an agent to inspect failures, and wait for approval before continuing. The run history shows the device, attempts, and result for each step.

[Open SandFlow](https://console.delino.io/products/sandflow)

### DeliDev

Use one native desktop app to continue a SandCrew conversation, respond to a permission request, approve a SandFlow step, check queued SandRun jobs, or control an OwnSand sandbox. It can also run coding agents installed on your computer through BYOA. Open the same product and organization in Delino Console when you need the web interface. Mobile builds are in internal testing.

[Download DeliDev for Linux, macOS, or Windows](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

Released CLI binaries have no built-in Logto configuration, so `delino login` requires your own Logto CLI settings. Use a separate API key for each service:

- Create a personal or organization OwnSand API key (`OWNSAND_API_KEY`) in Delino Console to list devices and manage sandboxes with `delino ownsand` (and create a personal `SANDRUN_API_KEY` in Console for SandRun dev sessions).
- Use `delino sandcrew` (`SANDCREW_API_KEY`) to manage coding agent sessions and `delino sandflow` (`SANDFLOW_API_KEY`) to manage workflows with keys created through a configured `delino login` session. Without one, use SandCrew and SandFlow in [Delino Console](https://console.delino.io).
- Use `delino mcp` to run the shared MCP server across configured services. Check SandRun GitHub Actions jobs in [Delino Console](https://console.delino.io/products/sandrun).

[Install the Delino CLI](https://docs.delino.io/guide/getting-started/downloads) · [Set up API keys](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

Embed coding agents such as OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI, and OpenCode into Tauri desktop applications. Each user runs the agent with their own login and plan through the `byoa` command, Tauri plugin, and React components.

[Read the BYOA guide](https://docs.delino.io/guide/byoa)

## How the products work together

In [Delino Console](https://console.delino.io), choose an organization and switch products without leaving it. The product links on this page open your personal organization. For a team, select the team in Console first and open the product there. Owners grant access to each product separately.

- **Delino Gateway** works on its own. A self-hosted gateway requires no Delino account.
- **OwnSand** works on its own with your Delino account, organization, billing account, and at least one enrolled device.
- **SandRun** builds on OwnSand to schedule GitHub Actions CI jobs from a prioritized queue on the same machines.
- **SandCrew** runs coding agent sessions directly in OwnSand sandboxes, or in legacy SandRun runner profiles when configured. An administrator selects which profiles the team can use.
- **SandFlow** runs sandbox commands on OwnSand or SandRun and sends agent work to SandCrew. Open the linked session from a run to see what the agent did.
- **DeliDev** and the **Delino CLI** are clients. You do not need to register the computer you use to connect to a sandbox.
- **BYOA by Delino** works on its own and requires no Delino account.

[Set up an organization and billing](https://docs.delino.io/guide/getting-started) · [Manage your account](https://accounts.delino.io)

## Licensing

The published source code lives in [delinoio/mono](https://github.com/delinoio/mono).

| Component                                                                     | License                                    |
| ----------------------------------------------------------------------------- | ------------------------------------------ |
| Self-hosted Delino Gateway, DeliDev, Delino CLI, SDKs, BYOA, and web consoles | Apache License 2.0                         |
| OwnSand device agent / guest helper                                           | Functional Source License (`FSL-1.1-ALv2`) |

Each version released under `FSL-1.1-ALv2` converts to Apache License 2.0 two years after release.

Looking for a personal AI assistant for everyday notes, links, and monitoring? [Meet Lino](/lino), or review [Privacy and hardware](/privacy) to see where data stays.

Need to report an issue or ask for help? Email [support@delino.io](mailto:support@delino.io).
