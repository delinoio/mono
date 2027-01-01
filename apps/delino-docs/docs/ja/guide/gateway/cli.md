# コマンドリファレンス

`delino-gateway` は、サーバーと管理ツールを 1 つの実行ファイルにまとめたものです。`init` と、`service.create` のフィールド `ExpiresAt` は、バージョン 0.3.0 で追加されました。`setup`、`whoami`、`logout`、オプションの `--save` と `--token`、料金確認のアクション、フィールド `CachedUSD`、`CacheWriteUSD`、`Tiers`、`Clear` には、バージョン 0.4.0 以降が必要です。`actions` と、アカウントとプールのアクションには、バージョン 0.5.0 以降が必要です。`account`、`skill` には、バージョン 0.6.0 以降が必要です。`DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` には、バージョン 0.7.0 以降が必要です。

## コマンド

| コマンド                                                               | 機能                                                                                                                  |
| ---------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | サーバーを起動します。[設定](/ja/guide/gateway/settings)を読み込みます。                                              |
| `delino-gateway bootstrap <email>`                                     | 新しいインストール環境のオーナーを 1 回だけ作成します。データベースに直接接続します。                                 |
| `delino-gateway init [<directory>]`                                    | [Docker Compose のインストール環境](/ja/guide/gateway/docker-compose)のファイルを書き出します。                       |
| `delino-gateway login <email>`                                         | ログインし、個人セッションを出力します。                                                                              |
| `delino-gateway whoami`                                                | [保存済みのログイン情報](#saved-login)を確認し、アカウントとワークスペースを表示します。                              |
| `delino-gateway logout`                                                | セッションを終了し、保存済みのログイン情報を削除します。                                                              |
| `delino-gateway rpc <action> [--input <file>]`                         | [管理アクション](#actions)を 1 つ実行します。                                                                         |
| `delino-gateway actions [<action>]`                                    | 管理アクションの一覧、または 1 つのアクションの入力スキーマと例を表示します。                                         |
| `delino-gateway setup <client> --model <alias>`                        | [Claude Code、Codex、OpenCode](/ja/guide/gateway/applications#coding-agents) がエイリアスを使用するように設定します。 |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | [自分のアカウント](/ja/guide/gateway/account-pools#connect)を 1 つ接続します。                                        |
| `delino-gateway account list`                                          | アカウントの一覧を、ステータスと次のステップとともに表示します。                                                      |
| `delino-gateway account status [<name>]`                               | プラン、使用量の期間、すべての次のステップを表示します。                                                              |
| `delino-gateway account reconnect <name>`                              | アカウントのキーを交換します。                                                                                        |
| `delino-gateway account remove <name>`                                 | ゲートウェイからアカウントを削除します。                                                                              |
| `delino-gateway account help`                                          | `account` コマンドのすべてのオプションを出力します。                                                                  |
| `delino mcp [--allow <level>]`                                         | AI エージェント用の [MCP サーバー](/ja/guide/gateway/ai-agents)を実行します。                                         |
| `delino mcp install <client>`                                          | Claude Code、Codex、OpenCode に MCP サーバーを登録します。                                                            |
| `delino-gateway skill`                                                 | [エージェントスキル](/ja/guide/gateway/ai-agents#skill)を出力します。                                                 |
| `delino-gateway skill install <client>`                                | 1 つのクライアントにエージェントスキルをインストールします。                                                          |
| `delino-gateway cloud login`                                           | [Gateway Cloud](/ja/guide/gateway/cloud) にログインし、アクセストークンを出力します。                                 |
| `delino-gateway cloud whoami`                                          | Gateway Cloud の保存済みのログイン情報を確認します。                                                                  |
| `delino-gateway cloud logout`                                          | Gateway Cloud の保存済みのログイン情報を失効させ、削除します。                                                        |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Gateway Cloud で管理アクションを実行します。                                                                          |
| `delino-gateway cloud register <name>`                                 | Hybrid 用にインストール環境を登録します。                                                                             |
| `delino-gateway cloud list`                                            | 自分のインストール環境の一覧を表示します。                                                                            |
| `delino-gateway cloud get <id> [<before-unix>]`                        | インストール環境のポリシー、ステータス、使用量を表示します。                                                          |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | ポリシーを公開します。                                                                                                |
| `delino-gateway cloud rotate <id>`                                     | インストール環境の認証情報を置き換えます。                                                                            |
| `delino-gateway cloud revoke <id>`                                     | 登録を完全に終了します。                                                                                              |
| `delino-gateway version`                                               | バージョンを出力します。                                                                                              |
| `delino-gateway help`                                                  | コマンドの一覧を出力します。                                                                                          |

`delino-gateway` コマンドの後に `-h`、`--help`、`--version` を指定すると、ヘルプまたはバージョンだけが出力され、コマンドは実行されません。`delino mcp` は `-h` と `--help` に対応していますが、`--version` には対応していません。

`<client>` は `claude-code`、`codex`、`opencode` のいずれかです。Gateway Cloud では、`setup`、`account`、`delino mcp`、`delino mcp install` に `--cloud` を追加してください。

## オプション

| オプション         | デフォルト                                                                           | 説明                                                                                                                                                                                                                    |
| ------------------ | ------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                                 | 最大 64 MiB の JSON オブジェクトを 1 つ含むファイル。`-` を指定すると標準入力から読み取ります。`rpc`、`cloud rpc`、`cloud publish` でのみ使用できます。これを送る[リクエスト](#api)のサイズもゲートウェイが制限します。 |
| `--save`           | オフ                                                                                 | ログイン情報を保存します。`login` と `cloud login` でのみ使用できます。                                                                                                                                                 |
| `--token`          | オフ                                                                                 | サービスアカウントのトークンを標準入力から読み取ります。`login` と `cloud login` で `--save` と併用する場合にのみ使用できます。                                                                                         |
| `--cloud`          | オフ                                                                                 | Gateway Cloud とそのログイン情報を使用します。`setup`、`account`、`delino mcp`、`delino mcp install` でのみ使用できます。                                                                                               |
| `--dry-run`        | オフ                                                                                 | 変更内容を表示するだけで、何も書き込みません。`init`、`setup`、`delino mcp install`、`skill install` でのみ使用できます。                                                                                               |
| `--undo`           | オフ                                                                                 | 以前の状態を復元します。`setup`、`delino mcp install`、`skill install` でのみ使用できます。                                                                                                                             |
| `--json`           | オフ                                                                                 | 結果とエラーを JSON 形式で出力します。`delino-gateway` コマンドでのみ使用できます。`delino mcp install` では `--output json` を使用し、`delino mcp` は JSON 出力に対応していません。                                    |
| `--url <url>`      | `DELINO_GATEWAY_URL`、保存したログイン情報のサーバー、または `http://127.0.0.1:8080` | ゲートウェイのアドレス。`cloud` コマンドと `--cloud` を指定した場合のデフォルトは `https://gateway.api.delino.io` です。                                                                                                |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`、または保存したログイン情報のワークスペース               | アクションの対象となるワークスペース。`cloud` コマンドはこの変数を使用しません。                                                                                                                                        |

アドレスには HTTPS を使用する必要があります。HTTP は `127.0.0.1` などのループバック IP アドレスでのみ使用できます。`localhost` という名前は使用できません。

## 環境変数

| 変数                                   | 説明                                                                                                                                                                                       |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_URL`                   | `login`、`rpc`、その他の管理コマンドで使用する、自分のインストール環境のアドレス。                                                                                                         |
| `DELINO_GATEWAY_TOKEN`                 | `rpc`、`actions`、`account`、`delino mcp` などのコマンドで使用する、個人セッションまたはサービスアカウントのトークン。設定しない場合は、[保存したログイン情報](#saved-login)を使用します。 |
| `DELINO_GATEWAY_WORKSPACE`             | これらのコマンドで使用するワークスペース ID。                                                                                                                                              |
| `DELINO_GATEWAY_PASSWORD`              | `bootstrap` と `login` で使用するパスワード。未設定の場合は、パイプでパスワードを渡してください。                                                                                          |
| `DELINO_GATEWAY_KEY`                   | `setup` で使用する仮想キー。                                                                                                                                                               |
| `DELINO_GATEWAY_PROVIDER_KEY`          | `account connect` と `account reconnect` で使用するプロバイダーキー。                                                                                                                      |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | `cloud` コマンドと `--cloud` で使用する、アクセストークンまたはサービストークン。                                                                                                          |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | Gateway Cloud の組織 ID。CLI は Gateway Cloud へのリクエストにこの ID を付けて送ります。                                                                                                   |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | `cloud login` のログインエンドポイント。                                                                                                                                                   |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | `cloud login` のアプリケーション ID。                                                                                                                                                      |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain`（デフォルト）または `file`。[ログイン情報](#saved-login)の保存先。                                                                                                              |
| `NO_COLOR`                             | 任意の値を設定すると、エラーの色表示が無効になります。                                                                                                                                     |

コマンドがターミナルでパスワードの入力を求めることはありません。ログイン情報を保存するのは `--save` を指定した場合のみです。

## ログイン情報を保存する {#saved-login}

`--save` を指定すると、以降のコマンドでは環境変数を設定しなくても、保存したログイン情報とそのサーバーおよびワークスペースが使用されます。

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

個人セッションは 12 時間後に終了します。AI エージェントやその他のプログラムには、[サービスアカウント](/ja/guide/gateway/access#service-accounts)のトークンを保存してください。コマンドは標準入力からトークンを読み取ります。

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- CLI は、オペレーティングシステムのキーチェーンにログイン情報を保存します。使用可能なキーチェーンがない場合は、設定ディレクトリ（例：`~/.config`）内の `delino-gateway/logins.json` にトークンを暗号化せずに書き込み、その旨を通知します。このファイルを読み取れるのは自分のユーザーのみです。
- スケジュールされたジョブの実行時など、キーチェーンがロックされているコンピューターでは、ログイン時に `DELINO_GATEWAY_LOGIN_STORE=file` を設定してください。
- CLI は、トークンの保存時に指定した URL にのみそのトークンを送信します。`DELINO_GATEWAY_TOKEN` は保存済みのログイン情報よりも優先されます。
- `whoami` はログイン情報を確認し、サーバー、アカウント、ワークスペース、有効期限を表示します。トークンは表示しません。
- `logout` はサーバー上のセッションを終了し、保存済みのログイン情報を削除します。サービスアカウントのトークンは失効させません。
- `cloud login`、`cloud whoami`、`cloud logout` は、[Gateway Cloud](/ja/guide/gateway/cloud#sign-in) に対して同じ操作を行います。

## ターミナルでセッションを保持する {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

セッションは 12 時間後に期限切れになります。`login` は最初のワークスペースを選択します。自分のすべてのワークスペースを一覧表示するには、`delino-gateway rpc identity.list` を使用してください。プログラムには[サービスアカウント](/ja/guide/gateway/access#service-accounts)のトークンを使用してください。

## 出力と終了ステータス

- 結果は標準出力に、エラーは標準エラー出力に書き込まれます。
- `--json` を指定しない場合、出力は操作の `Request ID` で始まり、1 行に 1 つのフィールドが表示されます。リストが空の場合は `No results.` と出力されます。
- 入力が正しくない場合、エラーには `message` と `field` が含まれ、多くの場合 `hint` も含まれます。`field` は `/Routes/0/Provider` のような入力内のパスです。
- 終了ステータスは成功時に 0、エラー時は常に 1 です。
- 各呼び出しの制限時間は 2 分です。コマンドが呼び出しを再試行することはありません。

変更の途中で接続が切れた場合は、再送信する前に現在の状態または[監査ログ](/ja/guide/gateway/access#audit)を確認してください。

## 管理アクション {#actions}

フィールドは 1 つの JSON オブジェクトとして送信してください。フィールド名は大文字で始まります。一覧取得アクションは、ワークスペースのすべてのエントリを返します。ページネーションはありません。

**権限**列には、ワークスペースで必要な[権限](/ja/guide/gateway/access#roles)を示します。

ゲートウェイは、自身のアクションを説明できます。どちらのコマンドも、[保存したログイン情報](#saved-login)または `DELINO_GATEWAY_TOKEN` を使用します。最初のコマンドは、すべてのアクションを権限とともに表示します。2 番目のコマンドは、1 つのアクションの入力スキーマと例を表示します。

```bash
delino-gateway actions
delino-gateway actions alias.set
```

`--json` を指定すると、シークレットを含むフィールドと、アクションが使用可能かどうか、破壊的かどうかも表示されます。

### プロバイダーとモデル

| アクション          | 権限          | 入力                                                                                                                                                                                                 |
| ------------------- | ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                              |
| `provider.list`     | `view`        | なし                                                                                                                                                                                                 |
| `provider.set`      | `manage_keys` | [プロバイダーのフィールド](/ja/guide/gateway/providers#fields)、`CreateOnly`                                                                                                                         |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                               |
| `credential.list`   | `view`        | なし                                                                                                                                                                                                 |
| `credential.set`    | `manage_keys` | `Name`、`Provider`、`Secret` または `Ref`、および[制限](/ja/guide/gateway/providers#restrict)。[自分のアカウント](/ja/guide/gateway/account-pools#plan)では `OwnAccount`、`Plan`、`ExpiresAt` も使用 |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                               |
| `account.connect`   | `manage_keys` | `Service`、`Name`、`Pool`、`Secret` または `Ref`、`OwnAccount`、`Tier`、`Plan`、`ExpiresAt`                                                                                                          |
| `account.usage`     | `view`        | なし                                                                                                                                                                                                 |
| `pool.list`         | `view`        | なし                                                                                                                                                                                                 |
| `pool.set`          | `manage_keys` | `Name`、`Strategy`、`Members`、`Models`                                                                                                                                                              |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                               |
| `model.sync`        | `manage_keys` | `Provider`、`Key`                                                                                                                                                                                    |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                           |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                           |
| `model.set`         | `manage`      | `Provider`、`ID`、`InputUSD`、`OutputUSD`、`CachedUSD`、`CacheWriteUSD`、`Tiers`、`Context`、`Features`、`RetiresAt`、`Deprecated`、`Replacement`、`Clear`                                           |
| `model.review`      | `view`        | `Provider`、`All`。保留中の[料金変更](/ja/guide/gateway/providers#price-review)を一覧表示                                                                                                            |
| `model.resolve`     | `manage`      | `Provider`、`ID`、`Proposal`、`Decision`：`accept` または `keep`                                                                                                                                     |
| `model.compare`     | `view`        | `Models`：`Provider` と `ID` を含むオブジェクト 2～32 個のリスト                                                                                                                                     |
| `model.retirements` | `view`        | `Days`（0～3650）、`Provider`                                                                                                                                                                        |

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
| `backup.create`        | `view` と `manage_keys`   | `Password`                                                                                                               |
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

### リクエスト、使用量、モニタリング

| アクション                                   | 権限     | 入力                                                                                 |
| -------------------------------------------- | -------- | ------------------------------------------------------------------------------------ |
| `request.list`                               | `view`   | なし                                                                                 |
| `request.get`                                | `view`   | `ID`                                                                                 |
| `playground`                                 | `use`    | `Token`、`Models`、`Text`、`Confirm`                                                 |
| `shadow.compare`                             | `view`   | `From`、`To`                                                                         |
| `video.cancel`                               | `manage` | `ID`、`Key`、`RunID`                                                                 |
| `usage.get`、`usage.list`                    | `view`   | `From`、`To`、`GroupBy`、および[フィルター](/ja/guide/gateway/usage#group)           |
| `usage.reconcile`                            | `manage` | `ID`、`ChargeUSD`、`Input`、`Output`                                                 |
| `billing.get`                                | `view`   | `Account`、`Provider`、`From`、`To`、`Currency`                                      |
| `billing.set`                                | `manage` | `billing.get` のフィールドと `MicroUSD`                                              |
| `budget.alerts`、`status.get`、`monitor.get` | `view`   | なし                                                                                 |
| `monitor.configure`                          | `manage` | `Rules`、`Publish`                                                                   |
| `monitor.replay`                             | `manage` | `ID`                                                                                 |
| `audit.list`                                 | `manage` | なし。ワークスペースを指定しない場合は、インストール環境のオーナーのみ使用できます。 |

### アカウントとアクセス

これらのアクションにはワークスペースは不要です。ゲートウェイは、入力で指定された組織またはチームでのロールを確認します。

| アクション                      | 使用できるユーザー                               | 入力                                                |
| ------------------------------- | ------------------------------------------------ | --------------------------------------------------- |
| `login`                         | すべてのユーザー                                 | `Email`、`Password`                                 |
| `accept`、`reset`               | ワンタイムトークンを持つユーザー                 | `Token`、`Password`                                 |
| `oidc.login`                    | 連携済みのアカウントを持つユーザー               | `Token`                                             |
| `oidc.link`                     | 自分のアカウント                                 | `Token`                                             |
| `identity.list`、`session.list` | 自分のアカウント                                 | なし                                                |
| `action.describe`               | ログインしているすべてのユーザー                 | `Action`                                            |
| `session.revoke`                | 自分のアカウント                                 | `ID`                                                |
| `organization.create`           | インストール環境のオーナー                       | `Name`                                              |
| `team.create`                   | 組織で `manage` 権限を持つユーザー               | `Name`、`Organization`                              |
| `workspace.create`              | チームで `manage` 権限を持つユーザー             | `Name`、`Team`                                      |
| `invite`                        | 対象スコープで `manage_roles` 権限を持つユーザー | `Email`、`Scope`、`Role`                            |
| `role.bind`                     | 対象スコープで `manage_roles` 権限を持つユーザー | `User`、`Scope`、`Role`                             |
| `role.remove`                   | 対象スコープで `manage_roles` 権限を持つユーザー | `User`、`Scope`                                     |
| `team.transfer`                 | 両方のチームで `manage_roles` 権限を持つユーザー | `User`、`Scope`、`Team`、`Role`                     |
| `service.create`                | 対象スコープで `manage_roles` 権限を持つユーザー | `Name`、`Scope`、`Role`、`Permissions`、`ExpiresAt` |
| `service.revoke`                | 作成者または `manage_roles` 権限を持つユーザー   | `ID`                                                |
| `recover`                       | インストール環境のオーナー                       | `User`                                              |
| `hybrid.status`                 | インストール環境のオーナー                       | なし                                                |
| `hybrid.replay`                 | インストール環境のオーナー                       | `ID`                                                |

サービスアカウントは `identity.list` と `action.describe` を使用できますが、この表のその他のアクションは使用できません。

## 管理 API を直接呼び出す {#api}

コンソールと CLI は同じ API を使用します。プログラムからは HTTP と JSON を使用して呼び出せます。

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` は、入力オブジェクトを JSON 文字列として表したものです。メッセージのサイズは最大 16 MiB です。`backup.restore` のメッセージは、圧縮されておらず、ログイン済みの呼び出し元が送る場合、最大 64 MiB です。
- 成功時のレスポンスには `requestId` と `resultJson` が含まれます。`resultJson` は JSON としてデコードしてください。
- エラーの場合、`code` には [Connect](https://connectrpc.com/docs/protocol/#error-codes) のコードが、`message` にはゲートウェイのコードが含まれます。`X-Request-ID` ヘッダーにはリクエスト ID が含まれます。
- 入力が正しくない場合、エラーの詳細には説明と `field` が含まれ、多くの場合 `hint` も含まれます。

| `code`                | `message`                 | 意味                                                                                                   |
| --------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------ |
| `invalid_argument`    | `invalid_input`           | 不明なアクションまたはフィールド、あるいは許可されていない値が指定されています。                       |
| `unauthenticated`     | `authentication_required` | トークンが指定されていないか、正しくないか、期限切れです。                                             |
| `permission_denied`   | `permission_denied`       | ロールでアクションが許可されていないか、オブジェクトが別のスコープに属しています。                     |
| `already_exists`      | `conflict`                | オブジェクトがすでに存在するか、現在の状態では変更できません。                                         |
| `failed_precondition` | `preview_required`        | 確認用の値が現在の状態と一致しません。                                                                 |
| `resource_exhausted`  | `request_too_large`       | リクエストがサイズの上限を超えています。何も変更されていません。                                       |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` は、サイズの上限に収まるアーカイブを返せません。                                       |
| `resource_exhausted`  | `rate_limited`            | パスワード、招待、または復旧の試行回数が多すぎます。`Retry-After` で指定された時間だけ待ってください。 |
| `not_found`           | `resource_unavailable`    | オブジェクトが存在しません。                                                                           |
| `unavailable`         | `provider_unavailable`    | プロバイダーのモデル一覧を読み取れませんでした。                                                       |
| `unavailable`         | `state_unavailable`       | データベースを利用できません。変更が保存された可能性があります。                                       |
