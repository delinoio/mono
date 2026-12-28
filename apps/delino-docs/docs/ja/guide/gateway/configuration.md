# ワークスペースの設定

ワークスペースのすべてのプロバイダー、エイリアス、ポリシーは、1 つの設定ドキュメントにまとめられています。YAML としてエクスポートしたり、変更を適用する前に内容を確認したり、以前のリビジョンに戻したりできます。このドキュメントでのみ指定できる設定もあります。

ドキュメントにシークレットは含まれません。プロバイダーキーと仮想キーも含まれません。

## コンソールで設定を変更する

1. **構成**を開きます。**宣言的ワークスペースYAML** カードに現在のドキュメントが表示されます。**YAMLをコピー**を選択し、エディターでテキストを編集します。
2. **YAMLをプレビュー**を選択し、テキストを貼り付けて、もう一度 **YAMLをプレビュー**を選択します。ゲートウェイがドキュメントを検証し、変更されたパスを一覧表示します。
3. すべてのパスを確認します。次に、**リビジョンを適用**を選択します。

適用とロールバックには、`manage` と `manage_keys` の権限が必要です。

**警告:** YAML は設定全体を置き換えます。テキストに含まれていないプロバイダーやエイリアスは削除されます。

## CLI で設定を変更する

`jq` が必要です。JSON は有効な YAML なので、`config.get` の出力を直接編集できます。

1. 現在の設定を保存し、ファイルを編集します。

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. 変更をプレビューします。

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. プレビューで取得した確認用の値を使って、同じファイルを適用します。

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

プレビュー後にファイルまたは稼働中の設定が変更された場合、ゲートウェイは確認用の値を拒否し、コード `failed_precondition` を返します。もう一度プレビューしてください。

## 例

このドキュメントには、モックプロバイダー 1 つ、エイリアス 1 つ、1 日あたり 10 米ドルの予算、キューが設定されています。

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

ドキュメントには次のルールが適用されます。

- サイズが 1 MiB 以下の単一の YAML マッピングとし、アンカー、エイリアス、カスタムタグ、重複する名前は使用できません。
- プロバイダーまたはエイリアスの `Name` は、ドキュメント内のキーと同じでなければなりません。
- 不明なフィールドや、`api_key` などシークレットを思わせる名前のフィールドは拒否されます。
- プロバイダーキーがあるプロバイダーを削除したり、その `BaseURL` を変更したりすることはできません。先にキーを失効させてください。

## ワークスペースの設定項目 {#settings}

| 設定項目                       | デフォルト | 意味                                                                                                                                                                       |
| ------------------------------ | ---------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | なし       | 名前別の[プロバイダー](/ja/guide/gateway/providers#fields)。                                                                                                               |
| `Aliases`                      | なし       | 名前別の[エイリアス](/ja/guide/gateway/routing#route-fields)。                                                                                                             |
| `Pools`                        | なし       | 名前別の[自分のアカウントのプール](/ja/guide/gateway/account-pools#pool)。ほかの人のプールは追加も変更もできません。                                                       |
| `DefaultAlias`                 | なし       | [モデルが指定されていない](/ja/guide/gateway/inference-api#model)リクエストに使用するエイリアス。                                                                          |
| `Policy`                       | なし       | ワークスペースの[ポリシー](/ja/guide/gateway/policies)。                                                                                                                   |
| `Keys`, `Customers`            | なし       | 仮想キー ID 別および顧客 ID 別のポリシー。                                                                                                                                 |
| `Queue`                        | オフ       | 同時実行数の上限を超えたリクエストの[キュー](/ja/guide/gateway/policies#queue)。                                                                                           |
| `Health.Failures`              | 3          | モデルを[異常](/ja/guide/gateway/routing#health)と判定するまでの連続失敗回数。                                                                                             |
| `Health.Recoveries`            | 1          | モデルを再び正常と判定するまでの連続成功回数。                                                                                                                             |
| `Health.ProbeInterval`         | 0（オフ）  | プローブの実行間隔（ナノ秒）。                                                                                                                                             |
| `Health.KeyCooldown`           | 1 分       | [ブロックされたプロバイダーキー](/ja/guide/gateway/routing#blocked-keys)と[異常状態のモデル](/ja/guide/gateway/routing#health)のクールダウンの基準時間。単位はナノ秒です。 |
| `TimeoutSeconds`               | 120        | すべての試行を含むリクエストの制限時間。各ルートにも[独自の制限時間](/ja/guide/gateway/inference-api#limits)があります。                                                   |
| `FirstSeconds`                 | 0（オフ）  | 各試行の最初の出力までの最大時間。                                                                                                                                         |
| `IdleSeconds`                  | 0（オフ）  | ストリームの出力と次の出力の間の最大時間。                                                                                                                                 |
| `StoreResults`, `CacheSeconds` | オフ       | [結果キャッシュ](#cache)。                                                                                                                                                 |
| `ResourceSeconds`              | 0（オフ）  | [ファイル、バッチ、動画、保存済みレスポンス](/ja/guide/gateway/inference-api#resources)にアクセスできる最大時間。                                                          |
| `ShadowAlias`, `ShadowPercent` | オフ       | [シャドウトラフィック](#shadow)。                                                                                                                                          |
| `AllowUnknownPrice`            | `false`    | 料金が設定されていないルートを許可します。これらのリクエストは[精算する](/ja/guide/gateway/usage#settle)まで予算に計上できません。                                         |

コンソールにも CLI にも、`DefaultAlias`、`Queue`、`Health`、制限時間、キャッシュ、シャドウトラフィックを設定するほかの方法はありません。このドキュメントで設定してください。

## 履歴とロールバック {#rollback}

`config.apply` とロールバックは、実行するたびにリビジョンを追加します。コンソールのフォームや `alias.set` などの操作による変更では、リビジョンは追加されません。完全な履歴が必要な場合は、すべての変更をドキュメントで行ってください。

コンソールで**リビジョンとロールバック**タブを開き、対象のリビジョンの行で**ロールバックをプレビュー**を選択し、変更内容を確認してから、**構成をロールバック**を選択します。CLI では次のように操作します。

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

ロールバックすると、以前の内容を持つ新しいリビジョンが追加されます。必要なプロバイダーキーが失効しているなど、以前の内容が現在の条件に合わなくなっている場合、ロールバックは失敗します。

## LiteLLM からのインポート {#litellm}

ゲートウェイは LiteLLM 設定のモデル一覧を読み取り、ルートを提案できます。設定は変更されません。

1. LiteLLM ファイルのコピーを作成し、シークレットを削除します。
2. **構成**で**インポートとバックアップ**タブを開き、**LiteLLMのインポート内容を確認**を選択します。CLI では次のように操作します。

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. `Routes` と `Warnings` を確認します。インポートでは `model_name`、`model`、`api_base`、`custom_llm_provider`、`fallbacks` を読み取ります。その他の設定は報告されますが、変換されません。
4. プロバイダー、プロバイダーキー、料金を追加します。次に、エイリアスをバインドします。

## 結果キャッシュ {#cache}

キャッシュを使うと、プロバイダーを呼び出さずに同一のリクエストに応答できます。レスポンスを保存するため、デフォルトではオフになっています。保存されたデータはインストールキーで暗号化されます。

1. ワークスペースの設定で `StoreResults: true` を指定し、`CacheSeconds` に正の値を設定します。
2. キャッシュを使用できる各ルートに `Version` を設定します。

レスポンスが保存されるのは、次の条件をすべて満たす場合のみです。

- 操作が `/v1/chat/completions` または `/v1/embeddings` で、ストリーミングを使用していない。
- リクエストが成功し、シャドウリクエストではない。

キャッシュがヒットするには、本文、仮想キー、顧客、実行、ラベル、ルートがすべて同じで、設定が変更されていない必要があります。ヒットしたレスポンスには `X-Delino-Gateway-Cache: hit` ヘッダーが付きます。料金はかかりませんが、制限には 1 件のリクエストとしてカウントされます。

設定を変更するたびにキャッシュはクリアされます。手動でクリアするには、**ポリシー**で**キャッシュを消去**を選択するか、`cache.invalidate` を使用します。

## シャドウトラフィック {#shadow}

シャドウトラフィックは、実際の入力でモデルを比較するために、一部のリクエストのコピーを 2 番目のエイリアスに送信します。アプリケーションが受け取るのは、最初のエイリアスのレスポンスのみです。

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**警告:** シャドウリクエストは実際のリクエストです。プロバイダーから料金が請求され、仮想キーとワークスペースの制限にもカウントされます。2 番目のプロバイダーにもユーザーの入力が渡ります。

ゲートウェイがコピーするのは、`/v1/chat/completions` へのテキストチャットのうち、ツール、画像、ウェブ検索、保存済みレスポンスを使用しないものだけです。両方のエイリアスが実際のプロバイダーを使用するか、両方ともモックを使用する必要があります。

結果を比較するには、**リクエスト**を開いてから**シャドー比較**を開くか、`shadow.compare` を使用します。必要に応じて `From` と `To` で時刻を指定できます。結果には、両グループのリクエスト数、成功率、平均所要時間、トークン数、コストが含まれます。回答の品質は評価されず、シャドウリクエストへの回答も保存されません。

## 次のステップ

- [バックアップとアップグレード](/ja/guide/gateway/backup-upgrade)では、設定を使用量とともに保存する方法を説明します。
