# スタイルとテキスト

完成済みのコンポーネントの色やテキストを変更したり、スタイルなしのコンポーネントを使って独自のマークアップを作成したりできます。

## 色とフォント

`AgentSetup` と `RunView` は、システムのライトモードまたはダークモードに従います。外観を変更するには、これらを囲む要素に CSS 変数を設定します。

```css
:root {
  --byoa-color-scheme: light;
  --byoa-color-accent: #0b6e4f;
  --byoa-color-accent-hover: #095c42;
  --byoa-color-accent-graphic: #0b6e4f;
  --byoa-radius: 6px;
  --byoa-font: "Inter", sans-serif;
}
```

| 変数                                                                           | 用途                                                                        |
| ------------------------------------------------------------------------------ | --------------------------------------------------------------------------- |
| `--byoa-color-scheme`                                                          | `light` または `dark`。デフォルトの `light dark` はシステム設定に従います。 |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | テキストと補助テキスト                                                      |
| `--byoa-color-surface`                                                         | 背景                                                                        |
| `--byoa-color-line`, `--byoa-color-border`                                     | 各部分の区切り線とコントロールの枠線                                        |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | セカンダリボタン                                                            |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | プライマリボタンとそのテキスト                                              |
| `--byoa-color-accent-graphic`                                                  | フォーカスリングと選択されたラジオボタン                                    |
| `--byoa-color-selected`                                                        | 選択されたエージェントの行                                                  |
| `--byoa-color-success`                                                         | 変更で追加された行                                                          |
| `--byoa-color-warning`                                                         | 権限リクエストの枠線                                                        |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | ログアウトボタン、エラー、削除された行                                      |
| `--byoa-font`, `--byoa-font-mono`                                              | フォント。デフォルトのテキストフォントはアプリケーションのフォントです。    |
| `--byoa-radius`                                                                | 外枠の角丸の半径。デフォルトは `12px` です。                                |

ライトモードとダークモードでそれぞれ異なる色を使うには、両方の値を指定します。例：`--byoa-color-surface: light-dark(#fff, #111)`。

パッケージのすべてのルールは、カスケードレイヤー `byoa` に含まれています。アプリケーション側のレイヤーに属さないルールは、`!important` を付けなくても優先されます。アプリケーションでレイヤーを使用している場合は、順序を設定します。

```css
@layer byoa, app;
```

## テキスト {#text}

コンポーネントのテキストは英語です。テキストの全部または一部を置き換えるには、`messages` を `ByoaProvider` に渡します。一部の項目は関数です。

```tsx
import {
  AgentSetup,
  AgentState,
  ByoaProvider,
  defaultMessages,
  type Messages,
} from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();

const german: Partial<Messages> = {
  setupTitle: "Agent auswählen",
  checkAgain: "Erneut prüfen",
  logIn: "Anmelden",
  agentStatus: (agent) => {
    switch (agent.state) {
      case AgentState.NotInstalled:
        return "Nicht installiert";
      case AgentState.LoggedOut:
        return "Nicht angemeldet";
      default:
        return defaultMessages.agentStatus(agent);
    }
  },
};

export function GermanSetup() {
  return (
    <ByoaProvider transport={transport} messages={german}>
      <AgentSetup />
    </ByoaProvider>
  );
}
```

TypeScript の `Messages` 型には、すべての項目が定義されています。`messages` オブジェクトはコンポーネントの外部で定義してください。

**Allow once** などの権限オプションのラベルは、`messages` に含まれていません。これらは `byoa` またはエージェントから提供されます。翻訳するには、オプションを自分でレンダリングし、`option.kind` の値（`ALLOW_ONCE`、`ALLOW_ALWAYS`、`REJECT_ONCE`、`REJECT_ALWAYS`）に応じてテキストを選択します。`ALLOW_ALWAYS` のラベルには許可の対象が記載されている場合があるため、元のラベルをそのまま使用してください。

## スタイルなしのコンポーネント

`Agent`、`Login`、`Setup`、`Run` の各グループには、動作とアクセシビリティ属性を備え、スタイルが設定されていない小さなコンポーネントが用意されています。各コンポーネントは 1 つの要素をレンダリングします。これらを使用する場合、`styles.css` は不要です。

```tsx
import { Agent, Login, Setup, useAgents } from "@delino/byoa-react";
import { useState } from "react";

export function AgentCards() {
  const { agents } = useAgents();
  const [selected, setSelected] = useState<number>();
  const problem = Setup.useCommandProblem();
  if (problem) {
    return (
      <p>
        {problem.title}. {problem.detail}
      </p>
    );
  }
  return (
    <Agent.List
      aria-label="Agents"
      className="cards"
      value={selected}
      onValueChange={setSelected}
    >
      {agents?.map((agent) => (
        <Agent.Root key={agent.agent} agent={agent} className="card">
          <label>
            <Agent.Radio /> <Agent.Name className="card-title" />
          </label>
          <Agent.Status />
          <Login.Trigger className="button" />
          <Login.Hint />
          <Login.DeviceCode />
          <Login.OpenPage className="button" />
          <Login.Cancel className="button" />
          <Login.LoginError />
          <Setup.InstallGuide>
            <Setup.Hint />
            <Setup.Command />
            <Setup.CopyCommand className="button" />
          </Setup.InstallGuide>
        </Agent.Root>
      ))}
      <Setup.Refresh className="button" />
    </Agent.List>
  );
}
```

現在の状態で役割がないコンポーネントは何もレンダリングしません。たとえば、`Login.DeviceCode` はコードを使ったログイン時にのみ表示されます。

### コンポーネント

| コンポーネント                                                  | 用途                                                                                                                     |
| --------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `Agent.List`                                                    | `value` と `onValueChange` を持つラジオボタンのグループです。グループに名前を付けてください。                            |
| `Agent.Root`                                                    | 1 つのエージェントを表します。内部の `Agent`、`Login`、`Setup` のコンポーネントは、このエージェントを使用します。        |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | エージェントの選択、名前、状態を表します。                                                                               |
| `Login.Trigger`                                                 | ログインを開始します。`method` プロパティでログイン方法を選択します。                                                    |
| `Login.Hint`, `Login.DeviceCode`                                | ユーザーが今行う必要のある操作とコードを表示します。                                                                     |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | 進行中のログインを操作するためのコントロールです。                                                                       |
| `Login.LoginError`                                              | 直近のログインまたはログアウトのエラーを表示します。                                                                     |
| `Login.Logout`, `Login.LogoutHint`                              | ログアウト用のコンポーネントです。ユーザーがボタンを選択できるようになる前にヒントを表示してください。                   |
| `Login.CopyButton`                                              | `text` プロパティの値をコピーします。                                                                                    |
| `Setup.InstallGuide`                                            | ターミナルで次に実行するコマンド（インストール、更新、ログイン）を含みます。                                             |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | ガイドを構成する各部分です。                                                                                             |
| `Setup.Refresh`                                                 | エージェントの情報を再取得します。                                                                                       |
| `Setup.useCommandProblem()`                                     | `byoa` 自体の問題に関するタイトル、テキスト、コマンドを返します。                                                        |
| `Run.Root`                                                      | 1 件の実行を含みます。`run` プロパティが必要です。                                                                       |
| `Run.Output`                                                    | 子要素として渡した関数を使って各項目をレンダリングします。                                                               |
| `Run.Diff`                                                      | unified 形式の差分です。各行には `data-line` 属性があり、値は `added`、`removed`、`position`、`context` のいずれかです。 |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | 1 件の権限リクエスト、そのタイトル、選択肢の 1 つを表します。                                                            |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | 実行の状態、終了した実行の説明、実行を停止するためのコントロールです。                                                   |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | 最も近い `Run.Root` の実行と、相対パスを使ったツール呼び出しのタイトルをそれぞれ返します。                               |

### アプリケーションが管理する実行

`Run.PermissionOptions`、`Run.CancelButton`、`Run.Diff` は、`ByoaProvider` と `useRun` がなくても動作します。たとえば、リモートセッションの実行を表示する場合に使用できます。この場合、接続の管理とエラーの処理はアプリケーションが行います。

- `Run.PermissionOptions` は、`options` の項目ごとにボタンを 1 つ表示し、選択された選択肢の ID を渡して `onAnswer` を呼び出します。`onAnswer` が返す Promise が完了するまで、すべてのボタンが無効になります。独自のボタンを使用するには、`renderButton` を渡します。
- `Run.CancelButton` は、`status` が `Starting`、`Running`、`WaitingForPermission` のいずれかである間、子要素をボタンとして表示し、ユーザーが選択すると `onCancel` を呼び出します。

### 要素を変更する

各コンポーネントは、対応する要素の通常のプロパティに加えて、`render` プロパティを受け取ります。`render` には、要素またはプロパティを受け取る関数を指定します。

```tsx
import { Login, Run } from "@delino/byoa-react";
import type { ButtonHTMLAttributes } from "react";

function Button(props: ButtonHTMLAttributes<HTMLButtonElement>) {
  return <button {...props} className="my-button" />;
}

export const LoginTrigger = () => <Login.Trigger render={<Button />} />;

export const StopButton = () => (
  <Run.Cancel
    onClick={(event) => {
      if (!window.confirm("Stop the agent?")) event.preventDefault();
    }}
  />
);
```

指定したプロパティが優先され、指定したイベントハンドラーが先に実行されます。そのハンドラーが `preventDefault()` を呼び出すと、コンポーネントは本来の処理を実行しません。

### 状態に応じてスタイルを設定する

コンポーネントには `data-state` 属性があるため、CSS セレクターを使用できます。

| コンポーネント                                                     | `data-state` の値                                                                                                                   |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root` には、選択されているときに `data-selected` 属性が付きます。`Run.PermissionOption` には `data-kind` 属性があり、値は `allow-once`、`allow-always`、`reject-once`、`reject-always` のいずれかです。

## 次のステップ

- [React フック](/ja/guide/byoa/react-hooks)では、同じ状態を通常の値として取得できます。
- [実行と権限](/ja/guide/byoa/runs)では、権限リクエストに表示する必要がある内容について説明します。
