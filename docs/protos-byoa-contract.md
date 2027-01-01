# protos-byoa contract

## Scope

This contract owns the protocol of [`byoa`](project-byoa.md) in the protobuf package `delino.byoa.v1`:

- `protos/delino/byoa/v1/`: `agent.proto` (installation, account and login), `run.proto` (runs and their events) and `wire.proto` (the message envelopes, errors and versions), with the committed Go bindings (Go package `byoav1`) and TypeScript bindings.
- `protos/delino/byoa/`: the npm package `@delino/byoa-protocol`, with the generated messages and the `Transport` interface in `transport.ts`.

The protocol is a draft. `byoa serve --stdio` implements it. It can change without compatibility until the first release of the `byoa` command or of `@delino/byoa-protocol`. Version `0.0.0` on npm only prepares the package for trusted publishing and does not end the draft.

## Runtime and Language

Protocol Buffers `proto3`. The generation tools and their versions are the same as for the other schemas in `protos/`. The package has no Connect RPC service.

## Users and Operators

- `byoa serve --stdio`, which reads `ClientMessage` and writes `ServerMessage`.
- `@delino/byoa-tauri` and `@delino/byoa-react`.
- Developers who write a `Transport` or a client in another language.

## Interfaces and Contracts

### Framing

- Each message is one protobuf JSON object in UTF-8 on one line that ends with a line feed. The client writes `ClientMessage` to stdin. `byoa` writes `ServerMessage` to stdout and nothing else. Logs go to stderr.
- A line is at most 4 MiB. `byoa` answers a longer line with `ERROR_CODE_INVALID_REQUEST` and continues with the next line. It never writes a longer line: it shortens `ToolCall.output` and `ToolCall.diffs` and sets `truncated`, and it divides long text into more chunks. It also shortens long titles, commands, reasons, option labels and model names, the IDs of texts and tool calls, which only group events, and the names of an account. It stops a login with `ERROR_CODE_AGENT_FAILED` when the page or the code is longer than 64 KiB. It never shortens an ID that the client sends back: a session ID above 1 KiB is empty, so no run can continue the session, and a permission request with such an option ID or with more than 32 options closes without an event, like a request without an answer.
- The Tauri plugin passes the lines without a change and does not interpret them.

### Requests

- The client selects an `id` that no active request on the connection uses. The ID stays active until `byoa` queues the final message, even if the work has already ended. The client can reuse the ID after receiving that message. Every message about the request has this value in `request_id`. Requests can run at the same time, and their messages can be mixed.
- Each request gets exactly one final message: its response or `error`. Only `login` and `start_run` can get progress messages before it. No message for the request follows the final message.
- An `id` has at most 128 bytes. `byoa` answers a longer one with `ERROR_CODE_INVALID_REQUEST` and an empty `request_id`.
- `request_id` is empty only when `byoa` could not use the ID of a line: it could not read the ID, the ID is too long, or an active request has the same ID. An error with the ID of the active request would end that request for the client.

| Request             | Progress         | Final message       |
| ------------------- | ---------------- | ------------------- |
| `hello`             | None             | `hello`             |
| `list_agents`       | None             | `list_agents`       |
| `login`             | `login_progress` | `login`             |
| `logout`            | None             | `logout`            |
| `start_run`         | `run_event`      | `run`               |
| `answer_permission` | None             | `answer_permission` |
| `cancel`            | None             | `cancel`            |

- `cancel` names a `login` or `start_run` request in `target_id`. Its response confirms that `byoa` accepted the cancellation. The target then ends with `ERROR_CODE_CANCELLED`, unless it ended first. An unknown or finished target gives `ERROR_CODE_NOT_FOUND`.

### Versions

- `hello` is the first request. `byoa` answers an earlier request with `ERROR_CODE_INVALID_REQUEST`.
- The protocol version is `1.1`. The major version is equal to the number in the protobuf package name. `byoa` answers a major version that it does not support with `ERROR_CODE_UNSUPPORTED_PROTOCOL`.
- A new field, enum value, request or event increases the minor version. Both sides work with every minor version of the same major version.
- Readers ignore what they do not know. Go readers set `DiscardUnknown`, and TypeScript readers set `ignoreUnknownFields`. An unknown enum value reads as the `UNSPECIFIED` value or is missing from a list. A client ignores a `ServerMessage` without a known case. `byoa` answers a `ClientMessage` without a known case with `ERROR_CODE_UNSUPPORTED_REQUEST`.
- `AgentCapability` and `AgentStatus.login_methods` show which optional features an agent has. A client uses them, not a version number.

### Agents and login

- `list_agents` returns one `AgentStatus` for each agent that the `byoa` version supports, also when the agent is not installed. There is no status notification. A client asks again after a user action, for example "Check again".
- An agent is ready when `install_state` is `INSTALL_STATE_INSTALLED` and `login_state` is `LOGIN_STATE_LOGGED_IN`.
- `login` can run once at a time for each agent. A second one fails with `ERROR_CODE_LOGIN_IN_PROGRESS`.
- `LoginProgress` holds the page to open and, for a device code, the code to show. Each message replaces the earlier one.
- `BrowserLogin.opened_by_agent` is true when the agent opened the page in the browser itself. The client then does not open the page a second time. It shows the URL as a link for the case that no browser opened.
- An empty `login_methods` list with `LOGIN_STATE_LOGGED_OUT` means that the user logs in with the agent itself. The client shows the login command of the agent and asks for the state again after a user action.
- `logout` changes the login of the installed agent, so it also affects other programs that use it. A client tells the user before it sends the request.

### Runs

- One `start_run` request is one turn of the agent. Its `id` is the run ID. To continue the conversation, start another run with the `session_id` of `RunStarted`.
- `RunEvent.sequence` starts at 1 and has no gaps. `started` is the first event of a run that reached the agent.
- `message_chunk` and `reasoning_chunk` hold parts of a text. Chunks with the same `text_id` belong together, in their sequence order. `tool_call` always holds the complete state.
- An execute `tool_call` can include `working_directory` and `working_directory_outside_run`. ACP drivers read `cwd`, `workdir` or `Cwd` from raw input first, then ACP locations. Relative values start at the run directory. For locations, the first outside path wins; otherwise the first path wins. Symlinks are resolved before `..` components. Only existing directories can be inside the run directory; a file followed by another component is unresolved. Windows reparse points, including junctions, are treated as unresolved without following their targets. An unresolved path and a Windows UNC path count as outside; UNC paths are not probed, including when the run directory is UNC. Windows paths rooted to the current drive but without a drive letter are also unresolved. Paths over 4096 bytes or with invalid UTF-8 are omitted and set `truncated`. An update without usable directory data preserves the earlier values.
- With `PERMISSION_MODE_ASK`, the agent decides which actions need a permission request. Each agent runs some actions without a request, for example reading a file or an action that an allow rule in the configuration of the user permits. `byoa` does not add a request for them.
- With `PERMISSION_MODE_ASK`, each `permission_request` waits for one `answer_permission`. `permission_resolved` follows after an answer and also when the request closes for another reason. An answer to a closed request, or with an unknown option, gives `ERROR_CODE_NOT_FOUND`.
- `PERMISSION_MODE_UNSPECIFIED` in `start_run` gives `ERROR_CODE_INVALID_REQUEST`, so that an unknown mode never approves an action.
- `working_directory` must be an absolute path of an existing directory. A relative path gives `ERROR_CODE_INVALID_REQUEST`.
- With no permitted directories, `byoa` returns `ERROR_CODE_DIRECTORY_NOT_ALLOWED` for an absolute working directory before accessing the filesystem. On Windows, it also returns that error before accessing a requested UNC or device path if its volume matches neither the configured nor the resolved volume of any permitted directory. The volume of a UNC path includes its server and share, including in a device namespace.
- `byoa` resolves symbolic links before it checks whether the working directory is in a permitted tree. A symbolic link outside a permitted tree can start a run if it resolves to a directory inside. On Windows, `byoa` follows junctions and compares the final filesystem paths by exact components. Different spellings of the same directory are accepted when the filesystem resolves them to the same path. When resolution fails or the path is a file, `byoa` returns `ERROR_CODE_INVALID_REQUEST` with details only if the cleaned path is equal to or under a configured or resolved permitted directory by exact path components. All other directory policy denials give `ERROR_CODE_DIRECTORY_NOT_ALLOWED`.

### Agent processes

These rules apply to an agent whose program serves many sessions in one process: Codex, Grok, Antigravity and OpenCode. OpenCode has one process for each permission mode, and the rules apply to each of them. Claude Code has one process for each run, which stops when the run ends. The [command contract](cmds-byoa-foundation.md#drivers) has the details of each driver.

Scope:

- Each `byoa serve` process has at most one process for each agent. The first request that needs the agent starts it, and all sessions, runs and logins of that agent share it. Runs of different sessions can be active at the same time.
- Two `byoa` processes never share an agent process, because each host application sets its own policy. `byoa run` starts its own agent process and stops it when the run ends.

Runs:

- `byoa` sends the working directory, the permission mode and the model to the agent for every run, also when the run continues a session. An empty `model` selects the default of the agent, not the model of the earlier run. A run never inherits a setting from an earlier run, so automatic approval cannot stay active in a `PERMISSION_MODE_ASK` run.
- A session can belong to its working directory. An agent that cannot find a session in the working directory of the run gives `ERROR_CODE_NOT_FOUND`.
- A session has at most one active run. A `start_run` for a session with an active run gives `ERROR_CODE_INVALID_REQUEST`. `byoa` does not send it to the agent, because Codex adds such a prompt to the active turn.
- `cancel` stops only the turn of its run and keeps the process. If the agent does not end the turn in 10 seconds, `byoa` stops the process.

Replacement: an agent process is idle when it has no active run and no active login. `byoa` replaces only an idle process, in these cases:

- Before it answers `list_agents`. Codex reads its stored login when it starts and does not see a later login or logout by another program. A new process shows the current state.
- Before `start_run` or `login`, when the path, size or modification time of the agent executable changed, for example after an update.

While a process is not idle, `list_agents` returns the state of that process, which is the login that its runs use. This state can be older than the stored login.

End:

- `byoa` stops a process that was idle for 5 minutes. The agent stores its sessions, so a later run can continue them with `session_id` in a new process.
- To stop a process, `byoa` closes its stdin. If the process does not exit in 5 seconds, `byoa` kills it. When a process ends for any reason, `byoa` also ends the processes that remain in its process group, except on Windows.
- When initialization fails or is cancelled, `byoa` waits for the failed process to exit before reporting the failure, starting a replacement or completing shutdown.
- When a process ends unexpectedly or `byoa` stops it after a failed cancellation, each other active run and login of that process ends with `ERROR_CODE_AGENT_FAILED`. A cancelled run still ends with `ERROR_CODE_CANCELLED`. `byoa` never repeats a run, because the agent could have changed files already. The next request starts a new process.

### Errors

`ErrorCode` is the stable value for programs. `Error.message` is a diagnostic text for developers and is not user text. `retry_time` is set only when the agent reports a time.

### TypeScript package

- `@delino/byoa-protocol/v1/<file>_pb` exports the generated messages and enums without wrapper types.
- `@delino/byoa-protocol/transport` exports this interface. It passes messages and does not know Tauri, stdio or React:

```ts
interface Transport {
  connect(handlers: TransportHandlers): Promise<TransportConnection>;
}

interface TransportHandlers {
  onMessage(message: ServerMessage): void;
  onClose(reason: TransportCloseReason): void;
}

interface TransportConnection {
  send(message: ClientMessage): Promise<void>;
  close(): Promise<void>;
}
```

- Messages arrive in their order. `onClose` is called exactly once for an opened connection, and no message follows it.
- When a connection cannot open, `connect` rejects with a `TransportError` and calls no handler. `send` rejects on a closed connection.
- `TransportCloseReason` separates a missing `byoa` command (`CommandNotFound`), a failed start (`StartFailed`), an unexpected exit (`UnexpectedExit`) and a normal close (`Closed`). `TransportError.reason` uses the same values.

## Storage

The protocol stores nothing. The agents store their sessions and credentials.

## Security

- No message has a field for a token, an API key or another credential.
- No message can set the executable, its arguments, its environment, the permitted directories or the permission for `PERMISSION_MODE_AUTO_APPROVE`. The [host application sets this policy](project-byoa.md#process-and-security-boundary) when it starts `byoa`.
- No message can enable persistent Codex rule options. The host enables them with `--allow-codex-persistent-rules` when it starts `byoa`.
- The login URL and the device code are for the user only. A client opens only an `https` login URL.
- Text, commands, paths, diffs and tool output come from the agent and are untrusted. A client shows them as text and never as HTML.

## Logging

Log the request ID, the case name, the agent, the `ErrorCode` and durations. Log each start and stop of an agent process with its agent, process ID, version, stop reason and exit code. Never log a complete message, a login URL, a device code, an account name, a prompt, agent output, a command, a path or a diff.

## Build and Test

- After a schema change, run `pnpm install` and `scripts/protos.sh generate`, and commit the schemas and the bindings. `scripts/protos.sh check` and `scripts/protos.sh breaking <base>` cover this package.
- `go test ./protos/delino/byoa/...` checks the `UNSPECIFIED` enum values, that no field name looks like a credential, the JSON line of each envelope case, and that a reader accepts a message of a newer minor version.
- `pnpm exec turbo run build typecheck --filter=@delino/byoa-protocol` checks the TypeScript package.

## Dependencies and Integrations

- `google.golang.org/protobuf` for Go and `@bufbuild/protobuf` for TypeScript.
- The schemas do not import another Delino schema. They use some of the concepts of the [SandCrew bridge schema](protos-sandcrew-api-contract.md), but the two schemas are independent.

## Change Triggers

- Update the [project index](project-byoa.md) when the security boundary, the supported agents or the package changes.
- Update the TypeScript target list in `scripts/protos.sh` when the schema path changes.
- After the first release, a change that `scripts/protos.sh breaking` rejects needs the package `delino.byoa.v2`.

## References

- [project-byoa.md](project-byoa.md)
- [Repository defaults](repository-defaults.md)
- [Domain contract template](domain-template.md)
- [ProtoJSON format](https://protobuf.dev/programming-guides/json/)
