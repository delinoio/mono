# BYOA

BYOA by Delino ("Bring Your Own Agent") lets a desktop application run a coding agent that the user already has, with that user's own login and plan. It supports Codex, Claude Code, Grok Build, Antigravity CLI and OpenCode.

BYOA is not an agent. It makes no model calls and has no tools or agent loop. It finds the installed agent program, starts it, converts its messages to one protocol and passes its permission requests to the user.

## Who it is for

- **Application developers:** Add a coding agent to a Tauri desktop application without providing your own agent, model account or API key.
- **People who work in a terminal:** Use one `byoa` command to see, log in to and run the agents on your machine.
- **Go and TypeScript developers:** Control the agents from your own program through the protocol or the Go packages.

## Parts

| Part                    | What it does                                                                                         | Where to get it                                    |
| ----------------------- | ---------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| `byoa`                  | The command that finds, logs in to and runs the agents. `byoa serve` serves an application.          | GitHub Releases                                    |
| `tauri-plugin-byoa`     | The Rust plugin that starts `byoa` for a Tauri application and controls what the web content can do. | A Git dependency on the `delinoio/mono` repository |
| `@delino/byoa-tauri`    | The connection between the web content and the Rust plugin.                                          | npm                                                |
| `@delino/byoa-react`    | React hooks and components for setup, login, runs and permission requests.                           | npm                                                |
| `@delino/byoa-protocol` | The message types and the `Transport` interface, for your own client or connection.                  | npm                                                |

In a Tauri application, the parts work together in this order:

```text
React components -> @delino/byoa-tauri -> tauri-plugin-byoa -> byoa serve -> agent
```

## Concepts

- An **agent** is a coding agent program from another vendor, for example `codex` or `claude`. The agent keeps its own login, settings and sessions.
- A **run** is one turn: one prompt, the agent's events and one result.
- A **session** is a conversation. Each run reports a session ID. A later run can use this ID to continue the session.
- A **permission request** is a question that the agent asks before it acts, for example before it runs a command. The user answers it.
- A **policy** defines what the application allows: the directories where a run can start, and whether an agent can act without asking. Only the application's native code sets it.
- A **connection** is one `byoa serve` process that serves one window. Its policy stays the same from start to end.

## Supported platforms

- The `byoa` command runs on Linux, macOS 12 or later, and Windows, on `amd64` and `arm64`.
- The Rust plugin supports only Tauri `3.0.0-alpha.7`, on desktop. It does not support Tauri 2.
- The React package needs React 19. Its default styles need a browser engine with the CSS function `light-dark()`, for example Chromium 123 or Safari 17.5.

## Current limits

- The `byoa` command is at version `0.2.5`, and the npm packages are at version `0.1.4`.
- Mobile applications cannot use the plugin, because they cannot start `byoa`.
- BYOA does not install or update an agent. The React components show the user the installation command.
- BYOA has no field for an API key. An agent that already uses an API key works, and BYOA shows that it uses one.
- BYOA cannot start a login for Claude Code or OpenCode. The user logs in with the agent's own program.
- A prompt is text. You cannot attach images or files.
- BYOA passes only permission requests to the user, not other questions from an agent.
- BYOA does not keep a list of conversations. Your application stores the session IDs that it needs.

BYOA does not need a Delino account. Model usage counts against the user's own plan or API key. All parts are licensed under Apache-2.0.

BYOA is not affiliated with OpenAI, Anthropic, xAI, Google or the OpenCode project.

## Find your task

| Task                                               | Page                                               |
| -------------------------------------------------- | -------------------------------------------------- |
| Build a small Tauri application that runs an agent | [Quickstart](/guide/byoa/quickstart)               |
| Install `byoa` and use it in a terminal            | [Command line](/guide/byoa/command-line)           |
| See what each agent needs and allows               | [Supported agents](/guide/byoa/agents)             |
| Add the plugin and set the policy                  | [Tauri integration](/guide/byoa/tauri)             |
| Put `byoa` in your installer                       | [Ship your application](/guide/byoa/distribution)  |
| Use the complete components                        | [React components](/guide/byoa/react-components)   |
| Build your own interface                           | [React hooks](/guide/byoa/react-hooks)             |
| Change the colors, text or markup                  | [Styles and text](/guide/byoa/customization)       |
| Handle permissions, cancellation and sessions      | [Runs and permissions](/guide/byoa/runs)           |
| Write a client or a connection without Tauri       | [Protocol and transports](/guide/byoa/protocol)    |
| Run an agent from a Go program                     | [Go packages](/guide/byoa/go)                      |
| Look up a command or a flag                        | [Command reference](/guide/byoa/command-reference) |
| Know what is stored and what leaves the machine    | [Security and data](/guide/byoa/security)          |
| Find the cause of an error                         | [Troubleshooting](/guide/byoa/troubleshooting)     |
