# Command reference

This page lists the commands, flags, exit codes and environment variables of `byoa` 0.1.0. For the usual tasks, see [Command line](/guide/byoa/command-line).

`byoa <command> --help` prints the flags of a command. Flags can be before or after the arguments. `--flag value` and `--flag=value` are equal. After `--`, everything is an argument.

The agent names are `codex`, `claude-code`, `grok`, `antigravity` and `opencode`.

## Flags of all commands

These flags work with `status`, `login`, `logout`, `run` and `serve`:

| Flag                          | Default                             | Purpose                                                                                         |
| ----------------------------- | ----------------------------------- | ----------------------------------------------------------------------------------------------- |
| `--agent-path <agent>=<path>` | [Search](/guide/byoa/agents#search) | Uses this executable for the agent. The path must be absolute. Repeat the flag for more agents. |
| `--log-level <level>`         | `warn`, and `info` for `serve`      | The level of the log on stderr: `debug`, `info`, `warn` or `error`.                             |

## byoa status

```sh
byoa status [--json]
```

Prints one line for each agent with its name, version and state.

| Flag     | Default | Purpose                                                                                    |
| -------- | ------- | ------------------------------------------------------------------------------------------ |
| `--json` | Off     | Prints one JSON object with the [status of the agents](/guide/byoa/protocol#agent-status). |

The exit code is 0 also when no agent is ready.

## byoa login

```sh
byoa login [--device-code] <agent>
```

Starts the login of the agent, prints the page or the code on stderr, and waits for the end of the login.

| Flag            | Default                       | Purpose                                                      |
| --------------- | ----------------------------- | ------------------------------------------------------------ |
| `--device-code` | Off. Grok always uses a code. | Logs in with a one-time code. Works with `codex` and `grok`. |

For `claude-code` and `opencode`, the command fails and prints the login command of the agent.

## byoa logout

```sh
byoa logout <agent>
```

Logs the agent out for all programs that use the same installation. It works with `codex`, `grok` and `antigravity`. It does not ask for a confirmation.

## byoa run

```sh
byoa run [flags] <prompt>
```

Runs one turn. The answer goes to stdout, and everything else goes to stderr. Several arguments become one prompt, with spaces between them. The prompt `-` reads stdin to its end.

| Flag             | Default                  | Purpose                                          |
| ---------------- | ------------------------ | ------------------------------------------------ |
| `--agent`        | `codex`                  | The agent.                                       |
| `--dir`          | The current directory    | The working directory. The path can be relative. |
| `--model`        | The default of the agent | The model name of the agent.                     |
| `--session`      | A new session            | Continues the session with this ID.              |
| `--auto-approve` | Off                      | Lets the agent act without asking.               |
| `--no-color`     | Off                      | Prints no color.                                 |

`byoa` asks for a permission only when stdin and stderr are terminals and stdin does not hold the prompt. Otherwise, it rejects the request. When the agent gives no option to reject it, `byoa` stops the run with an error.

`byoa` removes control characters from the text of an agent before it prints the text. When a description has several lines, each further line starts with `|`.

## byoa serve

```sh
byoa serve --stdio [flags]
```

Serves the [protocol](/guide/byoa/protocol) to an application on stdin and stdout, until stdin closes.

| Flag                      | Default                 | Purpose                                                                                                                 |
| ------------------------- | ----------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `--stdio`                 | Required                | Uses stdin and stdout.                                                                                                  |
| `--allow-dir <directory>` | None. No run can start. | Permits runs in this directory and its subdirectories. The path must be absolute. Repeat the flag for more directories. |
| `--allow-auto-approve`    | Off                     | Permits runs that act without asking.                                                                                   |

`byoa serve --help` shows `WARN` as the default of `--log-level`. The real default for `serve` is `info`.

## byoa version

```sh
byoa version
```

Prints only the version, for example `0.1.0`. `byoa --version` does the same.

## Exit codes {#exit-codes}

| Code | Meaning                                                                                                                                    |
| ---- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| 0    | The command was successful.                                                                                                                |
| 1    | The command failed. For `run`, this includes a refused request, the own limit of the agent, and a turn that ended after a rejected action. |
| 2    | The arguments are wrong.                                                                                                                   |
| 130  | You stopped the command, for example with Ctrl+C.                                                                                          |

The first Ctrl+C stops the agent and then `byoa`. A second one ends `byoa` immediately.

## Environment variables

| Variable   | Effect                                                |
| ---------- | ----------------------------------------------------- |
| `NO_COLOR` | When it is not empty, `byoa run` prints no color.     |
| `PATH`     | The first place where `byoa` searches for the agents. |

`byoa` has no configuration file and no variables of its own. It gives its complete environment to the agent, so a variable of the agent, such as `ANTHROPIC_API_KEY`, also works in a run. In `PATH`, it adds the directory of the agent and the [usual installation directories](/guide/byoa/agents#search).

BYOA sets the variables `OPENCODE_PERMISSION` or `OPENCODE_CONFIG_CONTENT` for [OpenCode](/guide/byoa/agents#opencode).
