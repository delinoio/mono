# cmds-byoa foundation

## Scope

This contract owns the component `byoa-command` of [`byoa`](project-byoa.md) (Apache-2.0):

- `cmds/byoa/`: the command `byoa`.
- `go/byoa/serve/`: the server of the [protocol](protos-byoa-contract.md) and the policy of the host application.
- `go/byoa/agent/`: the `Driver` interface, `Execution`, the search for programs, processes, the shared connection pool and JSON-RPC.
- `go/byoa/codex/`, `go/byoa/claude/` and `go/byoa/acp/`: the drivers.
- `go/byoa/acp/wire/`: ACP messages and a JSON-RPC client for programs that own the agent process.
- `go/byoa/byoatest/`: the fake agents of the tests. The tests of the command also use them, so the package is not in an `internal/` directory.

The Go packages are under `go/` because external users import them (see the [workflow contract](repository-workflow-contract.md#public-go-packages)). Their import path was `github.com/delinoio/mono/oss/byoa/<package>` in the release `byoa@0.1.0`.

## Runtime and Language

Go. The command runs on Linux, macOS and Windows. It has no configuration file and needs no network access of its own.

## Users and Operators

- Users who run an agent in a terminal.
- `tauri-plugin-byoa` and other programs that start `byoa serve --stdio`.
- Go programs that import the packages. They must not depend on `cmds/`.

## Interfaces and Contracts

### Commands

| Command                              | Behavior                                                                                                                               |
| ------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| `byoa status [--json]`               | Prints one line for each agent. `--json` prints the `ListAgentsResponse` message.                                                      |
| `byoa login [--device-code] <agent>` | Starts the login of the agent and prints the page and the code. For Claude Code and OpenCode it prints the login command of the agent. |
| `byoa logout <agent>`                | Logs the agent out for all programs.                                                                                                   |
| `byoa run [flags] <prompt>`          | Runs one turn. The answer goes to stdout, and everything else goes to stderr. The prompt `-` reads stdin.                              |
| `byoa serve --stdio [flags]`         | Serves the protocol. `--stdio` is required, so that another transport can be added.                                                    |
| `byoa version`                       | Prints only the version.                                                                                                               |

- Agent names: `codex`, `claude-code`, `grok`, `antigravity` and `opencode`.
- Flags of every command: `--agent-path <agent>=<path>` selects an executable, and `--log-level` sets the log level. The default is `info` for `serve` and `warn` for the other commands.
- Flags of `run`: `--agent` (default `codex`), `--dir` (default: the current directory), `--model`, `--session`, `--auto-approve` and `--no-color`. The variable `NO_COLOR` has the same effect as `--no-color`.
- Flags of `serve`: `--allow-dir <path>` (repeated) and `--allow-auto-approve`. Without `--allow-dir`, no run can start.
- `run` and `serve` accept `--allow-codex-persistent-rules`. The flag is off by default. For `serve`, the flag sets host policy for every run.
- `byoa run` asks for each permission request in the terminal. When stdin or stderr is not a terminal, or stdin holds the prompt, it rejects the request. When the agent gives no option to reject it, the run stops with an error. It asks one request at a time and shows the action together with its options. While a question is open, the other output of the run waits. A line that the user typed without an open question answers nothing. `byoa` starts to read stdin only at the first question, because a read stops a program in the background. So before it opens that question, it reads and drops the waiting lines until no line arrives for 200 milliseconds.
- Exit codes: 0 success, 1 failure, 2 wrong arguments (including an unknown agent name), 130 interrupted.
- The command removes control characters and characters that change the text direction from agent text before it prints the text. `byoa status --json` is for programs and prints the text as JSON. It marks each further line of a description, so that agent text cannot look like an option. The description of a permission request has the command, the reason, the paths and the diff of each file. It also says when the action was shortened.
- `byoa run` shows an execute tool call's reported working directory and warns when the agent reports a directory outside the run directory. The same information appears in permission descriptions. Directory text is printed as a sanitized single line.

### Search for a program

- The order is: the path of `--agent-path`, `PATH`, and the known installation directories. A selected path that does not work gives "not installed" and never another program. A match in the current directory is ignored.
- `byoa` caches the result of `<program> --version` for each executable. A file with another path, size or modification time is another executable. Before starting an asking OpenCode process, `byoa` reads the version again, refreshes the cache and applies the minimum version and permission rules to the fresh result. An unknown version blocks this start.
- The minimum version of an agent is the oldest version that passed the [live checks](#build-and-test).
- The `PATH` of an agent process gets the directory of the executable and the known installation directories, because an agent from npm needs `node`.

### Drivers

A driver implements `agent.Driver`. It gets a checked `RunRequest` and reports to a `Sink`. `Execution` owns the event numbers, the permission request IDs, automatic approval, the size limits and the state `RUN_OUTCOME_REJECTED`, so all drivers behave the same.

A run with `PERMISSION_MODE_AUTO_APPROVE` works in one of two ways. Codex gets its own mode without requests. The other agents stay in their asking mode, and `Execution` selects the first `ALLOW_ONCE` option, or else the first `ALLOW_ALWAYS` option, of each request. The deny rules of the user stay active in this way.

| Agent       | Process                      | `PERMISSION_MODE_ASK`                                                                  |
| ----------- | ---------------------------- | -------------------------------------------------------------------------------------- |
| Codex       | One for all sessions         | Approval policy `untrusted` with the sandbox `workspace-write` and the reviewer `user` |
| Claude Code | One for each run             | `--permission-mode default --permission-prompt-tool stdio`                             |
| Grok        | One for all sessions         | `--permission-mode default`, and `yoloMode: false` for each session                    |
| Antigravity | One for all sessions         | The session mode `default`                                                             |
| OpenCode    | One for each permission mode | The rule `ask` for all actions except reads and searches                               |

- `byoa` kills an agent process that does not read its input for 30 seconds. A cancellation does not wait for this time.
- The [process rules of the protocol](protos-byoa-contract.md#agent-processes) apply to the shared processes.
- Codex: an approval request of a subagent belongs to the run that started the subagent. When the driver does not know the subagent, because an earlier process started it, the request belongs to the active run if there is only one. When the run that started the subagent ended, the driver rejects the request, even if another run is active.
- Codex: an approval request for a file change of a subagent shows the paths and diffs of the item that the subagent reported for the request. The other items of a subagent stay out of the run events. When the item is unknown, the title is `Edit files (byoa cannot show the changes)`.
- A Codex request for additional permissions shows all requested access before the agent's reason, and `byoa` grants no access without prompting if the access description exceeds 32 KiB.
- Codex command approval offers permanent prefix rules only when the host sets `RunRequest.AllowCodexPersistentRules`. The label shows the full prefix and explains that the rule permits extra arguments across all Codex sessions and projects. `byoa` omits the option if the label exceeds 1024 bytes. Selecting the option sends the original amendment to Codex, which saves it in the user's rules. Session-only approval is available when Codex offers it, independently of the host opt-in.
- Codex: when a command approval request closes without an answer, the reply is a reject decision, even when Codex lists an allow option after a reject option. The reply never asks for an execpolicy amendment.
- Codex: `turn/start` must return the ID of the turn in 30 seconds, or in 10 seconds after a cancellation. Without the ID nothing can interrupt the turn, so the driver stops the process.
- Codex: the command in a tool call contains the full script, including pipelines and newlines. `byoa` shows the script alone when it can decode exactly three literal shell words: `bash`, `zsh` or `sh` (optionally as an absolute path), `-c` or `-lc`, and the script. Otherwise it shows the original command text. An approval with its own command describes an execution and uses that command, including when it contains input to an existing terminal. Codex's parsed actions supply paths and classify tool events.
- Codex and ACP agents keep the model of the last run in a session. For a resumed run without a model, the driver finds the default model and selects it. ACP reports the default model only in a session, so the first such run in a directory can create an empty session.
- Claude Code finds a session only in the working directory where it started. Another directory gives `ERROR_CODE_NOT_FOUND`.
- Claude Code permission requests show the compact JSON input for MCP and other tools without a dedicated description. A notebook edit shows the new cell source in the diff and lists the edit mode and cell ID when provided. An edit that replaces every occurrence says so before the reason from Claude Code.
- Claude Code: "allow always" applies the suggested permissions only to the process of the run. The option names every rule, whole-tool grant and added directory, or says that it allows all edits. `byoa` omits it when Claude Code suppresses the option or when the full label cannot fit within 1 KiB. `byoa` never changes a settings file of the user.
- Claude Code: the tool `AskUserQuestion` is off, because the protocol has no message for a question. Codex questions and MCP forms get an empty answer or a rejection for the same reason.
- Grok runs a fixed list of commands without a request, for example `ls`, `git status`, `mkdir` and `touch`.
- OpenCode permits every action by default, so its asking mode needs rules in an environment variable. OpenCode 1 reads `OPENCODE_PERMISSION`, and OpenCode 2 reads `OPENCODE_CONFIG_CONTENT`. The driver adds its rules to an existing value of this variable, and the run fails when the value is not a valid JSON configuration. The rules have priority over the general rules of the user, so an action that the user denied there becomes a request. The rules that the user gave to one OpenCode agent stay active. For OpenCode 1, the value of the variable must have the shape of the OpenCode permission configuration: one action (`allow`, `ask` or `deny`), or an object that has an action or a pattern object for each name. The driver keeps each name and pattern that its rules do not have, in their order and before its rules, because the last matching rule has priority. It changes `allow` in them to `ask`: OpenCode merges the variable into the configuration files and keeps the position of a name that a file has, so an `allow` could otherwise follow the rule for all actions. For another major version, a run with `PERMISSION_MODE_ASK` fails with `ERROR_CODE_AGENT_INCOMPATIBLE`, because byoa does not know how to make it ask.
- The ACP driver offers no file system and no terminal to the agent.
- For ACP execute tool calls, the driver finds a working directory in raw input fields `cwd`, `workdir` or `Cwd`, then falls back to ACP locations. Relative paths start at the run directory. It prefers the first location outside that directory, or the first location when all are inside. It resolves symlinks before applying `..`; unresolvable paths count as outside. Windows UNC paths count as outside without probing them. A path above 4096 bytes is omitted and marks the tool call truncated. Updates without directory data preserve the last value.
- Only Codex and Claude Code report `ERROR_CODE_USAGE_LIMIT_REACHED`. The other agents do not separate this case, and the run ends with `ERROR_CODE_AGENT_FAILED`.
- OpenCode always reports `LOGIN_STATE_LOGGED_IN`, because it has models that need no login.

### Go clients of ACP

The ACP driver and [SandCrew bridge](cmds-sandcrew-bridge-foundation.md) use the same request types for initialization, prompts, cancellation, modes and configuration. The driver uses its shared process pool. A program that already owns the process can use `wire.NewConn` with its streams and a handler. The program must close the streams when it stops the process.

- `StartSession` checks the ACP version, authenticates with the requested method if specified and advertised, and opens a session without client tools. An unavailable method fails the start. `StartSessionWithMeta` also forwards the caller’s optional ACP `_meta` object on `session/new` only. The caller owns any vendor-specific options. The command continues to use its own driver settings.
- `Prompt` reports when it wrote the request so the caller can order a cancellation after it. The response must have a stop reason.
- A closed connection admits no more messages. A request or notification that the writer has not admitted when the connection closes adds no bytes to the agent input and fails with `wire.ErrClosed`, unless the context of the caller already ended. A write that the writer admitted before the closure can still finish until the program closes the streams.
- The connection assigns sequence numbers to incoming messages. The caller can order updates against the replies to `StartSession` and `SetConfigOption`.
- A reply whose `id` names an outstanding call releases that call also when its `jsonrpc` member is missing or not `"2.0"`. The connection reports the malformed message to `Handler.HandleMalformed` once and the call returns a `wire.ReportedError`. A malformed request or notification reports the version error without touching an outstanding call.
- `acp.Approval` uses the same `agent.Approval` choice as `Execution`. It reports separately whether the agent offered an allow option, so the caller can handle a request without one.
- A `selected` permission outcome includes the option ID exactly as offered, including an empty string. A `cancelled` outcome has no `optionId`.

### Login

- `byoa` runs the login of the vendor: `account/login/start` of `codex app-server`, `grok login --device-auth` and `agy login`. A cancellation stops the login of the vendor.
- `byoa` has no login for Claude Code. See [Agents](project-byoa.md#agents).

### Slow and lost clients

- `serve` reads its input and writes its output independently. A client that does not read its answers cannot hide the end of stdin. When such a client also sends more lines than the queue holds, `serve` stops after 30 seconds.
- After the end of stdin or a signal, `serve` waits at most 15 seconds for its requests and 2 seconds for the last output. If the complete stop takes longer than 25 seconds, the process ends with exit code 1. This limit does not depend on the application that started `byoa`, and a log that nobody reads does not extend it.
- When stdout has no reader anymore, `serve` stops its agents and exits.

## Storage

`byoa` stores nothing. The agents store their sessions, credentials and settings in their own directories.

## Security

- The arguments of `serve` are the policy. `serve` resolves symbolic links in each `--allow-dir` path. It resolves the requested working directory only when the [protocol's directory checks](protos-byoa-contract.md#runs) permit it. The resolved working directory must be in a resolved permitted tree. On Windows, `serve` checks the final paths reported by the filesystem so that it follows junctions and compares the names of resolved path components exactly. The agent receives the resolved working directory. On Windows, when the final path has a drive letter, the agent receives that final path. When the final path is a network share, the agent receives the path from symbolic link resolution, which preserves a mapped drive letter.
- When Windows reports that a final drive path is missing, `serve` checks the final volume GUID path. The agent receives the path from symbolic link resolution for a directory on that volume.
- Windows can require list and read access to ancestor directories in an SMB share's UNC path, even when a mapped drive can open the working directory. `serve` rejects the directory if Windows cannot report its normalized final path. [Microsoft's documentation on mapped drive path resolution](https://learn.microsoft.com/en-us/troubleshoot/outlook/data-files/cannot-add-pst-or-ost-file-on-non-local-drive)
- Before upgrading a setup with an affected SMB mapping, ask the SMB administrator to grant the Windows account that runs `byoa` list and read access to the required UNC ancestor directories. If that access cannot be granted, ask the administrator to share the working directory directly. Map a drive to the new share, update `--allow-dir` and `working_directory` to use the new mapping, and verify that a run starts.
- A session ID and a model name must match a fixed character set and cannot start with `-`, because they become arguments of an agent. A session ID has at most 1 KiB, the limit of a [reported session ID](protos-byoa-contract.md#framing), so `start_run.session_id` and `run --session` accept each ID that `byoa` reports with these characters. A model name has at most 256 characters.
- The stderr of an agent is discarded, because it can hold prompts and paths.
- Error messages never hold text from an agent.
- `byoa` starts only programs from the search above. It passes its own environment to them.
- The working directory is not a sandbox. An agent also loads the configuration of the project in this directory, for example hooks. The host application permits only directories that the user trusts.

## Logging

`log/slog` writes JSON lines to stderr. The [logging rules of the protocol](protos-byoa-contract.md#logging) apply. The stable events are `request_started`, `request_completed`, `request_failed`, `client_connected`, `agent_process_started`, `agent_process_ended` (with `reason` and `exit_code`), `agent_version_unknown`, `agent_line_ignored`, `agent_line_too_long`, `agent_input_failed`, `server_stopping`, `server_stop_overdue`, `input_blocked`, `message_encode_failed` and `output_failed`. Both process events have `agent`, `pid` and `version`. `version` is an empty string when the version is [unknown](#search-for-a-program). An internal error is logged with its Go type and without its text. The name and the version of a client have at most 1 KiB.

## Build and Test

- `go test -race ./go/byoa/... ./cmds/byoa/...` runs all tests. The test binaries act as fake agents, so the tests need no installed agent, login or network.
- Before a change of a driver or of a minimum version, check the real agent through `byoa serve --stdio`: a rejected, a permitted and an automatic action, a cancellation, a continued session, an unknown session and an unknown model. Record the agent versions in the pull request. CI does not do this check, because it needs the login of a user.

## Release

- `cmds/byoa/package.json` is the release-only workspace package `byoa`. A changeset that names `byoa` selects the command for the [deployment workflow](repository-workflow-contract.md#binary-releases), which publishes the GitHub Release `byoa@<version>`.
- The release has the bare executables `byoa-<GOOS>-<GOARCH>` (`.exe` for Windows) for Linux, macOS and Windows on `amd64` and `arm64`, `LICENSE`, `NOTICE`, `GO-LICENSE`, `THIRD-PARTY-LICENSES.txt` and `SHA256SUMS`. The workflow signs and notarizes the macOS executables. The Windows executables have no signature.
- The release uses the credentials of the `releases` environment and needs no other secret.
- The build sets the version in `cmds/byoa/internal/version`. It fails when `byoa version` prints anything else.
- An application that contains `byoa` must also ship these license files.
- The first release ends the draft state of the [protocol](protos-byoa-contract.md#scope).

## Dependencies and Integrations

- `github.com/delinoio/mono/internal/procgroup` and `internal/semver`, `google.golang.org/protobuf` and the [protocol bindings](protos-byoa-contract.md).
- The programs `codex`, `claude`, `grok`, `agy` and `opencode`.
- [Codex app-server](https://learn.chatgpt.com/docs/app-server), [Claude Code headless mode](https://code.claude.com/docs/en/headless) and the [Agent Client Protocol](https://agentclientprotocol.com).

## Change Triggers

- Update the [project index](project-byoa.md) when an agent, a login or the security boundary changes.
- Update the [protocol contract](protos-byoa-contract.md) in the same change as a message.
- Update `cmds/byoa/README.md` when a command, a flag or a minimum version changes.

## References

- [project-byoa.md](project-byoa.md)
- [protos-byoa-contract.md](protos-byoa-contract.md)
- [Repository defaults](repository-defaults.md)
- [Domain contract template](domain-template.md)
