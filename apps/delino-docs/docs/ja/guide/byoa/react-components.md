# React コンポーネント

`@delino/byoa-react` パッケージには、そのまま使えるコンポーネントが 2 つあります。`AgentSetup` はエージェントの一覧を表示し、ユーザーがエージェントを使用できるようになるまで案内します。`RunView` は実行内容を表示します。どちらも `ByoaProvider` が必要です。

## インストール

```sh
npm install @delino/byoa-react
```

このパッケージには React 19 が必要です。Tauri には依存していません。接続には、たとえば `@delino/byoa-tauri` の `createTauriTransport()` を指定します。

スタイルは一度だけインポートします。

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` は `byoa` への接続を 1 つ開き、配下のすべてのコンポーネントとフックで共有します。

```tsx
import { ByoaProvider } from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";
import { openUrl } from "@tauri-apps/plugin-opener";
import type { ReactNode } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "1.4.0" };
const openPage = (url: string) => void openUrl(url);

export function Agents({ children }: { children: ReactNode }) {
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      {children}
    </ByoaProvider>
  );
}
```

| プロパティ       | 型                      | デフォルト             | 用途                                                                                                                          |
| ---------------- | ----------------------- | ---------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | 必須                   | `byoa` への接続です。新しいオブジェクトを渡すと既存の接続が閉じて新しい接続が開くため、コンポーネントの外で作成してください。 |
| `client`         | `{ name?, version? }`   | 空                     | `byoa` のログに記録するアプリケーション名とバージョンです。新しい値を渡すと新しい接続が開きます。                             |
| `openUrl`        | `(url: string) => void` | `window.open`          | ログインページを開きます。Tauri ウィンドウでは `window.open` が機能しないため、このプロパティを設定してください。             |
| `messages`       | `Partial<Messages>`     | 英語                   | [テキスト](/ja/guide/byoa/customization#text)を置き換えます。                                                                 |
| `platform`       | `Platform`              | 現在のプラットフォーム | インストールコマンドを選択します。`Platform.MacOS`、`Platform.Linux`、`Platform.Windows` のいずれかを指定します。             |
| `installCommand` | `string`                | なし                   | `byoa` をインストールするコマンドです。`byoa` がない場合にセットアップ画面に表示されます。`byoa` を同梱する場合は不要です。   |

`openUrl` に渡されるのは `https` の URL のみで、ユーザーがボタンを選択した後に限られます。

## AgentSetup

`AgentSetup` はすべてのエージェントをラジオボタンの一覧で表示します。ユーザーが選択できるのは、使用可能なエージェントのみです。それ以外のエージェントについては、ダイアログを開かずに、それぞれの行に次の手順を表示します。

```tsx
import { AgentId, AgentSetup } from "@delino/byoa-react";
import { useState } from "react";

function storedAgent(): AgentId | undefined {
  const value = Number(localStorage.getItem("agent"));
  return value in AgentId && value !== AgentId.UNSPECIFIED ? value : undefined;
}

export function AgentSettings() {
  const [agent, setAgent] = useState(storedAgent);
  return (
    <AgentSetup
      value={agent}
      onValueChange={(next) => {
        setAgent(next);
        localStorage.setItem("agent", String(next));
      }}
    />
  );
}
```

| プロパティ      | 型                         | 用途                                                                               |
| --------------- | -------------------------- | ---------------------------------------------------------------------------------- |
| `value`         | `AgentId`                  | 選択中のエージェントです。指定しない場合は、コンポーネントが選択状態を保持します。 |
| `defaultValue`  | `AgentId`                  | `value` を設定しない場合の初期選択です。                                           |
| `onValueChange` | `(agent: AgentId) => void` | ユーザーがエージェントを選択したときに呼び出されます。                             |
| `className`     | `string`                   | ルート要素に追加するクラスです。                                                   |

`AgentId` は、`CODEX`、`CLAUDE_CODE`、`GROK`、`ANTIGRAVITY`、`OPENCODE` の値を持つ列挙型です。BYOA は選択内容を保存しません。選択中のエージェントが使用できなくなった場合、`value` は変わりませんが、コンポーネント上ではどのボタンも選択されていない状態になります。

### ユーザーに表示される内容

| エージェントの状態 | 表示テキスト                                                  | 操作                                                                                                               |
| ------------------ | ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| 使用可能           | プランとアカウント、`Subscription`、`API key`、または `Ready` | ラジオボタン。Codex、Grok、Antigravity では **Log out** も表示されます。                                           |
| 未インストール     | Not installed                                                 | **Set up** を選択すると、インストールコマンド、**Copy**、**Check again** が表示されます。                          |
| バージョンが古い   | Version 0.150.0 is too old. Update to 0.160.0 or later.       | **Update** を選択すると、更新コマンドが表示されます。                                                              |
| ログアウト中       | Not logged in                                                 | **Log in** を選択すると、ログインが始まります。Claude Code の場合は、コマンド `claude auth login` が表示されます。 |
| ログイン処理中     | Waiting for your login                                        | **Open login page**、**Cancel**。コードを使ったログインの場合は、コードと **Copy code** も表示されます。           |
| 不明               | The login state is unknown                                    | なし。一覧上部の **Check again** を選択すると、状態を再取得します。                                                |

- **Log out** を選択すると、まずターミナルやほかのアプリケーションからもログアウトされることが説明されます。ユーザーはログアウトを確定するか、**Keep me logged in** を選択する必要があります。
- ユーザーがターミナルでエージェントをインストールしたり、エージェントにログインしたりしても、コンポーネントは自動更新されません。ユーザーが **Check again** を選択する必要があります。
- `byoa` 自体に問題がある場合、コンポーネントは一覧の代わりに **BYOA is not installed**、**BYOA needs an update**、**BYOA stopped** のいずれかを表示します。

## RunView

`RunView` は 1 回の実行内容を表示します。初回の実行前は何も表示しません。プロンプトの入力欄はアプリケーション側で用意し、`useRun` フックを使って実行を開始します。

```tsx
import { type AgentId, RunView, useRun } from "@delino/byoa-react";

export function Explain({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  return (
    <>
      <button
        type="button"
        onClick={() =>
          run.start({
            agent,
            prompt: "Explain this project",
            workingDirectory: directory,
          })
        }
      >
        Explain
      </button>
      <RunView run={run} />
    </>
  );
}
```

| プロパティ      | 型                            | 用途                                                                                                           |
| --------------- | ----------------------------- | -------------------------------------------------------------------------------------------------------------- |
| `run`           | `RunResult`                   | `useRun` の戻り値です。                                                                                        |
| `renderMessage` | `(text: string) => ReactNode` | エージェントのテキストを Markdown などの形式でレンダリングします。デフォルトではプレーンテキストで表示します。 |
| `className`     | `string`                      | ルート要素に追加するクラスです。                                                                               |

次の内容が表示されます。

- エージェントのテキストと、折りたたまれた **Reasoning** セクション内の推論内容。
- 各ツール呼び出しと、そのステータス、変更内容、出力。作業ディレクトリ内のパスは相対パスで表示されます。
- 未回答の各権限リクエストと、対象のコマンドまたはファイル、変更内容、理由、エージェントが提示する選択肢。回答するとリクエストは消えます。
- パッケージの 0.1.5 より後のバージョンでは、`byoa` が報告する場合はコマンドの作業ディレクトリ。実行ディレクトリの外の場合は警告も表示します。
- 実行ステータス、実行に失敗した場合の説明、実行中の **Stop** ボタン。

**警告:** エージェントのテキストは信頼できるとは限りません。ファイルや Web ページの内容が含まれる場合があります。`renderMessage` で Markdown を使用する場合は、生の HTML を許可しないか、レンダリング結果をサニタイズしてください。

## アクセシビリティ

- ネイティブのラジオボタンを使用しているため、矢印キーでエージェント間を移動できます。
- スクリーンリーダーはステータスが変わるたびにその変化を読み上げます。
- 新しい権限リクエストが届いても、フォーカスは移動しません。フォーカスのあるコントロールが消えると、フォーカスはその行または実行内容の表示領域に移動します。
- デフォルトのスタイルでは、ライトモードとダークモードのどちらでもテキストのコントラスト比が 4.5:1 以上になります。

## 次のステップ

- [React フック](/ja/guide/byoa/react-hooks)では、マークアップなしで同じ状態を取得できます。
- [スタイルとテキスト](/ja/guide/byoa/customization)では、外観と言語を変更する方法を説明します。
