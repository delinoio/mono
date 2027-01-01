# Gateway Cloud

Gateway Cloud は、Delino Gateway のホスト型プレビューです。2 つのモードがあります。

- **ホスト型推論:** Delino がゲートウェイを運用します。アプリケーションは `https://gateway.api.delino.io` にリクエストを送信し、プロバイダーキーは自分で用意します。
- **Hybrid:** 自分のインストール環境がリクエストを処理します。そのポリシーを Gateway Cloud で公開すると、Gateway Cloud がステータスと合計使用量を受け取ります。

モデルの利用料金はプロバイダーに直接お支払いください。ホスト型推論では、成功したモデルリクエスト 1 件につき、Gateway Cloud の料金 0.1 クレジットもかかります。そのため、プロバイダーにリクエストを送信する前に、[請求先アカウントをリンクしてください](/ja/guide/accounts-billing#set-up-billing)。モックリクエストと Hybrid には料金がかかりません。

[Delino アカウント](/ja/guide/accounts-billing/account)が必要です。

## Web コンソールを使用する {#console}

1. [Delino Console](https://console.delino.io) にログインしてください。個人組織が自動的に作成されます。[Gateway Cloud](https://console.delino.io/products/gateway) を開くと、個人組織の**概要**が表示されます。チームで作業するには、先に Delino Console でチームの組織を選択してから、その組織で Gateway Cloud を開いてください。Gateway Cloud を開いてもワークスペースは作成されないため、まず Gateway 管理者が**アクセス**でチームを作成します。チームを作成すると、`Default` ワークスペースも自動的に作成されます。
2. プロバイダー、プロバイダーキー、エイリアスを追加します。各ページは、[Gateway Cloud で利用できない機能](#differences)を除き、自分のインストール環境のコンソールと同じです。
3. 仮想キーを発行します。**概要**に SDK 用のベース URL が表示されます。
4. 自分のサブスクリプションを複数使用するには、**アカウント** を開きます。**モデル** には、判断待ちの大きな料金変更が表示されます。

**インストール環境**ページでは、[Hybrid](#hybrid)用のインストール環境を登録、管理できます。

コンソールには、まだ**ヘルス**ページと**構成**ページがなく、サービストークンも作成できません。アラート、監査ログ、[ワークスペースの設定](/ja/guide/gateway/configuration)、[サービストークン](#service-tokens)には、コマンドラインツールを使用してください。

以降のセクションでは、同じ操作をコマンドで行う方法を説明します。

## コマンドの使用準備 {#before-you-start}

- `delino-gateway` バージョン 0.7.0 以降の[アーカイブまたはイメージをインストールします](/ja/guide/gateway/installation)。
- アクセス権を付与した管理者から、プレビュー用のログインエンドポイントとアプリケーション ID を取得します。コマンドにはこれらの値のデフォルトがありません。
- `jq` をインストールします。例では Bash を使用します。

## コマンドでログインする {#sign-in}

1. Gateway Cloud のログイン情報と組織 ID を設定してください。

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. ログインを開始します。コマンドが Web アドレスとコードを表示します。そのアドレスを開き、ログインしてコードを入力します。

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

コマンドは、以降の `cloud` コマンドで使用するために、[ログイン情報を保存](/ja/guide/gateway/cli#saved-login)し、最初のワークスペースも保存します。アクセストークンは自動的に更新されます。ログイン情報を失効させて削除するには、`delino-gateway cloud logout` を実行します。

以前のバージョンがオペレーティングシステムのキーチェーンに保存したログイン情報は、0.7.4 より新しいバージョンでは更新できません。アップグレード後に `delino-gateway cloud login --save` をもう一度実行してください。

代わりに現在のターミナルにのみトークンを保持するには、次のコマンドを使用します。

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

このトークンの有効期間は短いため、コマンドが `unauthenticated` を返したら再度ログインしてください。作業が終わったら、`unset DELINO_GATEWAY_CLOUD_TOKEN` を実行します。

## ホスト型推論を使用する {#hosted}

1. Gateway Cloud で作成したワークスペースの ID を取得してください。

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. モックプロバイダーとエイリアスを追加します。

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. 仮想キーを発行し、リクエストを送信します。

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

実際のプロバイダーを使用するには、`cloud rpc` と `--workspace` を使用して、[プロバイダーとキー](/ja/guide/gateway/providers)の手順に従います。キーを発行する前に[制限](/ja/guide/gateway/policies)を設定してください。アプリケーションでは、OpenAI SDK のベース URL に `https://gateway.api.delino.io/v1` を、Anthropic SDK と Google SDK のベース URL に `https://gateway.api.delino.io` を使用します。

次のコマンドも Gateway Cloud で使用できます。

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` は、[自分のサブスクリプション](/ja/guide/gateway/account-pools)を接続します。
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` は、[Claude Code、Codex、OpenCode](/ja/guide/gateway/applications#coding-agents) を設定します。
- `delino mcp install <client> --cloud` は、[AI エージェント](/ja/guide/gateway/ai-agents)にワークスペースを運用させます。

CLI は `cloud` コマンドで `DELINO_GATEWAY_WORKSPACE`、`DELINO_GATEWAY_TOKEN`、`DELINO_GATEWAY_URL` を使用しません。`--workspace` でワークスペースを指定するか、保存したログイン情報のワークスペースを使用してください。

### 自分のインストール環境との違い {#differences}

- 実際のプロバイダーはキーを必須とし、ベース URL のオリジンは Delino が承認した HTTPS オリジンでなければなりません。それ以外のオリジンでは、`provider.set` が `permission_denied` で失敗します。デフォルトでは、公開されたベース URL を持つすべてのプリセットのオリジンが承認されています。自分のネットワーク上のプロバイダーは使用できません。
- プロバイダーキーは `Secret` に指定してください。シークレットストアへの参照は使用できません。
- チーム、ワークスペース、[サービストークン](#service-tokens)を作成できます。 オーナーはすべての製品の管理者です。組織の管理者を含むほかのメンバーには、オーナーが **設定** → **権限** で製品ごとにアクセス権を付与します。
- バックアップと復元、エージェントの実行、スケジュールに基づくキーのローテーション、Webhook、ステータスの公開、プロバイダーの明細書、OIDC ログインは利用できません。
- `config.preview`、`config.apply`、`config.history`、`config.rollback` を使用して、[ワークスペース設定](/ja/guide/gateway/configuration)全体を変更できます。設定に含める各プロバイダーは、モックプロバイダーであるか、承認済みのオリジンを使用してキーを必須とするプロバイダーである必要があります。`config.import` はそれ以外のエンドポイントを削除し、警告を表示します。
- `Health.ProbeInterval` は 0 または 1 分以上に設定する必要があります。プローブがない場合、[異常な状態のモデル](/ja/guide/gateway/routing#health)は後続のリクエストによってのみ復旧します。
- `CIDRs` の[アクセスルール](/ja/guide/gateway/policies#access)は、クライアントの IP アドレスを照合します。
- 監視ルールに `Destination` は指定できません。[記録されたアラート](/ja/guide/gateway/monitoring#recorded-alerts)は `monitor.get` で、プロバイダーのヘルスは `status.get` で確認します。

リクエストの詳細は 30 日間保持されます。使用量の記録と監査エントリは 365 日間保持されます。

### プログラムに専用のアクセス権を付与する {#service-tokens}

`cloud login` のトークンの有効期間は短いため、AI エージェントなどのプログラムには、1 つのワークスペースを対象とするサービストークンを作成します。プログラムに必要な権限のみを選択してください。次の例では、有効期間を 30 日間に設定します。

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

macOS では、最初の行で `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` を使用します。

ファイル `service.json` にはトークンが含まれています。`Token` の値を `DELINO_GATEWAY_CLOUD_TOKEN` としてプログラムのシークレットマネージャーに移し、ファイルを削除してください。

- コンピューター上にプログラム専用のユーザーアカウントがある場合は、代わりに `delino-gateway cloud login --token --save` で[トークンを保存](/ja/guide/gateway/cli#saved-login)できます。
- `Scope` はチームまたはワークスペースの ID です。`ExpiresAt` は省略可能で、最長で 365 日先まで指定できます。
- `Permissions` には `view`、`use`、`manage`、`manage_keys` を指定できます。アカウントの接続やプールの変更を行うプログラムには `manage_keys` が必要です。新しいアカウントの確認とステータスの表示には `view` も必要です。仮想キーの発行には `manage` と `use` が必要です。
- トークンは `cloud rpc` のほか、`--cloud` オプションを指定した `account`、`setup`、`delino mcp` コマンドで使用できます。推論の実行、Hybridのインストール環境の変更、チーム、ワークスペース、その他のサービストークンの作成はできません。
- `identity.list` は有効なサービスアカウントを `Services` に表示します。アカウントを失効させるには、その `ID` を指定して `service.revoke` を使用します。そのアカウントが自身に発行した仮想キーも同時に無効になります。

## Hybridでインストール環境を管理する {#hybrid}

Hybridでは、引き続き自分のインストール環境がすべてのリクエストを処理し、プロバイダーキーを保持します。Gateway Cloud への接続はインストール環境から開始するため、外部からのアクセスを許可する必要はありません。

### インストール環境を接続する

1. インストール環境でプロバイダー、プロバイダーキー、ルートを設定します。[ローカル管理セッション](/ja/guide/gateway/cli#session)は `DELINO_GATEWAY_TOKEN` と `DELINO_GATEWAY_WORKSPACE` に、クラウドトークンは `DELINO_GATEWAY_CLOUD_TOKEN` に保持します。
2. インストール環境を登録します。名前は、人がインストール環境を識別するためのもので、最大 128 バイトです。各インストール環境には、取り消すまで固有の名前が必要です。また、Gateway Cloud は、取り消し済みのものを含め、アカウントごとのインストール環境の数を制限しています。

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. 現在の設定を最初のバージョンとして公開します。ドキュメントは、ワークスペースごとに 1 つのエントリを持つ JSON オブジェクトです。初回公開時に指定する期待バージョンは 0 です。

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   インストール環境に設定済みのワークスペースが複数ある場合は、すべてを同じオブジェクトに含めてください。公開前に、名前、URL、モックレスポンスにシークレットや顧客データが含まれていないことを確認してください。

4. `registration` から 2 つの値をインストール環境のシークレットマネージャーに移します。`.credentials.token` は `HYBRID_TOKEN` として、`.credentials.signingKey` は `HYBRID_SIGNING_KEY` として保存します。Gateway Cloud はこれらの値を再表示しません。その後、`unset registration` を実行します。
5. インストール環境のすべてのプロセスに `HYBRID` を設定し、再起動します。`Validity` の単位はナノ秒です。この例の値は 5 分です。

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. 接続を確認します。`Serving` が `true` になっている必要があります。

   ```bash
   delino-gateway rpc hybrid.status
   ```

   コンソールでは、**アクセス**の**Hybrid**タブに同じデータが表示されます。インストール環境のオーナーのみが閲覧できます。

### ポリシーを変更する

1. 現在のバージョンとポリシーを確認します。

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. ポリシー全体を編集し、現在のバージョン番号を指定して公開します。

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

インストール環境は数秒以内に新しいバージョンを確認し、適用します。その間に別のユーザーが公開した場合、コマンドは `failed_precondition` で失敗します。ポリシーを再度確認してください。

Hybridが有効な間、インストール環境はプロバイダー、エイリアス、ポリシー、設定のローカルでの変更と、復元を拒否します。プロバイダーキー、仮想キー、ロールは引き続きローカルで管理され、変更できます。

Gateway Cloud ではプロバイダーを追加、変更できません。公開するポリシーのプロバイダーは、インストール環境のプロバイダーと同じである必要があります。プロバイダーを変更するには、次の手順を実行します。

1. インストール環境から 3 つの `HYBRID` 関連の設定を削除し、再起動します。
2. ローカルでプロバイダーを変更します。
3. 新しい設定を公開します。
4. 設定を元に戻し、インストール環境をもう一度再起動します。

### 接続が切れた場合

同期が成功するたびに、ポリシーの有効期間が 5 分間、または `Validity` がそれより短い場合はその期間だけ延長されます。接続が切れると、インストール環境はこの期間が終了するまで最後のポリシーで稼働を続けます。その後はすべてのリクエストをステータス 403 で拒否し、`GET /readyz` は 503 を返します。同期が成功すると稼働を再開します。

### ステータスと使用量を確認する

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

結果には、最後に報告されたステータス、`reportedUnix` に記録された報告時刻、最大 168 時間分の 1 時間ごとの使用量が含まれます。ステータスが古い場合があるため、報告時刻を確認してください。さらに古い使用量を取得するには、返された最も古い時間帯の開始時刻を Unix 秒でインストール環境 ID の後に追加します。

レポートの配信が複数回失敗すると、インストール環境はそのレポートを保留します。問題を修正してから、**Hybrid**タブの **IDを指定して配信を再試行**を使用するか、`HeldIDs` にある `ID` を指定して `hybrid.replay` を使用してください。

### Gateway Cloud が受け取るデータ {#hybrid-data}

- 公開された設定。
- ステータス：ポリシーのバージョン、最終同期時刻、有効期限、リクエストの処理可否、同期の失敗、保留中のレポート数。
- インストール環境全体の 1 時間ごとの使用量：リクエスト数、入力トークン数、出力トークン数、コスト。0.7.4 より新しいバージョンでは、インストール環境は、その 1 時間が終わってから 5 分以上経過した後に使用量を送信します。

プロンプト、レスポンス、プロバイダーキー、仮想キー、個々のキーや顧客ごとの使用量は受け取りません。

### 接続の認証情報をローテーションする、または接続を失効させる

- `delino-gateway cloud rotate "$installation" --json` はトークンと署名キーを新しいものに置き換えます。古い値は直ちに使用できなくなるため、現在のポリシーの有効期限が切れる前に、すべてのプロセスに新しい値を設定してください。
- `delino-gateway cloud revoke "$installation"` は登録を完全に終了します。インストール環境は最後のポリシーで最長 5 分間稼働を続けることができます。Gateway Cloud を使用せずにインストール環境を利用するには、`HYBRID` 関連の設定を削除して再起動します。最後のポリシーがローカル設定として保持されます。

## 次のステップ

- [セキュリティとデータ](/ja/guide/gateway/security)では、モードごとに保存されるデータを比較しています。
- [コマンドリファレンス](/ja/guide/gateway/cli)には、クラウドコマンドの一覧があります。
