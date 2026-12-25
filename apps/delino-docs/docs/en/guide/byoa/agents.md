# Supported agents

BYOA runs five coding agents. This page lists what each agent needs, how the user logs in, when it asks for permission, and which vendor terms you must know.

## Overview

| Agent           | Name in `byoa` | Program    | Minimum version | Login that BYOA starts | Logout with BYOA |
| --------------- | -------------- | ---------- | --------------- | ---------------------- | ---------------- |
| Codex           | `codex`        | `codex`    | 0.160.0         | Browser or device code | Yes              |
| Claude Code     | `claude-code`  | `claude`   | 2.1.300         | None                   | No               |
| Grok Build      | `grok`         | `grok`     | 1.0.116         | Device code            | Yes              |
| Antigravity CLI | `antigravity`  | `agy`      | 1.6.4           | Browser                | Yes              |
| OpenCode        | `opencode`     | `opencode` | 1.19.0          | None                   | No               |

All five agents support permission requests and continued sessions. When BYOA cannot read the version of a program, it does not block the agent.

BYOA uses the existing login of the agent and does not create a separate profile. A login in BYOA is therefore also a login in the terminal, and the other way around.

## Install {#install}

BYOA never installs or updates an agent. These are the commands that the React components show to the user:

| Agent           | macOS and Linux                                                | Windows (PowerShell)                                    | Update             |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## How BYOA finds an agent {#search}

`byoa` uses the first program that it finds, in this order:

1. The path that you select with `--agent-path` or, in a Tauri application, with `agent_path`. A selected path must be absolute. When it does not work, the agent is not installed. `byoa` does not search another place.
2. The directories in `PATH`. `byoa` ignores a program in the current directory.
3. The usual installation directories. A desktop application on macOS does not get the `PATH` of your shell, so this step is important there.

The usual directories are:

- In the home directory: `.local/bin`, `.grok/bin`, `.opencode/bin`, `.bun/bin`, `.volta/bin`, `.npm-global/bin`, `.local/share/mise/shims`, `.asdf/shims`, the default version of fnm, and the installed versions of nvm, with the newest version first.
- On macOS and Linux: `/opt/homebrew/bin`, `/usr/local/bin` and `/home/linuxbrew/.linuxbrew/bin`.
- On Windows: `%APPDATA%\npm`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` and `%LOCALAPPDATA%\agy\bin`.

## When an agent asks for permission {#permissions}

The agent decides which actions need a permission request. BYOA starts each agent in a mode that asks, also when your own settings of the agent select an automatic mode. Each agent still does some actions without a request, for example reading a file.

| Agent           | A run that asks                                                                                                                                              | A run with automatic approval                                                                       |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------- |
| Codex           | Asks before each command that is not a known read. Commands run in the sandbox of Codex, which can write in the working directory and has no network access. | Never asks, and has full access without the sandbox.                                                |
| Claude Code     | Uses the permission mode `default`. The allow and deny rules in your settings stay active.                                                                   | Stays in the same mode. BYOA answers each request with **Allow once**. Your deny rules stay active. |
| Grok Build      | Uses the permission mode `default`. Grok runs a fixed list of commands without a request, for example `ls`, `git status`, `mkdir` and `touch`.               | Stays in the same mode, and BYOA answers each request.                                              |
| Antigravity CLI | Uses the session mode `default`.                                                                                                                             | Stays in the same mode, and BYOA answers each request.                                              |
| OpenCode        | Asks before each action except reads, searches and some internal tools. Reading an `.env` file also asks.                                                    | Uses your own OpenCode rules, and BYOA answers the remaining requests.                              |

[Runs and permissions](/guide/byoa/runs) describes how an application shows and answers the requests.

## Differences between the agents

### Codex

- An account that uses an API key shows `API key`. A model provider that needs no OpenAI login shows as ready.
- When the plan has no usage left, the error can include the time when the limit resets.

### Claude Code

- A session belongs to the directory in which it started. In another directory, a run cannot continue it.
- An "always" answer to a permission request is valid only for the current run. BYOA never changes your Claude Code settings files.
- Claude Code cannot ask the user a question with choices, because BYOA turns off its tool `AskUserQuestion`.
- When a usage limit is reached, the error can include the time when it resets.

### Grok Build

- After a rejected action, Grok ends its turn. The run then has the result "rejected".
- BYOA cannot separate a usage limit from another failure. The run fails with the general error of the agent.

### Antigravity CLI

- The agent opens the browser for the login itself.
- BYOA cannot separate a usage limit from another failure.

### OpenCode {#opencode}

- OpenCode always shows as ready, because it has models that need no login. Add other providers with `opencode auth login`.
- In a run that asks, BYOA sets the general permission rules of OpenCode. An action that you denied in the general rules becomes a permission request. The rules of one OpenCode agent stay active.
- BYOA can make OpenCode 1 and OpenCode 2 ask. For another major version, a run that asks fails as incompatible.
- With OpenCode 2, BYOA adds its rules to the environment variable `OPENCODE_CONFIG_CONTENT`. When the existing value is not valid JSON, the run fails. With OpenCode 1, BYOA replaces the variable `OPENCODE_PERMISSION`.
- BYOA cannot separate a usage limit from another failure.

## Vendor terms {#vendor-terms}

The user has the contract with the vendor of the agent, and an application that runs an agent must follow the terms of that vendor. Read the current terms before you ship. This section is a summary and not legal advice.

### Claude Code

Anthropic publishes its rules in [Legal and compliance](https://code.claude.com/docs/en/legal-and-compliance). At the release of BYOA 0.1.0, they include these points:

- Anthropic does not permit third-party developers to offer the Claude.ai login in their applications, to route requests through the plan credentials of their users, or to handle these credentials. For this reason, BYOA does not start, show or complete a Claude login. It shows the command `claude auth login`, and the user runs it in a terminal.
- Users can log in to the unmodified Claude Code program with their own subscription.
- A product that preinstalls or runs Claude Code must accept the Commercial Terms of Anthropic, must not change the program or its login methods, and must not pay for or resell the use of its users. An exception needs an agreement with Anthropic.
- You can say in plain text that your product runs Claude Code. Do not use the name or the logo as a part of your product, feature or company name.

Do not build your own login button for Claude Code around BYOA.

### Antigravity CLI

Section 6 of the [Antigravity terms](https://antigravity.google/terms) forbids the use of Antigravity credentials in third-party software outside the official program. It permits a third-party user interface that runs the unmodified program through its supported interfaces, for example the Agent Client Protocol. BYOA uses this protocol and the unmodified program.

### Other agents

Read the terms of OpenAI, xAI, the OpenCode project and the model provider that the user configured. BYOA always runs the unmodified program and shows the names of the agents as plain text, without a logo.

## Next steps

- [Command line](/guide/byoa/command-line) logs in to an agent and runs it.
- [Security and data](/guide/byoa/security) describes what an agent can access.
