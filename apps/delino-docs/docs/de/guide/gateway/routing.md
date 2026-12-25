# Aliase und Routing

Ein Alias ist der Modellname, den Anwendungen senden. Seine Routen geben dem Gateway vor, welche Anbieter und Modelle Anfragen beantworten können, in welcher Reihenfolge und zu welchem Preis.

Um Aliase zu ändern, benötigen Sie im Arbeitsbereich die Berechtigung `manage`.

## Einen Alias binden {#bind}

In der Konsole:

1. Öffnen Sie **Aliase** und wählen Sie **Alias binden**.
2. Geben Sie den **Aliasnamen** und die Werte für die erste Route ein. Um einen [Pool aus eigenen Konten](/de/guide/gateway/account-pools) zu verwenden, wählen Sie unter **Route to** die Option **Account pool** und geben Sie den Namen des Pools ein.
3. Um eine weitere Route hinzuzufügen, wählen Sie **+ Ausweichroute hinzufügen**. Mit **Nach oben** und **Nach unten** ändern Sie die Reihenfolge.
4. Wählen Sie **Alias binden**.

Mit der CLI:

```bash
printf '%s\n' '{
  "Name": "coding",
  "Routes": [
    {
      "Provider": "openai",
      "Key": "service",
      "Model": "<upstream-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    },
    {
      "Provider": "openrouter",
      "Key": "openrouter-service",
      "Model": "<fallback-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    }
  ]
}' | delino-gateway rpc alias.set --input -
```

`alias.set` ersetzt den gesamten Alias. Das Formular in der Konsole zeigt nur einen Teil der Einstellungen an und behält die nicht angezeigten Einstellungen bei. Wenn Sie eine Route von einem Anbieter auf einen Pool umstellen, entfernt das Formular die Einstellungen, die eine Route zu einem Pool [nicht haben kann](/de/guide/gateway/account-pools#pool).

Bei den Gemini-Pfaden ist der Aliasname Teil der URL. Verwenden Sie in einem solchen Namen nur Buchstaben, Ziffern, `.`, `_` und `-`.

### Routenfelder {#route-fields}

| Feld                                           | Bedeutung                                                                                                                                                                                                 |
| ---------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`                                     | Name des Anbieters. Erforderlich, außer bei einer Route mit `Pool`.                                                                                                                                       |
| `Model`                                        | Modell-ID beim Anbieter. Erforderlich.                                                                                                                                                                    |
| `Key`                                          | Name des Anbieterschlüssels. Erforderlich, wenn der Anbieter einen Schlüssel verlangt.                                                                                                                    |
| `Pool`                                         | Name eines [Pools aus eigenen Konten](/de/guide/gateway/account-pools#pool). Er ersetzt `Provider` und `Key`.                                                                                             |
| `Context`                                      | Kontextgröße in Token. Legen Sie sie bei einem echten Anbieter hier oder im Modellkatalog fest. Ohne Angabe lehnt das Gateway die Route mit `context_limit` ab. Eine Mock-Route verwendet 8192.           |
| `Features`                                     | Vom Modell unterstützte Funktionen: `streaming`, `tools`, `structured_outputs`, `images`, `reasoning`. Benötigt eine Anfrage eine Funktion, die nicht in der Liste steht, lehnt das Gateway die Route ab. |
| `InputUSD`, `OutputUSD`                        | Preis in USD pro Token.                                                                                                                                                                                   |
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | Preis für Cache-Lesevorgänge, Cache-Schreibvorgänge und Reasoning-Token. Standardmäßig gilt für den Cache der Eingabepreis und für Reasoning der Ausgabepreis.                                            |
| `Tiers`                                        | [Höhere Preise](#price-tiers) für Anfragen mit großer Eingabe.                                                                                                                                            |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Preis pro Bild, pro Sekunde Audio und pro Sekunde Video.                                                                                                                                                  |
| `Free`                                         | `true`, wenn die Route kostenlos ist. Sie können diese Einstellung nicht mit einer Preisangabe kombinieren.                                                                                               |
| `Priority`, `KeyPriority`                      | Reihenfolge der Routen. Die niedrigere Zahl kommt zuerst. Der Standardwert ist 0.                                                                                                                         |
| `Weight`                                       | Anteil der Anfragen, der bei gleicher Priorität auf die jeweilige Route entfällt.                                                                                                                         |
| `TimeoutSeconds`                               | Zeitlimit für einen Versuch auf dieser Route. Der Standardwert beträgt 120 Sekunden. Zusätzlich gilt das Zeitlimit des Arbeitsbereichs.                                                                   |
| `Region`, `RetentionDays`                      | Angaben zur Route, die [Zugriffsregeln](/de/guide/gateway/policies#access) prüfen können. Das Gateway überprüft diese Angaben nicht.                                                                      |
| `Version`                                      | Bezeichnung der Modellversion. Der [Ergebnis-Cache](/de/guide/gateway/configuration#cache) benötigt sie.                                                                                                  |
| `ExpectedOutput`, `BytesPerToken`              | Werte für die Kostenschätzung. Die Standardwerte sind 256 Ausgabetoken und 4 Byte pro Token.                                                                                                              |

**Eine Route ohne bekannten Preis funktioniert nicht.** Ohne Preis kann das Gateway kein Budget prüfen und antwortet daher mit `price_unknown`. Für viele Anbieter liefert der [Modellkatalog](/de/guide/gateway/providers#models) die Preise. Legen Sie für die anderen die Preise fest oder kennzeichnen Sie die Route als kostenlos. Ein Administrator kann unbekannte Preise mit `AllowUnknownPrice` in der [Konfiguration des Arbeitsbereichs](/de/guide/gateway/configuration#settings) zulassen.

`Free` und die Funktionsliste beruhen auf Ihren Angaben. Gleichen Sie sie mit der Dokumentation des Anbieters ab.

### Preise für große Eingaben {#price-tiers}

Bei einigen Modellen gelten ab einer bestimmten Eingabegröße höhere Preise. `Tiers` beschreibt diese Preise. In diesem Beispiel gelten bei einer Anfrage mit mehr als 200.000 Eingabetoken die höheren Preise für alle Token der Anfrage:

```json
{
  "InputUSD": "0.000002",
  "OutputUSD": "0.000012",
  "CachedUSD": "0.0000002",
  "Tiers": [
    {
      "AboveInput": 200000,
      "InputUSD": "0.000004",
      "OutputUSD": "0.000018",
      "CachedUSD": "0.0000004"
    }
  ]
}
```

- Die Eingabegröße umfasst auch Cache-Lese- und -Schreibvorgänge. Das Gateway verwendet die höchste Preisstufe, deren Schwellenwert die Anfrage überschreitet.
- Eine Route kann höchstens 16 Preisstufen mit aufsteigenden Werten für `AboveInput` haben.
- Fehlt in einer Preisstufe `InputUSD` oder `OutputUSD`, bleibt für die jeweilige Seite der übliche Preis bestehen. Bei einer Preisstufe mit Eingabepreis, aber ohne Cache-Preis gilt der Eingabepreis auch für den Cache.
- `CacheWriteUSD` legt einen einheitlichen Preis für alle Cache-Laufzeiten fest. Wenn Ihre Anwendungen eine längere Laufzeit mit einem höheren Preis verwenden, geben Sie den höheren Preis ein.
- `CacheWriteUSD` und `Tiers` erfordern eine neuere Version als 0.3.0.

Die Preise einer Route haben Vorrang vor den Preisen im Modellkatalog. Wenn eine Route `InputUSD` festlegt, verwendet das Gateway für diese Route weder die Cache-Preise noch die Preisstufen des Katalogs.

## Die Route vor dem Einsatz testen {#simulate}

Eine Simulation trifft dieselbe Entscheidung wie bei einer echten Anfrage, sendet aber nichts und reserviert nichts.

Öffnen Sie in der Konsole **Aliase** und dann die Registerkarte **Simulator & Kostenschätzung**. Geben Sie die ID des virtuellen Schlüssels (nicht das Token), den Alias und eine Eingabe ein. Wählen Sie **Routing simulieren** oder **Kosten schätzen**.

Mit der CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` listet die zulässigen Routen in der Reihenfolge ihrer Verwendung auf. `Cost` ist der Schätzwert in Mikro-USD.
- `Denied` listet jede abgelehnte Route mit den [Gründen](/de/guide/gateway/troubleshooting#denied) auf.
- `Selected` ist der Index der Route, die die Limits derzeit zulassen, oder `-1`.

Um eine vollständige Anfrage zu simulieren, senden Sie `Path` und `Body` anstelle von `Text`. Ein Anfragetext mit `"stream": true` zeigt beispielsweise, ob die Route Streaming unterstützt.

## So wählt das Gateway eine Route aus {#order}

Für jede Anfrage entfernt das Gateway die Routen, die für diese Anfrage nicht infrage kommen. Anschließend sortiert es die übrigen Routen nach den folgenden Kriterien in dieser Reihenfolge:

1. Das Modell der ersten zutreffenden [Routing-Regel](#rules).
2. Der Anbieterschlüssel, der zuletzt dieselbe [Sitzung](#sessions) bedient hat.
3. `Priority` und dann `KeyPriority`.
4. Die Strategie des Alias.
5. Das vom Anbieter gemeldete verbleibende Kontingent.
6. Die Gewichtung.
7. Die Reihenfolge in der Liste.

Die Strategie eines Alias wird durch einen der folgenden Werte für `Strategy` festgelegt:

| Strategie             | Reihenfolge bei Routen mit gleicher Priorität                            |
| --------------------- | ------------------------------------------------------------------------ |
| `priority` (Standard) | Keine zusätzliche Regel.                                                 |
| `cost`                | Niedrigste geschätzte Kosten zuerst.                                     |
| `latency`             | Niedrigste mittlere Latenz zuerst. Routen ohne Messwerte kommen zuletzt. |
| `availability`        | Höchste Erfolgsquote zuerst.                                             |

Um etwa 10 % der Anfragen an ein neues Modell zu senden, geben Sie zwei Routen dieselbe Priorität und die Gewichtungen 90 und 10.

Sind die Limits der ersten Route ausgeschöpft, beispielsweise das Budget ihres Anbieters, verwendet das Gateway die nächste Route in der Reihenfolge.

Eine Route zu einem Pool kann mehrere Konten nutzen. Die [Strategie des Pools](/de/guide/gateway/account-pools#pool) bestimmt ihre Reihenfolge, und die Routen davor und danach behalten ihren Platz in der Liste.

### Sitzungen {#sessions}

Eine Sitzung entspricht einer Unterhaltung eines Clients. Das Gateway behält für eine Sitzung den Anbieterschlüssel bei, der sie zuletzt bedient hat, damit der Anbieter seinen Prompt-Cache wiederverwenden kann. Kann dieser Schlüssel eine Anfrage nicht bedienen, verwendet das Gateway eine andere zulässige Route. Die Sitzung wechselt zu dem Schlüssel, mit dem die Anfrage erfolgreich ist. Eine Sitzung endet nach 24 Stunden ohne erfolgreiche Anfrage.

Das Gateway verwendet die erste der folgenden Kennungen:

| Client                              | Kennung                                                                                        |
| ----------------------------------- | ---------------------------------------------------------------------------------------------- |
| Ihre Anwendung                      | Header `X-Delino-Gateway-Session`                                                              |
| Claude Code                         | Header `X-Claude-Code-Session-Id`                                                              |
| OpenCode                            | Header `X-OpenCode-Session`                                                                    |
| Codex                               | Header `Session-Id` oder `Session_id`                                                          |
| Claude Code                         | `session_id` in der JSON-Zeichenfolge von `metadata.user_id` im Anfragetext für `/v1/messages` |
| Codex und andere Clients für OpenAI | `prompt_cache_key` im Anfragetext für `/v1/responses` oder `/v1/chat/completions`              |

- Sitzungen sind für jeden Arbeitsbereich, jeden virtuellen Schlüssel und jeden Alias getrennt. Das Gateway speichert nur einen Hash der Kennung.
- Das Gateway ignoriert Kennungen mit mehr als 512 Byte. Ein einfacher Wert für `metadata.user_id` wählt keine Sitzung aus.
- Eine Sitzung setzt niemals eine Richtlinie, ein Limit oder die Sperre eines Anbieterschlüssels außer Kraft.
- Das Gateway leitet diese Header nicht weiter. Hat ein Anbieter einen [`SessionHeader`](/de/guide/gateway/providers#fields) oder befindet er sich unter `opencode.ai`, sendet das Gateway ihm ein Pseudonym für die Sitzung.

### Routing-Regeln {#rules}

Eine Regel bevorzugt ein Modell des Alias, wenn alle Bedingungen der Regel erfüllt sind. Die anderen Routen bleiben als Ausweichrouten verfügbar.

```json
{
  "Name": "assistant",
  "Routes": [
    { "Provider": "demo", "Model": "small" },
    { "Provider": "demo", "Model": "large" }
  ],
  "Rules": [
    { "Name": "review", "Model": "large", "Task": "review" },
    { "Name": "sql", "Model": "large", "Keywords": ["select ", "join "] },
    { "Name": "long", "Model": "large", "MinComplexity": 2000 }
  ]
}
```

- `Task` vergleicht den Wert mit dem Header `X-Delino-Gateway-Task`.
- `Keywords` trifft zu, wenn die Eingabe eines der Wörter enthält. Die Groß- und Kleinschreibung spielt keine Rolle.
- `MinComplexity` ist die Mindesteingabegröße in geschätzten Token, wobei 4 Byte pro Token angesetzt werden.

Das Gateway wertet die Regeln in der Reihenfolge der Liste aus. Das Formular in der Konsole zeigt weder Regeln noch Strategien an. Legen Sie diese mit der CLI oder in der [YAML-Konfiguration](/de/guide/gateway/configuration) fest.

### Rein lokale Aliase {#local-only}

Mit `"LocalOnly": true` akzeptiert das Gateway nur Routen zu Anbietern, die als lokal gekennzeichnet sind, sowie zu Mock-Anbietern. Es verweigert das Speichern eines Alias mit einer anderen Route.

## Fallback {#fallback}

Bei den folgenden Fehlern versucht das Gateway die nächste Route:

- Der Anbieter antwortet mit dem Status 401, 402, 403 oder 429 oder mit einem Status von 500 bis 599.
- Das Gateway kann keine Verbindung zum Anbieter herstellen.
- Das Gateway kann den Anbieterschlüssel nicht aus seinem Speicher für Geheimnisse lesen.

Nach einem Status 401, 402 oder 403 verwendet das Gateway für die Anfrage nicht noch einmal denselben Anbieterschlüssel. Dasselbe gilt, wenn ein Status 429 darauf hinweist, dass das Kontingent des Kontos ausgeschöpft ist. Nach einem anderen Status 429 oder einem Serverfehler kann es ein anderes Modell mit demselben Schlüssel verwenden.

In den folgenden Fällen versucht es keine andere Route:

- Der Anbieter lehnt die Anfrage mit einem anderen Status ab, etwa 400, 404 oder 422. Das Gateway gibt den Status mit dem Code `upstream_failure` zurück.
- Die Anfrage bezieht sich auf eine gespeicherte Antwort, eine Datei, einen Batch oder ein Video. Sie bleibt an den Anbieterschlüssel gebunden, dem dieses Objekt gehört.
- Die Übertragung der Antwort hat bereits begonnen, selbst wenn nur ein Stream-Kommentar gesendet wurde.
- Das Gateway hat die Anfrage gesendet, aber die Verbindung ist abgebrochen oder das Zeitlimit wurde überschritten. Der Anbieter hat die Arbeit möglicherweise bereits erledigt, sodass eine zweite Anfrage doppelte Kosten verursachen könnte. Der Code lautet `uncertain` oder `timeout`. Siehe [Eine Anfrage mit ungewissem Ausgang abrechnen](/de/guide/gateway/usage#settle).

Wenn alle zulässigen Routen fehlschlagen, erhält die Anwendung den hilfreichsten Fehler in dieser Reihenfolge: ein Ratenlimit, ein Ausfall, ein Konto ohne Guthaben oder Kontingent, eine Ablehnung und ein zurückgewiesener Anbieterschlüssel. Bei einem Ratenlimit oder einem Konto ohne Kontingent gibt `Retry-After` an, wie viele Sekunden es dauert, bis die erste Route wieder verfügbar ist. Wenn für alle Routen lediglich eine solche Wartezeit gilt, antwortet das Gateway mit dem Status 429 und `Retry-After`, ohne einen Anbieter aufzurufen.

Das Anfrageprotokoll zeigt für jeden Versuch den Status, die Dauer und den nächsten Anbieter an.

## Zustand und Wiederherstellung {#health}

Das Gateway zeichnet das Ergebnis jedes echten Versuchs für jeden Anbieter und jedes Modell auf.

- Nach 3 aufeinanderfolgenden Fehlern (Serverfehlern oder Zeitüberschreitungen) gilt das Modell als nicht funktionsfähig. Das Gateway lehnt seine Routen mit dem Grund `provider_unhealthy` ab.
- Nach der Zurückweisung eines Anbieterschlüssels oder der Ausschöpfung eines Kontos [sperrt das Gateway den Schlüssel](#blocked-keys) für einige Zeit. Der Grund lautet `key_unavailable`. Diese Ergebnisse zählen nicht als Fehler des Modells.
- Wenn der Anbieter sein verbleibendes Kontingent in den Antwortheadern meldet, lehnt das Gateway eine Route mit unzureichendem Kontingent bis zum Zeitpunkt der Zurücksetzung ab. Der Grund lautet `quota_exhausted`. Kann das Gateway den Zeitpunkt der Zurücksetzung nicht auslesen, ignoriert es die Kontingentangabe nach einer Minute.

**Ein nicht funktionsfähiges Modell wird nur durch eine erfolgreiche Zustandsprüfung wieder verfügbar.** Der reine Zeitablauf führt nicht zur Wiederherstellung. Ohne Prüfungen bleibt das Modell nicht verfügbar. Zustandsprüfungen sind standardmäßig deaktiviert. Aktivieren Sie sie, bevor Sie einen Alias im Produktivbetrieb verwenden:

1. Fügen Sie `/v1/models` zu den `Operations` des Anbieters hinzu. Die Zustandsprüfung ruft diesen Pfad ab und sucht in der Liste nach der Modell-ID.
2. Legen Sie in der [Konfiguration des Arbeitsbereichs](/de/guide/gateway/configuration) ein Prüfintervall fest. Zeitspannen werden in Nanosekunden angegeben. In diesem Beispiel wird jedes Modell alle 30 Sekunden geprüft:

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

Eine Zustandsprüfung benötigt eine Modellliste im OpenAI-Format mit Bearer-Authentifizierung. Sie verwendet niemals einen Anbieterschlüssel mit einer Einschränkung für `Users` oder `Keys`. Wenn die Richtlinie des Arbeitsbereichs die `CIDRs` einschränkt, muss die Liste `127.0.0.1` enthalten, da die Zustandsprüfung diese Adresse verwendet. Die nativen APIs von Anthropic und Gemini bieten keine solche Liste. Fügen Sie bei diesen Anbietern `/v1/models` nicht hinzu: Die abgelehnte Zustandsprüfung würde die weitere Verwendung des Schlüssels verhindern. Setzen Sie `Failures` stattdessen auf einen hohen Wert, beispielsweise `1000000`.

Wenn ein Modell bereits als nicht funktionsfähig gilt und Sie keine Zustandsprüfungen verwenden können, registrieren Sie denselben Endpunkt als Anbieter mit einem neuen Namen, fügen Sie dessen Schlüssel hinzu und binden Sie die Routen an diesen Anbieter.

### Gesperrte Anbieterschlüssel {#blocked-keys}

Die Antwort eines Anbieters kann dazu führen, dass ein Anbieterschlüssel für alle Anfragen gesperrt wird. `credential.list` zeigt die Ursache unter `Block.Reason` und das Ende der Sperre unter `Block.Until` an:

| Grund          | Antwort des Anbieters                                                                                                                       | Dauer                                                                                                                                          |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                                                                                         | Die vom Anbieter angegebene Zeit. Ohne Angabe eine Minute. Nach jeder weiteren Ablehnung verdoppelt sich die Dauer auf höchstens 1 Stunde.     |
| `unauthorized` | 401                                                                                                                                         | Eine Minute.                                                                                                                                   |
| `exhausted`    | 402 oder 403 bzw. 429 mit einem bekannten Fehlercode für fehlendes Guthaben, ein ausgeschöpftes Kontingent oder ein abgelaufenes Abonnement | Die in `Retry-After` angegebene Zeit. Ohne Angabe 10 Minuten. Nach jeder weiteren Ablehnung verdoppelt sich die Dauer auf höchstens 6 Stunden. |

- Bei einer Zeitangabe des Anbieters setzt das Gateway höchstens 24 Stunden an.
- Mit `Health.KeyCooldown` in der [Konfiguration des Arbeitsbereichs](/de/guide/gateway/configuration) ändern Sie die Dauer von einer Minute. Die erste Sperre mit dem Grund `exhausted` dauert das Zehnfache dieses Werts.
- Ein anderer Status 403 führt nur zur Ablehnung der jeweiligen Anfrage. Er sperrt den Schlüssel nicht.
- Eine erfolgreiche Anfrage beendet die Sperre. Nachdem Sie Guthaben aufgeladen oder ein Abonnement verlängert haben, [speichern Sie den Anbieterschlüssel erneut](/de/guide/gateway/providers#rotate) unter demselben Namen, um die Sperre sofort aufzuheben.

### Zustand anzeigen

Um den Zustand anzuzeigen, öffnen Sie **Anbieter**. Verwenden Sie in der CLI `provider.list`: `Status` hat den Wert `healthy`, `unhealthy`, `stale` (kein Ergebnis in der letzten Stunde) oder `unknown`.

## Nächste Schritte

- [Richtlinien und Budgets](/de/guide/gateway/policies) schränken ein, wer die Routen verwenden darf.
- [Virtuelle Schlüssel](/de/guide/gateway/virtual-keys) gewähren Anwendungen Zugriff.
