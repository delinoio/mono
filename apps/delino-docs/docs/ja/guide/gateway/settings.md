# 設定リファレンス

サーバーは起動時に環境変数から設定を読み取ります。同じインストール環境のすべてのプロセスで同じ値を使用し、変更後はプロセスを再起動してください。コマンドラインツールの環境変数については、[コマンドリファレンス](/ja/guide/gateway/cli)を参照してください。

エイリアスや予算などのワークスペースの設定は、環境変数ではありません。[ワークスペースの設定](/ja/guide/gateway/configuration)を参照してください。

## サーバー

| 変数                                           | デフォルト                    | 説明                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| ---------------------------------------------- | ----------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | 必須                          | PostgreSQL の接続 URL。リモートサーバーの場合は `sslmode=verify-full` を追加します。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `MASTER_KEY`                                   | 必須                          | [インストールキー](/ja/guide/gateway/installation#master-key)。32 バイトのランダムな値を Base64 でエンコードしたものです。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `ADDR`                                         | `127.0.0.1:8080`              | 待ち受けアドレス。コンテナイメージでは `:8080` に設定されています。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `TRUSTED_PROXY`                                | `false`                       | パスワード関連の試行回数の制限に、最後の `X-Forwarded-For` ヘッダーの最後の IP アドレスを使用します。[信頼できるプロキシ](/ja/guide/gateway/deployment#tls)の背後でのみ `true` に設定してください。                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `PUBLIC_ORIGIN`                                | なし                          | クライアントがゲートウェイに接続するときに使うオプションのオリジンです。たとえば `https://gateway.example.org` を指定できます。管理対象の[動画](/ja/guide/gateway/inference-api#operations)のレスポンスに含まれる `polling_url`、`urls`、`unsigned_urls` のリンクはこのオリジンで始まります。既定では未設定で、リンクは `/api/v1/videos/<id>` のようなルート相対パスになります。HTTPS を使用してください。HTTP は `localhost` またはループバックアドレスに限り使用できます。オリジンにユーザー情報、パス、クエリ、フラグメントを含めることはできません。値が無効な場合、サーバーは起動しません。0.7.2 より新しいバージョンが必要です。 |
| `REQUEST_TTL`                                  | `720h`                        | リクエストの詳細と実行トレースの保持期間。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `USAGE_TTL`                                    | `8760h`                       | 使用量レコード、明細書、予算アラートの保持期間。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `AUDIT_TTL`                                    | `8760h`                       | 監査ログの保持期間。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `IDEMPOTENCY_TTL`                              | `24h`                         | リクエスト終了後の [`Idempotency-Key`](/ja/guide/gateway/inference-api#idempotency) の保持期間。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | 無効                          | [OpenID Connect によるログイン](/ja/guide/gateway/access#oidc)。両方を設定します。発行者は HTTPS を使用し、起動時にアクセス可能である必要があります。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `SECRET_STORES`                                | なし                          | [シークレットストア](#secret-stores)の JSON 配列。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `WEBHOOKS`                                     | なし                          | [Webhook の送信先](#webhooks)の JSON 配列。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `STOP_ATTEMPTS`                                | `1`                           | [エージェント実行](/ja/guide/gateway/agent-runs#stop)の停止通知の配信試行回数。1～20 の範囲で指定します。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `OPENAI_BILLING`                               | なし                          | [OpenAI のコストのインポート](/ja/guide/gateway/usage#openai-billing)に使用する JSON 配列。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | 毎日更新される[モデルカタログ](/ja/guide/gateway/providers#models)の取得元。ミラーの HTTPS URL、またはダウンロードを停止する場合は `off` を設定します。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | 無効                          | [Gateway Cloud](/ja/guide/gateway/cloud#hybrid) への接続。3 つすべてを設定します。                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |

保持期間の値は、`720h` のように `h`、`m`、`s` を単位とする Go の期間形式で指定します。日を単位として指定することはできません。ゲートウェイは、処理中のリクエストと未精算のリクエストをこれらの期間より長く保持します。

`bootstrap` が使用するのは `DATABASE_URL` と `MASTER_KEY` のみです。

## テレメトリ {#telemetry}

| 変数                                 | 説明                                                    |
| ------------------------------------ | ------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | OTLP/HTTP コレクターのベース URL。                      |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | トレース用の完全な URL。ベース URL よりも優先されます。 |

ゲートウェイがエクスポートするのはトレースのみで、いずれかの変数が設定されている場合に限ります。URL にユーザー名、クエリ、フラグメントを含めることはできません。メトリクスを取得するには、[`/metrics`](/ja/guide/gateway/monitoring#metrics) をスクレイプしてください。

## シークレットストア {#secret-stores}

`SECRET_STORES` には、ゲートウェイが読み取りまたは書き込みできるシークレットを登録します。管理 API が受け付けるのはエントリ名のみで、アドレスやパスは受け付けません。

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| フィールド  | 説明                                                                                                                                                                                                                      |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Workspace` | エントリを使用できるワークスペースの ID。                                                                                                                                                                                 |
| `Ref`       | エントリ名。ワークスペース内で一意である必要があります。                                                                                                                                                                  |
| `Purpose`   | `provider`：ゲートウェイが[プロバイダーキー](/ja/guide/gateway/providers#secret-reference)を読み取ります。`delivery`：ゲートウェイが[ローテーション後の仮想キー](/ja/guide/gateway/virtual-keys#schedule)を書き込みます。 |
| `Origin`    | `provider` では必須です。キーを受け取れるプロバイダーのオリジンで、例は `https://api.openai.com` です。[承認済みオリジン](#secret-origin)を参照してください。                                                             |
| `Backend`   | `vault`、`infisical`、`aws`、`google`、`azure` のいずれか。                                                                                                                                                               |
| `Secret`    | ストア内のシークレットの名前またはパス。                                                                                                                                                                                  |
| `TokenEnv`  | ストアのトークンを格納する環境変数の名前。`aws` の場合のみ省略可能で、その場合のトークンはセッショントークンです。                                                                                                        |

| バックエンド | 追加フィールド                                                                                                              |
| ------------ | --------------------------------------------------------------------------------------------------------------------------- |
| `vault`      | `Endpoint`（HTTPS オリジン）、KV バージョン 2 エンジンの `Mount`、`Field`。書き込み時にはパスの内容全体が置き換えられます。 |
| `infisical`  | `Endpoint`（HTTPS オリジン）、`Project`、`Environment`、および任意の `Path`。パスは `/` で始まります。                      |
| `aws`        | `Region`、および変数名を指定する `AccessKeyEnv` と `SecretKeyEnv`。                                                         |
| `google`     | `Project`。                                                                                                                 |
| `azure`      | `Vault`（Key Vault の名前）。                                                                                               |

- ゲートウェイはトークンをそのまま使用し、更新しません。トークンの有効期間が短い場合は、別のプロセスで新しいトークンを提供し、ゲートウェイを再起動する必要があります。
- `provider` には読み取りのみが可能な ID を使用し、`delivery` には書き込みのみが可能な別の ID を使用してください。
- 1 つでも不正なエントリがあると、すべてのエントリが使用できなくなります。サーバーは起動しますが、参照を使用するたびに処理が失敗します。

### 承認済みオリジン {#secret-origin}

`provider` エントリには、そのキーを受け取れるプロバイダーのオリジンを 1 つ指定します。`Origin` には、プロバイダーのベース URL のスキーム、ホスト、ポート（指定がある場合）を、パスを付けずに設定します。ベース URL が `https://api.openai.com/v1` の場合、オリジンは `https://api.openai.com` です。ポートは、ベース URL に記述されている場合にのみ記述します。プレーン HTTP は `localhost` またはループバックアドレスでのみ使用できます。

参照は、そのオリジンのプロバイダーでのみ使用できます。ゲートウェイは、キーの保存時にオリジンを確認し、ストアを読み取る前にも再度確認します。`delivery` エントリは `Origin` を使用しません。

`Origin` がないリリースからアップグレードする場合は、すべての `provider` エントリにこのフィールドを追加して、ゲートウェイを再起動してください。それまで、ゲートウェイはシークレットを読み取りません。キーを保存し直す必要はありません。

## Webhook の送信先 {#webhooks}

`WEBHOOKS` には、[アラート](/ja/guide/gateway/monitoring#alerts)と[エージェント実行](/ja/guide/gateway/agent-runs)の停止通知の送信先を登録します。

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL` には HTTPS を使用する必要があります。`Name` はワークスペース内で一意である必要があります。
- `Secret` はイベントの署名に使用します。32 バイト以上である必要があります。`openssl rand -hex 32` で作成してください。
- この変数にはシークレットが含まれるため、シークレットマネージャーから値を渡してください。

値が不正でもサーバーは停止しません。エラーは、その送信先を使用するアラートルールを保存するときに表示されます。

## 設定が正しくない場合

設定が正しくない場合、`serve` は `gateway failed. Check the installation settings, database and listener` というメッセージを表示して終了します。メッセージには該当する設定の名前は表示されません。特定する方法については、[トラブルシューティング](/ja/guide/gateway/troubleshooting#start)を参照してください。
