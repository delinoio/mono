# Troubleshooting

Find the state or the message that you see. The **Requests** and **Runners** pages in the [SandRun console](https://sandrun.delino.io) show the **End reason** of work that failed. [Queue and runners](/guide/sandrun/queue) explains all states and reasons.

## Setup

| Message or problem                                                                              | Cause and fix                                                                                                                        |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | You entered another type of key. Create a key in the OwnSand console, not in SandRun.                                                |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | The key is incorrect or was revoked. Create a new key.                                                                               |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | The organization ID and the key are from different organizations.                                                                    |
| `another SandRun organization links this OwnSand organization`                                  | One OwnSand organization can link to one SandRun organization. Remove the other link first.                                          |
| **Dispatch has stopped**                                                                        | OwnSand rejected the saved API key. [Replace the key](/guide/sandrun/ownsand-link).                                                  |
| **No devices** in **Device pool**                                                               | The OwnSand organization has no device. [Add a device](/guide/ownsand/quickstart).                                                   |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | The GitHub installation link is more than 10 minutes old or was already used. Select **Connect GitHub** again.                       |
| `the installation is on a personal account; ...`                                                | Install the app in a GitHub organization.                                                                                            |
| `the installation is linked to another SandRun organization`                                    | Unlink it in the other SandRun organization first.                                                                                   |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | The template ID is incorrect, or the template is in another OwnSand organization. Enter the ID of the template, not of the snapshot. |
| `a runner profile names this agent integration; delete the profile first`                       | Delete the runner profiles of the integration first.                                                                                 |

## A request stays queued

1. If the console shows **Dispatch has stopped**, replace the OwnSand API key.
2. On the **Overview** page, check the **Device pool**. A device must be **Online** and have enough free vCPUs, memory and disk for the profile. Sandboxes that SandRun did not create also use the capacity.
3. For macOS, count the macOS sandboxes on the Mac. The limit is two. With a macOS template, only one sandbox of this origin can run, and the sandbox from which you made the template also counts. See [Runner images](/guide/sandrun/images).
4. If a runner stays in **Creating**, check the billing status in OwnSand. Without credit or an active subscription, OwnSand rejects new sandboxes. The request continues after you fix the [billing problem](/guide/accounts-billing/non-payment).
5. If other requests have a higher priority, wait or change the priority in the profile. The change applies only to new requests.

## No eligible device

No device can run the profile, even when it is idle. The usual causes are:

- The profile needs more vCPUs, memory or disk than the limits of each device.
- You did not set limits for the device in OwnSand. A new device runs no sandboxes until an admin sets them.
- The guest is macOS, but no Mac with Apple silicon has the macOS base image.
- The template comes from a snapshot that was not exported, and the device with the snapshot is no longer available in the organization.
- The template has a different architecture from the devices.

## Runner start failed

SandRun tried three times. The console does not show the detailed cause. Create a sandbox from the same source in OwnSand, and check the following:

1. The image has all [tools for this type of work](/guide/sandrun/images). The Linux base image with only BusyBox cannot run GitHub Actions jobs or agent sessions.
2. The sandbox can connect to the internet, and can download from `github.com`, `claude.ai`, `cursor.com` or `cli.devin.ai`.
3. The disk of the profile is at least as large as the disk of the template, and has space for the runner program.
4. For dev sessions, the workspace path is not the path of an existing file.
5. For an OwnSand template, the template still exists.

## GitHub Actions

| Problem                                                                                   | Cause and fix                                                                                                                                                                                                        |
| ----------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| The job is queued in GitHub, but SandRun shows no request                                 | The app is not installed on the repository, `runs-on` has labels other than one SandRun label and `self-hosted`, no profile has this name, or the installation is not **Active**. Fix the cause, and re-run the job. |
| A runner is in **Waiting for work**, but the job stays queued                             | The runner group does not allow the repository. Change the group in the settings of the GitHub organization.                                                                                                         |
| The request is **Expired**, and the job stays queued                                      | The request waited too long. Cancel the job in GitHub and run it again, or increase the maximum queue wait of the profile.                                                                                           |
| The job stops and GitHub reports that it lost the runner                                  | Check the end reason of the runner. For `MAX_TTL_EXPIRED`, increase the maximum TTL. For other reasons, check the device.                                                                                            |
| A step fails with `command not found`                                                     | The tool is not in the image. Add it to the [template](/guide/sandrun/images), or install it in the job.                                                                                                             |
| You cannot save a profile: `a previous runner profile still holds this GitHub label; ...` | A runner of an earlier profile with this name is still working. Wait until it ends, and try again.                                                                                                                   |

## Agent sessions

| Problem                                                          | Cause and fix                                                                                                                                                                           |
| ---------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| No request appears for a session                                 | The integration has no runner profile, the OwnSand link is not active, the credential is invalid, or the pool or outpost name is incorrect. Check them, and enter the credential again. |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | OpenAI Codex is not available in this version.                                                                                                                                          |
| Claude Code requests end with **Expired**                        | No runner was ready within 15 minutes. Add capacity, increase the priority, or set a warm count.                                                                                        |
| The session starts, but cannot clone the repository              | The image has no Git credential for the private repository. See the section of your vendor in [Agent sessions](/guide/sandrun/agent-sessions).                                          |
| **Runner lost** during a session                                 | The sandbox reached a time limit, or the agent program stopped. Check the end reason of the runner.                                                                                     |
| You cannot delete the integration                                | A runner profile still uses it, or a session is still active.                                                                                                                           |

## CLI and dev sessions

| Message                                                                            | Cause and fix                                                                                                                                                              |
| ---------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | The variable `SANDRUN_API_KEY` is not set in this terminal.                                                                                                                |
| `logto: the tenant endpoint and the application ID are required ...`               | `sandrun login` is not available in this version. Use an API key. See [CLI reference](/guide/sandrun/cli).                                                                 |
| `unauthenticated: invalid personal API key`                                        | The key is incorrect, has expired or was revoked. Create a new key.                                                                                                        |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | The command needs a sign-in. Use the console.                                                                                                                              |
| `not_found: organization not found`                                                | The key belongs to another organization, or you are no longer a member. Check `--org` and `SANDRUN_ORG`.                                                                   |
| `this command needs an organization: ...`                                          | Run `sandrun org use <organization-id>`.                                                                                                                                   |
| `no dev session profile is named "..."`                                            | Use a name from `sandrun session profiles`. Profiles for other types of work do not appear there.                                                                          |
| `the per-user dev session limit of the organization is reached`                    | Delete a session that you do not need, or ask an admin to increase the limit.                                                                                              |
| `the dev session is not RUNNING`                                                   | The session is waiting, starting or paused, or has ended. Run `sandrun session get <session-id>`. To continue a paused session, run `sandrun session resume <session-id>`. |
| `only the session owner can run commands and transfer files`                       | You cannot use another member's session. Create your own.                                                                                                                  |
| `the command could not start (program-not-found): ...`                             | The program is not in the image or in the `PATH`. For shell commands, use `sh -c`.                                                                                         |
| `rate limit exceeded; retry in ... s`                                              | There were too many failed attempts with an API key. Check the key, wait, and then try again.                                                                              |

## Sync and download

| Message                                                                  | Cause and fix                                                                                                |
| ------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------ |
| `the local directory is not in a Git working tree`                       | `sync` works only in a Git repository. For a new directory, run `git init`. You do not have to commit files. |
| `sandrun: sync needs git on the local machine`                           | Install Git, and make sure that it is on the `PATH`.                                                         |
| `another sync runs in this dev session (the sync lock exists); ...`      | Wait for the other `sync`. If none runs, add `--force`.                                                      |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | Add the file to `.gitignore`, or download it in the session with a command.                                  |
| `paths differ only in case, and the guest file system ignores case: ...` | Rename one of the files. macOS cannot save both.                                                             |
| A file is missing in the workspace                                       | Git ignores it, or it is in a submodule. `git status --ignored` shows ignored files.                         |
| `the guest path ... does not exist`                                      | Relative paths start at the workspace path. Check the file with `sandrun session exec <session-id> -- ls`.   |

## MCP server

| Problem                                           | Cause and fix                                                                                                                                                                          |
| ------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| The agent does not find `sandrun`                 | Use the full path of the program in `command`.                                                                                                                                         |
| Tools return `unauthenticated: not signed in`     | The agent did not pass `SANDRUN_API_KEY` to the server. Check `env` or `env_vars` in the [configuration](/guide/sandrun/mcp), and start the agent in a terminal that has the variable. |
| `exec` returns the variable name in `missing_env` | The variable of `--pass-env` is not set in the environment of the server.                                                                                                              |
| `transfer_status` returns `not_found`             | The server was restarted, or the transfer is too old. Start the `sync` or `download` again.                                                                                            |

## Get help

If the problem continues, open an issue in the [Delino repository on GitHub](https://github.com/delinoio/mono/issues). Give the version of the CLI, the ID of the request or runner, and the time. The **Runners** page and `sandrun session get` show the IDs. Do not include keys or secret output.
