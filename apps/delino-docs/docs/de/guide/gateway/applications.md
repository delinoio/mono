# Eine Anwendung verbinden

Eine Anwendung benötigt drei Werte: die Adresse des Gateways, einen virtuellen Schlüssel und den Namen eines Alias. Bei den meisten SDKs sind keine weiteren Änderungen erforderlich.

## Werte für die einzelnen SDKs {#values}

| SDK                        | Basis-URL                        | Schlüssel                              | Modell         |
| -------------------------- | -------------------------------- | -------------------------------------- | -------------- |
| OpenAI und kompatible SDKs | `https://gateway.example.org/v1` | Virtueller Schlüssel als API-Schlüssel | Name des Alias |
| Anthropic                  | `https://gateway.example.org`    | Virtueller Schlüssel als API-Schlüssel | Name des Alias |
| Google Gen AI              | `https://gateway.example.org`    | Virtueller Schlüssel als API-Schlüssel | Name des Alias |

Die Anfrage muss das native Format des Anbieters hinter dem Alias verwenden. Das Gateway konvertiert keine Formate. Verwenden Sie für das Anthropic SDK einen Alias mit Routen zu einem Anbieter, der `/v1/messages` zulässt. Verwenden Sie für das Google SDK einen Alias mit Routen zu einem Anbieter, der die Gemini-Operationen zulässt.

Speichern Sie den virtuellen Schlüssel in Ihrem Secret-Manager und stellen Sie ihn als Umgebungsvariable bereit. Fügen Sie ihn nicht in den Code einer Browser- oder Mobilanwendung ein.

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

Die Methoden unter `client.beta` funktionieren für Nachrichten und für die Tokenzählung. Das Gateway leitet ihren Abfrageparameter `beta=true` sowie die Header `Anthropic-Version` und `Anthropic-Beta` weiter. Version 0.3.0 und frühere Versionen lehnen `beta=true` mit dem Status 400 ab.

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

## Coding-Agenten verbinden {#coding-agents}

`delino-gateway setup` richtet Claude Code, Codex oder OpenCode 2 für einen Alias ein. Der Befehl funktioniert unter Linux und macOS und erfordert eine neuere Version als 0.3.0. Die Releases enthalten nur ausführbare Dateien für Linux. [Kompilieren Sie den Befehl](/de/guide/gateway/installation#build) unter macOS daher aus dem Quellcode.

1. Bereiten Sie den Alias vor. Sein Anbieter muss die Operation des Clients zulassen, und seine Routen benötigen die Funktionen `streaming`, `tools` und `reasoning`:

   | Client      | Argument      | Operation              | Geänderte Datei                     |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [Speichern Sie eine Anmeldung](/de/guide/gateway/cli#saved-login). Sehen Sie sich dann die Änderungen an und übernehmen Sie sie:

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. Starten Sie die laufenden Sitzungen des Clients neu.

Der Befehl ändert nur Ihre Benutzereinstellungen, behält Ihre übrigen Einstellungen bei und legt eine Sicherung an. `--issue-key` stellt einen virtuellen Schlüssel mit dem Namen des Clients und des Computers aus und schreibt ihn in eine private Datei, die nur Sie lesen können. Um einen vorhandenen Schlüssel zu verwenden, setzen Sie `DELINO_GATEWAY_KEY` oder übergeben Sie den Schlüssel dem Befehl per Pipe.

| Option               | Bedeutung                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| -------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--model <alias>`    | Alias für die gesamte Arbeit des Clients, einschließlich der Hintergrundarbeit.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `--context <tokens>` | Kontextgröße des Alias. Ohne diese Option verwendet der Client seinen eigenen Wert für ein unbekanntes Modell. Claude Code verwendet eine Million Tokens.                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `--issue-key`        | Stellt mit Ihrer Anmeldung einen virtuellen Schlüssel aus. Bei einer Wiederholung des Befehls bleibt der ausgestellte Schlüssel erhalten. In Versionen nach 0.7.4 verwendet der Befehl den Schlüssel nicht für einen anderen Arbeitsbereich: Führen Sie `--undo` aus, widerrufen Sie den alten Schlüssel und richten Sie den Client erneut ein. Ab Version 0.9.0 verwendet der Befehl auch keinen Schlüssel ohne gespeicherten Arbeitsbereich, etwa einen mit Version 0.7.4 oder älter ausgestellten. Gehen Sie dann genauso vor. Dafür sind die Berechtigungen `manage` und `use` erforderlich. |
| `--cloud`            | Verwendet [Gateway Cloud](/de/guide/gateway/cloud) und die zugehörige Anmeldung.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `--url <url>`        | Adresse des Gateways. Mit `--issue-key` ist der Server Ihrer gespeicherten Anmeldung der Standardwert.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `--dry-run`          | Zeigt die Änderungen an. Der Befehl schreibt keine Datei und stellt keinen Schlüssel aus.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `--undo`             | Stellt die vorherigen Einstellungen wieder her. Eine Einstellung, die Sie danach geändert haben, bleibt erhalten.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |

So machen Sie die Änderungen rückgängig:

```bash
delino-gateway setup claude-code --undo
```

- Der virtuelle Schlüssel funktioniert nach `--undo` weiterhin. Der Befehl zeigt seine ID an, damit Sie [ihn widerrufen](/de/guide/gateway/virtual-keys) können.
- Lange Antworten benötigen ein höheres [Zeitlimit](/de/guide/gateway/inference-api#limits). Setzen Sie `TimeoutSeconds` im Arbeitsbereich und in jeder Route, zum Beispiel auf `1800`.
- Claude Code verwendet adaptives Denken (adaptive thinking). Wählen Sie ein Modell, das dies unterstützt.
- Aktivieren Sie die Modellerkennung eines Clients nicht, da `GET /v1/models` die Aliasse nicht auflistet. Codex fragt diese Liste von selbst ab und arbeitet weiter, wenn das Gateway die Anfrage ablehnt.
- Der Befehl ändert kein Konfigurationsverzeichnis in einem Git-Repository. Hat eine Variable in Ihrem Terminal Vorrang vor den Einstellungen, zum Beispiel `ANTHROPIC_AUTH_TOKEN`, wird sie in der Ausgabe genannt.

Wenn der Agent auch das Gateway verwalten soll, lesen Sie [Mit einem KI-Agenten betreiben](/de/guide/gateway/ai-agents).

## Streaming

Verwenden Sie die Streaming-Funktion des SDKs. Dafür müssen zwei Bedingungen erfüllt sein:

- Der Anbieter muss die Operation zulassen.
- Die Route muss die [Funktion](/de/guide/gateway/routing#route-fields) `streaming` haben. Andernfalls erhält die Anfrage den Status 422 mit dem Code `no_eligible_route`.

Dieselbe Regel gilt für `tools`, `structured_outputs`, `images` und `reasoning`.

Wenn die Verbindung während eines Streams abbricht, setzt das Gateway den Stream nicht fort und sendet die Anfrage auch nicht an einen anderen Anbieter.

## Wiederholungsversuche {#retries}

Viele SDKs senden eine fehlgeschlagene Anfrage erneut. Das Gateway versucht bereits, die anderen Routen zu nutzen, sodass zusätzliche Wiederholungsversuche die Last und die Kosten vervielfachen können. Deaktivieren Sie die automatischen Wiederholungsversuche des SDKs wie in den Beispielen und entscheiden Sie anhand der Antwort:

- Lesen Sie den Header `X-Delino-Gateway-Retryable` aus. Wenn sein Wert `true` ist, können Sie die Anfrage erneut senden. Wenn die Antwort einen `Retry-After`-Header enthält, warten Sie die angegebene Zeit ab.
- Wenn der Wert `false` ist, senden Sie die Anfrage nicht erneut. Beim Code `uncertain` hat der Anbieter die Anfrage möglicherweise bereits verarbeitet.

Wenn Sie sicherstellen müssen, dass eine Anfrage nur einmal ausgeführt wird, senden Sie einen [`Idempotency-Key`](/de/guide/gateway/inference-api#idempotency).

## Anfrage-ID speichern

Jede Antwort enthält einen `X-Request-ID`-Header. Schreiben Sie dessen Wert in das Protokoll Ihrer Anwendung. Damit finden Sie die Anfrage in der Konsole unter **Anfragen** und mit `request.get`.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Kostenlabels hinzufügen {#labels}

Senden Sie im Header `X-Delino-Gateway-Tags` ein JSON-Objekt mit Textwerten. Anschließend können Sie die [Kosten](/de/guide/gateway/usage#group) nach jedem Label gruppieren.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

Das Gateway speichert die Labels zusammen mit den Nutzungsdaten. Geben Sie darin keine personenbezogenen Daten oder Secrets an.

## Modelle im Playground vergleichen {#playground}

Der Playground sendet eine Eingabe an maximal 16 Aliasse und zeigt die Antworten, die Latenz, die Token und die Kosten an.

1. Öffnen Sie **Anfragen** und dann die Registerkarte **Playground**.
2. Fügen Sie das Token eines virtuellen Schlüssels ein. Geben Sie die Aliasse und die Eingabe ein.
3. Wählen Sie **Ich autorisiere diese Aufrufe und Kosten** und dann **Modelle vergleichen**.

**Warnung:** Der Playground sendet echte Anfragen. Der Anbieter stellt diese in Rechnung.

## Nächste Schritte

- Die [Inferenz-API](/de/guide/gateway/inference-api) listet die Operationen, Header und Fehlercodes auf.
- Die [Fehlerbehebung](/de/guide/gateway/troubleshooting) hilft Ihnen bei abgelehnten Anfragen.
