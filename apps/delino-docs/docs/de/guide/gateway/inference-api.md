# Inferenz-API

Das Gateway akzeptiert die nativen HTTP-APIs der Anbieter unter seiner eigenen Adresse. Diese Seite listet die Operationen, Header, Statuscodes und Limits auf.

## Authentifizierung

Senden Sie genau einen virtuellen Schlüssel an einer der folgenden Stellen:

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>` für Anthropic-Clients
- `X-Goog-Api-Key: <virtual-key>` für Gemini-Clients

Eine Anfrage mit zwei verschiedenen Zugangsdaten erhält den Status 401. In neueren Versionen als 0.3.0 darf derselbe Schlüssel in zwei Headern stehen. Das Gateway akzeptiert auch den Abfrageparameter `key` von Gemini-Clients. Es entfernt ihn, bevor die Anfrage an den Anbieter geht. Verwenden Sie diesen Parameter nicht, da Proxys URLs in ihre Protokolle schreiben können.

## Operationen {#operations}

Ein Anbieter muss eine Operation in seinen `Operations` zulassen. Verwenden Sie die Pfade aus dieser Tabelle. Standardmäßig lässt ein echter Anbieter nur `/v1/chat/completions` zu.

| Gruppe                 | Methode und Pfad                                                                                                              |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| OpenAI-Text            | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| Gespeicherte Antworten | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| Modelle                | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic              | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini                 | `POST /v1/models/{model}:<method>` und `POST /v1beta/models/{model}:<method>`                                                 |
| Bilder                 | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| Audio                  | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime               | WebSocket über `GET /v1/realtime?model=<alias>`                                                                               |
| Dateien                | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| Batches                | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| OpenRouter-Video       | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| Sonstiges              | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

Die Gemini-Methoden sind `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents` und `predict`.

Das Gateway leitet die Anfrage in ihrem nativen Format weiter. Prüfen Sie in der Dokumentation des Anbieters, ob er die Operation unterstützt. Das Gateway kennt die Felder der obersten Ebene jedes Formats. Es lehnt unbekannte Felder, unbekannte Abfrageparameter und doppelte Felder mit dem Status 400 ab. Daher funktionieren ganz neue Funktionen eines Anbieters möglicherweise noch nicht. Bei den Anthropic-Operationen akzeptiert es den Abfrageparameter `beta=true`. Bei den Gemini-Operationen akzeptiert es für die Abfrageparameter `alt` und `$alt` nur `json`, `json;enum-encoding=int` und `sse` und lehnt `proto`, `media` sowie andere Werte mit HTTP 400 `invalid_request` ab.

## Dienststufen {#service-tiers}

Bei `/v1/chat/completions`, `/v1/responses` und `/v1/messages` können Sie `service_tier` weglassen oder auf `null` setzen. Chat Completions und Responses akzeptieren auch `auto`, `default`, `flex` und `on_demand`. Messages akzeptiert auch `auto` und `standard_only`. Das Gateway leitet akzeptierte Werte unverändert weiter.

Das Gateway kann für eine Dienststufe keinen eigenen Tarif anwenden. Bei anderen Werten wie `fast` und `priority` antwortet das Gateway mit HTTP 400 `invalid_request`, bevor die Anfrage den Anbieter erreicht. Deaktivieren Sie den Schnellmodus, wenn Ihr Client einen dieser Werte sendet. Wenn Sie dem Anbieter die Wahl der Dienststufe überlassen, prüfen Sie, ob die Standardstufe des Anbieterkontos zu den Tarifen der Route passt.

## Modell auswählen {#model}

- Senden Sie den Alias im Feld `model`. Bei Gemini steht der Alias in der URL: `/v1beta/models/<alias>:generateContent`.
- Wenn für den Arbeitsbereich ein `DefaultAlias` festgelegt ist, funktionieren diese Pfade ohne Modell: `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` und `/v1/audio/speech`. Ohne Standardalias erhält die Anfrage den Status 400.
- Operationen, die kein Modell nennen, etwa `GET /v1/models`, Dateien und Batches, verwenden die Routen des Standardalias. Legen Sie vor ihrer Verwendung einen `DefaultAlias` in der [Konfiguration des Arbeitsbereichs](/de/guide/gateway/configuration#settings) fest.
- `GET /v1/models` gibt die Modellliste des Anbieters hinter dem Standardalias zurück. Die Aliasse werden nicht aufgelistet.

Wenn der Anfragetext bei Gemini das Modell wiederholt, muss es `models/<alias>` lauten. Das Gateway lässt dieses Feld nur in `embedContent`, in den Elementen von `batchEmbedContents` und im Feld `generateContentRequest` von `countTokens` zu.

## Anfrageheader {#request-headers}

| Header                      | Bedeutung                                                                                                                            |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `Idempotency-Key`           | Führt eine logische Anfrage nur einmal aus. Siehe [Idempotenz](#idempotency).                                                        |
| `X-Delino-Gateway-Session`  | Sitzungs-ID. Das Gateway bevorzugt den Anbieterschlüssel, der die [Sitzung](/de/guide/gateway/routing#sessions) zuletzt bedient hat. |
| `X-Delino-Gateway-Task`     | Aufgabenname für [Routingregeln](/de/guide/gateway/routing#rules).                                                                   |
| `X-Delino-Gateway-Tags`     | JSON-Objekt mit Textlabels für die Nutzungsdaten, bis zu 4096 Byte.                                                                  |
| `X-Delino-Gateway-Customer` | Kunden-ID. In der Schlüsselrichtlinie muss [`TrustedCustomer`](/de/guide/gateway/policies#customers) aktiviert sein.                 |
| `X-Delino-Gateway-Priority` | Prioritätsklasse für die [Warteschlange](/de/guide/gateway/policies#queue).                                                          |
| `X-Delino-Gateway-Run`      | [Lauf-ID](/de/guide/gateway/agent-runs).                                                                                             |

An den Anbieter sendet das Gateway nur `Accept`, `Range`, `Content-Type`, `Anthropic-Version`, `Anthropic-Beta` und `OpenAI-Beta` sowie seine eigenen Zugangsdaten. Es entfernt Cookies und alle anderen Header. Zwei [Anbieterfelder](/de/guide/gateway/providers#fields) bilden eine Ausnahme: `SessionHeader` sendet ein Pseudonym für die Sitzung und `ForwardUserAgent` den `User-Agent` des Clients.

## Antwortheader

| Header                       | Bedeutung                                                                                          |
| ---------------------------- | -------------------------------------------------------------------------------------------------- |
| `X-Request-ID`               | ID der Anfrage im Gateway.                                                                         |
| `X-Delino-Gateway-Code`      | Fehlercode. Nur bei einem Fehler des Gateways vorhanden.                                           |
| `X-Delino-Gateway-Retryable` | `true`, wenn dieselbe Anfrage später ohne Risiko einer doppelten Ausführung erfolgreich sein kann. |
| `X-Delino-Gateway-Cache`     | `hit`, wenn die Antwort aus dem Ergebnis-Cache stammt.                                             |
| `Retry-After`                | Sekunden, bis die erste Route wieder verfügbar ist, oder die Wartezeit des Anbieters.              |

Die anderen Header des Anbieters werden nicht weitergeleitet.

## Fehler {#errors}

Der Antworttext bei einem Fehler hat das Format der aufgerufenen API. Bei OpenAI-Pfaden enthält `error.code` den Gateway-Fehlercode. Bei den anderen Formaten lesen Sie `X-Delino-Gateway-Code` aus. Das Gateway leitet den Fehlertext des Anbieters nicht weiter, da er Teile der Anfrage enthalten kann.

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

| Status         | Code                          | Wiederholbar      | Ursache                                                                                                                                                                                                                                                                                                     |
| -------------- | ----------------------------- | ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400            | `invalid_request`             | Nein              | Unbekannter Pfad, unbekanntes Feld oder unbekannter Abfrageparameter, ungültiges JSON oder weder Modell noch Standardalias vorhanden.                                                                                                                                                                       |
| 401            | `authentication`              | Nein              | Virtueller Schlüssel fehlt, ist unbekannt, abgelaufen oder widerrufen, oder der Lauf ist falsch oder wurde gestoppt. In Gateway Cloud gibt eine fehlgeschlagene Schlüsselauthentifizierung 401 `invalid_api_key` zurück (und 503 `unavailable`, wenn die Verzeichnis- oder Abrechnungsabfrage fehlschlägt). |
| 402            | `budget_exhausted`            | Nein              | Ein Budget, eine Anfrage-Obergrenze oder eine Token-Obergrenze ist ausgeschöpft.                                                                                                                                                                                                                            |
| 403            | `permission_denied`           | Nein              | Eine Inhalts- oder Toolregel hat die Anfrage blockiert, der Inhaber des Schlüssels hat den Zugriff verloren oder der Header ist nicht zulässig.                                                                                                                                                             |
| 403            | `policy_denied`               | Nein              | Eine Inhalts- oder Toolregel hat die Antwort blockiert.                                                                                                                                                                                                                                                     |
| 404            | `resource_unavailable`        | Nein              | Datei, Batch, Video oder Antwort ist unbekannt, abgelaufen oder einem anderen Schlüssel zugeordnet.                                                                                                                                                                                                         |
| 409            | `idempotency_conflict`        | Nein              | Der `Idempotency-Key` wurde für eine andere Anfrage verwendet.                                                                                                                                                                                                                                              |
| 409            | `unavailable`, `uncertain`    | Nein              | Eine Anfrage mit diesem `Idempotency-Key` ist beendet, und ihr Ergebnis ist nicht verfügbar.                                                                                                                                                                                                                |
| 413            | `payload_too_large`           | Nein              | Der Anfragetext ist größer als 64 MiB.                                                                                                                                                                                                                                                                      |
| 422            | `no_eligible_route`           | Nein              | Keine Route kann die Anfrage verarbeiten. [Simulieren Sie die Anfrage](/de/guide/gateway/routing#simulate), um den Grund zu erfahren.                                                                                                                                                                       |
| 429            | `rate_limit`                  | Ja                | Ein Limit für Anfragen oder Tokens pro Minute beim Gateway oder beim Anbieter wurde erreicht, oder alle Routen warten auf ein Limit oder ein [nicht funktionsfähiges Modell](/de/guide/gateway/routing#health).                                                                                             |
| 429            | `capacity`                    | Ja                | Alle Plätze für gleichzeitige Anfragen sind belegt.                                                                                                                                                                                                                                                         |
| 429            | `queue_full`, `queue_expired` | Ja                | Die Warteschlange ist voll oder die Anfrage hat zu lange gewartet.                                                                                                                                                                                                                                          |
| 499            | `cancelled`                   | Nein              | Jemand hat den Lauf gestoppt oder der Client hat die Verbindung getrennt.                                                                                                                                                                                                                                   |
| 502            | `uncertain`                   | Nein              | Die Verbindung zum Anbieter wurde unterbrochen. Möglicherweise hat der Anbieter die Arbeit bereits erledigt.                                                                                                                                                                                                |
| 503            | `price_unknown`               | Nein              | Für die Route ist kein Preis festgelegt.                                                                                                                                                                                                                                                                    |
| 503            | `dispatch_unavailable`        | Abhängig vom Fall | Die Konfiguration hat sich während der Anfrage geändert oder der Anbieterschlüssel konnte nicht gelesen werden.                                                                                                                                                                                             |
| 503            | `settlement_pending`          | Nein              | Der Anbieter hat geantwortet, aber das Gateway konnte die Kosten nicht erfassen.                                                                                                                                                                                                                            |
| 503            | `verification_failed`         | Ja                | Das Gateway kann seine Datenbank nicht verwenden oder wird gerade heruntergefahren.                                                                                                                                                                                                                         |
| 504            | `timeout`                     | Abhängig vom Fall | Ein Zeitlimit wurde erreicht. Die Anfrage ist nur wiederholbar, wenn sie den Anbieter nicht erreicht hat.                                                                                                                                                                                                   |
| Anbieterstatus | `credential_exhausted`        | Abhängig vom Fall | Das Konto beim Anbieter hat kein Guthaben, kein Kontingent oder kein Abonnement.                                                                                                                                                                                                                            |
| Anbieterstatus | `upstream_failure`            | Abhängig vom Fall | Der Anbieter hat die Anfrage abgelehnt, oder das Gateway konnte keine Verbindung zu ihm herstellen. Bei einem Status von 500 bis 599 ist sie wiederholbar.                                                                                                                                                  |

Nach dem Start eines Streams kann das Gateway den Status nicht mehr ändern. Tritt danach ein Fehler beim Anbieter auf, endet der Stream ohne sein reguläres Abschlussereignis.

## Idempotenz {#idempotency}

Senden Sie für jede logische Anfrage einen eindeutigen `Idempotency-Key`. Das Gateway sendet die Anfrage dann nur einmal an einen Anbieter.

| Zweite Anfrage mit demselben Schlüssel                    | Antwort                                                                                                      |
| --------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Die erste Anfrage ist aktiv                               | 202 mit `{"status":"pending","request_id":"<id>"}`                                                           |
| Die erste Anfrage ist beendet                             | 409 `unavailable`. Mit dem [Ergebnis-Cache](/de/guide/gateway/configuration#cache) die gespeicherte Antwort. |
| Die erste Anfrage hat einen Batch oder ein Video erstellt | Die ID des Batches oder Videos.                                                                              |
| Der Ausgang der ersten Anfrage ist ungewiss               | 409 `uncertain`                                                                                              |
| Die Anfrage unterscheidet sich                            | 409 `idempotency_conflict`                                                                                   |

Der Header `X-Request-ID` der zweiten Antwort enthält die ID der ersten Anfrage, außer bei einem Konflikt. Das Gateway bewahrt den Schlüssel nach dem Ende der Anfrage 24 Stunden lang auf. Bei ungewissem Ausgang bleibt der Schlüssel erhalten, bis Sie die [Anfrage abrechnen](/de/guide/gateway/usage#settle). Der Schlüssel gilt auch für abgelehnte Anbieteraufrufe, verwenden Sie daher für einen neuen Versuch einen neuen Schlüssel.

## Dateien, Batches, Videos und gespeicherte Antworten {#resources}

Der Anbieter speichert diese Objekte. Das Gateway ersetzt die IDs des Anbieters durch eigene IDs und akzeptiert sie nur von demselben virtuellen Schlüssel.

- Verwenden Sie die vom Gateway zurückgegebene ID auch in Feldern wie `previous_response_id` und `input_file_id`.
- Alle späteren Anfragen gehen an dasselbe Anbieterkonto. Sorgen Sie dafür, dass dieser Anbieterschlüssel und diese Route verfügbar bleiben.
- Das Gateway kann ein vom Anbieter gelöschtes Objekt nicht wiederherstellen. Mit `ResourceSeconds` in der Konfiguration des Arbeitsbereichs lässt sich die Zugriffsdauer verkürzen.
- Eine Liste zeigt nur die Objekte des virtuellen Schlüssels an. Auch eine leere Seite kann `"has_more": true` enthalten. Fahren Sie dann mit der `last_id` dieser Seite fort.
- Anfragen, die einen Vektorspeicher oder Container des Anbieters angeben, lehnt das Gateway mit dem Status 404 ab. Ein `code_interpreter`-Tool mit dem Container `{"type": "auto"}` funktioniert. Das Feld `conversation` wird nicht unterstützt, und eine Anfrage, die es enthält, erhält den Status 400.
- In Versionen nach 0.6.4 muss eine Batch-Eingabedatei den Zweck `batch` haben, und jede Zeile muss in `body.model` dieselbe Modell-ID des Anbieters angeben. Andere Dateien werden mit dem Status 400 abgelehnt. Der virtuelle Schlüssel muss dieses Modell verwenden dürfen, und das Modell benötigt Tokenpreise. Laden Sie Dateien erneut hoch, die Sie mit einer früheren Version hochgeladen haben.
- In Versionen nach 0.6.4 erfasst das Gateway die Nutzung eines Batches, wenn Sie ihn nach seinem Ende zum ersten Mal über das Gateway abrufen oder auflisten. Es prüft nicht im Hintergrund. Bis dahin ist die Anfrage [nicht abgerechnet](/de/guide/gateway/usage#settle) und behält eine Reservierung für die gesamte Datei.
- In Versionen nach 0.7.4 wird der Upload einer Batch-Eingabedatei auch dann abgelehnt, wenn ein Anfragetext auf ein beim Anbieter gespeichertes Objekt verweist, etwa eine Datei oder eine frühere Antwort. Die Fehlermeldung nennt die Eingabezeile.
- In Versionen nach 0.7.4 behält eine Hintergrundantwort (`"background": true`) auf einer kostenpflichtigen Route ihre Reservierung, bis Sie sie über das Gateway abrufen oder abbrechen und der Anbieter ihre Nutzung meldet. Das Gateway prüft sie nicht selbst.
- Das Gateway kann die Videoerstellung bei OpenRouter nicht abbrechen. `video.cancel` erfasst nur Ihre Anfrage, und der Anbieter kann Ihnen trotzdem Kosten berechnen.

## Limits {#limits}

| Element                                             | Limit                                                                                     |
| --------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| Anfragetext                                         | 64 MiB                                                                                    |
| Antworttext ohne Streaming                          | 64 MiB                                                                                    |
| Einzelnes vom Server gesendetes Ereignis            | 8 MiB                                                                                     |
| Einzelne Realtime-Nachricht                         | 16 MiB                                                                                    |
| Zeit für den Empfang der Anfrage                    | 2 Minuten                                                                                 |
| Zeit für eine Anfrage einschließlich aller Versuche | 120 Sekunden. Änderbar über [`TimeoutSeconds`](/de/guide/gateway/configuration#settings). |
| Komprimierte Anfragetexte (`Content-Encoding`)      | Nicht unterstützt                                                                         |

Auch Streams und Realtime-Sitzungen enden beim Erreichen des Zeitlimits. Erhöhen Sie für lange Agentenantworten `TimeoutSeconds` im Arbeitsbereich **und** in jeder Route des Alias. Jeder Versuch auf einer Route ohne eigenen Wert endet nach 120 Sekunden, auch wenn der Arbeitsbereich mehr Zeit zulässt.

## Realtime

Öffnen Sie eine WebSocket-Verbindung zu `/v1/realtime?model=<alias>`. Browser-Clients, die das Subprotokoll `openai-insecure-api-key.<virtual-key>` verwenden, funktionieren ebenfalls. Die Route benötigt die Funktion `streaming` und einen echten Anbieter. Das Gateway verschiebt eine Sitzung nicht zu einem anderen Anbieter.

## Nächste Schritte

- [Eine Anwendung verbinden](/de/guide/gateway/applications) enthält SDK-Beispiele.
- [Fehlerbehebung](/de/guide/gateway/troubleshooting) listet Ursachen und Lösungen auf.
