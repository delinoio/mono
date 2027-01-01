# CLI リファレンス

`delino sandrun` コマンドを使うと、ターミナルやスクリプトから開発セッションを利用できます。Delino CLI にはコーディングエージェント向けの [MCP サーバー](/ja/guide/sandrun/mcp)も含まれています。

## インストールと更新

[Delino CLI のリリース](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)から、お使いのシステムに対応するファイルをダウンロードしてください。このファイルには [OwnSand](/ja/guide/ownsand/cli)、[SandCrew](/ja/guide/sandcrew)、[SandFlow](/ja/guide/sandflow) のコマンドも含まれています。

| システム | ファイル                                               |
| -------- | ------------------------------------------------------ |
| Linux    | `delino-linux-amd64`, `delino-linux-arm64`             |
| macOS    | `delino-darwin-amd64`, `delino-darwin-arm64`           |
| Windows  | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

各リリースには `SHA256SUMS` も含まれています。Linux では、同じディレクトリで次のコマンドを実行して、ダウンロードしたファイルを検証します。

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

macOS では `shasum -a 256 --ignore-missing -c SHA256SUMS` を使用します。

次に、ファイルをインストールします。Linux と macOS では、次のコマンドを実行します。

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

CLI は自動更新されません。更新するには、新しいリリースのファイルをインストールしてください。アンインストールするには、ファイルと設定ディレクトリを削除してください。

## 認証

CLI を使用するには、環境変数 `SANDRUN_API_KEY` に[個人用 API キー](/ja/guide/sandrun/organization)を設定する必要があります。同じコンピューターのほかのユーザーがコマンドラインを読み取れるため、キーを指定するフラグはありません。

個人用 API キーを使用できるのは `delino sandrun session` と `delino mcp` のみです。データの読み取りや変更を行うほかのコマンドはすべて、`delino login` でログインする必要があります。ログインにはアプリケーション ID が必要ですが、このバージョンでは Delino がその ID を公開していないため、`delino login` は次のエラーで停止します。

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

次の操作には[コンソール](https://console.delino.io/products/sandrun)を使用してください。

| コマンド                      | コンソールのページ                              |
| ----------------------------- | ----------------------------------------------- |
| `org list`                    | 組織の切り替えメニューと**設定** → **メンバー** |
| `org-settings`                | **SandRun** → **設定**                          |
| `github`                      | **連携**                                        |
| `profile`                     | **ランナープロファイル**                        |
| `request`, `runner`, `status` | **リクエスト**、**ランナー**、**概要**          |
| `api-key`                     | **API キー**                                    |

## 組織の選択

**OwnSand** → **設定**で組織 ID をコピーしてください。SandRun でも同じ ID を使用します。URL の組織名はスラッグで、ID ではありません。

CLI は、次のうち最初に見つかった値を使用します。

1. フラグ `--org <organization-id>`
2. 環境変数 `SANDRUN_ORG`
3. `delino sandrun org use <organization-id>` で保存した ID

API キーを使用する場合は、そのキーを作成した組織を指定してください。別の組織を指定すると、CLI に `not_found: organization not found` と表示されます。

## グローバルフラグ

| フラグ                | 効果                                                                               |
| --------------------- | ---------------------------------------------------------------------------------- |
| `--org <id>`          | 組織を選択します。                                                                 |
| `--output text\|json` | 出力形式を選択します。デフォルトは `text` です。                                   |
| `--no-color`          | 色付き表示を無効にします。                                                         |
| `--verbose`           | デバッグログを標準エラー出力に書き込みます。                                       |
| `--api-url <url>`     | 別の API アドレスを使用します。デフォルトは `https://sandrun.api.delino.io` です。 |

グローバルフラグはコマンドの前後どちらにも指定できます。区切り文字 `--` を使用するコマンドでは、その前に指定してください。

## セッションコマンド

| コマンド                                                                    | 機能                                                                                 |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `delino sandrun session profiles`                                           | 開発セッション用のランナープロファイルを一覧表示します。                             |
| `delino sandrun session create [flags] <profile-name>`                      | セッションを作成し、その情報を表示します。                                           |
| `delino sandrun session wait [flags] <session-id>`                          | セッションが実行中になるか、終了するまで待機します。                                 |
| `delino sandrun session list [flags]`                                       | 自分のセッションのうち、終了していないものを一覧表示します。                         |
| `delino sandrun session get <session-id>`                                   | 1 つのセッションの情報を表示します。                                                 |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | Git の作業ツリーをワークスペースにコピーします。デフォルトは現在のディレクトリです。 |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | コマンドを実行します。                                                               |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | `exec` で開始したコマンドの出力と実行結果を表示します。                              |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | ファイルまたはディレクトリを自分のコンピューターにコピーします。                     |
| `delino sandrun session pause <session-id>`                                 | セッションを一時停止します。                                                         |
| `delino sandrun session resume <session-id>`                                | 一時停止中のセッションをキューに入れて再開します。                                   |
| `delino sandrun session delete <session-id>`                                | セッションを削除します。待機中の場合はキャンセルします。                             |

| コマンド | フラグ                       | デフォルト     | 効果                                               |
| -------- | ---------------------------- | -------------- | -------------------------------------------------- |
| `create` | `--label <text>`             | —              | 表示名（最大 100 文字）                            |
| `create` | `--client-request-id <uuid>` | —              | 再試行で同じセッションが返されるようにする UUID v7 |
| `create` | `--wait <duration>`          | 待機なし       | セッションが実行中になるか、終了するまで待機します |
| `wait`   | `--timeout <duration>`       | 制限なし       | 指定した時間が経過すると待機を終了します           |
| `list`   | `--all`                      | オフ           | ほかのメンバーのセッションも含めます               |
| `list`   | `--include-ended`            | オフ           | 終了したセッションも含めます                       |
| `sync`   | `--force`                    | オフ           | 途中で停止した `sync` のロックを解除します         |
| `exec`   | `--cwd <directory>`          | ワークスペース | コマンドを実行するディレクトリ                     |
| `exec`   | `--env KEY=VALUE`            | —              | 環境変数。このフラグは複数回指定できます。         |
| `exec`   | `--timeout <duration>`       | 制限なし       | 指定した時間が経過するとコマンドを停止します       |
| `attach` | `--stdout-offset <bytes>`    | `0`            | 標準出力の表示を開始するバイト位置                 |
| `attach` | `--stderr-offset <bytes>`    | `0`            | 標準エラー出力の表示を開始するバイト位置           |

時間は `30s`、`10m`、`2h`、`1h30m` のように、数値に単位を付けて指定します。日数は `2d` のように整数で指定してください。

コマンドの使い方については、[開発セッション](/ja/guide/sandrun/dev-sessions)を参照してください。

## その他のコマンド

| コマンド                                            | 機能                                                                                                                                          |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino mcp [--service <name>] [--pass-env <name>]` | [MCP サーバー](/ja/guide/sandrun/mcp)を起動します。                                                                                           |
| `delino mcp install claude-code\|codex\|opencode`   | 選択したクライアントに Delino MCP サーバーを登録します。                                                                                      |
| `delino sandrun org use <organization-id>`          | デフォルトの組織を保存します。API キーを使用する場合、CLI は ID を検証せずに保存します。                                                      |
| `delino sandrun version`                            | バージョンを表示します。                                                                                                                      |
| `delino sandrun help`                               | すべてのコマンドを一覧表示します。個別のコマンドのフラグを確認するには、`delino sandrun session exec --help` のように `--help` を使用します。 |

## 環境変数

| 変数                | 用途                                        |
| ------------------- | ------------------------------------------- |
| `SANDRUN_API_KEY`   | 個人用 API キー                             |
| `SANDRUN_ORG`       | 組織 ID                                     |
| `SANDRUN_API_URL`   | API アドレス。`--api-url` と同じです        |
| `DELINO_CONFIG_DIR` | Delino 共通の設定ディレクトリを上書きします |
| `NO_COLOR`          | 色付き表示を無効にします                    |

CLI は、選択した組織をデフォルトで Linux では `~/.config/delino/sandrun/config.json`、macOS では `~/Library/Application Support/delino/sandrun/config.json`、Windows では `%AppData%\delino\sandrun\config.json` に保存します。`DELINO_CONFIG_DIR` を設定すると、`$DELINO_CONFIG_DIR/sandrun/config.json` に保存します。 CLI は API キーを保存しません。

## 終了コード

| コード | 意味                                                         |
| ------ | ------------------------------------------------------------ |
| `0`    | 成功                                                         |
| `1`    | 操作が失敗したか、待機終了時にセッションが実行中ではなかった |
| `2`    | コマンドラインの指定が正しくない                             |
| `130`  | ユーザーが `exec` または `attach` を中断した                 |

テキスト形式では、`session exec` と `session attach` は、実行したコマンドの終了コードまたは次のいずれかのコードで終了します。

| コード    | 意味                                                                 |
| --------- | -------------------------------------------------------------------- |
| `124`     | `--timeout` によりコマンドが停止しました。                           |
| `125`     | コマンドが終了する前にセッションが終了しました。                     |
| `127`     | プログラムが存在しないなどの理由で、コマンドを開始できませんでした。 |
| `128` + n | シグナル n によりコマンドが終了しました。                            |
| `255`     | 接続に失敗したか、出力の一部が失われました。                         |

コマンド自体がこれらのコードを返すこともあります。スクリプトで正確な結果を確認するには、JSON 形式を使用してください。

## JSON 出力

`--output json` を指定すると、各コマンドは JSON を標準出力に書き込みます。エラーはテキスト形式で標準エラー出力に書き込まれます。

一覧には、配列を格納するフィールドが 1 つあります。

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` と `session attach` は、1 行に 1 つのオブジェクトを出力します。この形式では、`stream_error` の後、または出力の一部が失われた場合、CLI は `255` で終了します。それ以外の場合は、最終結果の後に `0` で終了します。コマンドの実行結果は `exit_code` で確認してください。

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| イベント           | 意味                                                                                                             |
| ------------------ | ---------------------------------------------------------------------------------------------------------------- |
| `started`          | コマンドが開始されました。                                                                                       |
| `stdout`, `stderr` | 出力の一部が `data` に、その位置が `offset` に格納されています。                                                 |
| `output_truncated` | 出力の一部が取得できなくなりました。                                                                             |
| `exited`           | コマンドが終了しました。`exit_code` または `signal` と、`timed_out` が含まれます。                               |
| `failed`           | コマンドを開始できませんでした。`reason` と `message` に原因が示されます。                                       |
| `sandbox_ended`    | コマンドが終了する前にセッションが終了しました。                                                                 |
| `stream_error`     | 接続に失敗しましたが、コマンドはまだ実行中の可能性があります。オフセットを指定して `attach` を使用してください。 |
