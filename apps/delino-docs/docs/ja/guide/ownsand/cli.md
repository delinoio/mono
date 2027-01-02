# コマンドラインツール

`delino ownsand` コマンドを使うと、ターミナル、スクリプト、CI ジョブからサンドボックスを作成して使用できます。

## インストール {#install}

1. 最新の [Delino CLI リリース](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)から、お使いのシステムに対応するファイルと `SHA256SUMS` をダウンロードします。

   | システム | ファイル                                               |
   | -------- | ------------------------------------------------------ |
   | Linux    | `delino-linux-amd64`、`delino-linux-arm64`             |
   | macOS    | `delino-darwin-arm64`、`delino-darwin-amd64`           |
   | Windows  | `delino-windows-amd64.exe`、`delino-windows-arm64.exe` |

2. ファイルのハッシュ値を `SHA256SUMS` に記載されている値と比較します。Linux では `sha256sum --check --ignore-missing SHA256SUMS` を実行します。macOS では `shasum -a 256 <file>` を実行します。
3. ファイル名を `delino` にして、`PATH` に含まれるディレクトリに配置します。Linux と macOS では次のコマンドを実行します。

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. `delino ownsand help` を実行します。コマンドの一覧が表示されます。

同じファイルに [SandRun](/ja/guide/sandrun/cli)、[SandCrew](/ja/guide/sandcrew)、[SandFlow](/ja/guide/sandflow) のコマンドに加えて、`delino mcp`、`delino whoami`、`delino version` などの共通コマンドも含まれています。CLI は自動更新されません。更新するには、新しいバージョンのファイルをインストールしてください。

## ログイン {#sign-in}

CLI では組織または個人用の [API キー](/ja/guide/ownsand/organizations#api-keys)を使用します。

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

最後のコマンドで組織のデバイスが表示されます。PowerShell 7 では次のコマンドを実行します。

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

一部のコマンドはログインしたユーザーだけが実行でき、API キーを使用すると `permission_denied` エラーで拒否されます。以下の表では、これらのコマンドに **ユーザー** と記載しています。CLI にはユーザーとしてログインするための `delino login` コマンドがありますが、`DELINO_LOGTO_ENDPOINT` と `DELINO_LOGTO_APP_ID` の設定が必要で、このバージョンでは Delino はこれらの設定値を公開していません。これらの操作にはコンソールを使用してください。

## コマンド {#commands}

各コマンドで `--help` を使用できます。ID には、CLI とコンソールに表示される完全な ID を指定します。

### サンドボックスとファイル

| コマンド                                                | フラグ                                                                                       |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | [作成オプション](/ja/guide/ownsand/sandboxes#options)を参照。`--wait`（デフォルトは `true`） |
| `delino ownsand sandbox list`                           | `--device`、`--state`、`--include-ended`、`--page-size`、`--page-token`                      |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                              |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                              |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                              |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                              |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`、`--cwd`、`--timeout`、`--binary`                                                    |
| `delino ownsand file read <sandbox-id> <path>`          | `--to`（デフォルトは標準出力）                                                               |
| `delino ownsand file write <sandbox-id> <path>`         | `--from`（デフォルトは標準入力）、`--mode`（デフォルトは `0644`）                            |

`sandbox list` の `--state` には、`queued`、`creating`、`running`、`paused`、`deleting`、`deleted`、`failed`、`unreachable` のいずれかを指定します。`exec` と `file` については、[コマンドとファイル](/ja/guide/ownsand/commands-and-files)で説明しています。

### ウォームプール

| コマンド                                    | フラグ                                                                                                                                                       |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `delino ownsand pool create`                | `--name`（必須）、`--target-count`（`0`～`50`、必須）、および `--priority` と `--max-queue-wait` を除く[作成オプション](/ja/guide/ownsand/sandboxes#options) |
| `delino ownsand pool list`                  | `--page-size`、`--page-token`                                                                                                                                |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                              |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`、`--idle-ttl`、`--max-ttl`、`--clear-max-ttl`、`--label`、`--clear-labels`                                                                  |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                              |

### スナップショットとテンプレート

| コマンド                                       | フラグ                                                 |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`、`--device`、`--page-size`、`--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot`（必須）、`--name`（必須）                 |
| `delino ownsand template list`                 | `--page-size`、`--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### デバイス

| コマンド                                            | アクセス | フラグ                                                                                                                               |
| --------------------------------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `delino ownsand device list`                        | API キー | `--state`（`online`、`offline`、`removed` のいずれか）、`--page-size`、`--page-token`                                                |
| `delino ownsand device get <device-id>`             | API キー |                                                                                                                                      |
| `delino ownsand device set-limits <device-id>`      | ユーザー | `--vcpu`、`--memory`（MiB）、`--disk`（GiB）は必須です。`--vcpu-overcommit`（100～400、25 刻み）を省略すると、現在の値が維持されます |
| `delino ownsand device remove <device-id>`          | ユーザー |                                                                                                                                      |
| `delino ownsand enrollment-token create`            | ユーザー | `--ttl`（デフォルトは `1h`、最大 `24h`）                                                                                             |
| `delino ownsand enrollment-token list`              | ユーザー | `--page-size`、`--page-token`                                                                                                        |
| `delino ownsand enrollment-token revoke <token-id>` | ユーザー |                                                                                                                                      |
| `delino ownsand agent-version get`                  | API キー |                                                                                                                                      |
| `delino ownsand agent-version set`                  | ユーザー | `--mode`（`follow-default`、`pin`、`hold` のいずれか）、`--version`（`pin` の場合のみ）                                              |

`device get --output json` を実行すると、デバイスのハイパーバイザーチェックの結果とその詳細が表示されます。

### 組織

[Delino Console](https://console.delino.io) の **設定** → **メンバー** でチームのメンバーを管理してください。管理者の指定とオーナー権限の譲渡はオーナーのみ可能です。管理者は一般メンバーを削除できます。 オーナーはすべての製品の管理者です。組織の管理者を含むほかのメンバーには、オーナーが **設定** → **権限** で製品ごとにアクセス権を付与します。

| コマンド                                                       | アクセス | フラグ                                                                     |
| -------------------------------------------------------------- | -------- | -------------------------------------------------------------------------- |
| `delino ownsand billing status`                                | API キー | API キーを使用すると、残高と使用量は表示されません                         |
| `delino ownsand org list`                                      | ユーザー | `--page-size`、`--page-token`                                              |
| `delino ownsand org get`                                       | ユーザー |                                                                            |
| `delino ownsand api-key create`                                | ユーザー | `--name`（必須）。組織の API キーのみ（オーナーまたは管理者）              |
| `delino ownsand api-key list`                                  | ユーザー | `--page-size`、`--page-token`。組織の API キーのみ（オーナーまたは管理者） |
| `delino ownsand api-key revoke <api-key-id>`                   | ユーザー | 組織の API キーのみ（オーナーまたは管理者）                                |
| `delino login`、`delino logout`、`delino whoami`、`delino mcp` |          | 共通 CLI コマンド。[ログイン](#sign-in)を参照                              |

`api-key` サブコマンドは組織の API キーのみを管理します。個人用 API キーを管理するにはコンソールを使用してください。

**警告:** `delete`、`remove`、`revoke` コマンドは、確認を求めずに実行されます。

## グローバルフラグと変数 {#global-flags}

| フラグ                | 変数                | デフォルト                      | 説明                                                                                                                 |
| --------------------- | ------------------- | ------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | なし                            | API キー。対応するフラグはありません                                                                                 |
| `--org <id>`          | `OWNSAND_ORG`       | なし                            | 組織 ID                                                                                                              |
| `--output text\|json` |                     | `text`                          | 出力形式                                                                                                             |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`、`peer-to-peer`、`relay` のいずれか。[直接接続とリレー](/ja/guide/ownsand/commands-and-files#transport)を参照 |
| `--verbose`           |                     | オフ                            | 診断情報を標準エラー出力に書き込みます                                                                               |
| `--no-color`          | `NO_COLOR`          | カラー表示はオン                | カラー表示をオフにします                                                                                             |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | OwnSand API のアドレス                                                                                               |

フラグは対応する変数よりも優先されます。`--verbose` で出力される診断情報には、認証情報、コマンド、出力、ファイルの内容は含まれません。

## スクリプトでの出力 {#scripts}

- `--output json` を指定すると、CLI は 1 つの JSON オブジェクトを出力します。ただし `sandbox exec` は例外で、イベントごとに [JSON オブジェクトを 1 行に 1 つ出力し](/ja/guide/ownsand/commands-and-files#run-a-command)、最後の行が結果（`exited`、`failed`、`sandbox_ended`、`data_path_error` のいずれか）になります。フィールド名は `sandbox_id` のような形式、状態は `SANDBOX_STATE_RUNNING` のような形式で、`memory_mib` などの大きな整数は文字列として出力されます。
- 一覧の項目数は最大 50 件ですが、`--page-size` を指定すると最大 200 件まで取得できます。続きがある場合、JSON には `next_page_token` フィールドが含まれます。テキスト形式では、CLI に `More results: pass --page-token <token>` と表示されます。この値を `--page-token` に指定してください。
- 結果は標準出力に、メッセージとエラーは標準エラー出力に送られます。

次の例では、一覧の最初のページにある実行中のサンドボックスのうち、`owner=ci` ラベルが付いたものをすべて削除します。

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### 終了ステータス

| ステータス | 意味                                                                       |
| ---------- | -------------------------------------------------------------------------- |
| `0`        | 成功                                                                       |
| `1`        | 操作に失敗しました。標準エラー出力のメッセージに理由が示されます           |
| `2`        | コマンドまたはフラグが正しくありません。CLI はリクエストを送信していません |
| `130`      | Ctrl+C が押されました                                                      |

`sandbox exec` には[独自の終了ステータス](/ja/guide/ownsand/commands-and-files#exit-status)があります。

## 次のステップ

- [サンドボックス](/ja/guide/ownsand/sandboxes): 作成オプションと状態。
- [トラブルシューティング](/ja/guide/ownsand/troubleshooting): エラーメッセージ。
