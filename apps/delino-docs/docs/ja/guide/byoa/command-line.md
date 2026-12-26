# コマンドライン

`byoa` コマンドを使うと、マシン上のコーディングエージェントの状態を確認したり、エージェントにログインしたり、エージェントを実行したりできます。このページでは、ターミナルでの使い方を説明します。アプリケーションで `byoa` を使用する場合は、[Tauri との統合](/ja/guide/byoa/tauri)を参照してください。

## インストール

[リリース `byoa@0.2.2`](https://github.com/delinoio/mono/releases/tag/byoa%400.2.2) から、お使いのプラットフォーム用の実行ファイルをダウンロードします。Homebrew、npm、その他のパッケージマネージャー向けのパッケージはありません。

| プラットフォーム      | ファイル                 |
| --------------------- | ------------------------ |
| Linux、`amd64`        | `byoa-linux-amd64`       |
| Linux、`arm64`        | `byoa-linux-arm64`       |
| macOS、Intel          | `byoa-darwin-amd64`      |
| macOS、Apple シリコン | `byoa-darwin-arm64`      |
| Windows、`amd64`      | `byoa-windows-amd64.exe` |
| Windows、`arm64`      | `byoa-windows-arm64.exe` |

macOS または Linux の場合：

1. 実行ファイルと `SHA256SUMS` をダウンロードします。以下は `amd64` 版 Linux の例です。

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.2.2/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.2.2/SHA256SUMS
   ```

2. ダウンロードしたファイルを検証します。Linux の場合：

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   macOS の場合：

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   コマンドを実行すると、ファイル名と `OK` が表示されます。

3. `PATH` に含まれるディレクトリにインストールします。

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. インストールを確認します。

   ```sh
   byoa version
   ```

   コマンドを実行すると、`0.2.2` が表示されます。

Windows では、ファイル名を `byoa.exe` に変更し、`PATH` に含まれるディレクトリに移動します。macOS 版のファイルは署名および公証済みです。Windows 版のファイルには署名がないため、初回起動前に Windows が警告を表示することがあります。

`byoa` を更新するには、ファイルを新しいリリースのものに置き換えます。アンインストールするには、ファイルを削除します。`byoa` は設定もデータも保存しません。

## エージェントの状態を確認する

```sh
byoa status
```

対応するエージェントごとに 1 行ずつ出力されます。

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| 状態                                | 意味と次の手順                                                                                                                  |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `ready`                             | エージェントを実行できます。エージェントから情報が提供される場合は、アカウント、プラン、または `API key` が続けて表示されます。 |
| `logged out`                        | `byoa login` またはその行に表示されているコマンドでログインします。                                                             |
| `not installed`                     | `byoa` がプログラムを見つけられませんでした。[エージェントをインストールしてください](/ja/guide/byoa/agents#install)。          |
| `too old, needs <version> or later` | エージェントを更新してください。                                                                                                |
| `login state unknown`               | エージェントから応答がありませんでした。エージェント自体を起動して原因を確認してください。                                      |

OpenCode にはログイン不要のモデルがあるため、常に `ready` と表示されます。

スクリプトでは `byoa status --json` を使用します。[プロトコルのフィールド](/ja/guide/byoa/protocol#agent-status)を含む JSON オブジェクトが 1 つ出力されます。

## ログイン

`byoa` はエージェントのログイン処理を開始します。認証情報はエージェントが保存し、`byoa` が読み取ることはありません。

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- Codex の場合、コマンドを実行するとページの URL が表示されます。このマシンでページを開き、ログインを完了してください。`--device-code` を指定すると、ページの URL とコードが表示され、別のマシンのブラウザーを使用できます。
- Grok の場合、ログインには常にコードを使用します。
- Antigravity の場合、エージェントがブラウザーを開きます。コマンドの出力にもページの URL が表示されます。
- Claude Code と OpenCode の場合、`byoa` からログイン処理を開始することはできません。代わりに、エージェントのコマンド `claude auth login` または `opencode auth login` が表示されます。

コマンドはログインが完了するまで待機し、完了すると、たとえば `Codex is logged in.` と表示します。中止するには Ctrl+C を押します。

Codex、Grok、Antigravity からログアウトするには、次のように実行します。

```sh
byoa logout codex
```

**警告：** ログアウトは `byoa` だけでなく、インストールされているエージェント自体に適用されます。ターミナルでも、その他すべてのアプリケーションでも、そのエージェントからログアウトした状態になります。

## プロンプトを実行する {#run-a-prompt}

プロジェクトのディレクトリに移動し、プロンプトを引数として渡します。

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

`--agent` を指定しない場合、`byoa` は Codex を使用します。回答は標準出力に、アクション、質問、セッション ID は標準エラー出力に送られます。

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

選択肢の番号を入力し、Enter キーを押します。選択肢はエージェントが提示するため、エージェントによって異なる場合があります。

実行を中止するには Ctrl+C を押します。エージェントがすでにファイルに加えた変更はそのまま残ります。

### 会話を続ける

前回の実行時のセッション ID を指定します。前回と同じエージェントとディレクトリを使用してください。

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

`--model` を指定しない限り、実行のたびにエージェントのデフォルトモデルが使用されます。前回の実行時のモデルは引き継がれません。

### スクリプトで使用する

ファイルやパイプからプロンプトを読み取るには、プロンプトとして `-` を指定します。

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

標準入力または標準エラー出力がターミナルでない場合や、標準入力からプロンプトを読み取る場合、`byoa` は質問を表示して回答を求めることができません。その場合、すべての権限リクエストを拒否し、次のメッセージを表示します。

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

エージェントは拒否されたアクションを実行せずに処理を続けられるため、アクションが拒否されても終了コード 0 で実行が終了することがあります。回答を確認してください。

確認を求めずにエージェントがアクションを実行できるようにするには、`--auto-approve` を追加します。

**警告：** `--auto-approve` を指定すると、エージェントは、お使いのユーザーアカウントで実行できるすべてのコマンドを実行し、変更できるすべてのファイルを変更できます。Codex の場合は、Codex のサンドボックスも無効になります。重要なデータがない仮想マシンまたはコンテナでのみ使用してください。

実行に失敗した場合、モデルがリクエストを拒否した場合、またはエージェントが自身の上限に達して停止した場合は、終了コード 1 で実行が終了します。[すべての終了コード](/ja/guide/byoa/command-reference#exit-codes)を参照してください。

## 次のステップ

- [対応エージェント](/ja/guide/byoa/agents)では、エージェントごとの違いを説明します。
- [コマンドリファレンス](/ja/guide/byoa/command-reference)には、すべてのフラグが記載されています。
