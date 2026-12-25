# Introduction

Delino builds developer tools for teams that run AI workloads, sandboxes and CI jobs on hardware that they own.

## Products

| Product                          | Purpose                                                                                                      |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| [Delino Gateway](/guide/gateway) | Give applications one endpoint for your model providers. You manage the routes, keys and budgets.            |
| [OwnSand](/guide/ownsand)        | Turn your Linux, macOS and Windows devices into a private sandbox cloud.                                     |
| [SandRun](/guide/sandrun)        | Run GitHub Actions jobs, coding-agent sessions and dev sessions on the devices of your OwnSand organization. |

## How the products work together

- Delino Gateway works on its own. You host it, and it does not need a Delino account.
- OwnSand runs each sandbox as a virtual machine on one of your devices. Delino hosts the control plane, which selects a device and manages access.
- SandRun uses OwnSand. It keeps one queue for all its work, so a CI job and an agent session can use the same devices.

## Where your data stays

- A self-hosted Delino Gateway keeps its database, identities and provider credentials in your installation.
- Sandbox disks and local snapshots stay on your devices. A snapshot leaves a device only when you export it.
- OwnSand sends command output and file contents directly between your computer and the device when the network permits it. Otherwise, a Delino relay forwards them and does not store them.

## Source code and licenses

The source code is in the [delinoio/mono](https://github.com/delinoio/mono) repository. Delino Gateway, the command-line tools and the SDKs use the Apache License 2.0. The hosted servers, the OwnSand device agent and its guest helper use the Functional Source License (`FSL-1.1-ALv2`).

## Next step

Go to [Getting started](/guide/getting-started) to select a product.
