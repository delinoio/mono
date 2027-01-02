# Security and data

SandRun controls the work, and your devices run it. This page explains where data goes, who can read it and how to replace credentials.

## Where work runs

- Each job or session runs in its own virtual machine on a device of your OwnSand organization. SandRun runs no customer code on its servers.
- SandRun uses a sandbox for only one job or session, and then deletes it with its disk.
- A runner can connect to the internet. It cannot connect to the device or its local network.
- Commands and jobs run as `root` in the virtual machine, not on the device.

## What SandRun stores

| Data                                                                      | Stored by SandRun                                |
| ------------------------------------------------------------------------- | ------------------------------------------------ |
| Settings and runner profiles                                              | Until you delete them or the organization        |
| Personal API key                                                          | Only a hash and the first characters for display |
| Requests and runners: times, states, device, repository name and job name | At least 30 days after they end                  |
| Labels of dev sessions                                                    | With the request                                 |
| Audit events                                                              | 90 days                                          |
| Commands, environment variables, output and files                         | Not stored                                       |

The commands, output and files of dev sessions go through the SandRun service to the device and back. The connections are encrypted, but SandRun handles the data in memory to forward it. SandRun does not store or log it. Do not put secrets in names or labels.

## Data at other services

- **GitHub Actions:** The runner sends the logs, caches and artifacts of a job directly to GitHub.
- **OwnSand:** Exported snapshots are kept in Delino's storage. All other sandbox data stays on the devices.

## Credentials

| Credential                      | Who can read it                                          |
| ------------------------------- | -------------------------------------------------------- |
| GitHub registration of a runner | Code in the job. It is valid for one runner and one job. |
| Personal API key                | The person who created it, only when it is created       |

A dev session gets no credential from SandRun. It contains only what you copy or pass to it.

SandRun uses the OwnSand devices in the same organization, so you do not need to share an OwnSand API key with it.

## Who can see what

- SandRun members can see requests, repository and job names, dev session labels and audit events. Sessions that another product starts on your behalf do not appear in the SandRun session list or queue.
- Only the owner of a dev session can run commands and read files in it. This rule also applies to admins.
- Members and API keys of the organization cannot run commands in runner sandboxes through OwnSand. A person with administrator access to a device can read the sandboxes on it. Give this access only to people you trust with all work.

## Recommendations

1. Do not save credentials in templates. All work that uses the template can read them.
2. Use short expiry times for personal API keys, and one key for each program.
3. Do not run jobs for public repositories unless you accept that a fork can run code on your devices. See [GitHub Actions](/guide/sandrun/github-actions).
4. Read the [audit events](/guide/sandrun/organization) regularly.

## Replace a credential

| Credential       | Steps                                                                                                                       |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Personal API key | Create a new key, switch your programs to it, and then revoke the old key. See [Organization](/guide/sandrun/organization). |
| GitHub App       | Nothing to do. SandRun creates a new registration for each runner.                                                          |

If a personal API key has leaked, revoke it first. Programs that use it stop working until you give them a new key.

## Network access

| From                          | To                                                                                       |
| ----------------------------- | ---------------------------------------------------------------------------------------- |
| Your computer (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                          |
| Browser                       | `https://console.delino.io`, `https://sandrun.api.delino.io` and the Delino sign-in page |
| Runner for GitHub Actions     | GitHub, and the servers that your jobs use                                               |

SandRun never connects to your network directly. It uses the connection that the OwnSand device agent opens.

## Report a security problem

Do not report a security problem in public. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new).
