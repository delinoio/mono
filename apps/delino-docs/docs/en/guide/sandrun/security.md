# Security and data

SandRun controls the work, and your devices run it. This page explains which data goes where, who can read it, and how to replace credentials.

## Where work runs

- Each job or session runs in its own virtual machine on a device of your OwnSand organization. SandRun runs no customer code on its servers.
- SandRun uses a sandbox for only one job or session, and then deletes it with its disk.
- A runner can connect to the internet. It cannot connect to the device or its local network.
- Commands and jobs run as `root` in the virtual machine, not on the device.

## What SandRun stores

| Data                                                                      | Stored by SandRun                                |
| ------------------------------------------------------------------------- | ------------------------------------------------ |
| Organization, members, invitations, settings and runner profiles          | Until you delete them or the organization        |
| OwnSand API key and vendor credentials                                    | Encrypted, until you replace or remove them      |
| Personal API keys and invitation links                                    | Only a hash and the first characters for display |
| Requests and runners: times, states, device, repository name and job name | At least 30 days after they end                  |
| Labels of dev sessions                                                    | With the request                                 |
| Audit events                                                              | 90 days                                          |
| Commands, environment variables, output and files                         | Not stored                                       |

The commands, output and files of dev sessions go through the SandRun service to the device and back. The connections are encrypted, but SandRun processes the data in its memory to send it on. SandRun does not store or log it. Do not put secrets in names or labels.

## Data at other services

- **GitHub Actions:** The runner sends the logs, caches and artifacts of a job directly to GitHub.
- **Agent sessions:** The agent program sends the content of the session, for example files, command output and screenshots, to its vendor. The policies of the vendor apply.
- **OwnSand:** Exported snapshots are in the storage of Delino. All other sandbox data stays on the devices.

## Credentials

| Credential                      | Who can read it                                                                          |
| ------------------------------- | ---------------------------------------------------------------------------------------- |
| OwnSand API key                 | Nobody, after you save it. SandRun uses it to create sandboxes. It is never in a runner. |
| Claude Code environment key     | Nobody. A runner gets a credential for only one session.                                 |
| Devin API token                 | Nobody. It is never in a runner.                                                         |
| Cursor service account API key  | Nobody. It is never in a runner.                                                         |
| Cursor session token            | Code in that Cursor session. It works only for that session.                             |
| Devin outpost token             | Code in a Devin session                                                                  |
| GitHub registration of a runner | Code in the job. It is valid for one runner and one job.                                 |
| Personal API key                | The person who created it, at the time of its creation                                   |

A dev session gets no credential from SandRun. It contains only what you copy or pass to it.

## Who can see what

- All members of the SandRun organization can see the requests, the repository and job names, the labels of dev sessions and the audit events.
- Only the owner of a dev session can run commands and read files in it. This rule also applies to admins.
- Members and API keys of the **OwnSand** organization can run commands in every sandbox. A person with administrator access to a device can read the sandboxes on it. Give this access only to people whom you trust with all work.

## Recommendations

1. Use a separate OwnSand API key, vendor account and outpost for SandRun.
2. Do not save credentials in templates. All work that uses the template can read them.
3. Use short expiry times for personal API keys, and one key for each program.
4. Do not run jobs for public repositories, unless you accept that a fork can run code on your devices. See [GitHub Actions](/guide/sandrun/github-actions).
5. For Claude Code, Cursor and Devin, limit who can start sessions in the settings of the vendor.
6. Read the [audit events](/guide/sandrun/organization) regularly.

## Replace a credential

| Credential        | Steps                                                                                                                                                      |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand API key   | Create a new key in OwnSand, select **Replace API key** in **Integrations**, and then revoke the old key. See [OwnSand link](/guide/sandrun/ownsand-link). |
| Vendor credential | Create a new credential at the vendor, select **Edit** for the integration, enter the value, and then revoke the old one.                                  |
| Personal API key  | Create a new key, change your programs, and then revoke the old key. See [Organization](/guide/sandrun/organization).                                      |
| GitHub App        | Nothing to do. SandRun creates a new registration for each runner.                                                                                         |

If a credential became known to other people, revoke it first. Work stops until you enter the new one.

## Network access

| From                          | To                                                                                       |
| ----------------------------- | ---------------------------------------------------------------------------------------- |
| Your computer (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                          |
| Browser                       | `https://sandrun.delino.io`, `https://sandrun.api.delino.io` and the Delino sign-in page |
| Runner for GitHub Actions     | GitHub, and the servers that your jobs use                                               |
| Runner for agent sessions     | The vendor, your Git host, and the servers that the session uses                         |

SandRun never connects to your network directly. It uses the connection that the OwnSand device agent opened.

## Report a security problem

Do not open a public issue. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new).
