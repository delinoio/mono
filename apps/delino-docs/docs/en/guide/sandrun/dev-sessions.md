# Dev sessions

A dev session is a sandbox for one user. You copy your working files into it, run builds and tests on another system, and download the results. For example, you can test a macOS build from a Linux computer.

You use dev sessions with the [CLI](/guide/sandrun/cli), the [MCP server](/guide/sandrun/mcp) for coding agents or the [Go SDK](/guide/sandrun/go-sdk). In the console, you can list, pause, resume and delete sessions, but you cannot see their commands, output or files.

SandRun dev sessions remain supported for compatibility. For new development workflows, use [OwnSand sandboxes](/guide/ownsand/sandboxes) directly, [SandCrew sessions](/guide/sandcrew) or [SandFlow workflows](/guide/sandflow).

## Before you start

- An admin must create a runner profile with the workload kind **Dev session**. Its image must contain the tools of your project. See [Runner profiles](/guide/sandrun/profiles) and [Runner images](/guide/sandrun/images).
- You need the Delino CLI and a personal API key. The [Quickstart](/guide/sandrun/quickstart) explains both.
- `sync` needs `git` on your computer and a directory in a Git repository.

The examples use the profile `macos-dev` with the workspace path `/Users/Shared/work`.

## Create a session

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

`session profiles` lists the profiles with their system, resources, workspace path and time limits. `session create` prints the session with its `dev_session_id` and its state.

- Without `--wait`, the command returns immediately, and the session is usually still in the queue.
- With `--wait`, the command returns when the session runs or ends, or after the given time. It exits with `1` if the session is not running by then. A session that is still waiting stays in the queue. To wait again, run `delino sandrun session wait --timeout 10m <session-id>`.
- The label is only for display and has at most 100 characters.
- To retry without creating a second session, for example after a lost connection, pass a UUID v7 as `--client-request-id` on the first attempt and on each retry. A retry with the same ID, profile and label returns the first session. SandRun rejects the ID with a different profile or label.

A session has these states:

| State           | Meaning                                                                                                                      |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `queued`        | The session is waiting for free capacity on a device.                                                                        |
| `starting`      | SandRun is preparing the sandbox.                                                                                            |
| `running`       | You can run commands and copy files.                                                                                         |
| `pausing`       | SandRun is pausing the session.                                                                                              |
| `paused`        | The session is paused. It keeps its files and processes, but you cannot run commands or copy files.                          |
| `resume-queued` | You resumed the session, and it is waiting until its device can continue it.                                                 |
| `resuming`      | The session is continuing.                                                                                                   |
| `ended`         | You deleted the session, or it reached a time limit.                                                                         |
| `canceled`      | The session was deleted before it started or its profile was removed.                                                        |
| `expired`       | The session waited longer than the maximum queue wait.                                                                       |
| `failed`        | The sandbox could not start, no device can run the profile, a paused session could not be restored, or the sandbox was lost. |

`delino sandrun session get <session-id>` shows the state in the form `REQUEST_STATE_RUNNING`. For a session that has ended, `end_reason` gives the cause. [Queue and runners](/guide/sandrun/queue) explains all reasons.

## Copy your files into the session

Open the repository and run:

```sh
delino sandrun session sync <session-id>
```

To copy another directory, add its path after the session ID. The content of the directory goes into the workspace path of the profile. Use one local directory for each session. If you copy a second directory, `sync` deletes the files from the first one.

SandRun copies the files that Git tracks and the untracked files that Git does not ignore. The next `sync` sends only the changes.

| Item                                            | What sync does                                                                  |
| ----------------------------------------------- | ------------------------------------------------------------------------------- |
| Changed and new files                           | Copies them. You do not have to commit them first.                              |
| Files that you deleted locally                  | Deletes them in the workspace.                                                  |
| Ignored files, such as `.env` or `node_modules` | Does not copy them.                                                             |
| The `.git` directory                            | Does not copy it, so Git commands in the workspace do not find your repository. |
| Submodules and nested repositories              | Skips them with a warning. A script in the session must download them.          |
| Files that a command created in the workspace   | Keeps them, for example build output.                                           |
| Copied files that a command changed             | Does not restore them until you change the local file.                          |
| Symbolic links                                  | Creates links.                                                                  |
| Executable permission                           | Keeps it.                                                                       |

One `sync` can copy at most 100 MiB for each changed file and 2 GiB for all changed files together. If a file is too large, `sync` copies nothing and lists the file.

A macOS guest does not distinguish between names that differ only in case. If two paths would have the same name there, `sync` stops before it copies anything.

Only one `sync` can run in a session at a time. If you stop a `sync` and the next one reports a lock, run `delino sandrun session sync --force <session-id>`. Do this only when no other `sync` is running.

## Run commands

Write the command after `--`:

```sh
delino sandrun session exec <session-id> -- make test
```

The command starts in the workspace. Its output goes to your terminal, and the CLI exits with the exit code of the command.

| Flag                | Effect                                                                                     |
| ------------------- | ------------------------------------------------------------------------------------------ |
| `--cwd <directory>` | Starts the command in another directory: an absolute path, or a path in the workspace      |
| `--env KEY=VALUE`   | Sets an environment variable. You can use the flag more than once.                         |
| `--timeout 10m`     | Stops the command after this time. The CLI then exits with `124`. The default is no limit. |

SandRun starts the program directly, without a shell. For pipes, variables or more than one command, start a shell:

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

Notes:

- Commands run as `root` in Linux and macOS guests.
- A command gets no standard input. Programs that ask for input do not work, so use their non-interactive options, for example `--yes`.
- **Warning:** Other users of your computer can see the values of `--env` in the process list. The [MCP server](/guide/sandrun/mcp) can pass variables without this risk.
- The command, its variables and the directory together can be at most 256 KiB.

### Commands that run for a long time

A command does not depend on your terminal. When you press Ctrl-C, or when the connection breaks, the command continues in the sandbox. After Ctrl-C, the CLI prints the command that reconnects to the output:

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

`attach` shows the output from the given positions and exits with the command's exit code. The sandbox keeps the last 8 MiB of standard output and of standard error, until 10 minutes after the command ends. If a part is no longer available, the CLI prints a warning and exits with `255`.

To stop a command, use `--timeout`, stop the process with another `exec`, or delete the session.

## Download results

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

The first path is in the guest: an absolute path, or a path in the workspace. The second path is on your computer. You can download a file or a directory. The content of a guest directory becomes the content of the local directory.

**Warning:** If the local path exists, the download replaces it. A local directory is replaced completely, not merged.

When you download a directory, SandRun keeps the working files and Git history and removes guest Git settings and hooks. The command warns when it changes a Git directory. Guest remote URLs and branch tracking settings are removed. You cannot download a Git config or hooks path directly.

The limits are 500 MiB for each file and 2 GiB in total. To download more, compress or split the files in the session.

## Pause and resume the session

```sh
delino sandrun session pause <session-id>
```

Pausing keeps the files and the running commands of the session. The commands continue when you resume it:

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

In the console, select **Pause** or **Resume** on the **Dev sessions** page. Only the owner of a session can pause and resume it.

- Both commands return immediately. You can resume the session when its state is `paused`.
- A resumed session waits in the queue with the priority and the maximum queue wait of its profile. It can continue only on the device that holds its sandbox.
- If the maximum queue wait ends first, the session is `paused` again, and you can run `resume` again. `wait` does not end while the session is `paused`, so set `--timeout`.
- The **Idle TTL** does not run while the session is paused, but the **Maximum TTL** does.
- A paused session still counts toward the limit of sessions per user. With the default settings of the device agent, it also keeps its vCPUs and memory on the device, and it does not survive a restart of the device or the agent. See [Pause and resume in OwnSand](/guide/ownsand/sandboxes#pause).

## Delete the session

```sh
delino sandrun session delete <session-id>
```

This deletes all files and stops all running commands in the session. You can also select **Delete** on the **Dev sessions** page of the console.

If you do not delete the session, OwnSand deletes it when it reaches one of the profile's limits:

- the **Idle TTL**, if no command runs and nobody copies files during that time
- the **Maximum TTL** after the sandbox was created, even if a command is running or the session is paused. A profile can have no maximum TTL.

A session does not end when you close the terminal. To see your sessions, run `delino sandrun session list`. You cannot extend the time limits of a session.

## Who can use a session

| Action                                              | Session owner | Organization owner and admin | Other members |
| --------------------------------------------------- | ------------- | ---------------------------- | ------------- |
| Run commands, copy and download files               | Yes           | No                           | No            |
| Pause and resume the session                        | Yes           | No                           | No            |
| See the session, its label, its state and its owner | Yes           | Yes                          | Yes           |
| Delete the session                                  | Yes           | Yes                          | No            |

`delino sandrun session list --all` shows the sessions of all members. An admin can limit the number of sessions per user in **Settings**. When you reach it, `session create` fails with `the per-user dev session limit of the organization is reached`.

## Example: test a Linux build from a Mac

This Bash script creates a session, runs the tests, downloads the report and always deletes the session. It needs `jq`.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## Next steps

- [MCP server](/guide/sandrun/mcp) gives a coding agent the same functions.
- [CLI reference](/guide/sandrun/cli) lists all exit codes and the JSON output.
