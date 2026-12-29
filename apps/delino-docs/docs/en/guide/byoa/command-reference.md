# Command reference

This page lists the commands, flags, exit codes and environment variables of `byoa`. For the usual tasks, see [Command line](/guide/byoa/command-line).

`byoa <command> --help` prints the flags of a command. Flags can be before or after the arguments. `--flag value` and `--flag=value` mean the same. After `--`, everything is an argument.

The agent names are `codex`, `claude-code`, `grok`, `antigravity` and `opencode`.

## Flags of all commands

These flags work with `status`, `login`, `logout`, `run` and `serve`:

| Flag                          | Default                             | Purpose                                                                                         |
| ----------------------------- | ----------------------------------- | ----------------------------------------------------------------------------------------------- |
| `--agent-path <agent>=<path>` | [Search](/guide/byoa/agents#search) | Uses this executable for the agent. The path must be absolute. Repeat the flag for more agents. |
| `--log-level <level>`         | `warn`, and `info` for `serve`      | The log level on stderr: `debug`, `info`, `warn` or `error`.                                    |

## byoa status

```sh
byoa status [--json]
```

Prints one line for each agent with its name, version and state.

| Flag     | Default | Purpose                                                                                    |
| -------- | ------- | ------------------------------------------------------------------------------------------ |
| `--json` | Off     | Prints one JSON object with the [status of each agent](/guide/byoa/protocol#agent-status). |

The exit code is 0 even when no agent is ready.

## byoa login

```sh
byoa login [--device-code] <agent>
```

Starts the agent's login, prints the page address or the code on stderr, and waits for the login to finish.

| Flag            | Default                       | Purpose                                                      |
| --------------- | ----------------------------- | ------------------------------------------------------------ |
| `--device-code` | Off. Grok always uses a code. | Logs in with a one-time code. Works with `codex` and `grok`. |

For `claude-code` and `opencode`, the command fails and prints the agent's own login command.

## byoa logout

```sh
byoa logout <agent>
```

Logs the agent out for all programs that use the same installation. It works with `codex`, `grok` and `antigravity`. It does not ask for confirmation.

## byoa run

```sh
byoa run [flags] <prompt>
```

Runs one turn. The answer goes to stdout, and everything else goes to stderr. Several arguments become one prompt, with spaces between them. With `-` as the prompt, the command reads stdin to its end.

| Flag                             | Default               | Purpose                                          |
| -------------------------------- | --------------------- | ------------------------------------------------ |
| `--agent`                        | `codex`               | The agent.                                       |
| `--dir`                          | The current directory | The working directory. The path can be relative. |
| `--model`                        | The agent's default   | The agent's name for the model.                  |
| `--session`                      | A new session         | Continues the session with this ID.              |
| `--auto-approve`                 | Off                   | Lets the agent act without asking.               |
| `--allow-codex-persistent-rules` | Off                   | Offers persistent Codex command approvals.       |
| `--no-color`                     | Off                   | Prints no colors.                                |

`byoa` asks for permission only when stdin and stderr are terminals and stdin does not hold the prompt. Otherwise, it rejects the request. If the agent offers no option to reject it, `byoa` stops the run with an error.

With `--allow-codex-persistent-rules`, you can approve the full command prefix shown in the option. Codex saves the approval permanently for all its sessions and projects, including matching commands with extra arguments.

`byoa` removes control characters from an agent's text before printing it. When a description has several lines, each line after the first starts with `|`.

## byoa serve

```sh
byoa serve --stdio [flags]
```

Serves the [protocol](/guide/byoa/protocol) to an application on stdin and stdout, until stdin closes.

| Flag                             | Default                 | Purpose                                                                                                                |
| -------------------------------- | ----------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `--stdio`                        | Required                | Uses stdin and stdout.                                                                                                 |
| `--allow-dir <directory>`        | None. No run can start. | Allows runs in this directory and its subdirectories. The path must be absolute. Repeat the flag for more directories. |
| `--allow-auto-approve`           | Off                     | Allows runs that act without asking.                                                                                   |
| `--allow-codex-persistent-rules` | Off                     | Lets users approve Codex command prefixes permanently.                                                                 |
| `--deny-codex-persistent-rules`  | Off                     | Keeps persistent Codex approvals off and requires an executable that supports the flag.                                |

An older executable rejects either flag before serving requests. Choose one of the two flags when setting the host policy. Passing both produces a usage error.

## byoa version

```sh
byoa version
```

Prints only the version, for example `0.2.6`. `byoa --version` does the same.

## Exit codes {#exit-codes}

| Code | Meaning                                                                                                                               |
| ---- | ------------------------------------------------------------------------------------------------------------------------------------- |
| 0    | The command was successful.                                                                                                           |
| 1    | The command failed. For `run`, this includes a refused request, the agent's own limit, and a turn that ended after a rejected action. |
| 2    | The arguments are wrong, for example an unknown agent name.                                                                           |
| 130  | You stopped the command, for example with Ctrl+C.                                                                                     |

The first Ctrl+C stops the agent and then `byoa`. A second one ends `byoa` immediately.

## Environment variables

| Variable   | Effect                                                |
| ---------- | ----------------------------------------------------- |
| `NO_COLOR` | When it is not empty, `byoa run` prints no colors.    |
| `PATH`     | The first place where `byoa` searches for the agents. |

`byoa` has no configuration file and no variables of its own. It passes its complete environment to the agent, so an agent's own variable, such as `ANTHROPIC_API_KEY`, also works in a run. It adds the agent's directory and the [usual installation directories](/guide/byoa/agents#search) to `PATH`.

BYOA sets the variable `OPENCODE_PERMISSION` or `OPENCODE_CONFIG_CONTENT` for [OpenCode](/guide/byoa/agents#opencode).
