# Eine Anwendung verbinden

Eine Anwendung benötigt drei Werte: die Adresse des Gateways, einen virtuellen Schlüssel und den Namen eines Alias. Bei den meisten SDKs sind keine weiteren Änderungen erforderlich.

## Werte für die einzelnen SDKs {#values}

| SDK                        | Basis-URL                        | Schlüssel                              | Modell         |
| -------------------------- | -------------------------------- | -------------------------------------- | -------------- |
| OpenAI und kompatible SDKs | `https://gateway.example.org/v1` | Virtueller Schlüssel als API-Schlüssel | Name des Alias |
| Anthropic                  | `https://gateway.example.org`    | Virtueller Schlüssel als API-Schlüssel | Name des Alias |
| Google Gen AI              | `https://gateway.example.org`    | Virtueller Schlüssel als API-Schlüssel | Name des Alias |

Das Format der Anfrage muss dem nativen Format des Anbieters hinter dem Alias entsprechen. Das Gateway konvertiert keine Formate. Verwenden Sie für das Anthropic SDK einen Alias mit Routen zu einem Anbieter, der `/v1/messages` zulässt. Verwenden Sie für das Google SDK einen Alias mit Routen zu einem Anbieter, der die Gemini-Operationen zulässt.

Speichern Sie den virtuellen Schlüssel in Ihrem Secret Manager und stellen Sie ihn als Umgebungsvariable bereit. Fügen Sie ihn nicht in den Code einer Browser- oder Mobilanwendung ein.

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

Die OpenAI SDKs lesen auch die Umgebungsvariablen `OPENAI_BASE_URL` und `OPENAI_API_KEY` aus. Die Konsole zeigt diese Werte auf der Seite **Übersicht** an.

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

Die Methoden unter `client.beta` funktionieren nicht. Sie fügen den Abfrageparameter `beta=true` hinzu, woraufhin das Gateway die Anfrage mit dem Status 400 ablehnt. Das Gateway leitet die Header `Anthropic-Version` und `Anthropic-Beta` weiter.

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

## Streaming

Verwenden Sie die Streaming-Funktion des SDKs. Dabei gelten zwei Bedingungen:

- Der Anbieter muss die Operation zulassen.
- Die Route muss über die [Funktion](/de/guide/gateway/routing#route-fields) `streaming` verfügen. Andernfalls erhält die Anfrage den Status 422 mit dem Code `no_eligible_route`.

Dieselbe Regel gilt für `tools`, `structured_outputs`, `images` und `reasoning`.

Wenn die Verbindung während eines Streams abbricht, setzt das Gateway den Stream nicht fort und sendet die Anfrage auch nicht an einen anderen Anbieter.

## Wiederholungsversuche {#retries}

Viele SDKs senden eine fehlgeschlagene Anfrage erneut. Das Gateway versucht bereits, die anderen Routen zu nutzen, sodass zusätzliche Wiederholungsversuche die Last und die Kosten vervielfachen können. Deaktivieren Sie die automatischen Wiederholungsversuche des SDKs wie in den Beispielen und entscheiden Sie anhand der Antwort:

- Lesen Sie den Header `X-Delino-Gateway-Retryable` aus. Wenn sein Wert `true` ist, können Sie die Anfrage erneut senden. Wenn die Antwort einen `Retry-After`-Header enthält, warten Sie die angegebene Zeit ab.
- Wenn der Wert `false` ist, senden Sie die Anfrage nicht erneut. Beim Code `uncertain` hat der Anbieter die Anfrage möglicherweise bereits verarbeitet.

Wenn Sie sicherstellen müssen, dass eine Anfrage nur einmal ausgeführt wird, senden Sie einen [`Idempotency-Key`](/de/guide/gateway/inference-api#idempotency).

## Anfrage-ID speichern

Jede Antwort enthält einen `X-Request-ID`-Header. Schreiben Sie dessen Wert in das Protokoll Ihrer Anwendung. Damit lässt sich die Anfrage in der Konsole unter **Anfragen** und in `request.get` identifizieren.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Kostenlabels hinzufügen {#labels}

Senden Sie im Header `X-Delino-Gateway-Tags` ein JSON-Objekt mit Textwerten. Anschließend können Sie die [Kosten gruppieren](/de/guide/gateway/usage#group), und zwar nach jedem einzelnen Label.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

Das Gateway speichert die Labels zusammen mit den Nutzungsdaten. Geben Sie darin keine personenbezogenen Daten oder Geheimnisse an.

## Modelle im Playground vergleichen {#playground}

Der Playground sendet eine Eingabe an maximal 16 Aliasse und zeigt die Antworten, die Latenz, die Token und die Kosten an.

1. Öffnen Sie **Anfragen** und dann die Registerkarte **Playground**.
2. Fügen Sie das Token eines virtuellen Schlüssels ein. Geben Sie die Aliasse und die Eingabe ein.
3. Wählen Sie **Ich autorisiere diese Aufrufe und die damit verbundenen Kosten** und dann **Modelle vergleichen**.

**Warnung:** Der Playground sendet echte Anfragen. Der Anbieter stellt diese in Rechnung.

## Nächste Schritte

- Die [Inferenz-API](/de/guide/gateway/inference-api) listet die Operationen, Header und Fehlercodes auf.
- Die [Fehlerbehebung](/de/guide/gateway/troubleshooting) hilft bei abgelehnten Anfragen.
