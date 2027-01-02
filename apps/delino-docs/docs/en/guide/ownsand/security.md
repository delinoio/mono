# Security and data

This page explains how OwnSand isolates sandboxes, where it stores data, and how to replace credentials.

## Isolation {#isolation}

- Each sandbox is a separate virtual machine with its own kernel, disk and memory. The agent never runs a sandbox's commands directly on the device.
- Commands have full rights in the sandbox, but no rights on the device.
- A sandbox cannot reach the device, other sandboxes or your private networks. See [Networking](/guide/ownsand/networking#blocked).
- A sandbox does not receive any device or OwnSand credentials.
- On Linux, the Firecracker process of each sandbox runs as a separate user without root rights, in a [jail](/guide/ownsand/linux-devices#jail). This needs agent version 0.4.0 or later. Earlier versions run Firecracker as root.

These limits apply:

- The agent runs with administrator rights, because it starts virtual machines and sets network rules. If you run untrusted code, use devices that do nothing else and hold no important data.
- A sandbox with outbound access can send any data that it has to the internet. Give it only the data that it needs, or use the network mode `none`.
- Everyone with access to OwnSand, and every API key, can run commands in every sandbox of the organization, except the sandboxes that SandRun creates. Use separate organizations for teams that must not see each other's work.

## Where data is stored {#data}

| Data                                                          | Location                                                         |
| ------------------------------------------------------------- | ---------------------------------------------------------------- |
| Disks and memory of sandboxes                                 | On the device, until the sandbox ends                            |
| Local snapshots and base images                               | On the device, until you delete them or remove the device        |
| Exported snapshots                                            | In Delino's cloud storage (Cloudflare R2), until you delete them |
| Command output                                                | In memory on the device, until 10 minutes after the command ends |
| Private key of the device                                     | On the device only                                               |
| Organization, members, roles, and names of devices and keys   | Delino Accounts, OwnSand                                         |
| State, resources, labels and times of sandboxes and snapshots | OwnSand control plane. Ended sandboxes stay for 30 days          |
| Audit events                                                  | OwnSand control plane, for 90 days                               |
| API keys and enrollment tokens                                | OwnSand control plane, only as hashes and short prefixes         |

OwnSand does not encrypt the disks, snapshots and images on the device. Turn on the operating system's disk encryption, such as LUKS, FileVault or BitLocker.

## What leaves your devices {#transfer}

- **Control data:** The agent sends the state of the device and its sandboxes to the control plane: the host name, the operating system, the capacity, the current CPU load and available memory, the results of the checks and the states of the sandboxes. It does not send commands, output or files.
- **Commands, output and files:** They go to the computer that uses the sandbox. On a direct connection, they are encrypted between this computer and the device, and Delino does not receive them.
- **Relay:** If a direct connection is not possible, the relay forwards the data. The connections to the relay use TLS, but the relay can read the data that it forwards. It does not store the data or write it to logs. To never use the relay, set `OWNSAND_TRANSPORT=peer-to-peer` for the CLI, or `ownsand.TransportPeerToPeer` in the Go SDK.
- **Exported snapshots:** The device uploads the complete snapshot. OwnSand never exports a snapshot unless someone requests it.
- **Network addresses:** For a direct connection, your computer and the device exchange their IP addresses through the control plane.

The logs of the agent and the CLI do not contain commands, output, file contents or credentials.

## Credentials {#credentials}

| Credential       | Form               | Lifetime                                                               | Permission                                           |
| ---------------- | ------------------ | ---------------------------------------------------------------------- | ---------------------------------------------------- |
| API key          | Starts with `osk_` | Until revoked. A personal key also needs its owner's access to OwnSand | Use sandboxes, snapshots and templates; read devices |
| Enrollment token | Starts with `ose_` | One use, at most 24 hours                                              | Add one device                                       |
| Device key       | File on the device | Until the device is removed or reset                                   | Connect as this device                               |

To invite a person to a team, a team owner or admin enters their email address in **Settings** → **Members** and shares the invitation link. The recipient must sign in with that verified primary email address and accept within 7 days.

Copy each new API key or enrollment token when it appears. You can only see it once.

### Replace a credential {#rotate}

- **API key:** Create a new key, update your programs, and revoke the old key. The [steps](/guide/ownsand/organizations#api-keys) are in Organizations and access.
- **Enrollment token or invitation:** Select **Revoke** in the console. You cannot revoke a token that a device has already used. Remove the device instead.
- **Device key:** You cannot replace the key on its own. [Remove the device](/guide/ownsand/manage-devices#remove), reset it if necessary, and enroll it again. It loses its sandboxes, local snapshots and base images.

### If a credential is stolen

1. Revoke the API key, or remove the device, in the console. OwnSand ends its open connections. Only its owner can revoke a personal key. To stop another person's personal key, remove their access to OwnSand or remove them from the organization.
2. In the sandbox list, turn on **Show ended sandboxes**, look for sandboxes that you do not recognize, and delete them.
3. Replace all secrets that were in the sandboxes and snapshots. Anyone with the key could read them.
4. If a member left, revoke the organization API keys that this person knew.

## Secrets in sandboxes {#secrets}

- Do not put secrets in labels or in the names of templates and API keys.
- Do not put a secret in the arguments of a command or in `--env`. Other users of the same computer can see the arguments of your processes.
- Send a secret as a file: `delino ownsand file write <sandbox-id> /root/token --mode 0600 < token.txt`.
- Delete secrets from the disk before you take a snapshot. A snapshot also contains files that were written before you took it.

## Agent updates and licenses {#updates}

The agent installs only releases with a valid signature and a correct hash. The public key is built into the agent. The executables for macOS are signed and notarized by Apple. Each release has a file `SHA256SUMS`.

The CLI and the SDK use the Apache License 2.0. The device agent and the guest helper in the images use the Functional Source License (`FSL-1.1-ALv2`). Your organization is responsible for the licenses of the operating systems and programs in its images.

## Report a security problem

Do not report a security problem in public. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Next steps

- [Organizations and access](/guide/ownsand/organizations): roles and API keys.
- [Networking](/guide/ownsand/networking): blocked destinations and firewall rules.
