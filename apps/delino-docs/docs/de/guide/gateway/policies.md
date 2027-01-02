# Richtlinien und Budgets

Eine Richtlinie schränkt Anfragen ein. Sie kann für den Arbeitsbereich, einen einzelnen virtuellen Schlüssel oder einen einzelnen Kunden gelten. Jede Richtlinie, die für eine Anfrage gilt, muss sie zulassen.

Um eine Richtlinie zu ändern, benötigen Sie die Berechtigung `manage` im Arbeitsbereich.

## Welche Richtlinien gelten

Bei jeder Anfrage prüft das Gateway die folgenden Geltungsbereiche:

1. Die Richtlinie des Arbeitsbereichs.
2. Die Richtlinie des Kunden, sofern die Anfrage einen Kunden angibt.
3. Die Richtlinie und die Obergrenzen des virtuellen Schlüssels.
4. Die Obergrenzen des kurzlebigen Schlüssels und des Agentenlaufs, sofern die Anfrage diese verwendet.
5. Die Limits des Anbieters und des Anbieterschlüssels, die die Route verwendet.

Für Zugriffslisten gilt die Schnittmenge, ein Anbieter muss also in jeder vorhandenen Liste enthalten sein. Jeder Geltungsbereich hat eigene Zähler, und jedes Limit gilt unabhängig von den anderen. Keine Richtlinie kann mehr Zugriff gewähren, als eine andere Richtlinie zulässt.

## Wirksame Richtlinie anzeigen

Öffnen Sie in der Konsole **Richtlinien**. Wählen Sie **Arbeitsbereichsstandard** oder **Wirksam für virtuellen Schlüssel**, oder verwenden Sie **Nach ID suchen**, um eine optionale ID eines virtuellen Schlüssels oder eine Kunden-ID einzugeben (wenn Sie beide Felder leer lassen, wird die Richtlinie des Arbeitsbereichs angezeigt). Die Seite zeigt die Limits, die Zugriffsregeln, die Inhalts- und Toolregeln sowie die geerbten Ebenen an.

Mit der CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>"}' |
  delino-gateway rpc policy.get --input - --json
```

`Inherited` listet die übergeordneten Ebenen auf, `Direct` ist die Richtlinie des Schlüssels und `Effective` ist die Schnittmenge der Zugriffsregeln.

## Richtlinie ersetzen

**Warnung:** `policy.set` ersetzt die gesamte Richtlinie. Für ein Feld, das Sie weglassen, gilt danach keine Einschränkung mehr. Lesen Sie zuerst die aktuelle Richtlinie aus.

Wählen Sie in der Konsole **Richtlinie ersetzen**. Sie können die Richtlinie des Arbeitsbereichs auswählen, indem Sie beide ID-Felder leer lassen, oder entweder eine optionale ID eines virtuellen Schlüssels oder eine Kunden-ID eingeben (nicht beides). Das Formular ist mit den aktuellen Werten der ausgewählten Richtlinie vorbelegt und speichert nur Ihre Änderungen; die übrigen Einstellungen bleiben erhalten. Wenn Sie ein Feld leeren, entfernen Sie dieses Limit oder diese Einschränkung.

- Das Formular **Geführt** enthält das Budget, die Anfragerate, die Anzahl gleichzeitiger Anfragen, die Obergrenzen für Anfragen und Tokens sowie die erlaubten Modelle und Anbieter. Für Budgetfenster, Tokenlimits pro Minute, Netzwerkregeln und andere Einstellungen verwenden Sie **Erweitertes JSON**.
- Das Feld **Inhalts- und Tool-Regeln (JSON)** ist immer leer. Lassen Sie es leer, um die gespeicherten Regeln zu behalten, oder geben Sie `{}` ein, um sie zu entfernen.

Wählen Sie zum Speichern **Ausgewählte Richtlinie ersetzen** und dann **Richtlinie ersetzen**. In Version 0.6.4 und früher liest das Formular die aktuelle Richtlinie nicht und setzt die Einstellungen zurück, die es nicht anzeigt.

Geben Sie in der CLI den Geltungsbereich mit `Key` oder `Customer` an. Ohne diese Angabe ersetzen Sie die Richtlinie des Arbeitsbereichs.

```bash
printf '%s\n' '{
  "Key": "<virtual-key-id>",
  "Limits": {
    "RPM": 60,
    "Concurrency": 5,
    "Windows": [
      {
        "Period": "daily",
        "Amount": 10000000,
        "Reset": "00:00",
        "TimeZone": "UTC",
        "Action": "block",
        "Thresholds": [80, 100]
      }
    ]
  }
}' | delino-gateway rpc policy.set --input -
```

## Limits {#limits}

Null oder ein ausgelassenes Feld bedeutet, dass kein Limit gilt.

| Feld          | Limit                                                                       | Code bei abgelehnter Anfrage                      |
| ------------- | --------------------------------------------------------------------------- | ------------------------------------------------- |
| `RPM`         | Anfragen in den letzten 60 Sekunden.                                        | 429 `rate_limit`                                  |
| `TPM`         | Tokens in den letzten 60 Sekunden, mit einer Schätzung für aktive Anfragen. | 429 `rate_limit`                                  |
| `Concurrency` | Aktive Anfragen. Ein Stream zählt bis zu seinem Ende mit.                   | 429 `capacity`, oder die Anfrage [wartet](#queue) |
| `Requests`    | Anfragen über die gesamte Lebensdauer des Geltungsbereichs.                 | 402 `budget_exhausted`                            |
| `Tokens`      | Tokens über die gesamte Lebensdauer des Geltungsbereichs.                   | 402 `budget_exhausted`                            |
| `Budget`      | Kosten in Mikro-USD über die gesamte Lebensdauer des Geltungsbereichs.      | 402 `budget_exhausted`                            |
| `Windows`     | [Budgets](#budgets) für einen Kalenderzeitraum.                             | 402 `budget_exhausted` bei der Aktion `block`     |

Beträge werden in Mikro-USD angegeben: 1 USD entspricht 1000000 Mikro-USD. Die Zähler für die gesamte Lebensdauer werden nie zurückgesetzt. Um mehr zuzulassen, erhöhen Sie den Wert.

## Kalenderbudgets {#budgets}

Ein Fenster ist ein Budget, das in jedem Zeitraum neu beginnt. Ein Geltungsbereich kann für jeden Wert von `Period` ein Fenster haben.

| Feld         | Wert                                                                                                                                   |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| `Period`     | `daily`, `weekly` oder `monthly`. Eine Woche beginnt am Montag, ein Monat am 1.                                                        |
| `Amount`     | Budget in Mikro-USD. Hier bedeutet null ein Budget von null, kein unbegrenztes Budget.                                                 |
| `Reset`      | Beginn des Zeitraums als Uhrzeit im 24-Stunden-Format `HH:MM`.                                                                         |
| `TimeZone`   | IANA-Zeitzone, z. B. `UTC` oder `Asia/Seoul`.                                                                                          |
| `Action`     | `block` lehnt Anfragen ab. `warn` lässt sie zu und zeichnet lediglich Warnmeldungen auf.                                               |
| `Thresholds` | Prozentwerte von 1 bis 100. Eine Warnmeldung wird aufgezeichnet, sobald die abgerechneten Kosten den jeweiligen Prozentwert erreichen. |

### So wird ein Budget geprüft

Bevor das Gateway eine Anfrage sendet, schätzt es die Kosten und reserviert diesen Betrag. Es lehnt die Anfrage ab, wenn die verbrauchten, reservierten und geschätzten Kosten zusammen das Budget überschreiten. Nach der Antwort ersetzt es die Reservierung durch die tatsächlichen Kosten.

- Die Schätzung geht bei der Eingabe von 4 Byte pro Token aus und berücksichtigt bis zu 256 Ausgabetokens. Eine tatsächliche Antwort kann mehr kosten, sodass die Gesamtkosten das Budget um die Kosten der aktiven Anfragen überschreiten können. Danach werden neue Anfragen abgelehnt.
- Bei einer Anfrage mit ungewissem Ausgang bleibt die Reservierung bestehen, bis Sie [sie abrechnen](/de/guide/gateway/usage#settle).
- Mock-Anfragen sind kostenlos, zählen aber als Anfragen.

Um die Warnmeldungen anzuzeigen, öffnen Sie **Zustand** und dann **Budgetalarme** oder verwenden Sie `budget.alerts`. Die Typen sind `threshold`, `overage` und `unknown_price`. Um eine Benachrichtigung zu erhalten, fügen Sie eine [Warnregel](/de/guide/gateway/monitoring#alerts) hinzu.

## Zugriffsregeln {#access}

`Access` schränkt die Routen ein, die eine Anfrage verwenden kann. Bleibt keine Route übrig, erhält die Anfrage den Status 422 mit dem Code `no_eligible_route`.

| Feld               | Bedeutung                                                                                             |
| ------------------ | ----------------------------------------------------------------------------------------------------- |
| `Providers`        | Zulässige Anbieternamen.                                                                              |
| `Models`           | Zulässige Modell-IDs beim Anbieter, keine Aliasnamen.                                                 |
| `Regions`          | Zulässige Werte für `Region` einer Route.                                                             |
| `MaxRetentionDays` | Höchster zulässiger Wert für `RetentionDays` einer Route. Eine Route ohne diesen Wert wird abgelehnt. |
| `LocalOnly`        | Lässt nur als lokal gekennzeichnete Anbieter und Mock-Anbieter zu.                                    |
| `CIDRs`            | Zulässige Clientnetzwerke, z. B. `["10.0.0.0/8"]`.                                                    |

Eine weggelassene Liste schränkt nichts ein. Eine leere Liste lässt nichts zu.

`CIDRs` prüft die Adresse der direkten Verbindung. Das Gateway liest `X-Forwarded-For` nicht aus. Hinter einem Reverse-Proxy hat jede Anfrage die Adresse des Proxys, filtern Sie Clientnetzwerke daher am Proxy.

```bash
printf '%s\n' '{
  "Access": {"Providers": ["openai"], "MaxRetentionDays": 30},
  "Limits": {"RPM": 600}
}' | delino-gateway rpc policy.set --input -
```

## Inhalts- und Toolregeln {#guard}

`Guard` prüft Anfragen und Antworten.

```json
{
  "Guard": {
    "Rules": [
      { "ID": "email", "Pattern": "[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", "Action": "mask" },
      { "ID": "project-name", "Pattern": "(?i)project aurora", "Action": "block" }
    ],
    "DenyNames": ["delete_file"]
  }
}
```

- `Pattern` ist ein regulärer Ausdruck in Go-Syntax mit einer Länge von bis zu 4096 Byte. Er darf nicht auf eine leere Zeichenfolge passen. Eine Richtlinie kann bis zu 128 Regeln enthalten.
- `mask` ersetzt jeden Treffer durch `[REDACTED]`. `block` lehnt die Anfrage mit dem Status 403 ab.
- `AllowNames` und `DenyNames` vergleichen den Namen eines Tools. `AllowTypes` und `DenyTypes` vergleichen seinen Typ, z. B. `function`. Beim Vergleich wird zwischen Groß- und Kleinschreibung unterschieden. Eine leere Zulassungsliste verbietet alle Tools.
- In Versionen nach 0.7.4 gelten die Versionen und Schreibweisen eines integrierten Tools eines Anbieters als ein Tool. So passt `web_search` in einer Liste auch auf `web_search_20250305` von Anthropic und `web_search_preview` von OpenAI.
- Die Regeln prüfen den Text jedes JSON-Felds. Ein Treffer in einem Feld wie `model`, `name` oder einem ID-Feld blockiert die Anfrage auch bei einer Regel mit der Aktion `mask`.

Für eine Richtlinie mit Inhalts- oder Toolregeln gelten folgende Einschränkungen:

- Das Gateway lehnt Multipart-Uploads, Sprachgenerierung, Datei- und Videodownloads sowie Realtime-Verbindungen ab, da es diese nicht prüfen kann.
- Das Gateway hält Teile eines Streams zurück, bis es sie prüfen kann, der erste Text kann daher später eintreffen.
- Wenn eine Regel eine Antwort blockiert, hat der Anbieter die Arbeit bereits ausgeführt. Die Anfrage erhält den Status `uncertain`, und Sie müssen [ihre Kosten abrechnen](/de/guide/gateway/usage#settle).
- Bei Inhaltsregeln erhält in Versionen nach 0.6.4 eine Anfrage nach Audioausgabe den Status 403, und das Gateway blockiert Antworten, die Audio enthalten, weil es Audio nicht prüfen kann. Eine Richtlinie, die nur Tool-Regeln enthält, behält die Audioausgabe.
- Trifft in Versionen nach 0.6.4 eine `mask`-Regel auf JSON-Toolargumente mit doppelten Schlüsseln oder mehr als 128 Verschachtelungsebenen zu, blockiert das Gateway den Aufruf, statt den Treffer zu maskieren.

Das Gateway führt niemals ein Tool aus. Das Programm, das das Tool ausführt, muss selbst prüfen, ob es das darf. Das Anfrageprotokoll erfasst die Regel-ID und das Ergebnis, aber nicht den Text des Treffers.

## Auf freie Kapazität warten {#queue}

Standardmäßig erhält eine Anfrage, die das Limit `Concurrency` überschreitet, sofort den Status 429. Mit einer Warteschlange wartet sie auf einen freien Platz. Die Warteschlange gilt nur für die Anzahl gleichzeitiger Anfragen, nicht für Ratenlimits oder Budgets.

Richten Sie die Warteschlange in der [Arbeitsbereichskonfiguration](/de/guide/gateway/configuration) ein:

```yaml
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
  Priorities:
    interactive: 10
    batch: 0
```

- `Depth` ist die maximale Anzahl wartender Anfragen im Arbeitsbereich. Die nächste Anfrage erhält 429 `queue_full`.
- Nach Ablauf von `MaxWaitSeconds` erhält eine wartende Anfrage 429 `queue_expired`.
- Eine Anfrage wählt mit dem Header `X-Delino-Gateway-Priority` eine Prioritätsklasse aus. Die Richtlinie ihres virtuellen Schlüssels muss die Klasse in `Priorities` zulassen, z. B. `{"Key":"<virtual-key-id>","Priorities":["interactive"]}`. Andernfalls erhält die Anfrage den Status 403.
- Höhere Zahlen haben Vorrang. Ohne den Header ist die Priorität 0.

## Limits für Ihre Kunden {#customers}

Wenn eine Anwendung viele Kunden bedient, kann sie den Kunden im Header `X-Delino-Gateway-Customer` angeben. Dann wird die Nutzung mit der Kunden-ID erfasst, und es gilt eine Kundenrichtlinie.

1. Erlauben Sie dem virtuellen Schlüssel der Anwendung, Kunden anzugeben. Dieses Feld gehört zur Schlüsselrichtlinie:

   ```bash
   printf '%s\n' '{"Key":"<virtual-key-id>","TrustedCustomer":true}' |
     delino-gateway rpc policy.set --input -
   ```

2. Legen Sie die Limits eines Kunden fest:

   ```bash
   printf '%s\n' '{"Customer":"acme","Limits":{"Budget":5000000}}' |
     delino-gateway rpc policy.set --input -
   ```

Ein Schlüssel ohne `TrustedCustomer` erhält den Status 403, wenn er den Header sendet. Das Gateway prüft nicht, ob der Kunde existiert. Ein Kunde ohne Richtlinie hat keine eigenen Limits.

## Nächste Schritte

- [Anfragen und Monitoring](/de/guide/gateway/monitoring) erklärt, wie Sie Budgetwarnungen versenden.
- [Fehlerbehebung](/de/guide/gateway/troubleshooting) erklärt, warum Anfragen abgelehnt werden.
