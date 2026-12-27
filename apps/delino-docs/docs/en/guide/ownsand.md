# OwnSand

OwnSand turns the devices that your team owns into a private sandbox cloud. People and programs create, use and delete isolated sandboxes on those devices.

## Who it is for

Use OwnSand when you need short-lived, isolated machines on your own hardware, for example for test environments, coding agents or jobs that run untrusted code. [SandRun](/guide/sandrun) uses OwnSand to run GitHub Actions jobs and dev sessions.

OwnSand does not provide computers. You need to add at least one Linux, macOS or Windows device before you can create a sandbox.

## How OwnSand works

- An **organization** holds devices, sandboxes, members and API keys. Nothing is shared between organizations.
- A **device** is a machine that runs the OwnSand device agent. It belongs to one organization.
- The **control plane** is the service that Delino hosts. It selects a device for each sandbox and checks access. It does not run sandboxes.
- A **base image** is the disk that a new sandbox starts from. You install or build it, and it stays on the device.
- A **sandbox** is a virtual machine on one device. It stays on that device until it ends.
- A **snapshot** saves a sandbox's disk. A **template** gives a snapshot a name so that you can create sandboxes from it.

You use OwnSand from the [console](https://console.delino.io/products/ownsand), the `delino` command-line tool or the Go SDK. The console does not run commands in a sandbox or show its files. Use the command-line tool or the SDK for that.

## Lifetime of a sandbox

You set a sandbox's time limits when you create it. The **idle TTL** ends a sandbox that nobody uses. The **maximum TTL** ends it at a fixed time, at most 7 days after it was created. When a sandbox reaches either limit, OwnSand deletes it along with its disk. The maximum TTL is optional. Without one, a sandbox can run until you delete it or its idle TTL ends.

## Supported devices

| Device  | Sandboxes      | Requirements                                                                    |
| ------- | -------------- | ------------------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` or `arm64` with access to `/dev/kvm`                                    |
| macOS   | Linux, macOS   | Apple silicon with macOS 15 or later                                            |
| Windows | Linux, Windows | Windows Server or Windows 11 Pro, Enterprise or Education, with Hyper-V enabled |

- A sandbox has the same processor architecture as its device. OwnSand does not emulate another architecture.
- One Mac can run at most two macOS sandboxes at the same time.
- Windows sandboxes need an x64 device. They have no network access in this version.

## Limits of this version

- Delino provides only a Linux base image. You build the macOS and Windows base images yourself.
- A sandbox does not accept connections from the network. You can use it only through commands and files.
- A command gets no standard input, so interactive programs do not work.
- Stopping or restarting the device agent ends running sandboxes and, by default, [paused sandboxes](/guide/ownsand/sandboxes#pause).
- A sandbox does not move to another device.
- The TypeScript SDK is not published.

## Set up OwnSand

- [Quickstart](/guide/ownsand/quickstart): go from an empty account to running a command in a sandbox on a Linux device.
- [Linux devices](/guide/ownsand/linux-devices), [macOS devices](/guide/ownsand/macos-devices) and [Windows devices](/guide/ownsand/windows-devices): requirements and installation.
- [Base images](/guide/ownsand/base-images): what each image contains, and how to build or replace it.
- [Larger Linux images](/guide/ownsand/larger-linux-image): use a Linux distribution with a package manager.
- [Manage devices](/guide/ownsand/manage-devices): limits, draining, updates and removal.

## Use sandboxes

- [Sandboxes](/guide/ownsand/sandboxes): create options, states, time limits, pause and resume.
- [Commands and files](/guide/ownsand/commands-and-files): run commands and copy files.
- [Snapshots and templates](/guide/ownsand/snapshots-and-templates): save a prepared sandbox and start from it.
- [Networking](/guide/ownsand/networking): network modes, connections and firewall rules.

## Administration and reference

- [Organizations and access](/guide/ownsand/organizations): members, roles and API keys.
- [Command-line tool](/guide/ownsand/cli), [device agent](/guide/ownsand/agent) and [Go SDK](/guide/ownsand/go-sdk).
- [Security and data](/guide/ownsand/security): what is stored where, and how to replace credentials.
- [Troubleshooting](/guide/ownsand/troubleshooting): messages, causes and fixes.

[Accounts and billing](/guide/accounts-billing) lists the OwnSand prices.
