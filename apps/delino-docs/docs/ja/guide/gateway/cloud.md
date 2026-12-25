# Gateway Cloud

Gateway Cloud は、Delino Gateway のホスト型プレビュー版です。次の 2 つのモードがあります。

- **ホスト型推論：** Delino がゲートウェイを運用します。アプリケーションから `https://gateway.api.delino.io` にリクエストを送信し、プロバイダーキーはご自身で用意します。
- **Hybrid：** ご自身の環境にインストールしたゲートウェイがリクエストを処理します。ポリシーは Gateway Cloud で公開し、Gateway Cloud がゲートウェイのステータスと合計使用量を受信します。

料金はモデルプロバイダーに直接支払います。プレビュー期間中、Gateway Cloud の追加料金はなく、請求先アカウントも不要です。

## 始める前に

- バージョン 0.2.0 以降の `delino-gateway` を[アーカイブまたはイメージからインストール](/ja/guide/gateway/installation)します。Gateway Cloud には Web コンソールがありません。`delino-gateway cloud` コマンドを使用します。
- Delino アカウントが必要です。アカウントは [Delino Accounts](https://accounts.delino.io) で管理します。
- プレビューへのアクセス権を付与した管理者から、プレビュー用のサインインエンドポイントとアプリケーション ID を取得します。コマンドにはこれらの値のデフォルト設定がありません。
- `jq` をインストールします。以下の例は Bash 用です。

## サインイン {#sign-in}

1. 2 つの値を設定します。

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. サインインを開始します。コマンドが Web アドレスとコードを表示します。アドレスを開いてサインインし、コードを入力します。

   ```bash
   export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
   ```

コマンドはトークンを標準出力にのみ書き込むため、この例ではトークンは画面に表示されません。トークンの有効期間は短く設定されています。コマンドが `unauthenticated` を返した場合は、再度サインインしてください。作業が終わったら、`unset DELINO_GATEWAY_CLOUD_TOKEN` を実行してください。

## ホスト型推論を使用する {#hosted}

1. ワークスペースの ID を取得します。初回の呼び出し時に、アカウント専用の非公開の組織、チーム、ワークスペースが作成されます。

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

実際のプロバイダーを使用するには、`cloud rpc` と `--workspace` を使って[プロバイダーとキー](/ja/guide/gateway/providers)の手順に従ってください。キーを発行する前に[制限](/ja/guide/gateway/policies)を設定してください。アプリケーションでは、OpenAI SDK のベース URL に `https://gateway.api.delino.io/v1` を、Anthropic SDK と Google SDK のベース URL に `https://gateway.api.delino.io` を使用します。

CLI は `cloud` コマンドで `DELINO_GATEWAY_WORKSPACE`、`DELINO_GATEWAY_TOKEN`、`DELINO_GATEWAY_URL` を使用しません。必ず `--workspace` でワークスペースを指定してください。

### 自身の環境にインストールした場合との違い {#differences}

- 実際のプロバイダーはキーを必須とし、ベース URL は Delino が承認した HTTPS オリジンである必要があります。それ以外のオリジンを指定すると、`provider.set` は `permission_denied` で失敗します。デフォルトで承認されているオリジンは `https://api.openai.com` です。
- プロバイダーキーは `Secret` に指定してください。シークレットストアへの参照は使用できません。
- チーム、ワークスペース、[サービストークン](#service-tokens)を作成できますが、他のユーザーを招待したり、ロールを割り当てたりすることはできません。
- バックアップと復元、エージェントの実行、スケジュールに基づくキーローテーション、Webhook、ステータスの公開、プロバイダーの利用明細、OIDC サインインは利用できません。
- `config.preview`、`config.apply`、`config.history`、`config.rollback` を使って、[ワークスペース設定](/ja/guide/gateway/configuration)全体を変更できます。設定内の各プロバイダーは、モックプロバイダーであるか、承認済みのオリジンを使用し、かつキーを必須とする必要があります。`config.import` はそれ以外のエンドポイントを削除し、警告を表示します。
- `Health.ProbeInterval` は 0 または 1 分以上に設定する必要があります。プローブを実行しないと、[異常と判定されたモデル](/ja/guide/gateway/routing#health)は復旧しません。
- 監視ルールに `Destination` を設定することはできません。[記録されたアラート](/ja/guide/gateway/monitoring#recorded-alerts)は `monitor.get` で、プロバイダーの正常性は `status.get` で確認してください。

リクエストの詳細は 30 日間保存されます。使用量の記録と監査エントリは 365 日間保存されます。

### プログラムに専用のアクセス権を付与する {#service-tokens}

`cloud login` で取得したトークンの有効期間は短く設定されています。AI エージェントなどのプログラムには、1 つのワークスペースを対象とするサービストークンを作成してください。プログラムに必要な権限だけを選択します。次の例では、有効期間は 30 日間です。

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

macOS では、1 行目に `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` を使用してください。

`service.json` ファイルにはトークンが含まれています。`Token` の値を `DELINO_GATEWAY_CLOUD_TOKEN` としてプログラムのシークレットマネージャーに移し、ファイルを削除してください。

- `Scope` はチームまたはワークスペースの ID です。`ExpiresAt` は省略可能で、指定できるのは最長で 365 日後までです。
- `Permissions` には `view`、`use`、`manage`、`manage_keys` を指定できます。
- トークンは `cloud rpc` でのみ使用できます。推論の実行、Hybrid 環境の変更、チームやワークスペース、他のサービストークンの作成には使用できません。
- `identity.list` は、有効なサービスアカウントを `Services` に表示します。サービスアカウントを失効させるには、その `ID` を指定して `service.revoke` を使用します。そのアカウントが自身のために発行した仮想キーも同時に無効になります。

## Hybrid で自身の環境を管理する {#hybrid}

Hybrid では、引き続きご自身の環境にインストールしたゲートウェイがすべてのリクエストを処理し、プロバイダーキーを保持します。ゲートウェイ側から Gateway Cloud への接続を開始するため、外部からのアクセスを許可する必要はありません。

### ゲートウェイを接続する

1. ご自身の環境でプロバイダー、プロバイダーキー、ルートを設定します。[ローカル管理セッション](/ja/guide/gateway/cli#session)は `DELINO_GATEWAY_TOKEN` と `DELINO_GATEWAY_WORKSPACE` に、クラウドトークンは `DELINO_GATEWAY_CLOUD_TOKEN` に保持します。
2. ゲートウェイのインストール環境を登録します。名前は人が識別するためのものです。

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. 現在の設定を最初のバージョンとして公開します。ドキュメントは、ワークスペースごとに 1 つのエントリを含む JSON オブジェクトです。初回の公開時に指定する期待バージョンは 0 です。

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   インストール環境に複数のワークスペースを設定している場合は、すべて同じオブジェクトに含めてください。公開前に、名前、URL、モックレスポンスにシークレットや顧客データが含まれていないことを確認してください。

4. `registration` の 2 つの値をインストール環境のシークレットマネージャーに移します。`.credentials.token` は `HYBRID_TOKEN` として、`.credentials.signingKey` は `HYBRID_SIGNING_KEY` として保存します。Gateway Cloud ではこれらの値は再表示されません。その後、`unset registration` を実行してください。
5. インストール環境のすべてのプロセスに `HYBRID` を設定し、再起動します。`Validity` の単位はナノ秒で、次の値は 5 分を表します。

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

   コンソールの**アクセス**にある **Hybrid** タブにも同じデータが表示されます。確認できるのはインストール環境の所有者だけです。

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

ゲートウェイは数秒以内に新しいバージョンを確認し、適用します。その間に別のユーザーがポリシーを公開した場合、コマンドは `failed_precondition` で失敗します。ポリシーを再度確認してください。

Hybrid が有効な間、ゲートウェイはプロバイダー、エイリアス、ポリシー、設定のローカルでの変更と、復元を拒否します。プロバイダーキー、仮想キー、ロールは引き続きローカルで管理され、変更できます。

Gateway Cloud からプロバイダーを追加または変更することはできません。公開するポリシーのプロバイダーは、インストール環境のプロバイダーと同じである必要があります。プロバイダーを変更するには、次の手順に従います。

1. インストール環境から 3 つの `HYBRID` 設定を削除し、再起動します。
2. プロバイダーをローカルで変更します。
3. 新しい設定を公開します。
4. 設定を元に戻し、インストール環境を再度起動します。

### 接続が切れた場合

同期が成功するたびに、ポリシーの有効期限がその時点から 5 分後まで延長されます。`Validity` がそれより短い場合は、その期間が適用されます。接続が切れても、有効期限まではゲートウェイが最後のポリシーで動作を続けます。期限を過ぎると、すべてのリクエストをステータス 403 で拒否し、`GET /readyz` は 503 を返します。同期が成功すると動作を再開します。

### ステータスと使用量を確認する

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

結果には、最後に報告されたステータス、その報告時刻を示す `reportedUnix`、最大 168 時間分の 1 時間ごとの使用量が含まれます。ステータスが古い場合があるため、報告時刻を確認してください。さらに古い使用量を取得するには、インストール ID の後に、結果に含まれる最も古い時間帯の開始時刻を Unix 時間（秒）で追加します。

レポートの配信に数回失敗すると、ゲートウェイはそのレポートを保留します。問題を解決してから、**Hybrid** タブの **ID を指定して配信を再試行**を使用するか、`HeldIDs` にある `ID` を指定して `hybrid.replay` を使用してください。

### Gateway Cloud が受信するデータ {#hybrid-data}

- 公開された設定。
- ステータス：ポリシーのバージョン、最終同期、有効期限、リクエストの処理可否、同期の失敗、保留中のレポート数。
- インストール環境全体の 1 時間ごとの使用量：リクエスト数、入力トークン数、出力トークン数、コスト。

プロンプト、レスポンス、プロバイダーキー、仮想キー、個々のキーや顧客ごとの使用量は受信しません。

### 接続の認証情報をローテーションする、または接続を取り消す

- `delino-gateway cloud rotate "$installation" --json` はトークンと署名キーを置き換えます。古い値は直ちに無効になるため、現在のポリシーの有効期限が切れる前に、すべてのプロセスに新しい値を設定してください。
- `delino-gateway cloud revoke "$installation"` は登録を永久に取り消します。ゲートウェイは最後のポリシーで最長 5 分間動作を続けることができます。Gateway Cloud を使わずにゲートウェイを使用するには、`HYBRID` 設定を削除して再起動してください。最後のポリシーがローカル設定として保持されます。

## 次のステップ

- [セキュリティとデータ](/ja/guide/gateway/security)では、すべてのモードのデータ保存方法を比較しています。
- [コマンドリファレンス](/ja/guide/gateway/cli)にはクラウドコマンドの一覧があります。
