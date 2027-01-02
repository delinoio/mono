# Nutzung und Kosten

Das Gateway erfasst die Token und die Kosten jeder echten Anfrage. Es verwendet diese Datensätze für Budgets, Berichte und den Abgleich mit den Rechnungen Ihrer Anbieter. Mock-Anfragen werden nicht erfasst.

Beträge werden in Mikro-USD angegeben: 1 USD entspricht 1000000 Mikro-USD. Das Gateway berechnet und vergleicht die Kosten. Es bezahlt weder den Anbieter noch stellt es Ihnen Rechnungen aus.

## Kosten anzeigen

Öffnen Sie in der Konsole **Nutzung**. Die Registerkarte **Aufschlüsselung** zeigt die Gesamtkosten, die Tokens und die Anfragen für einen Zeitraum sowie den Anteil jeder Gruppe. Die Registerkarte **Nutzungseinträge** zeigt für jede Anfrage eine Zeile. Die Zeitangaben entsprechen Ihrer lokalen Zeitzone.

In **Aufschlüsselung** zeigt eine Gruppe, deren Anfragen alle die Basis `unknown` haben, **Ohne Preis** statt `$0.00` an. Eine Gruppe mit gemischten Anfragen ohne und mit Preis sowie **Gesamtausgaben**, sobald mindestens eine Anfrage keinen Preis hat, werden als unvollständig markiert. In **Anfragen** zeigt der Anfrage-Trace **Nicht abgerechnet** statt eines Kostenbetrags an, bis die Anfrage abgerechnet ist.

In der CLI gibt `usage.get` die Summen und `usage.list` die Datensätze zurück:

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

`From` ist einschließlich und `To` ausschließlich. Sie benötigen die Berechtigung `view`.

### Gruppieren und filtern {#group}

`GroupBy` akzeptiert `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` und `tag:<name>`. Beispielsweise gruppiert `tag:project` nach dem Label `project` des [Headers `X-Delino-Gateway-Tags`](/de/guide/gateway/applications#labels). Datensätze ohne Wert gehören zur Gruppe mit leerem Namen. Die Konsole zeigt sie als **Nicht erfasst** an.

Diese Filter funktionieren mit beiden Aktionen: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` und `Tags`. `Tags` ist ein Objekt, und ein Datensatz muss alle darin angegebenen Werte enthalten.

## So werden die Kosten berechnet {#basis}

Das Gateway verwendet den Preis, der zum Zeitpunkt der Anfrage galt. Eine spätere Preisänderung wirkt sich nicht auf ältere Datensätze aus. Das Feld `Basis` eines Datensatzes gibt an, woher der Betrag stammt:

| Basis       | Bedeutung                                                                                                                                             |
| ----------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `measured`  | Vom Anbieter gemeldete Tokenzahlen, multipliziert mit dem Preis der Route.                                                                            |
| `provider`  | Der Anbieter hat die Kosten gemeldet, wie es etwa OpenRouter tut, oder eine Person hat die Anfrage abgerechnet.                                       |
| `estimated` | Der Anbieter hat für eine Antwort, die kein Stream ist, keine Tokenzahlen gemeldet. Das Gateway hat seine eigene Schätzung vor der Anfrage verwendet. |
| `free`      | Die Route ist kostenlos.                                                                                                                              |
| `unknown`   | Der Preis oder eine Mengenangabe fehlt. `Unpriced` zählt diese Anfragen. Ihre Kosten sind nicht in der Gesamtsumme enthalten.                         |

Für die Eingabe verwendet die Schätzung den Routenwert `BytesPerToken` (standardmäßig 4 Byte pro Token). Für die Ausgabe gilt der kleinere Wert aus `ExpectedOutput` der Route (standardmäßig 256 Token) und dem Ausgabelimit der Operation, das sich bei unterstützten Operationen in der Anfrage festlegen lässt. Bei einer langen Antwort kann die Schätzung viel zu niedrig ausfallen. OpenAI-kompatible Streams melden Tokenzahlen nur, wenn sie in der Anfrage angefordert werden. Senden Sie dieses Feld bei jeder Streaming-Chat-Anfrage mit:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

In Versionen nach 0.6.4 schätzt das Gateway einen abgeschlossenen Stream ohne gemeldete Tokenzahlen nicht. Sofern die Route nicht kostenlos ist, bleibt die Anfrage [nicht abgerechnet](#settle), und ihre Basis ist `unknown`, bis Sie sie abrechnen. Bei JSON-Array-Streams von Gemini `:streamGenerateContent` rechnet das Gateway die Nutzung anhand der letzten kumulativen `usageMetadata`-Zusammenfassung ab, wenn das Array mit einem Abschluss- oder Blockierungsgrund endet und kein Fehlerelement enthält.

Die Eingabe- und Ausgabezahlen enthalten auch zwischengespeicherte Tokens und Reasoning-Tokens. `CacheWrite` zählt die Token, die der Anbieter in seinen Cache geschrieben hat. Wenn weder die Route noch der [Modellkatalog](/de/guide/gateway/providers#models) `CachedUSD` oder `CacheWriteUSD` enthält, verwendet das Gateway für diese Tokens den normalen Eingabepreis. [Cache-Schreibvorgänge von Anthropic](/de/guide/gateway/routing#price-tiers) sind eine Ausnahme: Sie kosten je nach Laufzeit mehr. Ohne `ReasoningUSD` verwendet es den Ausgabepreis.

Bei einem Abonnement sind die Kosten der Wert der Nutzung zu Listenpreisen und keine Forderung des Anbieters. [Pools aus eigenen Konten](/de/guide/gateway/account-pools#usage) zeigt, wie Sie diesen Wert mit der Tarifgebühr vergleichen.

## Eine Anfrage mit ungewissen Kosten abrechnen {#settle}

Eine Anfrage ist nicht abgerechnet, wenn das Gateway ihre endgültigen Kosten nicht kennt. Mögliche Ursachen sind ein Verbindungsabbruch, eine Zeitüberschreitung nach dem Senden der Anfrage, ein abgebrochener Stream, eine blockierte Antwort oder ein gestoppter Gateway-Prozess. Bei diesen Ursachen lautet der Status `uncertain`. In Versionen nach 0.6.4 sind auch ein abgeschlossener Stream ohne Tokenzahlen auf einer kostenpflichtigen Route und ein [Batch](/de/guide/gateway/inference-api#resources), dessen Nutzung noch nicht erfasst ist, nicht abgerechnet, obwohl die Anfrage nicht fehlgeschlagen ist. In Versionen nach 0.7.4 ist auch eine [Hintergrundantwort](/de/guide/gateway/inference-api#resources) auf einer kostenpflichtigen Route nicht abgerechnet, bis ein Abruf oder ein Abbruch ihre Nutzung meldet. Eine nicht abgerechnete Anfrage behält ihre Reservierung in allen Budgets.

1. Öffnen Sie in der Konsole **Anfragen** und wählen Sie den Filter **Nicht abgerechnet** aus. Mit der CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Suchen Sie die Anfrage in den Nutzungsdatensätzen des Anbieters. Gehen Sie nicht davon aus, dass eine abgebrochene Anfrage keine Kosten verursacht hat.
3. Wählen Sie unter **Nutzung** die Option **Anfrage abrechnen** aus. Geben Sie die Anfrage-ID und den geprüften Rechnungsbetrag in USD ein. In der CLI ist `ChargeUSD` eine Zeichenfolge mit einer Dezimalzahl. `Input` und `Output` sind optionale Tokenzahlen:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

Der Status ändert sich in `reconciled`. Die Kosten werden dem Budgetzeitraum zugerechnet, in dem die Anfrage begann. Geben Sie `0` nur ein, wenn der Anbieter bestätigt, dass er nichts berechnet hat.

## Mit einer Anbieterrechnung abgleichen {#statements}

Eine Abrechnung ist der Betrag, den ein Anbieter einem Konto für einen bestimmten Zeitraum berechnet hat. Das Gateway zeigt die Differenz zwischen diesem Betrag und seinen eigenen Aufzeichnungen an.

1. Um den Namen des Kontos zu finden, öffnen Sie die Registerkarte **Nutzungseinträge** oder verwenden Sie `usage.list`. Der Wert hat das Format `<provider>/<account>`. Wenn für den Anbieterschlüssel kein `Account` angegeben ist, ist der zweite Teil der Name des Schlüssels.
2. Wählen Sie auf der Registerkarte **Rechnungsabgleich** die Option **Abrechnung eingeben** aus. Mit der CLI:

   ```bash
   printf '%s\n' '{
     "Account": "openai/service",
     "Provider": "openai",
     "From": "2027-01-01T00:00:00Z",
     "To": "2027-02-01T00:00:00Z",
     "Currency": "USD",
     "MicroUSD": 125000000
   }' | delino-gateway rpc billing.set --input - --json |
     jq '{MicroUSD, DeltaMicroUSD, Unpriced}'
   ```

3. Um den Vergleich erneut anzuzeigen, wählen Sie **Abrechnung vergleichen** aus oder verwenden Sie `billing.get` mit demselben Konto, Anbieter, Zeitraum und derselben Währung.

`DeltaMicroUSD` ist der Abrechnungsbetrag abzüglich des vom Gateway ermittelten Betrags. Ist die Differenz positiv, suchen Sie nach Anfragen, die nicht über das Gateway liefen, nach Anfragen ohne Preisangabe und nach falschen Preisen. Die einzige Währung ist `USD`.

### OpenAI-Kosten täglich importieren {#openai-billing}

Das Gateway kann die täglichen Kosten eines OpenAI-Projekts abrufen und als Abrechnungen eintragen. Der Betreiber legt `OPENAI_BILLING` für jeden Gateway-Prozess fest:

```json
[
  {
    "Workspace": "<workspace-id>",
    "Provider": "openai",
    "Account": "service",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

| Feld              | Wert                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `Provider`        | Ein Anbieter des Arbeitsbereichs mit der Basis-URL `https://api.openai.com`.                                                         |
| `Account`         | Der Wert von `Account` des Anbieterschlüssels oder der Name des Schlüssels.                                                          |
| `Project`         | Die OpenAI-Projekt-ID. Verwenden Sie ein Projekt, das nur dieses Konto nutzt.                                                        |
| `TokenEnv`        | Name der Umgebungsvariablen mit einem OpenAI-Administratorschlüssel. Der Name muss mit `STORE_` beginnen.                            |
| `Days`            | Anzahl der vollständigen UTC-Tage, für die Kosten abgerufen werden, von 1 bis 31. `USAGE_TTL` muss mindestens einen Tag länger sein. |
| `IntervalMinutes` | Mindestzeit zwischen zwei Abrufen für denselben Tag in Minuten, von 15 bis 1440.                                                     |

Alle Personen mit der Berechtigung `view` im Arbeitsbereich können die Kosten des gesamten Projekts sehen.

Bei der Abfrage eines einzelnen UTC-Tages gibt `billing.get` auch `Sync` zurück. `Sync.Failed` ist `true`, solange seit dem letzten Versuch kein Abruf erfolgreich war. Die letzte korrekte Abrechnung bleibt dann erhalten. Ein späterer Abruf kann eine Abrechnung ersetzen, die Sie für denselben Tag eingegeben haben.

## Aufbewahrung

Das Gateway bewahrt Nutzungsdatensätze 365 Tage und Anfragedetails 30 Tage lang auf. Nicht abgerechnete Anfragen bleiben erhalten, bis Sie sie abrechnen. Mit den Einstellungen [`USAGE_TTL` und `REQUEST_TTL`](/de/guide/gateway/settings) ändern Sie diese Fristen.

## Nächste Schritte

- [Richtlinien und Budgets](/de/guide/gateway/policies) erklärt, wie Sie Anfragen beim Erreichen eines Budgets stoppen.
- [Anfragen und Monitoring](/de/guide/gateway/monitoring) erklärt, wie Sie eine Benachrichtigung senden, bevor ein Budget aufgebraucht ist.
