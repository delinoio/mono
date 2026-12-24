# cmds-byoa foundation contract

## Scope

This contract owns the `byoa` command of [`byoa`](project-byoa.md), component `byoa-command`, and its Go packages in `oss/byoa/`:

| Path                  | Content                                                                         |
| --------------------- | ------------------------------------------------------------------------------- |
| `oss/byoa/cmd/byoa/`  | The command                                                                     |
| `oss/byoa/agent/`     | Public package: the `Driver` and `Sink` interfaces, and one package per driver  |
| `oss/byoa/engine/`    | Public package: the policy of the host application, runs and permission answers |
| `oss/byoa/serve/`     | Public package: `byoa serve --stdio`                                            |
| `oss/byoa/internal/`  | Installation search, process control, JSON-RPC, command line and test helpers   |
| `oss/byoa/packaging/` | Release instructions                                                            |

## Runtime and Language

Go, in the root module. The command runs on Linux, macOS and Windows. The packages import no code from `servers/` or `cmds/`.

## Users and Operators

- A desktop application that starts `byoa serve --stdio`.
- A user who runs `byoa` in a terminal.
- A Go program that uses the public packages.

## Interfaces and Contracts

### Commands

| Command                     | Purpose                                                                                   |
| --------------------------- | ----------------------------------------------------------------------------------------- |
| `byoa status`               | Show the installation and the login of each agent. `--json` prints a `ListAgentsResponse` |
| `byoa login <agent>`        | Log in through the vendor. `--device-code` selects the device code                        |
| `byoa logout <agent>`       | Log out for every program that uses the agent                                             |
| `byoa run <agent> <prompt>` | Run one turn. `--dir`, `--model`, `--session` and `--auto-approve` set the run            |
| `byoa serve --stdio`        | Serve the [protocol](protos-byoa-contract.md)                                             |
| `byoa version`              | Print the version                                                                         |

The agent names are `codex`, `claude-code`, `grok` and `opencode`.

- Exit codes: `0` success, `1` failure, `2` wrong arguments and `130` interrupt.
- `serve` takes the [policy of the host application](project-byoa.md#process-and-security-boundary): `--allow-dir <path>` (repeatable) and `--allow-auto-approve`. Without `--allow-dir`, no run can start.
- Every command that uses agents takes `--enable-agent <agent>` for an agent that is off by default, `--agent-path <agent>=<path>` for a program that the user selected, `--log-level` and `--no-color` (also `NO_COLOR`).
- `run` prints the text of the agent, one line for each state of a tool call and each permission request with numbered options. At the end of its input it rejects the open requests. It writes the session ID to stderr.
- The terminal output has no control characters of the agent.

### Installation search

`byoa` uses the first program of this list: the selected path, `PATH`, the installation directories of the vendor and the common directories of package managers. When the user selected a path and no program is there, the agent is not installed. `byoa` does not use another program.

The version comes from `<program> --version`. `byoa` reads it again when the path, the size or the modification time of the program changes. A version that `byoa` cannot read is incompatible.

An agent gets the environment of `byoa`. `PATH` additionally has the directory of the program and the common directories, because an application that the macOS desktop starts has a short `PATH` and a program can be a script that needs an interpreter.

### Engine

- The engine resolves symbolic links in the allowed directories at the start and in the working directory of each run, and then compares the paths.
- A run can start only when no active run uses its session.
- With `PERMISSION_MODE_AUTO_APPROVE`, the engine answers. A driver always sends the permission requests of the agent to the engine and never selects an automatic mode of the agent.
- The options of a permission request are in this order: allow once, allow always, reject once, reject always.
- Progress events of one tool call have at least 200 milliseconds between them, and the last state always arrives. Other states are sent at once.
- One event has at most 256 KiB of text. A tool call has at most 200 KiB of output (the end), 200 KiB of diffs, 64 KiB of paths and 32 KiB of command. These limits keep each JSON line below 4 MiB for every text.

### Drivers

A driver converts the messages of one agent. It is a Go package below `oss/byoa/agent/` with the interface `agent.Driver`.

- A driver declines a request of the agent that is not a permission request, so that the agent never waits for an answer that cannot come.
- An error message of a driver is a fixed text. It never has text of the agent.
- The minimum version of an agent is a version whose messages were checked against the driver.

#### OpenAI Codex

- Command: `codex app-server`, one process for all sessions. Minimum version: 0.172.0.
- Each turn has the approval policy `untrusted`, the reviewer `user` and the sandbox `workspace-write`, whatever the user configured. Codex then asks for each file change and for each command that it does not know as safe.
- The permission requests of a subagent belong to the run that started it.
- A continued session without a `model` gets the model of the configuration of the user, or the default of the model catalog.
- Codex uses its form request also for the permission of an MCP tool call. The driver sends only this kind to the user.
- When the user configured a model provider that needs no OpenAI login, the login state is `LOGIN_STATE_LOGGED_IN` with `ACCOUNT_KIND_OTHER`.

#### Agent Client Protocol

One driver covers the agents with an ACP server in their command. It starts one process for all sessions. It offers the agent no file system and no terminal, and it closes a session in the agent after each run. The agent keeps the session on the disk.

- The driver sends only options with a known kind to the user.
- Some agents end the turn as cancelled when the user rejects an action. The run then ends with `RUN_OUTCOME_COMPLETED`.
- The JSON-RPC error `-32000` means a missing login, and `-32003` means a usage limit.

Grok Build:

- Command: `grok agent --no-leader stdio`. Minimum version: 1.0.45. Version 2, which replaces the Cursor CLI, works in the same way.
- Grok Build can start a session in a mode that approves actions, from its own configuration or from the settings of Claude Code. The driver turns this mode off for each session before the prompt, with the fields `yoloMode` and `autoMode` and with the notification `_x.ai/yolo_mode_changed`.
- Grok Build never asks for reads, for its list of read-only shell commands, and for `mkdir` and `touch`.
- The login, the logout and the account use the `_x.ai/auth/` methods of Grok Build. The login opens the page of the vendor, and Grok Build can also open it itself.

OpenCode:

- Command: `opencode acp`. Minimum version: 2.6.7.
- OpenCode allows every action by default. For a run with `PERMISSION_MODE_ASK`, the driver adds rules through `OPENCODE_CONFIG_CONTENT` that ask for edits, shell commands, web access, access outside the working directory and tools of MCP servers. OpenCode applies them after the configuration of the project.
- The rules would also replace a denial of the user. Thus a run with `PERMISSION_MODE_AUTO_APPROVE` uses a second process without them, and the denials of the user stay active.
- A rule that the user set for an agent other than `build` wins over the added rules.
- The user logs in with `opencode auth login`.

#### Claude Code

- The driver is off by default. `--enable-agent claude-code` turns it on. The [project index](project-byoa.md#agents) gives the reason.
- Command: `claude --print` with JSON messages on stdin and stdout, one process for each run. Minimum version: 2.1.352, the version that was checked.
- The run has the permission mode `default`, whatever the user configured, and Claude Code sends its permission requests to the driver.
- With `--print`, Claude Code shows no trust dialog and would apply the permission rules, the hooks and the MCP servers of a project at once. The run thus loads only the settings of the user (`--setting-sources user`). It also does not read the `CLAUDE.md` files of the project.
- The driver denies the tools that ask the user a question.
- The driver has no login and no logout. The user runs `claude auth login`.
- The line numbers in the diff of an edit start at 1, because Claude Code reports only the changed text.

## Storage

`byoa` stores nothing. The agents store their sessions, settings and credentials.

## Security

- `byoa` opens no network port and reads no credential.
- The [protocol contract](protos-byoa-contract.md#security) lists what a message cannot do.
- `--allow-dir` limits where a run starts. It is not a sandbox.
- `byoa` discards the stderr of an agent.

## Logging

`byoa` writes `log/slog` text records to stderr. The [protocol contract](protos-byoa-contract.md#logging) lists the permitted values. The events are `client_connected`, `request_finished`, `request_rejected`, `message_dropped`, `agent_process_started` and `agent_process_stopped`. The stop reasons are `idle`, `replaced`, `finished`, `cancel_timeout`, `failed`, `shutdown` and `exited`.

## Build and Test

- `go build ./oss/byoa/cmd/byoa` builds the command, and `go test -race ./oss/byoa/...` runs the tests.
- The tests of a driver start the test binary as a fake agent, so they cover the real process handling without an installed agent.
- CI does not run a real agent. Before a change of a driver or of a minimum version, run `byoa run` with the installed agent and check a permission request, a rejection, a continued session and a cancellation. Record the versions and the results in the pull request.

## Dependencies and Integrations

- The generated Go package of the [protocol](protos-byoa-contract.md).
- `internal/semver` and `internal/procgroup` of this repository.
- The programs of the agents, which the user installs.

## Change Triggers

- Update this contract when a command, an option, a limit, the installation search or a driver changes.
- Update the [protocol contract](protos-byoa-contract.md) when the behavior of a message changes.
- Update the [project index](project-byoa.md) when the supported agents, the security boundary or a package changes.

## References

- [project-byoa.md](project-byoa.md)
- [protos-byoa-contract.md](protos-byoa-contract.md)
- [Repository defaults](repository-defaults.md)
- [License contract](repository-license-contract.md)
