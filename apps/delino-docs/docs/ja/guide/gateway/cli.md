# コマンドリファレンス

`delino-gateway` は、サーバーと管理ツールを 1 つの実行ファイルにまとめたものです。`init` と `service.create` の `ExpiresAt` オプションには、0.2.1 より後のバージョンが必要です。その他のコマンドはバージョン 0.2.1 で使用できます。

## コマンド

| コマンド                                                              | 機能                                                                                              |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                | サーバーを起動します。[設定](/ja/guide/gateway/settings)を読み込みます。                          |
| `delino-gateway bootstrap <email>`                                    | 新規インストールのオーナーを一度だけ作成します。データベースに直接接続します。                    |
| `delino-gateway init [<directory>]`                                   | [Docker Compose によるインストール](/ja/guide/gateway/docker-compose)用のファイルを書き出します。 |
| `delino-gateway login <email>`                                        | サインインし、個人セッションを出力します。                                                        |
| `delino-gateway rpc <action> [--input <file>]`                        | [管理アクション](#actions)を 1 つ実行します。                                                     |
| `delino-gateway cloud login`                                          | [Gateway Cloud](/ja/guide/gateway/cloud) にサインインし、アクセストークンを出力します。           |
| `delino-gateway cloud rpc <action> [--input <file>]`                  | Gateway Cloud で管理アクションを実行します。                                                      |
| `delino-gateway cloud register <name>`                                | Hybrid 用にインストール環境を登録します。                                                         |
| `delino-gateway cloud list`                                           | 自分のインストール環境の一覧を表示します。                                                        |
| `delino-gateway cloud get <id> [<before-unix>]`                       | インストール環境のポリシー、ステータス、使用状況を表示します。                                    |
| `delino-gateway cloud publish <id> <expected-version> --input <file>` | ポリシーを公開します。                                                                            |
| `delino-gateway cloud rotate <id>`                                    | インストール環境の認証情報を置き換えます。                                                        |
| `delino-gateway cloud revoke <id>`                                    | 登録を完全に解除します。                                                                          |
| `delino-gateway version`                                              | バージョンを出力します。                                                                          |
| `delino-gateway help`                                                 | コマンドの一覧を出力します。                                                                      |

コマンドの後に `-h`、`--help`、`--version` を指定すると、ヘルプまたはバージョンのみが出力されます。コマンドは実行されません。

## オプション

| オプション         | デフォルト                                          | 説明                                                                                                                                                    |
| ------------------ | --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                | 最大 32 MiB の JSON オブジェクトを 1 つ含むファイル。`-` を指定すると標準入力から読み込みます。`rpc`、`cloud rpc`、`cloud publish` でのみ使用できます。 |
| `--json`           | オフ                                                | 結果とエラーを JSON 形式で出力します。                                                                                                                  |
| `--url <url>`      | `DELINO_GATEWAY_URL` または `http://127.0.0.1:8080` | ゲートウェイのアドレス。`cloud` コマンドのデフォルトは `https://gateway.api.delino.io` です。                                                           |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`                          | アクションの対象となるワークスペース。`cloud rpc` ではオプションでの指定のみ有効です。                                                                  |

アドレスには HTTPS を使用する必要があります。HTTP は `127.0.0.1` などのループバック IP アドレスでのみ使用できます。`localhost` という名前は拒否されます。

## 環境変数

| 変数                            | 説明                                                                                                |
| ------------------------------- | --------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`            | `login` と `rpc` で使用するゲートウェイのアドレス。                                                 |
| `DELINO_GATEWAY_TOKEN`          | `rpc` で使用する個人セッションまたはサービスアカウントのトークン。                                  |
| `DELINO_GATEWAY_WORKSPACE`      | `rpc` で使用するワークスペース ID。                                                                 |
| `DELINO_GATEWAY_PASSWORD`       | `bootstrap` と `login` で使用するパスワード。設定しない場合は、パイプでパスワードを渡してください。 |
| `DELINO_GATEWAY_CLOUD_TOKEN`    | `cloud` コマンドで使用するアクセストークン。                                                        |
| `DELINO_GATEWAY_LOGTO_ENDPOINT` | `cloud login` で使用するサインインエンドポイント。                                                  |
| `DELINO_GATEWAY_LOGTO_APP_ID`   | `cloud login` で使用するアプリケーション ID。                                                       |
| `NO_COLOR`                      | 任意の値を設定すると、エラーの色付けが無効になります。                                              |

コマンドがターミナルでパスワードの入力を求めることはなく、セッションをファイルに保存することもありません。

## ターミナルでセッションを保持する {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

セッションは 12 時間後に期限切れになります。`login` は最初のワークスペースを選択します。自分のすべてのワークスペースを一覧表示するには、`delino-gateway rpc identity.list` を使用します。プログラムでは、[サービスアカウント](/ja/guide/gateway/access#service-accounts)のトークンを使用してください。

## 出力と終了ステータス

- 結果は標準出力に、エラーは標準エラー出力に書き込まれます。
- `--json` を指定しない場合、出力の先頭に操作の `Request ID` が表示され、その後に各フィールドが 1 行ずつ表示されます。リストが空の場合は `No results.` と出力されます。
- 終了ステータスは、成功時は 0、エラー時はすべて 1 です。
- 各呼び出しの制限時間は 2 分です。コマンドが呼び出しを再試行することはありません。

変更中に接続が切れた場合は、変更を再送信する前に現在の状態または[監査ログ](/ja/guide/gateway/access#audit)を確認してください。

## 管理アクション {#actions}

フィールドは 1 つの JSON オブジェクトとして送信します。フィールド名は大文字で始まります。一覧取得アクションは、ワークスペース内のすべてのエントリを返します。ページネーションはありません。

**権限**列は、ワークスペースで必要な[権限](/ja/guide/gateway/access#roles)を示します。

### プロバイダーとモデル

| アクション          | 権限          | 入力                                                                                          |
| ------------------- | ------------- | --------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                       |
| `provider.list`     | `view`        | なし                                                                                          |
| `provider.set`      | `manage_keys` | [プロバイダーのフィールド](/ja/guide/gateway/providers#fields)、`CreateOnly`                  |
| `provider.delete`   | `manage_keys` | `Name`                                                                                        |
| `credential.list`   | `view`        | なし                                                                                          |
| `credential.set`    | `manage_keys` | `Name`、`Provider`、`Secret` または `Ref`、および[制限](/ja/guide/gateway/providers#restrict) |
| `credential.revoke` | `manage_keys` | `Name`                                                                                        |
| `model.sync`        | `manage_keys` | `Provider`、`Key`                                                                             |
| `model.list`        | `view`        | `Provider`                                                                                    |
| `model.status`      | `view`        | `Provider`                                                                                    |
| `model.set`         | `manage`      | `Provider`、`ID`、`InputUSD`、`OutputUSD`、`Context`、`Features`、`RetiresAt`、`Replacement`  |
| `model.compare`     | `view`        | `Models`：`Provider` と `ID` を含む 2 ～ 32 個のオブジェクトのリスト                          |
| `model.retirements` | `view`        | `Days`（0 ～ 3650）、`Provider`                                                               |

### エイリアス、ポリシー、設定

| アクション             | 権限                      | 入力                                                                                                                     |
| ---------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `alias.list`           | `view`                    | なし                                                                                                                     |
| `alias.set`            | `manage`                  | `Name`、`Routes`、`Rules`、`Strategy`、`LocalOnly`                                                                       |
| `alias.delete`         | `manage`                  | `Name`                                                                                                                   |
| `simulate`、`estimate` | `use`                     | `Key`、`Model`、`Text` または `Body`、および `Path`、`MaxTokens`、`IP`、`Task`、`Session`、`Run`、`Customer`、`Priority` |
| `policy.get`           | `view`                    | `Key`、`Customer`                                                                                                        |
| `policy.set`           | `manage`                  | `Key` または `Customer`、`Access`、`Limits`、`Guard`、`Priorities`、`TrustedCustomer`                                    |
| `config.get`           | `view`                    | なし                                                                                                                     |
| `config.preview`       | `manage`                  | `YAML`                                                                                                                   |
| `config.apply`         | `manage` と `manage_keys` | `YAML`、`Confirmation`                                                                                                   |
| `config.history`       | `view`                    | なし                                                                                                                     |
| `config.rollback`      | `manage` と `manage_keys` | `Version`、`Confirmation`                                                                                                |
| `config.import`        | `manage`                  | `YAML`                                                                                                                   |
| `cache.invalidate`     | `manage`                  | なし                                                                                                                     |
| `backup.create`        | `manage_keys`             | `Password`                                                                                                               |
| `backup.restore`       | `manage` と `manage_keys` | `Password`、`Archive`、`Confirmation`、`SourceWorkspace`、`GrantMappings`                                                |

### 仮想キーと実行

| アクション                | 権限              | 入力                                                                                  |
| ------------------------- | ----------------- | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`            | なし                                                                                  |
| `key.issue`               | `manage` と `use` | `Name`、`Owner`、`Models`、`Providers`、`Requests`、`Tokens`、`MicroUSD`、`ExpiresAt` |
| `key.update`              | `manage`          | `KeyID` と変更するフィールド                                                          |
| `key.rotate`              | `manage` と `use` | `KeyID`、`OverlapSeconds`                                                             |
| `key.schedule`            | `manage` と `use` | `KeyID`、`At`、`Destination`、`OverlapSeconds`                                        |
| `key.cancel`              | `manage`          | `KeyID`                                                                               |
| `key.derive`              | `manage` と `use` | `KeyID`、`ExpiresAt`、`Name`、`RunID`、および `key.issue` の上限値                    |
| `key.revoke`              | `manage`          | `KeyID`、`VersionID`                                                                  |
| `run.start`               | `use`             | `KeyID`、`ParentID`、`Runtime`、`Requests`、`Tokens`、`MicroUSD`                      |
| `run.list`                | `view`            | なし                                                                                  |
| `run.get`                 | `view`            | `RunID`                                                                               |
| `tool.record`             | `use`             | `RunID`、`RequestID`、`CallID`、`Name`、`DurationMS`、`Outcome`、`Rule`               |
| `run.stop`、`run.confirm` | `manage`          | `RunID`                                                                               |

### リクエスト、使用状況、モニタリング

| アクション                                   | 権限     | 入力                                                                             |
| -------------------------------------------- | -------- | -------------------------------------------------------------------------------- |
| `request.list`                               | `view`   | なし                                                                             |
| `request.get`                                | `view`   | `ID`                                                                             |
| `playground`                                 | `use`    | `Token`、`Models`、`Text`、`Confirm`                                             |
| `shadow.compare`                             | `view`   | `From`、`To`                                                                     |
| `video.cancel`                               | `manage` | `ID`、`Key`、`RunID`                                                             |
| `usage.get`、`usage.list`                    | `view`   | `From`、`To`、`GroupBy`、および[フィルター](/ja/guide/gateway/usage#group)       |
| `usage.reconcile`                            | `manage` | `ID`、`ChargeUSD`、`Input`、`Output`                                             |
| `billing.get`                                | `view`   | `Account`、`Provider`、`From`、`To`、`Currency`                                  |
| `billing.set`                                | `manage` | `billing.get` のフィールドと `MicroUSD`                                          |
| `budget.alerts`、`status.get`、`monitor.get` | `view`   | なし                                                                             |
| `monitor.configure`                          | `manage` | `Rules`、`Publish`                                                               |
| `monitor.replay`                             | `manage` | `ID`                                                                             |
| `audit.list`                                 | `manage` | なし。ワークスペースを指定しない場合は、インストール環境のオーナーのみ使用可能。 |

### アカウントとアクセス

これらのアクションにはワークスペースは不要です。ゲートウェイは、入力で指定された組織またはチームでのユーザーのロールを確認します。

| アクション                      | 使用できるユーザー                               | 入力                                                |
| ------------------------------- | ------------------------------------------------ | --------------------------------------------------- |
| `login`                         | すべてのユーザー                                 | `Email`、`Password`                                 |
| `accept`、`reset`               | ワンタイムトークンを持つユーザー                 | `Token`、`Password`                                 |
| `oidc.login`                    | アカウントを連携済みのユーザー                   | `Token`                                             |
| `oidc.link`                     | 自分のアカウント                                 | `Token`                                             |
| `identity.list`、`session.list` | 自分のアカウント                                 | なし                                                |
| `session.revoke`                | 自分のアカウント                                 | `ID`                                                |
| `organization.create`           | インストール環境のオーナー                       | `Name`                                              |
| `team.create`                   | 組織の `manage` 権限を持つユーザー               | `Name`、`Organization`                              |
| `workspace.create`              | チームの `manage` 権限を持つユーザー             | `Name`、`Team`                                      |
| `invite`                        | 対象スコープの `manage_roles` 権限を持つユーザー | `Email`、`Scope`、`Role`                            |
| `role.bind`                     | 対象スコープの `manage_roles` 権限を持つユーザー | `User`、`Scope`、`Role`                             |
| `role.remove`                   | 対象スコープの `manage_roles` 権限を持つユーザー | `User`、`Scope`                                     |
| `team.transfer`                 | 両方のチームの `manage_roles` 権限を持つユーザー | `User`、`Scope`、`Team`、`Role`                     |
| `service.create`                | 対象スコープの `manage_roles` 権限を持つユーザー | `Name`、`Scope`、`Role`、`Permissions`、`ExpiresAt` |
| `service.revoke`                | 作成者または `manage_roles` 権限を持つユーザー   | `ID`                                                |
| `recover`                       | インストール環境のオーナー                       | `User`                                              |
| `hybrid.status`                 | インストール環境のオーナー                       | なし                                                |
| `hybrid.replay`                 | インストール環境のオーナー                       | `ID`                                                |

サービスアカウントは `identity.list` を使用できますが、この表のその他のアクションは使用できません。

## 管理 API を直接呼び出す {#api}

コンソールと CLI は同じ API を使用します。プログラムからは HTTP と JSON を使って呼び出すことができます。

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` は入力オブジェクトを JSON 文字列にしたものです。メッセージのサイズは最大 16 MiB です。
- 成功時のレスポンスには `requestId` と `resultJson` が含まれます。`resultJson` を JSON としてデコードしてください。
- エラー時は、`code` に [Connect](https://connectrpc.com/docs/protocol/#error-codes) のコードが、`message` にゲートウェイのコードが含まれます。`X-Request-ID` ヘッダーにはリクエスト ID が含まれます。

| `code`                | `message`                 | 説明                                                                               |
| --------------------- | ------------------------- | ---------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | 不明なアクションまたはフィールド、あるいは許可されていない値です。                 |
| `unauthenticated`     | `authentication_required` | トークンが指定されていないか、正しくないか、期限切れです。                         |
| `permission_denied`   | `permission_denied`       | ロールでアクションが許可されていないか、オブジェクトが別のスコープに属しています。 |
| `already_exists`      | `conflict`                | オブジェクトがすでに存在するか、現在の状態では変更できません。                     |
| `failed_precondition` | `preview_required`        | 確認内容が現在の状態と一致しません。                                               |
| `not_found`           | `resource_unavailable`    | オブジェクトが存在しません。                                                       |
| `unavailable`         | `provider_unavailable`    | プロバイダーのモデル一覧を読み取れませんでした。                                   |
| `unavailable`         | `state_unavailable`       | データベースを利用できません。変更は保存された可能性があります。                   |
