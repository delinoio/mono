# CLI reference

Use the `delino sandrun` command to work with dev sessions from a terminal or a script. The Delino CLI also includes the [MCP server](/guide/sandrun/mcp) for coding agents.

## Install and update

Download the file for your system from the [Delino CLI releases](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). It also contains the [OwnSand](/guide/ownsand/cli), [SandCrew](/guide/sandcrew) and [SandFlow](/guide/sandflow) commands.

| System  | Files                                                  |
| ------- | ------------------------------------------------------ |
| Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
| macOS   | `delino-darwin-amd64`, `delino-darwin-arm64`           |
| Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

Each release also contains `SHA256SUMS`. On Linux, check the download in the same directory:

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

On macOS, use `shasum -a 256 --ignore-missing -c SHA256SUMS`.

Then install the file. On Linux and macOS:

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

The CLI does not update itself. To update it, install the file of a newer release. To remove it, delete the file and the configuration directory.

## Authentication

The CLI needs a [personal API key](/guide/sandrun/organization) in the environment variable `SANDRUN_API_KEY`. There is no flag for the key, because other users of the computer can read command lines.

A personal API key works only for `delino sandrun session` and `delino mcp`. All other commands that read or change data need a sign-in with `delino login`. This sign-in needs an application ID that Delino does not publish in this version, so `delino login` stops with this error:

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

Use the [console](https://console.delino.io/products/sandrun) for these tasks:

| Commands                      | Page in the console                                      |
| ----------------------------- | -------------------------------------------------------- |
| `org list`                    | The organization switcher and **Settings** → **Members** |
| `org-settings`                | **SandRun** → **Settings**                               |
| `github`                      | **Integrations**                                         |
| `profile`                     | **Runner profiles**                                      |
| `request`, `runner`, `status` | **Requests**, **Runners**, **Overview**                  |
| `api-key`                     | **API keys**                                             |

## Select the organization

Copy the organization ID from **OwnSand** → **Settings**. SandRun uses the same ID. The name in the URL is a slug, not the ID.

The CLI uses the first of these values:

1. the flag `--org <organization-id>`
2. the environment variable `SANDRUN_ORG`
3. the ID that `delino sandrun org use <organization-id>` saved

With an API key, use the organization in which you created the key. For any other organization, the CLI shows `not_found: organization not found`.

## Global flags

| Flag                  | Effect                                                                    |
| --------------------- | ------------------------------------------------------------------------- |
| `--org <id>`          | Selects the organization.                                                 |
| `--output text\|json` | Selects the output format. The default is `text`.                         |
| `--no-color`          | Turns off colors.                                                         |
| `--verbose`           | Writes debug logs to standard error.                                      |
| `--api-url <url>`     | Uses another API address. The default is `https://sandrun.api.delino.io`. |

You can write global flags before or after the command. In commands with a `--` separator, write them before it.

## Session commands

| Command                                                                     | Function                                                                            |
| --------------------------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| `delino sandrun session profiles`                                           | Lists the runner profiles for dev sessions.                                         |
| `delino sandrun session create [flags] <profile-name>`                      | Creates a session and prints it.                                                    |
| `delino sandrun session wait [flags] <session-id>`                          | Waits until the session runs or ends.                                               |
| `delino sandrun session list [flags]`                                       | Lists your sessions that have not ended.                                            |
| `delino sandrun session get <session-id>`                                   | Prints one session.                                                                 |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | Copies a Git working tree into the workspace. The default is the current directory. |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | Runs a command.                                                                     |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | Shows the output and the result of a command that `exec` started.                   |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | Copies a file or directory to your computer.                                        |
| `delino sandrun session pause <session-id>`                                 | Pauses a session.                                                                   |
| `delino sandrun session resume <session-id>`                                | Puts a paused session in the queue to continue it.                                  |
| `delino sandrun session delete <session-id>`                                | Deletes a session, or cancels it while it waits.                                    |

| Command  | Flag                         | Default   | Effect                                               |
| -------- | ---------------------------- | --------- | ---------------------------------------------------- |
| `create` | `--label <text>`             | —         | A name for display, at most 100 characters           |
| `create` | `--client-request-id <uuid>` | —         | A UUID v7 that makes a retry return the same session |
| `create` | `--wait <duration>`          | no wait   | Waits for the session to run or end                  |
| `wait`   | `--timeout <duration>`       | no limit  | Stops waiting after this time                        |
| `list`   | `--all`                      | off       | Includes the sessions of other members               |
| `list`   | `--include-ended`            | off       | Includes sessions that have ended                    |
| `sync`   | `--force`                    | off       | Removes the lock of a `sync` that stopped            |
| `exec`   | `--cwd <directory>`          | workspace | The directory of the command                         |
| `exec`   | `--env KEY=VALUE`            | —         | An environment variable. You can repeat the flag.    |
| `exec`   | `--timeout <duration>`       | no limit  | Stops the command after this time                    |
| `attach` | `--stdout-offset <bytes>`    | `0`       | The first byte of standard output to show            |
| `attach` | `--stderr-offset <bytes>`    | `0`       | The first byte of standard error to show             |

A duration is a number with a unit, such as `30s`, `10m`, `2h` or `1h30m`. For days, use a whole number, such as `2d`.

[Dev sessions](/guide/sandrun/dev-sessions) explains how to use the commands.

## Other commands

| Command                                             | Function                                                                                                          |
| --------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `delino mcp [--service <name>] [--pass-env <name>]` | Starts the [MCP server](/guide/sandrun/mcp).                                                                      |
| `delino mcp install claude-code\|codex\|opencode`   | Registers the Delino MCP server in the selected client.                                                           |
| `delino sandrun org use <organization-id>`          | Saves the default organization. With an API key, the CLI saves the ID without checking it.                        |
| `delino sandrun version`                            | Prints the version.                                                                                               |
| `delino sandrun help`                               | Lists all commands. For the flags of one command, use `--help`, for example `delino sandrun session exec --help`. |

## Environment variables

| Variable            | Use                                                 |
| ------------------- | --------------------------------------------------- |
| `SANDRUN_API_KEY`   | The personal API key                                |
| `SANDRUN_ORG`       | The organization ID                                 |
| `SANDRUN_API_URL`   | The API address, the same as `--api-url`            |
| `DELINO_CONFIG_DIR` | Overrides the shared Delino configuration directory |
| `NO_COLOR`          | Turns off colors                                    |

By default, the CLI saves the selected organization in `~/.config/delino/sandrun/config.json` on Linux, `~/Library/Application Support/delino/sandrun/config.json` on macOS, and `%AppData%\delino\sandrun\config.json` on Windows. If you set `DELINO_CONFIG_DIR`, the CLI saves it in `$DELINO_CONFIG_DIR/sandrun/config.json`. The CLI does not save the API key.

## Exit codes

| Code  | Meaning                                                                |
| ----- | ---------------------------------------------------------------------- |
| `0`   | Success                                                                |
| `1`   | The operation failed, or a session was not running when the wait ended |
| `2`   | The command line is invalid                                            |
| `130` | You interrupted `exec` or `attach`                                     |

In text format, `session exec` and `session attach` exit with the exit code of the command, or with one of these codes:

| Code      | Meaning                                                                      |
| --------- | ---------------------------------------------------------------------------- |
| `124`     | `--timeout` stopped the command.                                             |
| `125`     | The session ended before the command.                                        |
| `127`     | The command could not start, for example because the program does not exist. |
| `128` + n | Signal n ended the command.                                                  |
| `255`     | The connection failed, or a part of the output was lost.                     |

A command can also return these codes itself. To get the exact result in a script, use the JSON format.

## JSON output

With `--output json`, each command prints JSON to standard output. Errors go to standard error as text.

Lists have one field with an array:

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` and `session attach` print one object in each line. In this format, the CLI exits with `255` after a `stream_error` or if a part of the output was lost. Otherwise, it exits with `0` after a final result. Read `exit_code` for the result of the command.

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| Event              | Meaning                                                                                     |
| ------------------ | ------------------------------------------------------------------------------------------- |
| `started`          | The command started.                                                                        |
| `stdout`, `stderr` | A part of the output in `data`, with its position in `offset`                               |
| `output_truncated` | A part of the output is no longer available.                                                |
| `exited`           | The command ended, with `exit_code` or `signal`, and `timed_out`.                           |
| `failed`           | The command could not start. `reason` and `message` give the cause.                         |
| `sandbox_ended`    | The session ended before the command.                                                       |
| `stream_error`     | The connection failed, but the command may still be running. Use `attach` with the offsets. |
