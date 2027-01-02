# プロトコルとトランスポート

`byoa serve --stdio` は、標準入力と標準出力を介してアプリケーションにサービスを提供します。Electron、エディターの拡張機能、他の言語で書かれたプログラムなど、Tauri を使用しない場合は、プロトコルを直接使用します。

プロトコルのバージョンは `1.1` です。`byoa` 0.2.6 以前は `1.0` を使います。メッセージのパッケージ名は `delino.byoa.v1` です。[メッセージ定義](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1)は Protocol Buffers ファイルです。

## サーバーを起動する

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` は、指定したディレクトリとそのサブディレクトリでの実行を許可します。パスは絶対パスで、ディレクトリは存在している必要があります。複数のディレクトリを指定するには、このフラグを繰り返します。指定しない場合、実行を開始できません。
- `--allow-auto-approve` は、自動承認での実行を許可します。
- `--allow-codex-persistent-rules` は、Codex のコマンドの接頭辞を恒久的に承認する選択肢を表示します。
- `--agent-path <agent>=<path>` は、エージェントの実行ファイルを指定します。

これらの引数がポリシーを定めます。どのメッセージを使っても変更できません。信頼できないコードにこれらの引数を選択させないでください。

`byoa` は標準出力にメッセージのみを書き込みます。ログは標準エラー出力に、1 行につき 1 つの JSON オブジェクトとして出力されます。バッファーがいっぱいにならないように、標準エラー出力を読み取るか破棄してください。

## メッセージ形式

- 各メッセージは、改行文字（LF）で終わる 1 行の UTF-8 エンコードされた JSON オブジェクトです。クライアントは `ClientMessage` を書き込み、`byoa` は `ServerMessage` を書き込みます。
- JSON は Protocol Buffers の標準 JSON 形式です。フィールド名はローワーキャメルケース、列挙値は完全な名前、時刻は RFC 3339 形式の文字列で表します。
- 値が空またはゼロのフィールドは省略されます。JSON 内の空白は変わることがあるため、JSON パーサーを使用してください。
- 1 行の上限は 4 MiB です。これを超える行に対して、`byoa` は `ERROR_CODE_INVALID_REQUEST` を返します。
- 未知のフィールド、列挙値、メッセージは無視してください。今後のマイナーバージョンで追加される可能性があります。

## リクエスト

各リクエストには、クライアントが選択する `id` があります。接続内で一意である必要があり、上限は 128 バイトです。各応答の `requestId` には同じ値が入ります。複数のリクエストを同時に実行でき、それぞれの応答が混在することがあります。

各リクエストに対して、最終メッセージが必ず 1 つだけ返されます。リクエストへの応答または `error` です。最終メッセージの前に進捗メッセージが返されるのは、`login` と `startRun` のみです。

| リクエスト         | フィールド                                                                    | 進捗            | 最終メッセージ     |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion`（`major`、`minor`）、`clientName`、`clientVersion`          | なし            | `hello`            |
| `listAgents`       | なし                                                                          | なし            | `listAgents`       |
| `login`            | `agent`、`method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | なし            | `logout`           |
| `startRun`         | `agent`、`prompt`、`workingDirectory`、`permissionMode`、`sessionId`、`model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`、`permissionRequestId`、`optionId`                                    | なし            | `answerPermission` |
| `cancel`           | `targetId`                                                                    | なし            | `cancel`           |

- 最初のリクエストは `hello` である必要があります。`byoa` は、それより前のリクエストをすべて拒否します。
- `runId` と `targetId` には、`startRun` または `login` リクエストの `id` を使用します。
- `cancel` の後、対象のリクエストは、先に終了していない限り `ERROR_CODE_CANCELLED` で終了します。
- エラーで `requestId` が省略されるのは、`byoa` が送信された行の ID を使用できなかった場合のみです。

## 例

次の各行は、実行を開始し、1 つのコマンドを許可する例です。`>` はクライアントが書き込む行、`<` は `byoa` が書き込む行を示します。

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

## エージェントの状態 {#agent-status}

`listAgents` は、インストールされていないものも含め、サポート対象のエージェントごとに 1 つのエントリを `agents` に含めて返します。

| フィールド       | 値                                                                                                                        |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AGENT_CODEX`、`AGENT_CLAUDE_CODE`、`AGENT_GROK`、`AGENT_ANTIGRAVITY`、`AGENT_OPENCODE`                                   |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`、`INSTALL_STATE_INCOMPATIBLE`、`INSTALL_STATE_INSTALLED`                                    |
| `version`        | インストールされているバージョン。不明な場合は省略されます。                                                              |
| `minimumVersion` | `byoa` がサポートする最も古いバージョン。                                                                                 |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`、`LOGIN_STATE_LOGGED_IN`、`LOGIN_STATE_UNKNOWN`                                                  |
| `account`        | `kind`（`ACCOUNT_KIND_SUBSCRIPTION`、`ACCOUNT_KIND_API_KEY`、`ACCOUNT_KIND_OTHER` のいずれか）、`displayName`、`planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`、`LOGIN_METHOD_DEVICE_CODE`。ユーザーがエージェント自体でログインする場合は省略されます。          |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`、`AGENT_CAPABILITY_RESUME_SESSION`、`AGENT_CAPABILITY_LOGOUT`                      |

エージェントがインストールされ、ログイン済みであれば、使用できます。状態が変わっても `byoa` はメッセージを送信しません。ユーザーの操作後に再度問い合わせてください。

`loginProgress` メッセージには、次のいずれかのステップが含まれます。後のステップが前のステップを置き換えます。

- `browser` には `url` と `openedByAgent` が含まれます。エージェントがページを開いていない場合は、ページを開いてください。
- `deviceCode` には `verificationUrl`、`userCode` と、エージェントが報告した場合は `expireTime` が含まれます。

## 実行イベント

各 `runEvent` には、1 から始まり欠番のない `sequence`、`time`、および次のイベントのいずれか 1 つが含まれます。

| イベント             | 内容                                                                                                                 |
| -------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` と `model`。実行がエージェントに到達した場合の最初のイベントです。                                       |
| `messageChunk`       | `textId` と `text`。同じ `textId` を持つ部分を順に連結します。                                                       |
| `reasoningChunk`     | 推論の `textId` と `text`。                                                                                          |
| `toolCall`           | ツール呼び出しの現在の状態全体。同じ `toolCallId` を持つ以前の状態を置き換えます。                                   |
| `permissionRequest`  | `permissionRequestId`、`toolCall`、`reason`、`options`。`optionId` を 1 つ指定して `answerPermission` を送信します。 |
| `permissionResolved` | 権限リクエストは終了しました。回答なしで終了した場合、`optionId` は省略されます。                                    |

`toolCall` には `toolCallId`、`title`、`kind`、`status`、`command`、`paths`、`diffs`（`path` と `unifiedDiff`）、`output`、`truncated` が含まれます。

プロトコル `1.1` 以降では、種類が `TOOL_KIND_EXECUTE` の `toolCall` に `workingDirectory` と `workingDirectoryOutsideRun` が含まれることもあります。Grok Build、Antigravity CLI、OpenCode のドライバーは、エージェントが場所を報告するとこれらを設定します。ディレクトリが実行ディレクトリの外にある場合や `byoa` が解決できない場合、`workingDirectoryOutsideRun` は `true` です。

- `kind`：`TOOL_KIND_READ`、`TOOL_KIND_EDIT`、`TOOL_KIND_SEARCH`、`TOOL_KIND_EXECUTE`、`TOOL_KIND_FETCH`、`TOOL_KIND_OTHER` のいずれか
- `status`：`TOOL_CALL_STATUS_PENDING`、`TOOL_CALL_STATUS_IN_PROGRESS`、`TOOL_CALL_STATUS_COMPLETED`、`TOOL_CALL_STATUS_FAILED` のいずれか

`permissionMode` には `PERMISSION_MODE_ASK` または `PERMISSION_MODE_AUTO_APPROVE` を指定する必要があります。デフォルト値はありません。

最終メッセージ `run` の `outcome` は、`RUN_OUTCOME_COMPLETED`、`RUN_OUTCOME_REFUSED`、`RUN_OUTCOME_LIMIT_REACHED`、`RUN_OUTCOME_REJECTED` のいずれかです。実行が失敗またはキャンセルされた場合は、`error` で終了します。このメッセージには `code`、開発者向けの `message` と、エージェントが報告した場合は `retryTime` が含まれます。[すべてのエラーコード](/ja/guide/byoa/troubleshooting#error-codes)を参照してください。

## エージェントのプロセス

- Codex、Grok、Antigravity、OpenCode は、それぞれ接続内のすべてのセッションで 1 つのプロセスを共有します。OpenCode には、自動承認用の 2 つ目のプロセスがあります。Claude Code は実行ごとに 1 つのプロセスを使用します。
- `byoa` は、5 分間処理を行わなかったプロセスを停止します。次の実行時に再び起動します。
- プロセスが予期せず終了すると、そのプロセスで進行中の他の実行とログインは `ERROR_CODE_AGENT_FAILED` で終了します。
- `listAgents` はアイドル状態のエージェントプロセスを再起動するため、別のプログラムで行ったログインやログアウトが反映されます。

## 接続を終了する

標準入力を閉じます。すると `byoa` は実行とログインをキャンセルし、エージェントを停止して、最長 25 秒で終了します。アプリケーションがクラッシュした場合も同様です。

接続が開いている間は、標準出力を読み取り続けてください。標準出力を読み取らずに多数のリクエストを送信すると、`byoa` は 30 秒後に停止します。

## トランスポートを実装する

`@delino/byoa-react` は、`Transport` を実装する任意のオブジェクトで動作します。トランスポートは接続を開き、メッセージを順番に送信し、接続の終了を通知します。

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

- 接続を開けない場合は、`TransportError` で `connect` を拒否し、ハンドラーを呼び出さないでください。
- 開いた接続ごとに `onClose` を必ず 1 回だけ呼び出します。その後はメッセージを渡さないでください。
- 接続が閉じている場合は `send` を拒否します。

| `TransportCloseReason` | 使用する状況                             | `AgentSetup` の表示       |
| ---------------------- | ---------------------------------------- | ------------------------- |
| `CommandNotFound`      | `byoa` の実行ファイルが見つからない。    | **BYOA is not installed** |
| `StartFailed`          | `byoa` が起動しなかった。                | **BYOA stopped**          |
| `UnexpectedExit`       | コードで閉じていないのに接続が終了した。 | **BYOA stopped**          |
| `Closed`               | コードが `close` を呼び出した。          | 表示なし                  |

### Node.js の例

パッケージをインストールします。`@bufbuild/protobuf` のバージョンは、BYOA パッケージで使用されているものと同じである必要があります。

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

次のファイル `transport.ts` は、`byoa` を子プロセスとして起動します。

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

次のプログラムは、React を使わずにトランスポートを使用します。Codex の応答を出力し、すべての権限リクエストを拒否します。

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

このプログラムを `run.ts` として保存し、Node.js 24 以降で `node run.ts` を実行して起動します。

Electron などの Web インターフェースを備えたアプリケーションでは、このコードをメインプロセスに配置してください。Web コンテンツにコマンドやディレクトリを選択させてはいけません。

## 次のステップ

- [セキュリティとデータ](/ja/guide/byoa/security)では、アプリケーションのコードと Web コンテンツの境界について説明します。
- [トラブルシューティング](/ja/guide/byoa/troubleshooting)には、エラーコードの一覧があります。
