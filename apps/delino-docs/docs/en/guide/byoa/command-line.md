# Command line

The `byoa` command shows, logs in to and runs the coding agents on your machine. This page is for use in a terminal. To use `byoa` in an application, see [Tauri integration](/guide/byoa/tauri).

## Install

Download the executable for your platform from the [release `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). There is no package for Homebrew, npm or another package manager.

| Platform             | File                     |
| -------------------- | ------------------------ |
| Linux, `amd64`       | `byoa-linux-amd64`       |
| Linux, `arm64`       | `byoa-linux-arm64`       |
| macOS, Intel         | `byoa-darwin-amd64`      |
| macOS, Apple silicon | `byoa-darwin-arm64`      |
| Windows, `amd64`     | `byoa-windows-amd64.exe` |
| Windows, `arm64`     | `byoa-windows-arm64.exe` |

On macOS or Linux:

1. Download the file and `SHA256SUMS`. This example is for Linux on `amd64`:

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. Check the download. On Linux:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   On macOS:

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   The command prints the file name and `OK`.

3. Install it in a directory of your `PATH`:

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. Check the installation:

   ```sh
   byoa version
   ```

   The command prints `0.1.0`.

On Windows, rename the file to `byoa.exe`, and move it to a directory of your `PATH`. The macOS files are signed and notarized. The Windows files have no signature, so Windows can show a warning before the first start.

To update `byoa`, replace the file with the one of a newer release. To remove it, delete the file. `byoa` stores no settings and no data.

## See your agents

```sh
byoa status
```

The output has one line for each supported agent:

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| State                               | Meaning and next step                                                                        |
| ----------------------------------- | -------------------------------------------------------------------------------------------- |
| `ready`                             | You can run the agent. The account, the plan or `API key` follows when the agent reports it. |
| `logged out`                        | Log in with `byoa login`, or with the command in the line.                                   |
| `not installed`                     | `byoa` did not find the program. [Install the agent](/guide/byoa/agents#install).            |
| `too old, needs <version> or later` | Update the agent.                                                                            |
| `login state unknown`               | The agent did not answer. Start the agent itself to see the reason.                          |

OpenCode is always `ready`, because it has models that need no login.

For a script, use `byoa status --json`. It prints one JSON object with the [fields of the protocol](/guide/byoa/protocol#agent-status).

## Log in

`byoa` starts the login of the agent. The agent stores the credential, and `byoa` never reads it.

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- For Codex, the command prints a page. Open it, and complete the login on this machine. With `--device-code`, the command prints a page and a code, and you can use a browser on another machine.
- For Grok, the login always uses a code.
- For Antigravity, the agent opens your browser. The command also prints the page.
- For Claude Code and OpenCode, `byoa` cannot start the login. It prints the command of the agent: `claude auth login` or `opencode auth login`.

The command waits until you complete the login, and then prints, for example, `Codex is logged in.` To stop it, press Ctrl+C.

To log out of Codex, Grok or Antigravity:

```sh
byoa logout codex
```

**Warning:** A logout is for the installed agent, not only for `byoa`. The agent is then logged out in your terminal and in all other applications.

## Run a prompt {#run-a-prompt}

Go to your project, and give the prompt as an argument:

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

Without `--agent`, `byoa` uses Codex. The answer goes to stdout. The actions, the questions and the session ID go to stderr:

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

Enter the number of an option, and press Enter. The options come from the agent and can differ.

To stop the run, press Ctrl+C. Changes that the agent already made stay in your files.

### Continue a conversation

Give the session ID of the earlier run. Use the same agent and the same directory:

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

Each run uses the default model of the agent, unless you add `--model`. It does not use the model of the earlier run.

### Use it in a script

To read the prompt from a file or a pipe, use `-` as the prompt:

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

`byoa` cannot ask a question when stdin or stderr is not a terminal, or when stdin holds the prompt. It then rejects each permission request and prints:

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

A run can still end with exit code 0 after a rejected action, because the agent can continue without it. Check the answer.

To let the agent act without questions, add `--auto-approve`.

**Warning:** With `--auto-approve`, the agent can run each command and change each file that your user account can. For Codex, this also turns off the sandbox of Codex. Use it only in a virtual machine or a container that has no important data.

A run ends with exit code 1 when it fails, when the model refuses the request or when the agent stops at its own limit. See [all exit codes](/guide/byoa/command-reference#exit-codes).

## Next steps

- [Supported agents](/guide/byoa/agents) describes the differences between the agents.
- [Command reference](/guide/byoa/command-reference) lists all flags.
