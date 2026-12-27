---
title: Developers
description: Run AI gateways, private VM sandboxes, CI queues, and desktop coding agents on your own hardware.
sidebar: false
outline: false
---

# Run AI workloads, sandboxes, and CI on your own hardware

Use each Delino tool on its own or combine them into a private execution stack controlled by your team.

[Read the docs](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Products

### Delino Gateway

Give your applications one endpoint for your model providers. Manage model aliases, workspace keys, credential rotation, budgets, and request visibility without modifying your applications. Available as a self-hosted development preview under Apache 2.0 and as a hosted preview (Gateway Cloud).

[Read the Delino Gateway guide](https://docs.delino.io/guide/gateway)

### OwnSand

Turn your Linux, macOS, and Windows machines into a private sandbox cloud. Each sandbox runs as an isolated virtual machine whose disk stays on your device. Manage devices and sandboxes from the web console, the Delino CLI, or the TypeScript and Go SDKs.

[Read the OwnSand guide](https://docs.delino.io/guide/ownsand)

### SandRun

Run GitHub Actions jobs and interactive dev sessions from one prioritized queue on your OwnSand devices. Each job or session gets a fresh virtual machine sandbox and is cleaned up automatically when the work ends.

[Read the SandRun guide](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

Embed coding agents — including OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI, and OpenCode — into Tauri desktop applications. Each user runs the agent with their own login and plan through the `byoa` command, Tauri plugin, and React components.

[Read the BYOA guide](https://docs.delino.io/guide/byoa)

## How the products work together

- **Delino Gateway** works on its own. A self-hosted gateway requires no Delino account.
- **OwnSand** works on its own with your Delino account, organization, billing account, and at least one enrolled device.
- **SandRun** builds on OwnSand so CI jobs and dev sessions share one queue and the same machines.
- **BYOA by Delino** works on its own and requires no Delino account.

## Transparent licensing

All source code lives in [delinoio/mono](https://github.com/delinoio/mono).

| Component                                                     | License                                    |
| ------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway, Delino CLI, SDKs, BYOA, and web consoles      | Apache License 2.0                         |
| Hosted control planes and OwnSand device agent / guest helper | Functional Source License (`FSL-1.1-ALv2`) |

Each version released under `FSL-1.1-ALv2` converts to Apache License 2.0 two years after release.

Looking for a personal AI assistant for everyday notes, links, and monitoring? [Meet Lino](/lino), or review [Privacy and hardware](/privacy) to see where data stays.
