# Protocol and transports

`byoa serve --stdio` serves an application on stdin and stdout. Use the protocol directly when you do not use Tauri, for example in Electron, in an editor extension or in a program written in another language.

The protocol version is `1.1`. `byoa` 0.2.6 and earlier use `1.0`. The package name of the messages is `delino.byoa.v1`. The [message definitions](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1) are Protocol Buffers files.

## Start the server

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` allows runs in a directory and its subdirectories. The path must be absolute, and the directory must exist. Repeat the flag for more directories. Without it, no run can start.
- `--allow-auto-approve` allows runs with automatic approval.
- `--allow-codex-persistent-rules` offers permanent Codex command prefix approvals.
- `--agent-path <agent>=<path>` selects the executable of an agent.

These arguments are the policy. No message can change them. Never let untrusted code select them.

`byoa` writes only messages to stdout. Its log goes to stderr, as one JSON object on each line. Read stderr or discard it, so that it does not fill up.

## Message format

- Each message is one JSON object in UTF-8 on one line that ends with a line feed. You write a `ClientMessage`, and `byoa` writes a `ServerMessage`.
- The JSON is the standard JSON format of Protocol Buffers: field names in lower camel case, enum values as their full names, and times as RFC 3339 strings.
- Fields with an empty or zero value are omitted. The whitespace in the JSON can change, so use a JSON parser.
- A line is at most 4 MiB long. `byoa` answers a longer line with `ERROR_CODE_INVALID_REQUEST`.
- Ignore fields, enum values and messages that you do not know. A later minor version can add them.

## Requests

Each request has an `id` that you choose. It is unique within the connection and at most 128 bytes long. Each answer has the same value in `requestId`. Requests can run at the same time, and their answers can be interleaved.

Each request gets exactly one final message: its answer or `error`. Only `login` and `startRun` get progress messages before the final one.

| Request            | Fields                                                                        | Progress        | Final message      |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion` (`major`, `minor`), `clientName`, `clientVersion`           | None            | `hello`            |
| `listAgents`       | None                                                                          | None            | `listAgents`       |
| `login`            | `agent`, `method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | None            | `logout`           |
| `startRun`         | `agent`, `prompt`, `workingDirectory`, `permissionMode`, `sessionId`, `model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`, `permissionRequestId`, `optionId`                                    | None            | `answerPermission` |
| `cancel`           | `targetId`                                                                    | None            | `cancel`           |

- `hello` must be the first request. `byoa` rejects any request that comes before it.
- `runId` and `targetId` are the `id` of the `startRun` or `login` request.
- After a `cancel`, the target ends with `ERROR_CODE_CANCELLED`, unless it ended first.
- `requestId` is missing in an error only when `byoa` could not use the ID of your line.

## Example

These lines start a run and allow one command. `>` marks a line that you write, and `<` marks a line from `byoa`:

```text
> {"id":"1","hello":{"protocolVersion":{"major":1,"minor":0},"clientName":"my-app"}}
< {"requestId":"1","hello":{"protocolVersion":{"major":1,"minor":1},"byoaVersion":"0.3.2"}}
> {"id":"2","startRun":{"agent":"AGENT_CLAUDE_CODE","prompt":"Run the tests","workingDirectory":"/home/user/project","permissionMode":"PERMISSION_MODE_ASK"}}
< {"requestId":"2","runEvent":{"sequence":1,"time":"2026-12-25T03:34:19.862807Z","started":{"sessionId":"3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10","model":"claude-sonnet"}}}
< {"requestId":"2","runEvent":{"sequence":2,"time":"2026-12-25T03:34:19.863Z","messageChunk":{"textId":"m1#0","text":"I will run the tests."}}}
< {"requestId":"2","runEvent":{"sequence":3,"time":"2026-12-25T03:34:19.863060Z","permissionRequest":{"permissionRequestId":"1","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_PENDING","command":"npm test"},"options":[{"optionId":"allow","label":"Allow once","kind":"PERMISSION_OPTION_KIND_ALLOW_ONCE"},{"optionId":"reject","label":"Reject","kind":"PERMISSION_OPTION_KIND_REJECT_ONCE"}]}}}
> {"id":"3","answerPermission":{"runId":"2","permissionRequestId":"1","optionId":"allow"}}
< {"requestId":"2","runEvent":{"sequence":4,"time":"2026-12-25T03:34:21.759840Z","permissionResolved":{"permissionRequestId":"1","optionId":"allow"}}}
< {"requestId":"3","answerPermission":{}}
< {"requestId":"2","runEvent":{"sequence":5,"time":"2026-12-25T03:34:21.762122Z","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_COMPLETED","command":"npm test","output":"3 tests passed"}}}
< {"requestId":"2","run":{"outcome":"RUN_OUTCOME_COMPLETED"}}
```

## Agent status {#agent-status}

`listAgents` returns one entry in `agents` for each supported agent, even when it is not installed:

| Field            | Values                                                                                                             |
| ---------------- | ------------------------------------------------------------------------------------------------------------------ |
| `agent`          | `AGENT_CODEX`, `AGENT_CLAUDE_CODE`, `AGENT_GROK`, `AGENT_ANTIGRAVITY`, `AGENT_OPENCODE`                            |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`, `INSTALL_STATE_INCOMPATIBLE`, `INSTALL_STATE_INSTALLED`                             |
| `version`        | The installed version. Missing when it is unknown.                                                                 |
| `minimumVersion` | The oldest version that `byoa` supports.                                                                           |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`, `LOGIN_STATE_LOGGED_IN`, `LOGIN_STATE_UNKNOWN`                                           |
| `account`        | `kind` (`ACCOUNT_KIND_SUBSCRIPTION`, `ACCOUNT_KIND_API_KEY` or `ACCOUNT_KIND_OTHER`), `displayName` and `planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`, `LOGIN_METHOD_DEVICE_CODE`. Missing when the user logs in with the agent itself.           |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`, `AGENT_CAPABILITY_RESUME_SESSION`, `AGENT_CAPABILITY_LOGOUT`               |

An agent is ready when it is installed and logged in. `byoa` sends no message when a state changes. Ask again after the user takes an action.

A `loginProgress` message has one of these steps. A later step replaces the earlier one:

- `browser` with `url` and `openedByAgent`. Open the page, unless the agent opened it.
- `deviceCode` with `verificationUrl`, `userCode` and, when the agent reports it, `expireTime`.

## Run events

Each `runEvent` has a `sequence`, which starts at 1 and has no gaps, a `time` and one of these events:

| Event                | Content                                                                                                 |
| -------------------- | ------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` and `model`. The first event of a run that reached the agent.                               |
| `messageChunk`       | `textId` and `text`. Append the parts with the same `textId`.                                           |
| `reasoningChunk`     | `textId` and `text` of the reasoning.                                                                   |
| `toolCall`           | The complete current state of a tool call. It replaces the earlier state with the same `toolCallId`.    |
| `permissionRequest`  | `permissionRequestId`, `toolCall`, `reason` and `options`. Send `answerPermission` with one `optionId`. |
| `permissionResolved` | The request is closed. `optionId` is missing when it closed without an answer.                          |

A `toolCall` has `toolCallId`, `title`, `kind`, `status`, `command`, `paths`, `diffs` (`path` and `unifiedDiff`), `output` and `truncated`.

Since protocol `1.1`, a `toolCall` of the kind `TOOL_KIND_EXECUTE` can also have `workingDirectory` and `workingDirectoryOutsideRun`. The drivers for Grok Build, Antigravity CLI and OpenCode set them when the agent reports a location. `workingDirectoryOutsideRun` is `true` when the directory is outside the run directory or `byoa` cannot resolve it.

- `kind`: `TOOL_KIND_READ`, `TOOL_KIND_EDIT`, `TOOL_KIND_SEARCH`, `TOOL_KIND_EXECUTE`, `TOOL_KIND_FETCH` or `TOOL_KIND_OTHER`
- `status`: `TOOL_CALL_STATUS_PENDING`, `TOOL_CALL_STATUS_IN_PROGRESS`, `TOOL_CALL_STATUS_COMPLETED` or `TOOL_CALL_STATUS_FAILED`

`permissionMode` must be `PERMISSION_MODE_ASK` or `PERMISSION_MODE_AUTO_APPROVE`. There is no default.

The `outcome` of the final `run` message is `RUN_OUTCOME_COMPLETED`, `RUN_OUTCOME_REFUSED`, `RUN_OUTCOME_LIMIT_REACHED` or `RUN_OUTCOME_REJECTED`. A failed or cancelled run ends with `error`. It has a `code`, a `message` for developers and, when the agent reports it, a `retryTime`. See [all error codes](/guide/byoa/troubleshooting#error-codes).

## Agent processes

- Codex, Grok, Antigravity and OpenCode have one process for all sessions of a connection, and OpenCode has a second one for automatic approval. Claude Code has one process for each run.
- `byoa` stops a process that has had no work for 5 minutes. The next run starts it again.
- When a process ends unexpectedly, its other active runs and logins end with `ERROR_CODE_AGENT_FAILED`.
- `listAgents` restarts an idle agent process, so that it picks up a login or logout from another program.

## End the connection

Close stdin. `byoa` then cancels the runs and the logins, stops the agents and exits within 25 seconds. This also happens when your application crashes.

Keep reading stdout while the connection is open. If you do not read it and also send many requests, `byoa` stops after 30 seconds.

## Write a transport

`@delino/byoa-react` works with any object that implements `Transport`. A transport opens a connection, sends the messages in order and reports when the connection ends:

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

- If the connection cannot be opened, reject `connect` with a `TransportError`, and do not call a handler.
- Call `onClose` exactly once for an opened connection. Do not pass on any message after it.
- Reject `send` if the connection is closed.

| `TransportCloseReason` | Use it when                                  | `AgentSetup` shows        |
| ---------------------- | -------------------------------------------- | ------------------------- |
| `CommandNotFound`      | The `byoa` executable is missing.            | **BYOA is not installed** |
| `StartFailed`          | `byoa` did not start.                        | **BYOA stopped**          |
| `UnexpectedExit`       | The connection ended without you closing it. | **BYOA stopped**          |
| `Closed`               | Your code called `close`.                    | Nothing                   |

### Example for Node.js

Install the packages. `@bufbuild/protobuf` must have the same version as in the BYOA packages:

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

This file, `transport.ts`, starts `byoa` as a child process:

```ts
import { spawn } from "node:child_process";
import { fromJsonString, toJsonString } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  TransportError,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";

export function createStdioTransport(
  command: string,
  allowedDirectories: string[],
): Transport {
  return {
    async connect(handlers) {
      const child = spawn(
        command,
        [
          "serve",
          "--stdio",
          ...allowedDirectories.flatMap((path) => ["--allow-dir", path]),
        ],
        { stdio: ["pipe", "pipe", "ignore"] },
      );
      await new Promise<void>((resolve, reject) => {
        child.once("spawn", resolve);
        child.once("error", (cause: NodeJS.ErrnoException) => {
          const reason =
            cause.code === "ENOENT"
              ? TransportCloseReason.CommandNotFound
              : TransportCloseReason.StartFailed;
          reject(new TransportError(reason, { cause }));
        });
      });

      let closed = false;
      const finish = (reason: TransportCloseReason) => {
        if (closed) return;
        closed = true;
        handlers.onClose(reason);
      };
      let rest = "";
      child.stdout.setEncoding("utf8");
      child.stdout.on("data", (text: string) => {
        const lines = (rest + text).split("\n");
        rest = lines.pop() ?? "";
        for (const line of lines) {
          if (closed) return;
          handlers.onMessage(
            fromJsonString(ServerMessageSchema, line, {
              ignoreUnknownFields: true,
            }),
          );
        }
      });
      // A write to an ended process fails. The event "close" reports the end.
      child.stdin.on("error", () => {});
      child.once("close", () => finish(TransportCloseReason.UnexpectedExit));

      return {
        async send(message) {
          if (closed) throw new TransportError(TransportCloseReason.Closed);
          child.stdin.write(`${toJsonString(ClientMessageSchema, message)}\n`);
        },
        async close() {
          finish(TransportCloseReason.Closed);
          child.stdin.end();
        },
      };
    },
  };
}
```

This program uses the transport without React. It prints Codex's answer and rejects each permission request:

```ts
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Agent } from "@delino/byoa-protocol/v1/agent_pb";
import {
  PermissionMode,
  PermissionOptionKind,
} from "@delino/byoa-protocol/v1/run_pb";
import { ClientMessageSchema, ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
import { createStdioTransport } from "./transport.ts";

type Request = MessageInitShape<typeof ClientMessageSchema>["request"];

const directory = process.cwd();
let next = 1;
const send = (request: Request) =>
  connection.send(create(ClientMessageSchema, { id: String(next++), request }));

const connection = await createStdioTransport("byoa", [directory]).connect({
  onClose: (reason) => console.error(`connection: ${reason}`),
  onMessage: ({ requestId, message }) => {
    if (message.case === "error") {
      console.error(ErrorCode[message.value.code], message.value.message);
      void connection.close();
    } else if (message.case === "run") {
      void connection.close();
    } else if (message.case === "runEvent") {
      const { event } = message.value;
      if (event.case === "messageChunk") {
        process.stdout.write(event.value.text);
      } else if (event.case === "permissionRequest") {
        const option = event.value.options.find(
          ({ kind }) => kind === PermissionOptionKind.REJECT_ONCE,
        );
        void send({
          case: "answerPermission",
          value: {
            runId: requestId,
            permissionRequestId: event.value.permissionRequestId,
            optionId: option?.optionId,
          },
        });
      }
    }
  },
});

await send({
  case: "hello",
  value: { protocolVersion: { major: 1, minor: 0 }, clientName: "example" },
});
await send({
  case: "startRun",
  value: {
    agent: Agent.CODEX,
    prompt: "Explain this repository",
    workingDirectory: directory,
    permissionMode: PermissionMode.ASK,
  },
});
```

Save it as `run.ts` and start it with `node run.ts` in Node.js 24 or later.

In an application with a web interface, such as Electron, keep this code in the main process. The web content must not select the command or the directories.

## Next steps

- [Security and data](/guide/byoa/security) describes the boundary between your code and the web content.
- [Troubleshooting](/guide/byoa/troubleshooting) lists the error codes.
