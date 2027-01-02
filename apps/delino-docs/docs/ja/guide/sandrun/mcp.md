# MCP サーバー

Delino CLI には、Model Context Protocol（MCP）用のサーバーが含まれています。このサーバーを使うと、手元のコンピューター上のコーディングエージェントが[開発セッション](/ja/guide/sandrun/dev-sessions)を作成し、ファイルをコピーして、別のシステムでビルドやテストを実行できます。たとえば、Linux 上のエージェントが macOS 向けのテストを実行できます。

`delino mcp` はエージェントのローカルプロセスとして動作し、標準入出力を使用します。ネットワークポートは開きません。

SandRun の開発セッションは互換性のために引き続きサポートされます。新しい開発ワークフローでは、[OwnSand サンドボックス](/ja/guide/ownsand/sandboxes)を直接使用するか、[SandCrew セッション](/ja/guide/sandcrew)または [SandFlow ワークフロー](/ja/guide/sandflow)をご利用ください。

以前のサーバー設定を 1 つの `delino` エントリに置き換えます。アクセスを制限するには `--service gateway`、`--service ownsand`、`--service sandcrew`、`--service sandflow`、`--service sandrun` のいずれかを使います。既定ではゲートウェイは読み取り専用で、組織を選択すると各 Sand サービスが有効になります。

クライアントには 2 つのツールが表示されます。JavaScript 関数を `code` として渡し、`search` で操作を探し、`execute` で呼び出します。スクリプトごとに新しいサンドボックスを使います。承認が必要な変更は個別に送信してください。

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## 始める前に

1. [クイックスタート](/ja/guide/sandrun/quickstart)の説明に従って、CLI をインストールし、個人用 API キーを作成します。
2. `delino sandrun session profiles` を実行し、プロジェクトに必要なツールを備えたプロファイルが一覧に表示されることを確認します。
3. エージェントを起動するターミナルで `SANDRUN_API_KEY` を設定します。Bash の場合は次のとおりです。

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   zsh と PowerShell のコマンドは[クイックスタート](/ja/guide/sandrun/quickstart)に記載されています。

コミットする設定ファイルにキーを書き込まないでください。

## Claude Code の設定

プロジェクトのルートに `.mcp.json` ファイルを作成します。Claude Code は `${SANDRUN_API_KEY}` を自身の環境変数の値に置き換えるため、このファイルはコミットできます。

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Claude Code を起動し、サーバーを承認します。`/mcp` でサーバーの状態を確認できます。

## Codex の設定

次のテーブルを `~/.codex/config.toml` またはプロジェクト内の `.codex/config.toml` に追加します。`env_vars` を指定すると、Codex がサーバーに環境変数を渡せるようになります。

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Codex はデフォルトで 60 秒後にツール呼び出しを停止します。SandRun のツールは最長 50 秒で応答を返すため、`tool_timeout_sec` を変更する必要はありません。Codex で `/mcp` を実行すると、サーバーの状態を確認できます。

## Cursor の設定

プロジェクト内に `.cursor/mcp.json` を作成します。すべてのプロジェクトに適用する場合は、`~/.cursor/mcp.json` を作成します。

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

環境変数を設定したターミナルから Cursor を起動するか、ユーザーアカウントに環境変数を設定してください。

## その他のエージェントの設定

ローカルサーバーを起動できる MCP クライアントであれば、どれでも SandRun を使用できます。コマンドは `delino mcp` です。`delino sandrun org use` で組織を保存済みの場合は、`--org` を省略できます。

Windows でエージェントがコマンドを見つけられない場合は、`delino.exe` のフルパスを指定してください。

## オプション

| オプション          | 効果                                                                                                                                                                                           |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | 選択した Sand サービスの組織 ID を指定します。省略すると、各サービスは自身の組織変数（`OWNSAND_ORG`、`SANDCREW_ORG`、`SANDFLOW_ORG`、`SANDRUN_ORG`）を使用し、次に保存済みの組織を使用します。 |
| `--service <name>`  | サーバーの対象を 1 つのサービス（`gateway`、`ownsand`、`sandcrew`、`sandflow`、または `sandrun`）に制限します。デフォルトは `all` です。                                                       |
| `--pass-env <name>` | サーバーの環境変数を SandRun セッション内の各コマンドに渡します。このオプションは複数回指定できます。                                                                                          |
| `--verbose`         | より詳細なログを標準エラー出力に書き込みます。                                                                                                                                                 |

対応しているクライアントにサーバーを自動登録するには、`delino mcp install claude-code`、`delino mcp install codex`、または `delino mcp install opencode` を実行してください。

ビルドに必要なシークレットには、`--pass-env NPM_TOKEN` のように `--pass-env` を使用します。サーバーの環境にもその変数が必要なため、設定の `env` または `env_vars` に追加してください。エージェントは他の変数を選択できず、ツールの結果にも変数の値は含まれません。ただし、コマンドが値を出力すると、エージェントにもその値が見えます。

## ツール

すべてのツールはサーバーに設定された組織を使用します。1 回の呼び出しでの待機時間は最長 50 秒です。処理にそれ以上の時間がかかる場合は、処理が継続され、エージェントが再度状態を問い合わせます。

| ツール            | 引数                                                                                            | 結果                                                                                         |
| ----------------- | ----------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                               | 開発セッションのプロファイル：名前、ゲストシステム、リソース、ワークスペースのパス、制限時間 |
| `create_session`  | `profile`、`label`、`client_request_id`（後の 2 つは省略可）                                    | セッション ID と状態。待機せずに返します。                                                   |
| `wait_session`    | `session_id`、`wait_seconds`（省略可）                                                          | セッションが実行中または終了状態になった時点、あるいは待機時間が経過した時点の状態           |
| `list_sessions`   | `include_ended`（省略可）                                                                       | 自分のセッションの一覧                                                                       |
| `get_session`     | `session_id`                                                                                    | 1 件のセッション                                                                             |
| `delete_session`  | `session_id`                                                                                    | 最終状態                                                                                     |
| `sync`            | `session_id`、`local_path`、`force`、`wait_seconds`（最後の 3 つは省略可）                      | コピー、削除、スキップされたファイルの数、または `transfer_id`                               |
| `exec`            | `session_id`、`command`、`cwd`、`env`、`timeout_seconds`、`wait_seconds`（最後の 4 つは省略可） | 終了コードと出力、または `running: true` と `exec_id`                                        |
| `exec_output`     | `session_id`、`exec_id`、`stdout_offset`、`stderr_offset`、`wait_seconds`（省略可）             | 指定位置からの出力と、コマンドが終了している場合は終了コード                                 |
| `download`        | `session_id`、`guest_path`、`local_path`、`wait_seconds`（省略可）                              | ローカルパスとファイル数およびバイト数、または `transfer_id`                                 |
| `transfer_status` | `transfer_id`、`wait_seconds`（省略可）                                                         | `sync` または `download` の進行状況または結果                                                |

- `wait_seconds` は 0 から 50 までの整数です。デフォルトは 50 です。
- `command` はプログラムとその引数のリストです。例：`["npm", "test"]`。パイプや変数を使用する場合、エージェントはシェルを起動します。例：`["sh", "-c", "npm test | tail"]`。
- `client_request_id` は UUID v7 です。エージェントが同じ ID、プロファイル、ラベルで `create_session` を再度呼び出すと、2 つ目は作成されず、最初のセッションが返されます。
- `timeout_seconds` で指定した時間が経過すると、コマンドが停止します。デフォルトでは時間制限はありません。
- `local_path` はサーバーが動作するディレクトリからの相対パスです。通常、このディレクトリはプロジェクトのルートです。引数を省略すると、`sync` はこのディレクトリを使用します。
- `exec` は新しい出力の先頭 8 KiB と末尾 24 KiB を返します。残りの部分の位置は `omitted` フィールドに示され、`exec_output` で読み取れます。
- 1 つのセッションで同時に実行できる `sync` は 1 つだけです。実行中に同じセッションの `sync` をもう一度呼び出すと、`force` を指定しても `failed_precondition` で失敗します。エラーメッセージには実行中の `sync` の `transfer_id` が含まれ、エージェントはこれを `transfer_status` に渡せます。

ファイルとコマンドのルールおよび制限は、[開発セッション](/ja/guide/sandrun/dev-sessions)と同じです。

## 例：Linux から macOS のテストを修正する

Linux コンピューター上のエージェントに次のように依頼します。

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

エージェントは次の手順を実行します。

1. プロファイル `macos-dev` を指定して `create_session` を呼び出し、続いて `wait_session` で状態が `running` になるまで待機します。
2. `sync` で作業中のファイルをコピーします。先にコミットする必要はありません。
3. `["make", "test-keychain"]` を指定して `exec` を呼び出します。結果にはテストの失敗が示されます。

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. 手元のコンピューター上でコードを変更し、再度 `sync` を呼び出して、テストを繰り返します。`sync` は変更されたファイルだけを送信します。
5. 必要に応じて、`download` で結果をコピーします。
6. テストに合格したら `delete_session` を呼び出します。

このワークフローをよく使う場合は、`CLAUDE.md` や `AGENTS.md` など、プロジェクトの指示ファイルに記載してください。プロファイル名とコマンドを明記し、セッションを削除するようエージェントに指示します。

## エージェントが停止したとき

開発セッションは MCP サーバーに依存しません。エージェントまたはそのサーバーが停止しても、誰かがセッションを削除するか、制限時間に達して終了するまで、セッションは継続します。新しい会話で、エージェントは `list_sessions` を使ってそのセッションを見つけられます。MCP サーバーには、セッションを一時停止または再開するツールはありません。[CLI](/ja/guide/sandrun/cli) またはコンソールを使用してください。

実行中の `sync` または `download` はサーバーとともに停止します。次回の `sync` で不足しているファイルが送信されます。

## セキュリティ

- エージェントは組織内でユーザー本人として操作しますが、操作の対象は開発セッションに限られます。プロファイル、メンバー、連携設定は変更できません。
- エージェントは `sync` が選択したすべてのファイルをアップロードでき、ユーザーアカウントに書き込み権限がある任意のローカルパスにダウンロードしたファイルを書き込めます。
- コンピューターまたはエージェントごとに、有効期限を設定した個別の API キーを作成してください。そうすれば、他のキーに影響を与えずに 1 つのキーだけを失効させられます。

## 次のステップ

- [開発セッション](/ja/guide/sandrun/dev-sessions)
- [トラブルシューティング](/ja/guide/sandrun/troubleshooting)
