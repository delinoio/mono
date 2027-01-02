# MCP server

The Delino CLI includes a Model Context Protocol (MCP) server. With it, a coding agent on your computer can create a [dev session](/guide/sandrun/dev-sessions), copy your files, and build and test on another system. For example, an agent on Linux can run the macOS tests.

`delino mcp` runs as a local process of the agent and uses standard input and output. It opens no network port.

SandRun dev sessions remain supported for compatibility. For new development workflows, use [OwnSand sandboxes](/guide/ownsand/sandboxes) directly, [SandCrew sessions](/guide/sandcrew) or [SandFlow workflows](/guide/sandflow).

Replace old server entries with one `delino` entry. Use `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` or `--service sandrun` to restrict access. By default, Gateway is read-only and each Sand service is enabled when an organization is selected.

The client sees two tools. Pass a JavaScript function as `code` to `search` to find operations or to `execute` to call them. Each script runs in a fresh sandbox. Submit changes that need approval separately.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## Before you start

1. Install the CLI and create a personal API key, as the [Quickstart](/guide/sandrun/quickstart) explains.
2. Make sure that `delino sandrun session profiles` lists a profile with the tools of your project.
3. Set `SANDRUN_API_KEY` in the terminal from which you start the agent. In Bash:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   The [Quickstart](/guide/sandrun/quickstart) shows the commands for zsh and PowerShell.

Do not write the key into a configuration file that you commit.

## Configure Claude Code

Create the file `.mcp.json` in the root of the project. Claude Code replaces `${SANDRUN_API_KEY}` with the value from its environment, so you can commit the file.

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Start Claude Code and approve the server. `/mcp` shows its state.

## Configure Codex

Add this table to `~/.codex/config.toml`, or to `.codex/config.toml` in the project. `env_vars` lets Codex pass the variable to the server.

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Codex stops a tool call after 60 seconds by default. The SandRun tools return after at most 50 seconds, so you do not have to change `tool_timeout_sec`. `/mcp` in Codex shows the state of the server.

## Configure Cursor

Create `.cursor/mcp.json` in the project, or `~/.cursor/mcp.json` for all projects:

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

Start Cursor from a terminal that has the variable, or set the variable for your user account.

## Configure another agent

Any MCP client that starts local servers can use SandRun. The command is `delino mcp`. If you saved the organization with `delino sandrun org use`, you can omit `--org`.

On Windows, use the full path to `delino.exe` if the agent does not find the command.

## Options

| Option              | Effect                                                                                                                                                                                                     |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | Organization ID for the selected Sand services. Without it, each service uses its own organization variable (`OWNSAND_ORG`, `SANDCREW_ORG`, `SANDFLOW_ORG` or `SANDRUN_ORG`), then its saved organization. |
| `--service <name>`  | Restricts the server to one service (`gateway`, `ownsand`, `sandcrew`, `sandflow` or `sandrun`), or `all` (default).                                                                                       |
| `--pass-env <name>` | Passes an environment variable of the server to every command in a SandRun session. You can use the option more than once.                                                                                 |
| `--verbose`         | Writes more logs to standard error.                                                                                                                                                                        |

To register the server automatically in a supported client, run `delino mcp install claude-code`, `delino mcp install codex` or `delino mcp install opencode`.

Use `--pass-env` for secrets that a build needs, for example `--pass-env NPM_TOKEN`. The variable must also be in the environment of the server, so add it to `env` or `env_vars` in the configuration. The agent cannot select other variables, and the tool results do not contain the value. However, if a command prints the value, the agent sees it.

## Tools

All tools use the organization of the server. A call waits at most 50 seconds. If the work takes longer, it continues, and the agent asks for the state again.

| Tool              | Arguments                                                                                             | Result                                                                                  |
| ----------------- | ----------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                     | The dev session profiles: name, guest system, resources, workspace path and time limits |
| `create_session`  | `profile`, `label`, `client_request_id` (the last two are optional)                                   | The session ID and the state. It does not wait.                                         |
| `wait_session`    | `session_id`, `wait_seconds` (optional)                                                               | The state when the session runs or ends, or after the wait                              |
| `list_sessions`   | `include_ended` (optional)                                                                            | Your own sessions                                                                       |
| `get_session`     | `session_id`                                                                                          | One session                                                                             |
| `delete_session`  | `session_id`                                                                                          | The final state                                                                         |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds` (the last three are optional)                     | The numbers of copied, deleted and skipped files, or a `transfer_id`                    |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds` (the last four are optional) | The exit code and the output, or `running: true` with an `exec_id`                      |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds` (optional)                  | The output from the given positions, and the exit code if the command has ended         |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds` (optional)                                   | The local path and the numbers of files and bytes, or a `transfer_id`                   |
| `transfer_status` | `transfer_id`, `wait_seconds` (optional)                                                              | The progress or the result of a `sync` or `download`                                    |

- `wait_seconds` is a whole number from 0 to 50. The default is 50.
- `command` is a list with the program and its arguments, for example `["npm", "test"]`. For pipes or variables, the agent starts a shell: `["sh", "-c", "npm test | tail"]`.
- `client_request_id` is a UUID v7. When the agent repeats `create_session` with the same ID, profile and label, it gets the first session instead of a second one.
- `timeout_seconds` stops the command after this time. The default is no limit.
- `local_path` is relative to the directory in which the server runs, which is usually the root of the project. `sync` uses this directory if you omit the argument.
- `exec` returns the first 8 KiB and the last 24 KiB of new output. The `omitted` field gives the positions of the rest, which `exec_output` can read.
- A session runs one `sync` at a time. While one is active, another `sync` call for the session fails with `failed_precondition`, even with `force`. The error message gives the `transfer_id` of the active `sync`, which the agent can pass to `transfer_status`.

The rules and limits for files and commands are the same as for [dev sessions](/guide/sandrun/dev-sessions).

## Example: fix a macOS test from Linux

You ask the agent on your Linux computer:

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

The agent does these steps:

1. `create_session` with the profile `macos-dev`, and then `wait_session` until the state is `running`.
2. `sync` to copy your working files. You do not have to commit them first.
3. `exec` with `["make", "test-keychain"]`. The result shows the failure:

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. It changes the code on your computer, calls `sync` again, and repeats the test. `sync` sends only the changed files.
5. `download` copies a result, if you need one.
6. `delete_session` when the test passes.

If you use this workflow often, describe it in the project's instructions file, such as `CLAUDE.md` or `AGENTS.md`. Name the profile and the commands, and tell the agent to delete the session.

## When the agent stops

Dev sessions do not depend on the MCP server. If the agent or its server stops, the session continues until somebody deletes it or a time limit ends it. In a new conversation, the agent can find it with `list_sessions`. The MCP server has no tools to pause or resume a session. Use the [CLI](/guide/sandrun/cli) or the console.

A `sync` or `download` that is still active stops with the server. The next `sync` sends the missing files.

## Security

- The agent acts as you in the organization, but only for dev sessions. It cannot change profiles, members or integrations.
- The agent can upload all files that `sync` selects, and it can write downloads to any local path that your user account can write to.
- Create a separate API key for each computer or agent, with an expiry date. Then you can revoke one key without affecting the others.

## Next steps

- [Dev sessions](/guide/sandrun/dev-sessions)
- [Troubleshooting](/guide/sandrun/troubleshooting)
