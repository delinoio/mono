# アプリケーションを接続する

アプリケーションには、ゲートウェイのアドレス、仮想キー、エイリアス名の 3 つの値が必要です。ほとんどの SDK では、これ以外の変更は不要です。

## SDK ごとの設定値 {#values}

| SDK                   | ベース URL                       | キー                         | モデル       |
| --------------------- | -------------------------------- | ---------------------------- | ------------ |
| OpenAI および互換 SDK | `https://gateway.example.org/v1` | API キーとして仮想キーを使用 | エイリアス名 |
| Anthropic             | `https://gateway.example.org`    | API キーとして仮想キーを使用 | エイリアス名 |
| Google Gen AI         | `https://gateway.example.org`    | API キーとして仮想キーを使用 | エイリアス名 |

リクエストの形式は、エイリアスの接続先プロバイダーのネイティブ形式である必要があります。ゲートウェイは形式を変換しません。Anthropic SDK では、`/v1/messages` を許可するプロバイダーへのルートを持つエイリアスを使用してください。Google SDK では、Gemini のオペレーションを許可するプロバイダーへのルートを持つエイリアスを使用してください。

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

`client.beta` 配下のメソッドは、メッセージとトークン数の計算で使用できます。ゲートウェイは、これらのメソッドが追加するクエリパラメーター `beta=true` と、`Anthropic-Version` ヘッダーおよび `Anthropic-Beta` ヘッダーを転送します。バージョン 0.3.0 以前は、`beta=true` をステータス 400 で拒否します。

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

## コーディングエージェントを接続する {#coding-agents}

`delino-gateway setup` は、Claude Code、Codex、OpenCode 2 が 1 つのエイリアスを使用するように設定します。Linux と macOS で動作し、0.3.0 より新しいバージョンが必要です。リリースに含まれるのは Linux 用の実行ファイルだけです。macOS では[ソースからコマンドをビルド](/ja/guide/gateway/installation#build)してください。

1. エイリアスを準備します。プロバイダーがクライアントのオペレーションを許可し、ルートに `streaming`、`tools`、`reasoning` の機能がある必要があります。

   | クライアント | 引数          | オペレーション         | 変更されるファイル                  |
   | ------------ | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code  | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex        | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2   | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [ログイン情報を保存](/ja/guide/gateway/cli#saved-login)します。次に、変更内容を確認して適用します。

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. 実行中のクライアントのセッションを再起動します。

コマンドが変更するのは自分のユーザーの設定だけで、その他の設定とバックアップは保持されます。`--issue-key` は、クライアントとコンピューターの名前を付けた仮想キーを発行し、自分だけが読み取れる非公開のファイルに書き込みます。既存のキーを使用するには、`DELINO_GATEWAY_KEY` を設定するか、キーをパイプでコマンドに渡してください。

| オプション           | 意味                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| -------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | バックグラウンドの処理も含め、クライアントのすべての処理に使用するエイリアス。                                                                                                                                                                                                                                                                                                                                                                                                  |
| `--context <tokens>` | エイリアスのコンテキストサイズ。指定しない場合、クライアントは未知のモデルに対する独自の値を使用します。Claude Code は 100 万トークンとみなします。                                                                                                                                                                                                                                                                                                                             |
| `--issue-key`        | ログイン情報を使用して仮想キーを発行します。コマンドを再度実行した場合は、発行済みのキーを維持します。0.7.4 より新しいバージョンでは、別のワークスペースでこのキーを再利用することを拒否します。`--undo` を実行し、古いキーを失効させてから、もう一度セットアップしてください。バージョン 0.9.0 以降では、バージョン 0.7.4 以前で発行したキーのようにワークスペースが記録されていないキーの再利用も拒否します。同じ手順に従ってください。`manage` 権限と `use` 権限が必要です。 |
| `--cloud`            | [Gateway Cloud](/ja/guide/gateway/cloud) とそのログイン情報を使用します。                                                                                                                                                                                                                                                                                                                                                                                                       |
| `--url <url>`        | ゲートウェイのアドレス。`--issue-key` を指定した場合のデフォルトは、保存したログイン情報のサーバーです。                                                                                                                                                                                                                                                                                                                                                                        |
| `--dry-run`          | 変更内容を表示します。ファイルの書き込みもキーの発行も行いません。                                                                                                                                                                                                                                                                                                                                                                                                              |
| `--undo`             | 以前の設定を復元します。後から自分で変更した設定はそのまま残ります。                                                                                                                                                                                                                                                                                                                                                                                                            |

元に戻すには、次のコマンドを実行します。

```bash
delino-gateway setup claude-code --undo
```

- `--undo` の実行後も仮想キーは有効です。コマンドがキーの ID を表示するので、[キーを失効させる](/ja/guide/gateway/virtual-keys)ことができます。
- 長い応答には、[制限時間](/ja/guide/gateway/inference-api#limits)を延ばす必要があります。ワークスペースと各ルートの両方で、`TimeoutSeconds` を `1800` などに設定してください。
- Claude Code は適応的思考（adaptive thinking）を使用します。これに対応するモデルを選択してください。
- `GET /v1/models` はエイリアスの一覧を返さないため、クライアントのモデル検出機能を有効にしないでください。Codex はこの一覧を自動的に要求しますが、ゲートウェイが拒否しても動作を続けます。
- Git リポジトリ内の設定ディレクトリは変更されません。`ANTHROPIC_AUTH_TOKEN` のように、ターミナルの変数が設定より優先される場合は、出力にその名前が表示されます。

エージェントにゲートウェイの管理も任せるには、[AI エージェントで運用する](/ja/guide/gateway/ai-agents)を参照してください。

## ストリーミング

SDK のストリーミング機能を使用してください。次の 2 つの条件を満たす必要があります。

- プロバイダーがそのオペレーションを許可していること。
- ルートで `streaming` [機能](/ja/guide/gateway/routing#route-fields)が有効になっていること。有効になっていない場合、リクエストはステータス 422 とコード `no_eligible_route` になります。

`tools`、`structured_outputs`、`images`、`reasoning` にも同じルールが適用されます。

ストリーミング中に接続が切断された場合、ゲートウェイはストリーミングを再開せず、別のプロバイダーにリクエストを送信することもありません。

## 再試行 {#retries}

多くの SDK は、失敗したリクエストを再送信します。ゲートウェイ自体がほかのルートを試すため、さらに再試行すると、負荷とコストが何倍にも増える可能性があります。例に示すように SDK の自動再試行を無効にし、レスポンスに基づいて再試行するかどうかを判断してください。

- `X-Delino-Gateway-Retryable` を確認してください。値が `true` の場合は、リクエストを再送信できます。レスポンスに `Retry-After` ヘッダーがある場合は、その時間だけ待ってください。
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

ゲートウェイはラベルを使用量とともに保存します。ラベルに個人情報やシークレットを含めないでください。

## Playground でモデルを比較する {#playground}

Playground は、1 つの入力を最大 16 個のエイリアスに送信し、回答、レイテンシ、トークン数、コストを表示します。

1. **リクエスト**を開き、**Playground**タブを開きます。
2. 仮想キーのトークンを貼り付けます。エイリアスと入力内容を指定します。
3. **これらの呼び出しと料金を承認します**を選択し、**モデルを比較**を選択します。

**警告:** Playground は実際のリクエストを送信します。これらのリクエストにはプロバイダーの料金が発生します。

## 次のステップ

- [推論 API](/ja/guide/gateway/inference-api) では、オペレーション、ヘッダー、エラーコードの一覧を確認できます。
- [トラブルシューティング](/ja/guide/gateway/troubleshooting) では、リクエストが拒否された場合の対処方法を確認できます。
