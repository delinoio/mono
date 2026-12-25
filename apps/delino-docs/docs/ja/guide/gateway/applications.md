# アプリケーションを接続する

アプリケーションには、ゲートウェイのアドレス、仮想キー、エイリアス名の 3 つの値が必要です。ほとんどの SDK では、これ以外の変更は不要です。

## SDK ごとの設定値 {#values}

| SDK                   | ベース URL                       | キー                         | モデル       |
| --------------------- | -------------------------------- | ---------------------------- | ------------ |
| OpenAI および互換 SDK | `https://gateway.example.org/v1` | API キーとして仮想キーを使用 | エイリアス名 |
| Anthropic             | `https://gateway.example.org`    | API キーとして仮想キーを使用 | エイリアス名 |
| Google Gen AI         | `https://gateway.example.org`    | API キーとして仮想キーを使用 | エイリアス名 |

リクエストの形式は、エイリアスの接続先プロバイダーのネイティブ形式である必要があります。ゲートウェイは形式を変換しません。Anthropic SDK では、`/v1/messages` を許可するプロバイダーへのルートを持つエイリアスを使用してください。Google SDK では、Gemini の操作を許可するプロバイダーへのルートを持つエイリアスを使用してください。

仮想キーはシークレットマネージャーに保管し、環境変数として渡してください。ブラウザーやモバイルアプリケーションのコードに含めないでください。

## OpenAI SDK

Python:

```python
import os

from openai import OpenAI

client = OpenAI(
    base_url="https://gateway.example.org/v1",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)
```

TypeScript:

```ts
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://gateway.example.org/v1",
  apiKey: process.env.GATEWAY_KEY,
  maxRetries: 0,
});
const response = await client.chat.completions.create({
  model: "coding",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(response.choices[0].message.content);
```

OpenAI SDK は、環境変数 `OPENAI_BASE_URL` と `OPENAI_API_KEY` も読み取ります。これらの値は、コンソールの**概要**ページに表示されます。

## Anthropic SDK

```python
import os

import anthropic

client = anthropic.Anthropic(
    base_url="https://gateway.example.org",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
message = client.messages.create(
    model="writer",
    max_tokens=256,
    messages=[{"role": "user", "content": "Hello"}],
)
print(message.content[0].text)
```

`client.beta` 配下のメソッドは使用できません。これらのメソッドはクエリパラメーター `beta=true` を追加するため、ゲートウェイはステータス 400 でリクエストを拒否します。ゲートウェイは `Anthropic-Version` ヘッダーと `Anthropic-Beta` ヘッダーを転送します。

## Google Gen AI SDK

```python
import os

from google import genai

client = genai.Client(
    api_key=os.environ["GATEWAY_KEY"],
    http_options={"base_url": "https://gateway.example.org"},
)
response = client.models.generate_content(model="gemini", contents="Hello")
print(response.text)
```

## ストリーミング

SDK のストリーミング機能を使用してください。次の 2 つの条件を満たす必要があります。

- プロバイダーがその操作を許可していること。
- ルートで `streaming` [機能](/ja/guide/gateway/routing#route-fields)が有効になっていること。有効になっていない場合、リクエストに対してステータス 422 とコード `no_eligible_route` が返されます。

`tools`、`structured_outputs`、`images`、`reasoning` にも同じルールが適用されます。

ストリーミング中に接続が切断された場合、ゲートウェイはストリーミングを再開せず、別のプロバイダーにリクエストを送信することもありません。

## 再試行 {#retries}

多くの SDK は、失敗したリクエストを再送信します。ゲートウェイ自体がほかのルートを試すため、さらに再試行すると、負荷とコストが何倍にも増える可能性があります。例に示すように SDK の自動再試行を無効にし、レスポンスに基づいて再試行するかどうかを判断してください。

- `X-Delino-Gateway-Retryable` を確認してください。値が `true` の場合は、リクエストを再送信できます。レスポンスに `Retry-After` ヘッダーがある場合は、指定された時間だけ待ってください。
- 値が `false` の場合は、リクエストを再送信しないでください。コードが `uncertain` の場合、プロバイダーがすでに処理を実行した可能性があります。

リクエストが 1 回だけ実行されることを保証する必要がある場合は、[`Idempotency-Key`](/ja/guide/gateway/inference-api#idempotency) を送信してください。

## リクエスト ID を記録する

各レスポンスには `X-Request-ID` ヘッダーが含まれます。アプリケーションのログに記録してください。この ID を使って、コンソールの**リクエスト**と `request.get` でリクエストを特定できます。

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## コストラベルを追加する {#labels}

`X-Delino-Gateway-Tags` に、各値が文字列の JSON オブジェクトを指定して送信してください。これにより、ラベルごとに[コストをグループ化](/ja/guide/gateway/usage#group)できます。

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

ゲートウェイは使用量とともにラベルを保存します。ラベルに個人情報やシークレットを含めないでください。

## プレイグラウンドでモデルを比較する {#playground}

プレイグラウンドは、1 つの入力を最大 16 個のエイリアスに送信し、回答、レイテンシ、トークン数、コストを表示します。

1. **リクエスト**を開き、**プレイグラウンド**タブを開きます。
2. 仮想キーのトークンを貼り付けます。エイリアスと入力内容を指定します。
3. **これらの呼び出しと課金を承認します**を選択し、**モデルを比較**を選択します。

**警告:** プレイグラウンドは実際のリクエストを送信します。これらのリクエストにはプロバイダーの料金が発生します。

## 次のステップ

- [推論 API](/ja/guide/gateway/inference-api) では、操作、ヘッダー、エラーコードの一覧を確認できます。
- [トラブルシューティング](/ja/guide/gateway/troubleshooting) では、リクエストが拒否された場合の対処方法を確認できます。
