# 推論 API

ゲートウェイは、各プロバイダーのネイティブ HTTP API へのリクエストを自身のアドレスで受け付けます。このページでは、操作、ヘッダー、ステータスコード、制限について説明します。

## 認証

次のいずれかの場所に、仮想キーを 1 つだけ指定して送信します。

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`（Anthropic クライアント用）
- `X-Goog-Api-Key: <virtual-key>`（Gemini クライアント用）

異なる認証情報を 2 つ含むリクエストは、ステータス 401 になります。0.3.0 より新しいバージョンでは、同じキーを 2 つのヘッダーに指定できます。ゲートウェイは Gemini クライアントの `key` クエリパラメーターも受け付けますが、プロキシが URL をログに記録する可能性があるため、使用しないでください。このパラメーターは、リクエストがプロバイダーに送信される前に削除されます。

## 操作 {#operations}

操作は、プロバイダーの `Operations` で許可されている必要があります。次の表のパスを使用してください。デフォルトでは、実際のプロバイダーで許可されるのは `/v1/chat/completions` のみです。

| グループ           | メソッドとパス                                                                                                                |
| ------------------ | ----------------------------------------------------------------------------------------------------------------------------- |
| OpenAI テキスト    | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| 保存済みレスポンス | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| モデル             | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic          | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini             | `POST /v1/models/{model}:<method>` および `POST /v1beta/models/{model}:<method>`                                              |
| 画像               | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| 音声               | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime           | `GET /v1/realtime?model=<alias>` での WebSocket 接続                                                                          |
| ファイル           | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| バッチ             | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| OpenRouter 動画    | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| その他             | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

Gemini のメソッドは `generateContent`、`streamGenerateContent`、`countTokens`、`embedContent`、`batchEmbedContents`、`predict` です。

ゲートウェイはリクエストをネイティブ形式のまま転送します。プロバイダーがその操作をサポートしているかどうかは、プロバイダーのドキュメントで確認してください。ゲートウェイは各形式のトップレベルフィールドを認識します。未知のフィールド、未知のクエリパラメーター、重複するフィールドがある場合はステータス 400 で拒否するため、プロバイダーの新しい機能は動作しない可能性があります。Anthropic の操作では、クエリパラメーター `beta=true` を受け付けます。Gemini の操作では、クエリパラメーター `alt` と `$alt` に `json`、`json;enum-encoding=int`、`sse` のみを受け付け、`proto`、`media`、その他の値は HTTP 400 `invalid_request` で拒否します。

## サービスレベル {#service-tiers}

`service_tier` は、`null` に設定するか、省略できます。対象は `/v1/chat/completions`、`/v1/responses`、`/v1/messages` です。Chat Completions と Responses では、`auto`、`default`、`flex`、`on_demand` も指定できます。Messages では、`auto` と `standard_only` も指定できます。ゲートウェイは受け付けた値を変更せずに転送します。

ゲートウェイはサービスレベルごとに異なる料金を適用できません。`fast` や `priority` など、ほかの値を指定すると、リクエストがプロバイダーに届く前に HTTP 400 `invalid_request` が返ります。クライアントがこれらの値を送信する場合は、高速モードをオフにしてください。サービスレベルの選択をプロバイダーに任せる場合は、プロバイダーアカウントの既定のサービスレベルがルートの料金と一致することを確認してください。

## モデルの選択 {#model}

- `model` フィールドにエイリアスを指定して送信します。Gemini の場合、エイリアスは URL に含めます：`/v1beta/models/<alias>:generateContent`。
- ワークスペースに `DefaultAlias` が設定されている場合、`/v1/chat/completions`、`/v1/responses`、`/v1/embeddings`、`/v1/messages`、`/v1/audio/speech` ではモデルを省略できます。デフォルトのエイリアスがない場合、リクエストはステータス 400 になります。
- モデルを指定しない操作では、デフォルトのエイリアスのルートが使用されます。`GET /v1/models`、ファイル、バッチの操作がこれに当たります。これらを使用する前に、[ワークスペース設定](/ja/guide/gateway/configuration#settings)で `DefaultAlias` を設定してください。
- `GET /v1/models` は、デフォルトのエイリアスに対応するプロバイダーのモデル一覧を返します。エイリアスの一覧は返しません。

Gemini のリクエストボディにもモデルを指定する場合は、`models/<alias>` の形式にする必要があります。ゲートウェイがこのフィールドを許可するのは、`embedContent`、`batchEmbedContents` の各項目、`countTokens` の `generateContentRequest` 内のみです。

## リクエストヘッダー {#request-headers}

| ヘッダー                    | 意味                                                                                                                            |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | 論理的に同一のリクエストを 1 回だけ実行します。[冪等性](#idempotency)を参照してください。                                       |
| `X-Delino-Gateway-Session`  | セッション ID。ゲートウェイは、前回その[セッション](/ja/guide/gateway/routing#sessions)を処理したプロバイダーキーを優先します。 |
| `X-Delino-Gateway-Task`     | [ルーティングルール](/ja/guide/gateway/routing#rules)で使用するタスク名。                                                       |
| `X-Delino-Gateway-Tags`     | 使用量に付けるテキストラベルの JSON オブジェクト。最大 4096 バイト。                                                            |
| `X-Delino-Gateway-Customer` | 顧客 ID。キーポリシーに [`TrustedCustomer`](/ja/guide/gateway/policies#customers) が設定されている必要があります。              |
| `X-Delino-Gateway-Priority` | [キュー](/ja/guide/gateway/policies#queue)の優先度クラス。                                                                      |
| `X-Delino-Gateway-Run`      | [実行 ID](/ja/guide/gateway/agent-runs)。                                                                                       |

ゲートウェイがプロバイダーに送信するのは、`Accept`、`Range`、`Content-Type`、`Anthropic-Version`、`Anthropic-Beta`、`OpenAI-Beta` と、ゲートウェイ自身の認証情報のみです。Cookie とその他すべてのヘッダーは削除されます。2 つの[プロバイダーのフィールド](/ja/guide/gateway/providers#fields)は例外です。`SessionHeader` はセッションを仮名化した識別子を、`ForwardUserAgent` はクライアントの `User-Agent` を送信します。

## レスポンスヘッダー

| ヘッダー                     | 意味                                                                               |
| ---------------------------- | ---------------------------------------------------------------------------------- |
| `X-Request-ID`               | ゲートウェイでのリクエスト ID。                                                    |
| `X-Delino-Gateway-Code`      | エラーコード。ゲートウェイからのエラーの場合のみ返されます。                       |
| `X-Delino-Gateway-Retryable` | 重複処理のリスクなく、同じリクエストが後で成功する可能性がある場合は `true`。      |
| `X-Delino-Gateway-Cache`     | 結果キャッシュからレスポンスを返した場合は `hit`。                                 |
| `Retry-After`                | 最初のルートが再び使用可能になるまでの秒数、またはプロバイダーが送信した待機時間。 |

プロバイダーのその他のヘッダーは転送されません。

## エラー {#errors}

エラーのレスポンスボディは、呼び出した API の形式に従います。OpenAI のパスでは、`error.code` がゲートウェイのエラーコードです。その他の形式では、`X-Delino-Gateway-Code` を確認してください。プロバイダーのエラーメッセージにはリクエストの一部が含まれる可能性があるため、ゲートウェイは転送しません。

```json
{
  "error": {
    "code": "no_eligible_route",
    "message": "Unprocessable Entity",
    "param": null,
    "type": "no_eligible_route"
  }
}
```

| ステータス               | コード                        | 再試行可否 | 原因                                                                                                                                                                                                                                                     |
| ------------------------ | ----------------------------- | ---------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400                      | `invalid_request`             | 不可       | 未知のパス、フィールド、クエリパラメーターがあるか、JSON が不正か、モデルもデフォルトのエイリアスもありません。                                                                                                                                          |
| 401                      | `authentication`              | 不可       | 仮想キーが未指定、不明、期限切れ、失効済みのいずれか、または指定した実行が正しくないか停止済みです。Gateway Cloud では、キーの認証に失敗すると 401 `invalid_api_key` を返し、ディレクトリまたは請求情報の参照に失敗すると 503 `unavailable` を返します。 |
| 402                      | `budget_exhausted`            | 不可       | 予算を使い切ったか、リクエスト数またはトークン数の上限に達しました。                                                                                                                                                                                     |
| 403                      | `permission_denied`           | 不可       | コンテンツまたはツールのルールがリクエストをブロックした、キーのオーナーがアクセス権を失った、またはヘッダーが許可されていません。                                                                                                                       |
| 403                      | `policy_denied`               | 不可       | コンテンツまたはツールのルールがレスポンスをブロックしました。                                                                                                                                                                                           |
| 404                      | `resource_unavailable`        | 不可       | ファイル、バッチ、動画、レスポンスが不明、期限切れ、または別のキーに属しています。                                                                                                                                                                       |
| 409                      | `idempotency_conflict`        | 不可       | `Idempotency-Key` が別のリクエストに使用されています。                                                                                                                                                                                                   |
| 409                      | `unavailable`, `uncertain`    | 不可       | この `Idempotency-Key` を使用したリクエストは終了していますが、結果を取得できません。                                                                                                                                                                    |
| 413                      | `payload_too_large`           | 不可       | リクエストボディが 64 MiB を超えています。                                                                                                                                                                                                               |
| 422                      | `no_eligible_route`           | 不可       | リクエストを処理できるルートがありません。[シミュレーション](/ja/guide/gateway/routing#simulate)で原因を確認してください。                                                                                                                               |
| 429                      | `rate_limit`                  | 可         | ゲートウェイまたはプロバイダーの 1 分あたりのリクエスト数またはトークン数の上限に達したか、すべてのルートが制限や[異常状態のモデル](/ja/guide/gateway/routing#health)のために待機しています。                                                            |
| 429                      | `capacity`                    | 可         | すべての同時実行スロットが使用中です。                                                                                                                                                                                                                   |
| 429                      | `queue_full`, `queue_expired` | 可         | キューが満杯か、リクエストの待機時間が長すぎます。                                                                                                                                                                                                       |
| 499                      | `cancelled`                   | 不可       | 誰かが実行を停止したか、クライアントが接続を切断しました。                                                                                                                                                                                               |
| 502                      | `uncertain`                   | 不可       | プロバイダーへの接続が切断されました。プロバイダーが処理を実行した可能性があります。                                                                                                                                                                     |
| 503                      | `price_unknown`               | 不可       | ルートに料金が設定されていません。                                                                                                                                                                                                                       |
| 503                      | `dispatch_unavailable`        | 場合による | リクエスト中に設定が変更されたか、プロバイダーキーを読み取れませんでした。                                                                                                                                                                               |
| 503                      | `settlement_pending`          | 不可       | プロバイダーは応答しましたが、ゲートウェイがコストを記録できませんでした。                                                                                                                                                                               |
| 503                      | `verification_failed`         | 可         | ゲートウェイがデータベースを使用できないか、シャットダウン中です。                                                                                                                                                                                       |
| 504                      | `timeout`                     | 場合による | 制限時間に達しました。リクエストがプロバイダーに届いていない場合のみ再試行できます。                                                                                                                                                                     |
| プロバイダーのステータス | `credential_exhausted`        | 場合による | プロバイダーのアカウントに残高、利用枠、またはサブスクリプションがありません。                                                                                                                                                                           |
| プロバイダーのステータス | `upstream_failure`            | 場合による | プロバイダーがリクエストを拒否したか、ゲートウェイがプロバイダーに接続できませんでした。ステータスが 500～599 の場合は再試行できます。                                                                                                                   |

ストリームの開始後、ゲートウェイはステータスを変更できません。その時点でプロバイダーに障害が発生すると、通常の最終イベントがないままストリームが終了します。

## 冪等性 {#idempotency}

論理リクエストごとに一意の `Idempotency-Key` を送信します。これにより、ゲートウェイはリクエストをプロバイダーに 1 回だけ送信します。

| 同じキーを使用した 2 回目のリクエスト        | レスポンス                                                                                                             |
| -------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| 最初のリクエストが処理中                     | 202 と `{"status":"pending","request_id":"<id>"}`                                                                      |
| 最初のリクエストが終了済み                   | 409 `unavailable`。[結果キャッシュ](/ja/guide/gateway/configuration#cache)を使用している場合は、保存済みのレスポンス。 |
| 最初のリクエストでバッチまたは動画を作成済み | バッチまたは動画の ID。                                                                                                |
| 最初のリクエストの結果が不確か               | 409 `uncertain`                                                                                                        |
| リクエストの内容が異なる                     | 409 `idempotency_conflict`                                                                                             |

競合の場合を除き、2 回目のレスポンスの `X-Request-ID` は最初のリクエストの ID です。ゲートウェイはリクエストの終了後 24 時間、キーを保持します。結果が不確かなリクエストの場合は、[リクエストを精算](/ja/guide/gateway/usage#settle)するまでキーが保持されます。プロバイダーに拒否された呼び出しにもキーが適用されるため、新たに試行する場合は新しいキーを使用してください。

## ファイル、バッチ、動画、保存済みレスポンス {#resources}

これらのオブジェクトはプロバイダーが保存します。ゲートウェイはプロバイダーの ID を独自の ID に置き換え、同じ仮想キーからのみその ID を受け付けます。

- `previous_response_id` や `input_file_id` などのフィールドでも、ゲートウェイが返した ID を使用してください。
- 以降のリクエストはすべて同じプロバイダーアカウントに送信されます。このプロバイダーキーとルートを引き続き使用できる状態にしてください。
- プロバイダーが削除したオブジェクトをゲートウェイが復元することはできません。ワークスペース設定の `ResourceSeconds` でアクセスできる期間を短縮できます。
- 一覧には、その仮想キーに属するオブジェクトのみが表示されます。ページが空でも `"has_more": true` となる場合があります。その場合は、そのページの `last_id` を使用して次のページに進んでください。
- プロバイダーのベクトルストアまたはコンテナを指定するリクエストは、ステータス 404 で拒否されます。コンテナが `{"type": "auto"}` の `code_interpreter` ツールは使用できます。`conversation` フィールドはサポートされておらず、このフィールドを含むリクエストはステータス 400 になります。
- 0.6.4 より新しいバージョンでは、バッチ入力ファイルの用途は `batch` で、すべての行の `body.model` に同じプロバイダーのモデル ID を指定する必要があります。それ以外のファイルはステータス 400 で拒否されます。仮想キーにこのモデルを使用する権限があり、モデルにトークン料金が設定されている必要があります。以前のバージョンでアップロードしたファイルは、もう一度アップロードしてください。
- 0.6.4 より新しいバージョンでは、バッチの終了後にゲートウェイ経由で初めて取得または一覧表示したときに、ゲートウェイが使用量を記録します。バックグラウンドでの確認は行いません。それまでリクエストは[未精算](/ja/guide/gateway/usage#settle)で、ファイル全体の予約額が維持されます。
- 0.7.4 より新しいバージョンでは、リクエスト本文がファイルや以前のレスポンスなど、プロバイダーに保存されたオブジェクトを参照している場合も、バッチ入力のアップロードを拒否します。エラーには該当する入力行が示されます。
- 0.7.4 より新しいバージョンでは、無料でないルートのバックグラウンドレスポンス（`"background": true`）は、ゲートウェイ経由で取得またはキャンセルし、プロバイダーが使用量を報告するまで予約額が維持されます。ゲートウェイが自動で確認することはありません。
- ゲートウェイは OpenRouter で動画をキャンセルできません。`video.cancel` はキャンセルリクエストを記録するだけで、プロバイダーから料金が請求される可能性があります。

## 制限 {#limits}

| 項目                                             | 制限                                                                                  |
| ------------------------------------------------ | ------------------------------------------------------------------------------------- |
| リクエストボディ                                 | 64 MiB                                                                                |
| ストリーミングなしのレスポンスボディ             | 64 MiB                                                                                |
| サーバー送信イベント 1 件                        | 8 MiB                                                                                 |
| Realtime メッセージ 1 件                         | 16 MiB                                                                                |
| リクエストの受信時間                             | 2 分                                                                                  |
| すべての試行を含む 1 リクエストの処理時間        | 120 秒。[`TimeoutSeconds`](/ja/guide/gateway/configuration#settings) で変更できます。 |
| 圧縮されたリクエストボディ（`Content-Encoding`） | 非対応                                                                                |

ストリームと Realtime セッションも制限時間に達すると終了します。エージェントの応答に時間がかかる場合は、ワークスペース**と**エイリアスの各ルートの両方で `TimeoutSeconds` の値を増やしてください。ルートに個別の値が設定されていない場合、ワークスペースでより長い時間が許可されていても、そのルートでの各試行は 120 秒で終了します。

## Realtime

`/v1/realtime?model=<alias>` への WebSocket 接続を開きます。サブプロトコル `openai-insecure-api-key.<virtual-key>` を使用するブラウザクライアントにも対応しています。ルートには `streaming` 機能と実際のプロバイダーが必要です。ゲートウェイがセッションを別のプロバイダーに移すことはありません。

## 次のステップ

- [アプリケーションを接続する](/ja/guide/gateway/applications)では、SDK の使用例を紹介しています。
- [トラブルシューティング](/ja/guide/gateway/troubleshooting)では、問題の原因と解決方法を紹介しています。
