# React フック

フックを使うと、マークアップなしで BYOA の状態とアクションを値として直接取得できます。[完成済みのコンポーネント](/ja/guide/byoa/react-components)がインターフェースに合わない場合に使用してください。すべてのフックで、上位に `ByoaProvider` が必要です。

## useAgents

`useAgents()` は、ユーザーのマシン上のエージェントを返します。

```tsx
import { AgentState, ConnectionStatus, useAgents } from "@delino/byoa-react";

export function AgentSummary() {
  const { connection, agents, refreshing, refresh } = useAgents();
  if (connection === ConnectionStatus.CommandNotFound) {
    return <p>BYOA is missing. Install this application again.</p>;
  }
  if (!agents) return <p>Loading</p>;
  const ready = agents.filter(({ state }) => state === AgentState.Ready);
  return (
    <>
      <p>
        {ready.length > 0
          ? `Ready: ${ready.map(({ name }) => name).join(", ")}`
          : "No agent is ready."}
      </p>
      <button type="button" disabled={refreshing} onClick={refresh}>
        Check again
      </button>
    </>
  );
}
```

| フィールド   | 型                                  | 意味                                                                         |
| ------------ | ----------------------------------- | ---------------------------------------------------------------------------- |
| `connection` | `ConnectionStatus`                  | `byoa` への接続状態。                                                        |
| `agents`     | `readonly AgentView[] \| undefined` | サポートされているすべてのエージェント。最初の応答があるまでは `undefined`。 |
| `refreshing` | `boolean`                           | 確認が進行中であることを示します。                                           |
| `error`      | `ByoaError \| undefined`            | 前回の確認時のエラー。                                                       |
| `refresh`    | `() => void`                        | エージェントを再取得します。接続が終了している場合は再接続も行います。       |

BYOA は変更を自動で通知しません。ユーザーがエージェントをインストールした後や、ターミナルでエージェントにログインした後に `refresh` を呼び出してください。

`ConnectionStatus` には次の値があります。

| 値                | 意味                                                          |
| ----------------- | ------------------------------------------------------------- |
| `Connecting`      | 接続を確立しています。                                        |
| `Connected`       | `byoa` が応答しています。                                     |
| `CommandNotFound` | `byoa` の実行ファイルが見つかりません。                       |
| `Incompatible`    | `byoa` がパッケージのプロトコルバージョンに対応していません。 |
| `Failed`          | `byoa` が起動しなかったか、予期せず終了しました。             |
| `Closed`          | プロバイダーが接続を閉じました。                              |

`AgentView` には次のフィールドがあります。

| フィールド       | 型                       | 意味                                                                                                              |
| ---------------- | ------------------------ | ----------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | エージェント。例：`AgentId.CODEX`。                                                                               |
| `name`           | `string`                 | ユーザーに表示する名前。例：`Codex`。                                                                             |
| `state`          | `AgentState`             | `NotInstalled`、`Incompatible`、`LoggedOut`、`LoggingIn`、`Ready`、`Unknown` のいずれか。                         |
| `version`        | `string`                 | インストールされているバージョン。不明な場合は空文字列。                                                          |
| `minimumVersion` | `string`                 | BYOA がサポートする最も古いバージョン。                                                                           |
| `account`        | `Account \| undefined`   | `kind`、`displayName`、`planName`。準備が完了したエージェントでのみ取得できます。各テキストは空の場合があります。 |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` または `DEVICE_CODE`。ユーザーがエージェント自体でログインする場合は空です。                            |
| `canLogOut`      | `boolean`                | BYOA からエージェントをログアウトできることを示します。                                                           |

## useLogin

`useLogin(agent)` は、1 つのエージェントのログインを制御します。

```tsx
import {
  type AgentView,
  ErrorCode,
  LoginMethod,
  useLogin,
} from "@delino/byoa-react";

export function LoginButton({
  agent,
  openPage,
}: {
  agent: AgentView;
  openPage: (url: string) => void;
}) {
  const { attempt, error, logIn, cancel } = useLogin(agent.agent);

  if (attempt) {
    const step = attempt.progress;
    return (
      <div>
        {step?.case === "browser" && (
          <button type="button" onClick={() => openPage(step.value.url)}>
            Open login page
          </button>
        )}
        {step?.case === "deviceCode" && (
          <>
            <output>{step.value.userCode}</output>
            <button
              type="button"
              onClick={() => openPage(step.value.verificationUrl)}
            >
              Open login page
            </button>
          </>
        )}
        <button type="button" onClick={cancel}>
          Cancel
        </button>
      </div>
    );
  }
  if (!agent.loginMethods.includes(LoginMethod.BROWSER)) return null;
  return (
    <>
      <button type="button" onClick={() => logIn(LoginMethod.BROWSER)}>
        Log in to {agent.name}
      </button>
      {error?.code === ErrorCode.LOGIN_FAILED && <p>The login failed.</p>}
    </>
  );
}
```

| フィールド   | 型                              | 意味                                                                                                               |
| ------------ | ------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `attempt`    | `LoginAttempt \| undefined`     | 進行中のログイン。`attempt.progress` にはユーザーが行う手順が含まれます。ログインの開始処理中は `undefined` です。 |
| `error`      | `ByoaError \| undefined`        | 前回のログインまたはログアウト時のエラー。ログインをキャンセルした場合、エラーはありません。                       |
| `loggingOut` | `boolean`                       | ログアウトが進行中であることを示します。                                                                           |
| `logIn`      | `(method: LoginMethod) => void` | ログインを開始します。`loginMethods` に含まれる方法を使用してください。                                            |
| `cancel`     | `() => void`                    | 進行中のログインを停止します。                                                                                     |
| `logOut`     | `() => void`                    | すべてのプログラムでエージェントをログアウトします。呼び出す前にユーザーに知らせてください。                       |

- ログインまたはログアウト後、`useAgents` でエージェントの新しい状態を取得できます。
- ブラウザーログインでは、エージェントが自分でページを開いた場合に `step.value.openedByAgent` が true になります。その場合、リンクは代替手段としてのみ表示してください。
- ログイン URL には、ログイン用のワンタイム情報が含まれることがあります。ログに記録しないでください。URL は別のプログラムから渡されるため、`https` の URL のみを開いてください。

## useRun {#use-run}

`useRun()` は、一度に 1 件の実行を制御します。

```tsx
import {
  type AgentId,
  RunItemType,
  RunStatus,
  useRun,
} from "@delino/byoa-react";
import { useState } from "react";

export function Chat({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const [prompt, setPrompt] = useState("");
  const active =
    run.status === RunStatus.Starting ||
    run.status === RunStatus.Running ||
    run.status === RunStatus.WaitingForPermission;

  return (
    <>
      {run.items.map((item) =>
        item.type === RunItemType.ToolCall ? (
          <code key={item.id}>{item.call.title}</code>
        ) : (
          <p key={item.id}>{item.text}</p>
        ),
      )}
      {run.permissions.map(({ id, call, reason, options }) => (
        <fieldset key={id}>
          <legend>{call.command || call.title}</legend>
          {call.paths.map((path) => (
            <code key={path}>{path}</code>
          ))}
          {call.diffs.map(({ path, unifiedDiff }) => (
            <pre key={path}>{unifiedDiff}</pre>
          ))}
          <p>{reason}</p>
          {options.map((option) => (
            <button
              key={option.id}
              type="button"
              onClick={() => run.answer(id, option.id)}
            >
              {option.label}
            </button>
          ))}
        </fieldset>
      ))}
      <input
        aria-label="Message"
        value={prompt}
        onChange={(event) => setPrompt(event.target.value)}
      />
      {active ? (
        <button type="button" onClick={run.cancel}>
          Stop
        </button>
      ) : (
        <button
          type="button"
          onClick={() =>
            run.start({
              agent,
              prompt,
              workingDirectory: directory,
              sessionId: run.sessionId || undefined,
            })
          }
        >
          Send
        </button>
      )}
      <p role="status">{run.status}</p>
    </>
  );
}
```

この例では、前回の実行のセッションを継続します。`start` を呼び出すたびに前回の実行の出力が消去されるため、会話全体を表示する場合は `items` を保存してください。ユーザーがエージェントまたはディレクトリを変更した場合は、セッション ID を指定せずに開始してください。

`start` は `RunRequest` を受け取ります。

| フィールド         | 型        | 意味                                                                                                                    |
| ------------------ | --------- | ----------------------------------------------------------------------------------------------------------------------- |
| `agent`            | `AgentId` | 必須。エージェントの準備が完了している必要があります。                                                                  |
| `prompt`           | `string`  | 必須。空にはできません。                                                                                                |
| `workingDirectory` | `string`  | 必須。許可されたディレクトリ内の絶対パス。                                                                              |
| `sessionId`        | `string`  | 指定したセッションを継続します。デフォルトでは新しいセッションを開始します。                                            |
| `model`            | `string`  | エージェントのモデル名。デフォルトではエージェントの既定のモデルを使用します。                                          |
| `autoApprove`      | `boolean` | エージェントが確認を求めずに動作します。[ポリシー](/ja/guide/byoa/tauri#set-the-policy)で許可されている必要があります。 |

戻り値には次のフィールドがあります。

| フィールド    | 型                                                 | 意味                                                                 |
| ------------- | -------------------------------------------------- | -------------------------------------------------------------------- |
| `status`      | `RunStatus`                                        | 次の表を参照してください。                                           |
| `sessionId`   | `string`                                           | エージェントが起動するまでは空文字列です。                           |
| `model`       | `string`                                           | エージェントが報告するモデル。空の場合があります。                   |
| `items`       | `readonly RunItem[]`                               | メッセージ、推論、ツール呼び出しをエージェントの出力順に並べたもの。 |
| `permissions` | `readonly PermissionView[]`                        | 未回答の許可リクエスト。                                             |
| `error`       | `ByoaError \| undefined`                           | `status` が `Failed` の場合にのみ設定されます。                      |
| `request`     | `RunRequest \| undefined`                          | 現在または前回の実行のリクエスト。                                   |
| `start`       | `(request: RunRequest) => void`                    | 実行を開始します。すでに実行中の場合は何も起こりません。             |
| `cancel`      | `() => void`                                       | 進行中の実行を停止します。                                           |
| `answer`      | `(permissionId: string, optionId: string) => void` | 許可リクエストに回答します。                                         |

| `RunStatus`            | 意味                                                                       |
| ---------------------- | -------------------------------------------------------------------------- |
| `Idle`                 | まだ一度も実行を開始していません。                                         |
| `Starting`             | エージェントはまだ起動していません。                                       |
| `Running`              | エージェントが作業中です。                                                 |
| `WaitingForPermission` | 未回答の許可リクエストが 1 件以上あります。                                |
| `Completed`            | エージェントが自分のターンを終了しました。                                 |
| `Refused`              | モデルがリクエストを拒否しました。                                         |
| `LimitReached`         | エージェントが自身のトークン数またはステップ数の上限に達して停止しました。 |
| `Rejected`             | ユーザーが操作を拒否したため、エージェントが停止しました。                 |
| `Cancelled`            | ユーザーが実行を停止しました。                                             |
| `Failed`               | 実行に失敗しました。`error` に理由が含まれます。                           |

**警告：** `useRun` を使用するコンポーネントがアンマウントされると、フックはその実行をキャンセルします。ユーザーが他のビューを開いてもマウントされたままのコンポーネントにフックを配置してください。

2 件を同時に実行するには、フックを 2 回使用してください。1 つのセッションで同時に進行できる実行は 1 件だけです。

## エラー

`ByoaError` には次のフィールドがあります。

- `code` は `ErrorCode` です。応答を受け取る前に接続が終了した場合は `undefined` になります。
- `retryTime` は、エージェントが使用量制限のリセット時刻を報告した場合に、その時刻を示す `Date` です。
- `message` は開発者向けの英語のテキストです。ユーザーには表示しないでください。`code` に応じて独自のテキストを選択してください。

[トラブルシューティング](/ja/guide/byoa/troubleshooting#error-codes)にすべてのコードが記載されています。

## 次のステップ

- [実行と許可](/ja/guide/byoa/runs)では、実行時の動作について説明します。
- [スタイルとテキスト](/ja/guide/byoa/customization)では、これらのフックとアクセシブルなマークアップがあらかじめ連携する、スタイル未設定のコンポーネントについて説明します。
