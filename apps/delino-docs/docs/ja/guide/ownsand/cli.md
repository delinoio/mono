# コマンドラインツール

`ownsand` を使うと、ターミナル、スクリプト、CI ジョブからサンドボックスを作成して使用できます。

## インストール {#install}

1. 最新の [OwnSand CLI リリース](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)から、お使いのシステムに対応するファイルと `SHA256SUMS` をダウンロードします。

   | システム | ファイル                                                 |
   | -------- | -------------------------------------------------------- |
   | Linux    | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS    | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows  | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. ファイルのハッシュ値を `SHA256SUMS` の該当項目と照合します。Linux では `sha256sum --check --ignore-missing SHA256SUMS` を実行します。macOS では `shasum -a 256 <file>` を実行します。
3. ファイルに `ownsand` という名前を付けて、`PATH` の通ったディレクトリに配置します。Linux と macOS では次のように実行します。

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. `ownsand help` を実行します。コマンドの一覧が表示されます。

CLI には自動更新機能がなく、バージョンを表示するコマンドもありません。更新するには、新しいファイルをインストールしてください。

## サインイン {#sign-in}

CLI は組織の [API キー](/ja/guide/ownsand/organizations#api-keys)を使用します。

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

最後のコマンドで、組織のデバイスが表示されます。PowerShell 7 では次のように実行します。

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

一部のコマンドでは、ユーザーとしてサインインする必要があり、API キーを使用すると `permission_denied` エラーで拒否されます。以下の表では、これらのコマンドに **ユーザー** と記載しています。CLI にはユーザーとしてサインインするための `ownsand login` コマンドがありますが、`OWNSAND_LOGTO_ENDPOINT` と `OWNSAND_LOGTO_APP_ID` の設定が必要で、このバージョンでは Delino はこれらの設定値を公開していません。これらの操作にはコンソールを使用してください。

## コマンド {#commands}

各コマンドで `--help` を使用できます。ID には、CLI とコンソールに表示される完全な ID を使用します。

### サンドボックスとファイル

| コマンド                                         | フラグ                                                                                       |
| ------------------------------------------------ | -------------------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | [作成オプション](/ja/guide/ownsand/sandboxes#options)を参照。`--wait`（デフォルトは `true`） |
| `ownsand sandbox list`                           | `--device`、`--state`、`--include-ended`、`--page-size`、`--page-token`                      |
| `ownsand sandbox get <sandbox-id>`               |                                                                                              |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                              |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                              |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                              |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`、`--cwd`、`--timeout`、`--binary`                                                    |
| `ownsand file read <sandbox-id> <path>`          | `--to`（デフォルトは標準出力）                                                               |
| `ownsand file write <sandbox-id> <path>`         | `--from`（デフォルトは標準入力）、`--mode`（デフォルトは `0644`）                            |

`sandbox list` の `--state` には、`creating`、`running`、`paused`、`deleting`、`deleted`、`failed`、`unreachable` のいずれかを指定します。[コマンドとファイル](/ja/guide/ownsand/commands-and-files)では、`exec` と `file` について説明しています。

### スナップショットとテンプレート

| コマンド                                | フラグ                                                 |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`、`--device`、`--page-size`、`--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot`（必須）、`--name`（必須）                 |
| `ownsand template list`                 | `--page-size`、`--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### デバイス

| コマンド                                     | アクセス | フラグ                                                                                                                               |
| -------------------------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `ownsand device list`                        | API キー | `--state`（`online`、`offline`、`removed` のいずれか）、`--page-size`、`--page-token`                                                |
| `ownsand device get <device-id>`             | API キー |                                                                                                                                      |
| `ownsand device set-limits <device-id>`      | ユーザー | `--vcpu`、`--memory`（MiB）、`--disk`（GiB）は必須です。`--vcpu-overcommit`（100～400、25 刻み）を省略すると、現在の値が維持されます |
| `ownsand device remove <device-id>`          | ユーザー |                                                                                                                                      |
| `ownsand enrollment-token create`            | ユーザー | `--ttl`（デフォルトは `1h`、最大 `24h`）                                                                                             |
| `ownsand enrollment-token list`              | ユーザー | `--page-size`、`--page-token`                                                                                                        |
| `ownsand enrollment-token revoke <token-id>` | ユーザー |                                                                                                                                      |
| `ownsand agent-version get`                  | API キー |                                                                                                                                      |
| `ownsand agent-version set`                  | ユーザー | `--mode`（`follow-default`、`pin`、`hold` のいずれか）、`--version`（`pin` の場合のみ）                                              |

`device get --format json` を実行すると、デバイスのハイパーバイザーチェックの結果とその詳細が表示されます。

### 組織

| コマンド                                           | アクセス | フラグ                                                     |
| -------------------------------------------------- | -------- | ---------------------------------------------------------- |
| `ownsand billing status`                           | API キー | API キーを使用した場合、残高と使用量は表示されません       |
| `ownsand org list`                                 | ユーザー | `--page-size`、`--page-token`                              |
| `ownsand org create`                               | ユーザー | `--name`（必須）                                           |
| `ownsand org get`                                  | ユーザー |                                                            |
| `ownsand org transfer <user-id>`                   | ユーザー |                                                            |
| `ownsand org delete`                               | ユーザー |                                                            |
| `ownsand member list`                              | ユーザー | `--page-size`、`--page-token`                              |
| `ownsand member invite`                            | ユーザー | `--role`（`member` または `admin`、デフォルトは `member`） |
| `ownsand member invitations`                       | ユーザー | `--page-size`、`--page-token`                              |
| `ownsand member revoke-invitation <invitation-id>` | ユーザー |                                                            |
| `ownsand member accept`                            | ユーザー | `--secret-file`（デフォルトは標準入力）                    |
| `ownsand member set-role <user-id>`                | ユーザー | `--role`（必須）                                           |
| `ownsand member remove <user-id>`                  | ユーザー |                                                            |
| `ownsand api-key create`                           | ユーザー | `--name`（必須）                                           |
| `ownsand api-key list`                             | ユーザー | `--page-size`、`--page-token`                              |
| `ownsand api-key revoke <api-key-id>`              | ユーザー |                                                            |
| `ownsand login`、`ownsand logout`                  |          | [サインイン](#sign-in)を参照                               |

**警告:** `delete`、`remove`、`revoke` コマンドでは、実行前に確認を求められません。

## グローバルフラグと環境変数 {#global-flags}

| フラグ                | 環境変数            | デフォルト                      | 説明                                                                                                                 |
| --------------------- | ------------------- | ------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | なし                            | API キー。対応するフラグはありません                                                                                 |
| `--org <id>`          | `OWNSAND_ORG`       | なし                            | 組織 ID                                                                                                              |
| `--format text\|json` |                     | `text`                          | 出力形式                                                                                                             |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`、`peer-to-peer`、`relay` のいずれか。[直接接続とリレー](/ja/guide/ownsand/commands-and-files#transport)を参照 |
| `--verbose`           |                     | オフ                            | 診断情報を標準エラー出力に書き込みます                                                                               |
| `--no-color`          | `NO_COLOR`          | カラー表示がオン                | カラー表示をオフにします                                                                                             |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | OwnSand API のアドレス                                                                                               |

フラグは対応する環境変数より優先されます。`--verbose` で出力される診断情報には、認証情報、コマンド、出力、ファイルの内容は含まれません。

## スクリプトでの出力 {#scripts}

- `--format json` を指定すると、CLI は 1 つの JSON オブジェクトを出力します。フィールド名は `sandbox_id`、状態は `SANDBOX_STATE_RUNNING` のような形式で表され、`memory_mib` などの大きな整数は文字列として出力されます。
- 一覧の表示件数は最大 50 件で、`--page-size` を指定すると最大 200 件まで増やせます。続きがある場合、JSON には `next_page_token` フィールドが含まれます。テキスト形式では、CLI は `More results: pass --page-token <token>` と表示します。この値を `--page-token` に指定してください。
- 結果は標準出力に、メッセージとエラーは標準エラー出力に書き込まれます。

次の例では、一覧の最初のページにある実行中のサンドボックスのうち、`owner=ci` ラベルが付いたものをすべて削除します。

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
```

### 終了ステータス

| ステータス | 意味                                                                       |
| ---------- | -------------------------------------------------------------------------- |
| `0`        | 成功                                                                       |
| `1`        | 操作に失敗しました。標準エラー出力のメッセージに理由が表示されます         |
| `2`        | コマンドまたはフラグが正しくありません。CLI はリクエストを送信していません |
| `130`      | Ctrl+C が押されました                                                      |

`sandbox exec` には[独自の終了ステータス](/ja/guide/ownsand/commands-and-files#exit-status)があります。

## 次のステップ

- [サンドボックス](/ja/guide/ownsand/sandboxes): 作成オプションと状態。
- [トラブルシューティング](/ja/guide/ownsand/troubleshooting): エラーメッセージ。
