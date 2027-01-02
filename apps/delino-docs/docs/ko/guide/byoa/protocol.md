# 프로토콜 및 전송 계층

`byoa serve --stdio`는 표준 입력과 표준 출력을 통해 애플리케이션에 서비스를 제공합니다. Electron, 편집기 확장 프로그램 또는 다른 언어로 작성한 프로그램 등에서 Tauri를 사용하지 않는 경우 프로토콜을 직접 사용하세요.

프로토콜 버전은 `1.1`입니다. `byoa` 0.2.6 이하는 `1.0`을 사용합니다. 메시지의 패키지 이름은 `delino.byoa.v1`입니다. [메시지 정의](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1)는 Protocol Buffers 파일로 작성되어 있습니다.

## 서버 시작

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir`은 지정한 디렉터리와 그 하위 디렉터리에서 실행을 허용합니다. 경로는 절대 경로여야 하며 디렉터리가 존재해야 합니다. 디렉터리를 더 지정하려면 플래그를 반복해서 사용하세요. 이 플래그가 없으면 어떤 실행도 시작할 수 없습니다.
- `--allow-auto-approve`는 자동 승인을 사용하는 실행을 허용합니다.
- `--allow-codex-persistent-rules`는 Codex 명령어 접두사를 영구적으로 승인하는 옵션을 제공합니다.
- `--agent-path <agent>=<path>`는 에이전트의 실행 파일을 선택합니다.

이 인수들이 정책을 결정합니다. 어떤 메시지로도 정책을 변경할 수 없습니다. 신뢰할 수 없는 코드가 이 인수들을 선택하도록 허용하지 마세요.

`byoa`는 표준 출력에 메시지만 씁니다. 로그는 한 줄에 JSON 객체 하나씩 표준 오류로 출력합니다. 표준 오류 버퍼가 가득 차지 않도록 표준 오류를 읽거나 폐기하세요.

## 메시지 형식

- 각 메시지는 줄 바꿈 문자(LF)로 끝나는 한 줄의 UTF-8 인코딩 JSON 객체입니다. 클라이언트는 `ClientMessage`를 쓰고 `byoa`는 `ServerMessage`를 씁니다.
- JSON은 Protocol Buffers의 표준 JSON 형식을 따릅니다. 필드 이름은 소문자로 시작하는 카멜 표기법을 사용하고, 열거형 값은 전체 이름으로, 시간은 RFC 3339 문자열로 표시합니다.
- 값이 비어 있거나 0인 필드는 생략됩니다. JSON의 공백은 달라질 수 있으므로 JSON 파서를 사용하세요.
- 한 줄의 최대 크기는 4 MiB입니다. 이보다 긴 줄에 대해 `byoa`는 `ERROR_CODE_INVALID_REQUEST`로 응답합니다.
- 알 수 없는 필드, 열거형 값 및 메시지는 무시하세요. 이후 마이너 버전에서 추가될 수 있습니다.

## 요청

각 요청에는 클라이언트가 지정하는 `id`가 있습니다. 이 값은 연결 내에서 고유해야 하며 최대 128바이트입니다. 각 응답의 `requestId`에는 같은 값이 들어 있습니다. 여러 요청이 동시에 실행될 수 있으며 응답이 서로 뒤섞일 수 있습니다.

각 요청은 응답 또는 `error` 중 정확히 하나의 최종 메시지를 받습니다. `login`과 `startRun`만 최종 메시지 전에 진행 상황 메시지를 받습니다.

| 요청               | 필드                                                                          | 진행 상황       | 최종 메시지        |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion` (`major`, `minor`), `clientName`, `clientVersion`           | 없음            | `hello`            |
| `listAgents`       | 없음                                                                          | 없음            | `listAgents`       |
| `login`            | `agent`, `method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | 없음            | `logout`           |
| `startRun`         | `agent`, `prompt`, `workingDirectory`, `permissionMode`, `sessionId`, `model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`, `permissionRequestId`, `optionId`                                    | 없음            | `answerPermission` |
| `cancel`           | `targetId`                                                                    | 없음            | `cancel`           |

- 첫 번째 요청은 반드시 `hello`여야 합니다. `byoa`는 그보다 앞서 들어오는 모든 요청을 거부합니다.
- `runId`와 `targetId`는 `startRun` 또는 `login` 요청의 `id`입니다.
- `cancel` 요청 후 대상이 이미 종료된 경우가 아니라면 대상은 `ERROR_CODE_CANCELLED`로 종료됩니다.
- 클라이언트가 보낸 줄의 ID를 `byoa`가 사용할 수 없었던 경우에만 오류에 `requestId`가 없습니다.

## 예시

다음은 실행을 시작하고 명령 하나를 허용하는 예시입니다. `>`는 클라이언트가 쓰는 줄을, `<`는 `byoa`가 쓰는 줄을 나타냅니다.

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

## 에이전트 상태 {#agent-status}

`listAgents`는 설치 여부와 관계없이 지원하는 각 에이전트에 대해 `agents`에 항목 하나를 반환합니다.

| 필드             | 값                                                                                                                  |
| ---------------- | ------------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AGENT_CODEX`, `AGENT_CLAUDE_CODE`, `AGENT_GROK`, `AGENT_ANTIGRAVITY`, `AGENT_OPENCODE`                             |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`, `INSTALL_STATE_INCOMPATIBLE`, `INSTALL_STATE_INSTALLED`                              |
| `version`        | 설치된 버전입니다. 알 수 없는 경우 생략됩니다.                                                                      |
| `minimumVersion` | `byoa`가 지원하는 가장 오래된 버전입니다.                                                                           |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`, `LOGIN_STATE_LOGGED_IN`, `LOGIN_STATE_UNKNOWN`                                            |
| `account`        | `kind` (`ACCOUNT_KIND_SUBSCRIPTION`, `ACCOUNT_KIND_API_KEY` 또는 `ACCOUNT_KIND_OTHER`), `displayName` 및 `planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`, `LOGIN_METHOD_DEVICE_CODE`. 사용자가 에이전트 자체에서 로그인하는 경우 생략됩니다.          |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`, `AGENT_CAPABILITY_RESUME_SESSION`, `AGENT_CAPABILITY_LOGOUT`                |

에이전트가 설치되어 있고 로그인된 상태이면 사용할 준비가 된 것입니다. `byoa`는 상태가 변경되어도 메시지를 보내지 않습니다. 사용자가 작업을 수행한 후 상태를 다시 요청하세요.

`loginProgress` 메시지에는 다음 단계 중 하나가 포함됩니다. 이후 단계가 이전 단계를 대체합니다.

- `browser`에는 `url`과 `openedByAgent`가 포함됩니다. 에이전트가 페이지를 열지 않았다면 페이지를 여세요.
- `deviceCode`에는 `verificationUrl`, `userCode`가 포함되며, 에이전트가 보고하는 경우 `expireTime`도 포함됩니다.

## 실행 이벤트

각 `runEvent`에는 1부터 시작하여 빠짐없이 증가하는 `sequence`, `time` 및 다음 이벤트 중 하나가 포함됩니다.

| 이벤트               | 내용                                                                                                                |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId`와 `model`. 에이전트에 도달한 실행의 첫 번째 이벤트입니다.                                               |
| `messageChunk`       | `textId`와 `text`. `textId`가 같은 부분을 이어 붙이세요.                                                            |
| `reasoningChunk`     | 추론의 `textId`와 `text`.                                                                                           |
| `toolCall`           | 도구 호출의 전체 현재 상태입니다. `toolCallId`가 같은 이전 상태를 대체합니다.                                       |
| `permissionRequest`  | `permissionRequestId`, `toolCall`, `reason` 및 `options`. `optionId` 하나를 지정하여 `answerPermission`을 보내세요. |
| `permissionResolved` | 요청이 종료되었습니다. 응답 없이 종료된 경우 `optionId`가 생략됩니다.                                               |

`toolCall`에는 `toolCallId`, `title`, `kind`, `status`, `command`, `paths`, `diffs` (`path` 및 `unifiedDiff`), `output` 및 `truncated`가 포함됩니다.

프로토콜 `1.1`부터 종류가 `TOOL_KIND_EXECUTE`인 `toolCall`에는 `workingDirectory`와 `workingDirectoryOutsideRun`도 포함될 수 있습니다. Grok Build, Antigravity CLI, OpenCode 드라이버는 에이전트가 위치를 알려 주면 이 필드를 설정합니다. 디렉터리가 실행 디렉터리 밖에 있거나 `byoa`가 실제 경로를 확인할 수 없으면 `workingDirectoryOutsideRun`은 `true`입니다.

- `kind`: `TOOL_KIND_READ`, `TOOL_KIND_EDIT`, `TOOL_KIND_SEARCH`, `TOOL_KIND_EXECUTE`, `TOOL_KIND_FETCH` 또는 `TOOL_KIND_OTHER`
- `status`: `TOOL_CALL_STATUS_PENDING`, `TOOL_CALL_STATUS_IN_PROGRESS`, `TOOL_CALL_STATUS_COMPLETED` 또는 `TOOL_CALL_STATUS_FAILED`

`permissionMode`는 반드시 `PERMISSION_MODE_ASK` 또는 `PERMISSION_MODE_AUTO_APPROVE`여야 합니다. 기본값은 없습니다.

최종 `run` 메시지의 `outcome`은 `RUN_OUTCOME_COMPLETED`, `RUN_OUTCOME_REFUSED`, `RUN_OUTCOME_LIMIT_REACHED` 또는 `RUN_OUTCOME_REJECTED`입니다. 실패하거나 취소된 실행은 `error`로 종료됩니다. 여기에는 `code`, 개발자용 `message`가 포함되며, 에이전트가 보고하는 경우 `retryTime`도 포함됩니다. [모든 오류 코드](/ko/guide/byoa/troubleshooting#error-codes)를 참조하세요.

## 에이전트 프로세스

- Codex, Grok, Antigravity 및 OpenCode는 각각 한 연결의 모든 세션에 프로세스 하나를 사용합니다. OpenCode에는 자동 승인을 위한 두 번째 프로세스가 있습니다. Claude Code는 실행마다 프로세스 하나를 사용합니다.
- `byoa`는 5분 동안 작업이 없었던 프로세스를 중지합니다. 다음 실행 시 프로세스를 다시 시작합니다.
- 프로세스가 예기치 않게 종료되면 해당 프로세스에서 진행 중이던 다른 실행과 로그인은 `ERROR_CODE_AGENT_FAILED`로 종료됩니다.
- `listAgents`는 유휴 상태인 에이전트 프로세스를 다시 시작하므로, 다른 프로그램에서 한 로그인이나 로그아웃이 반영됩니다.

## 연결 종료

표준 입력을 닫으세요. 그러면 `byoa`가 실행과 로그인을 취소하고 에이전트를 중지한 후 25초 이내에 종료됩니다. 애플리케이션이 비정상적으로 종료되는 경우에도 마찬가지입니다.

연결이 열려 있는 동안 표준 출력을 계속 읽으세요. 표준 출력을 읽지 않으면서 많은 요청을 보내면 `byoa`가 30초 후에 중지됩니다.

## 전송 계층 작성

`@delino/byoa-react`는 `Transport`를 구현하는 모든 객체와 함께 작동합니다. 전송 계층은 연결을 열고 메시지를 순서대로 보내며 연결 종료를 알립니다.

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

- 연결을 열 수 없으면 `TransportError`로 `connect`를 거부하고 핸들러를 호출하지 마세요.
- 열린 연결마다 `onClose`를 정확히 한 번 호출하세요. 그 이후에는 메시지를 전달하지 마세요.
- 연결이 닫혀 있으면 `send`를 거부하세요.

| `TransportCloseReason` | 사용 조건                                            | `AgentSetup` 표시 내용    |
| ---------------------- | ---------------------------------------------------- | ------------------------- |
| `CommandNotFound`      | `byoa` 실행 파일이 없습니다.                         | **BYOA is not installed** |
| `StartFailed`          | `byoa`가 시작되지 않았습니다.                        | **BYOA stopped**          |
| `UnexpectedExit`       | 코드에서 연결을 닫지 않았는데 연결이 종료되었습니다. | **BYOA stopped**          |
| `Closed`               | 코드에서 `close`를 호출했습니다.                     | 표시 안 함                |

### Node.js 예시

패키지를 설치하세요. `@bufbuild/protobuf`는 BYOA 패키지에서 사용하는 버전과 동일해야 합니다.

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

다음 `transport.ts` 파일은 `byoa`를 자식 프로세스로 시작합니다.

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

다음 프로그램은 React 없이 전송 계층을 사용합니다. Codex의 응답을 출력하고 모든 권한 요청을 거부합니다.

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

`run.ts`로 저장하고 Node.js 24 이상에서 `node run.ts`로 실행하세요.

Electron과 같이 웹 인터페이스가 있는 애플리케이션에서는 이 코드를 메인 프로세스에 두세요. 웹 콘텐츠가 명령이나 디렉터리를 선택할 수 없도록 해야 합니다.

## 다음 단계

- [보안 및 데이터](/ko/guide/byoa/security)에서는 코드와 웹 콘텐츠 사이의 경계를 설명합니다.
- [문제 해결](/ko/guide/byoa/troubleshooting)에서는 오류 코드를 확인할 수 있습니다.
