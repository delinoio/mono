# 协议和传输

`byoa serve --stdio` 通过标准输入和标准输出为应用程序提供服务。如果不使用 Tauri，例如在 Electron、编辑器扩展或用其他语言编写的程序中，可以直接使用此协议。

协议版本为 `1.1`。`byoa` 0.2.6 及更早版本使用 `1.0`。消息的包名为 `delino.byoa.v1`。[消息定义](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1)采用 Protocol Buffers 文件格式。

## 启动服务器

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` 允许在指定目录及其子目录中启动运行。路径必须是绝对路径，且目录必须存在。可重复使用此选项来指定更多目录。如果不指定此选项，则无法启动任何运行。
- `--allow-auto-approve` 允许使用自动批准的运行。
- `--allow-codex-persistent-rules` 提供永久批准 Codex 命令前缀的选项。
- `--agent-path <agent>=<path>` 指定智能体的可执行文件。

这些参数决定了策略。任何消息都无法更改它们。切勿让不受信任的代码指定这些参数。

`byoa` 仅将消息写入标准输出。日志写入标准错误，每行一个 JSON 对象。请读取或丢弃标准错误中的内容，以免缓冲区填满。

## 消息格式

- 每条消息都是一个采用 UTF-8 编码的 JSON 对象，独占一行，以换行符（LF）结尾。您写入 `ClientMessage`，而 `byoa` 写入 `ServerMessage`。
- JSON 采用 Protocol Buffers 的标准 JSON 格式：字段名使用小驼峰命名法，枚举值使用完整名称，时间使用 RFC 3339 字符串。
- 值为空或零的字段会被省略。JSON 中的空格可能会变化，因此请使用 JSON 解析器。
- 每行最多 4 MiB。如果某行超过此限制，`byoa` 会返回 `ERROR_CODE_INVALID_REQUEST`。
- 忽略无法识别的字段、枚举值和消息。后续的次版本可能会添加这些内容。

## 请求

每个请求都有一个由您指定的 `id`。它在当前连接中必须唯一，长度不得超过 128 字节。每条响应的 `requestId` 都与此值相同。多个请求可以并发执行，响应也可能交错到达。

每个请求恰好收到一条最终消息：对应的响应或 `error`。只有 `login` 和 `startRun` 会在最终消息之前收到进度消息。

| 请求               | 字段                                                                          | 进度            | 最终消息           |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion`（`major`、`minor`）、`clientName`、`clientVersion`          | 无              | `hello`            |
| `listAgents`       | 无                                                                            | 无              | `listAgents`       |
| `login`            | `agent`、`method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | 无              | `logout`           |
| `startRun`         | `agent`、`prompt`、`workingDirectory`、`permissionMode`、`sessionId`、`model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`、`permissionRequestId`、`optionId`                                    | 无              | `answerPermission` |
| `cancel`           | `targetId`                                                                    | 无              | `cancel`           |

- `hello` 必须是第一个请求。`byoa` 会拒绝在此之前收到的所有请求。
- `runId` 和 `targetId` 的值为 `startRun` 或 `login` 请求的 `id`。
- 发送 `cancel` 后，目标请求会以 `ERROR_CODE_CANCELLED` 结束，除非它已先行结束。
- 只有当 `byoa` 无法使用您所发送行中的 ID 时，错误消息才会省略 `requestId`。

## 示例

以下各行启动一次运行并允许执行一条命令。`>` 表示您写入的行，`<` 表示 `byoa` 写入的行：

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

## 智能体状态 {#agent-status}

`listAgents` 会在 `agents` 中为每个受支持的智能体返回一个条目，即使该智能体尚未安装：

| 字段             | 值                                                                                                                 |
| ---------------- | ------------------------------------------------------------------------------------------------------------------ |
| `agent`          | `AGENT_CODEX`、`AGENT_CLAUDE_CODE`、`AGENT_GROK`、`AGENT_ANTIGRAVITY`、`AGENT_OPENCODE`                            |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`、`INSTALL_STATE_INCOMPATIBLE`、`INSTALL_STATE_INSTALLED`                             |
| `version`        | 已安装的版本。版本未知时省略。                                                                                     |
| `minimumVersion` | `byoa` 支持的最低版本。                                                                                            |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`、`LOGIN_STATE_LOGGED_IN`、`LOGIN_STATE_UNKNOWN`                                           |
| `account`        | `kind`（`ACCOUNT_KIND_SUBSCRIPTION`、`ACCOUNT_KIND_API_KEY` 或 `ACCOUNT_KIND_OTHER`）、`displayName` 和 `planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`、`LOGIN_METHOD_DEVICE_CODE`。用户通过智能体本身登录时省略。                                 |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`、`AGENT_CAPABILITY_RESUME_SESSION`、`AGENT_CAPABILITY_LOGOUT`               |

智能体安装完成且已登录后即处于就绪状态。状态发生变化时，`byoa` 不会发送消息。请在用户执行操作后重新查询。

每条 `loginProgress` 消息都包含以下步骤之一。后续步骤会替换之前的步骤：

- `browser` 包含 `url` 和 `openedByAgent`。如果智能体尚未打开该页面，请打开它。
- `deviceCode` 包含 `verificationUrl`、`userCode`，以及智能体提供的 `expireTime`（如有）。

## 运行事件

每条 `runEvent` 消息都包含从 1 开始且连续递增的 `sequence`、`time` 和以下事件之一：

| 事件                 | 内容                                                                                                      |
| -------------------- | --------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` 和 `model`。这是运行到达智能体后的第一个事件。                                                |
| `messageChunk`       | `textId` 和 `text`。将具有相同 `textId` 的片段依次拼接起来。                                              |
| `reasoningChunk`     | 推理内容的 `textId` 和 `text`。                                                                           |
| `toolCall`           | 工具调用的完整当前状态。它会替换具有相同 `toolCallId` 的先前状态。                                        |
| `permissionRequest`  | `permissionRequestId`、`toolCall`、`reason` 和 `options`。发送 `answerPermission` 并指定一个 `optionId`。 |
| `permissionResolved` | 权限请求已关闭。如果关闭时未收到答复，则省略 `optionId`。                                                 |

`toolCall` 包含 `toolCallId`、`title`、`kind`、`status`、`command`、`paths`、`diffs`（`path` 和 `unifiedDiff`）、`output` 和 `truncated`。

从协议 `1.1` 起，类型为 `TOOL_KIND_EXECUTE` 的 `toolCall` 还可能包含 `workingDirectory` 和 `workingDirectoryOutsideRun`。当智能体报告位置时，Grok Build、Antigravity CLI 和 OpenCode 的驱动会设置这些字段。如果目录位于运行目录之外，或 `byoa` 无法解析该目录，`workingDirectoryOutsideRun` 为 `true`。

- `kind`：`TOOL_KIND_READ`、`TOOL_KIND_EDIT`、`TOOL_KIND_SEARCH`、`TOOL_KIND_EXECUTE`、`TOOL_KIND_FETCH` 或 `TOOL_KIND_OTHER`
- `status`：`TOOL_CALL_STATUS_PENDING`、`TOOL_CALL_STATUS_IN_PROGRESS`、`TOOL_CALL_STATUS_COMPLETED` 或 `TOOL_CALL_STATUS_FAILED`

`permissionMode` 必须为 `PERMISSION_MODE_ASK` 或 `PERMISSION_MODE_AUTO_APPROVE`。没有默认值。

最终的 `run` 消息中的 `outcome` 为 `RUN_OUTCOME_COMPLETED`、`RUN_OUTCOME_REFUSED`、`RUN_OUTCOME_LIMIT_REACHED` 或 `RUN_OUTCOME_REJECTED`。运行失败或取消时，以 `error` 结束。错误消息包含 `code`、面向开发者的 `message`，以及智能体提供的 `retryTime`（如有）。请参阅[所有错误代码](/zh-Hans/guide/byoa/troubleshooting#error-codes)。

## 智能体进程

- 在同一连接中，Codex、Grok、Antigravity 和 OpenCode 各自使用一个进程处理所有会话。OpenCode 另有一个进程用于自动批准。Claude Code 为每次运行使用一个进程。
- `byoa` 会停止空闲达 5 分钟的进程。下次运行时会重新启动该进程。
- 如果某个进程意外结束，该进程中其他正在进行的运行和登录操作都会以 `ERROR_CODE_AGENT_FAILED` 结束。
- `listAgents` 会重新启动空闲的智能体进程，以便检测到在其他程序中进行的登录或退出登录。

## 结束连接

关闭标准输入。随后，`byoa` 会取消运行和登录操作，停止智能体，并在 25 秒内退出。应用程序崩溃时也会如此。

连接保持打开时，请持续读取标准输出。如果不读取标准输出，同时又发送大量请求，`byoa` 会在 30 秒后停止。

## 编写传输层

`@delino/byoa-react` 可以与任何实现了 `Transport` 的对象配合使用。传输层负责打开连接、按顺序发送消息并通知连接结束：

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

- 如果无法打开连接，请让 `connect` 以 `TransportError` 拒绝，且不要调用任何处理程序。
- 对于已打开的连接，必须且只能调用一次 `onClose`。调用后不要再传递任何消息。
- 如果连接已关闭，请拒绝 `send`。

| `TransportCloseReason` | 使用场景                         | `AgentSetup` 显示的内容   |
| ---------------------- | -------------------------------- | ------------------------- |
| `CommandNotFound`      | 找不到 `byoa` 可执行文件。       | **BYOA is not installed** |
| `StartFailed`          | `byoa` 启动失败。                | **BYOA stopped**          |
| `UnexpectedExit`       | 连接已结束，但并非由您主动关闭。 | **BYOA stopped**          |
| `Closed`               | 您的代码调用了 `close`。         | 不显示任何内容            |

### Node.js 示例

安装以下包。`@bufbuild/protobuf` 的版本必须与 BYOA 各包所用的版本相同：

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

以下 `transport.ts` 文件将 `byoa` 作为子进程启动：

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

以下程序在不使用 React 的情况下使用该传输层。它会输出 Codex 的回答，并拒绝所有权限请求：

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

将其保存为 `run.ts`，然后在 Node.js 24 或更高版本中使用 `node run.ts` 启动。

在具有 Web 界面的应用程序（例如 Electron 应用程序）中，请将此代码保留在主进程中。不得让 Web 内容指定命令或目录。

## 后续步骤

- [安全与数据](/zh-Hans/guide/byoa/security)介绍了您的代码与 Web 内容之间的边界。
- [故障排查](/zh-Hans/guide/byoa/troubleshooting)列出了错误代码。
