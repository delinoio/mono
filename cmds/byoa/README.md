# BYOA by Delino

BYOA ("Bring Your Own Agent") runs an installed coding agent with its user's login. An application uses it to offer Codex, Claude Code, Grok, Antigravity or OpenCode without an agent or API key of its own.

BYOA is not an agent. It finds the installed program, starts it, converts its messages to one protocol and shows its permission requests.

The [BYOA guides](https://docs.delino.io/guide/byoa) describe how to install, use and integrate it.

## Agents

| Agent           | Name          | Minimum version | Login with `byoa login` | Login with the agent  |
| --------------- | ------------- | --------------- | ----------------------- | --------------------- |
| OpenAI Codex    | `codex`       | 0.160.0         | Browser or device code  | `codex login`         |
| Claude Code     | `claude-code` | 2.1.300         | No                      | `claude auth login`   |
| Grok Build      | `grok`        | 1.0.116         | Device code             | `grok login`          |
| Antigravity CLI | `antigravity` | 1.6.4           | Browser                 | `agy login`           |
| OpenCode        | `opencode`    | 1.19.0          | No                      | `opencode auth login` |

BYOA itself never downloads, updates or changes an agent, and it never reads a credential. In a terminal, install the agents yourself. In an application, the application developer installs them.

## Use the command

```sh
byoa status
byoa login grok
byoa run --agent claude-code "Explain this repository"
```

`byoa run` asks before any action that needs permission. Without a terminal, it rejects the action. `--auto-approve` lets the agent act without asking.

`byoa run` and `byoa serve` hide persistent Codex approval options by default. `--allow-codex-persistent-rules` lets a user select an option that permanently approves a command prefix across Codex sessions and projects, including commands with extra arguments.

Applications that start `byoa serve` can pass `--deny-codex-persistent-rules` to require a compatible executable and keep these options off. An older executable exits before serving requests.

`byoa run` prints the session ID. Continue the conversation with `--session <ID>` in the same directory.

## Use it in an application

As the application developer, you install `byoa` and the agents for your application, for example by shipping `byoa` in the application bundle and installing the agent from your setup screen. Your users do not have to install them. In a Tauri application, set the paths with `command_path` and `agent_path`.

- `byoa serve --stdio` serves the [protocol](https://docs.delino.io/guide/byoa/protocol) on stdin and stdout.
- [`tauri-plugin-byoa`](https://docs.delino.io/guide/byoa/tauri) and `@delino/byoa-tauri` connect a Tauri application to the command.
- [`@delino/byoa-react`](https://docs.delino.io/guide/byoa/react-components) provides the list of agents with their setup and login, and a view of each run with its permission requests.
- The [Go packages](https://docs.delino.io/guide/byoa/go) `agent`, `codex`, `claude` and `acp` run the agents in a Go program.

Download `byoa` for Linux, macOS or Windows from the [GitHub Releases](https://github.com/delinoio/mono/releases) named `byoa@<version>`, and check the file with `SHA256SUMS`. You can also build the command from a checkout of the repository:

```sh
go build -o byoa ./cmds/byoa
```

## Release

The `byoa` command is released on GitHub Releases as `byoa@<version>`. To release it, add a changeset that names `byoa` and run the Deploy workflow. The [release section](../../docs/cmds-byoa-foundation.md#release) of the command contract lists the platforms and files.

The packages `@delino/byoa-protocol`, `@delino/byoa-react` and `@delino/byoa-tauri` are released on npm and share one version. To release them, add a changeset that names the changed packages and run the Deploy workflow. See [npm packages](../../docs/repository-workflow-contract.md#npm-packages).

The Rust crate is not on crates.io. An application adds it as a Git dependency with a `byoa@<version>` tag, as the [Tauri guide](https://docs.delino.io/guide/byoa/tauri) shows. How to distribute the crate is an [open decision](../../docs/project-byoa.md#open-decisions).

To build the command with a version number, run this command at the root of a checkout:

```sh
go build -trimpath -ldflags "-X github.com/delinoio/mono/cmds/byoa/internal/version.Version=0.1.0" -o byoa ./cmds/byoa
```

A distribution of the command must contain `LICENSE`, `NOTICE`, the license of the Go toolchain and the licenses of the linked Go modules. Each GitHub Release has these files.

## Security

- An agent works with your permissions. The working directory is not a sandbox.
- When permission requests are on, the agent decides what needs permission. Each agent runs some actions without asking, for example reading files or running commands that your own configuration allows.
- An agent also loads the project's configuration from the working directory. Open only projects that you trust.

BYOA is not affiliated with OpenAI, Anthropic, xAI, Google or the OpenCode project. If you ship an application that runs one of these agents, read its vendor's terms. For Claude Code, see [Legal and compliance](https://code.claude.com/docs/en/legal-and-compliance).

License: [Apache-2.0](LICENSE).
