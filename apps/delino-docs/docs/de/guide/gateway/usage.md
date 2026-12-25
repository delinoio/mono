# Nutzung und Kosten

Das Gateway erfasst die Token und die Kosten jeder echten Anfrage. Es verwendet diese Daten für Budgets, Berichte und den Vergleich mit den Rechnungen Ihrer Anbieter. Mock-Anfragen werden nicht erfasst.

Beträge werden in Mikro-USD angegeben: 1 USD entspricht 1000000 Mikro-USD. Das Gateway berechnet und vergleicht die Kosten. Es bezahlt weder den Anbieter noch stellt es Ihnen eine Rechnung.

## Kosten anzeigen

Öffnen Sie in der Konsole **Nutzung**. Die Registerkarte **Aufschlüsselung** zeigt die Gesamtkosten, die Token und die Anfragen für einen Zeitraum sowie den Anteil jeder Gruppe. Die Registerkarte **Nutzungsdatensätze** zeigt für jede Anfrage eine Zeile. Die Zeitangaben beziehen sich auf Ihre lokale Zeitzone.

In der CLI gibt `usage.get` die Gesamtwerte und `usage.list` die Datensätze zurück:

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

`GroupBy` akzeptiert `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` und `tag:<name>`. Beispielsweise gruppiert `tag:project` nach dem Label `project` im [Header `X-Delino-Gateway-Tags`](/de/guide/gateway/applications#labels). Datensätze ohne Wert befinden sich in der Gruppe mit leerem Namen. Die Konsole zeigt sie als `unknown` an.

Diese Filter funktionieren bei beiden Aktionen: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` und `Tags`. `Tags` ist ein Objekt. Ein Datensatz muss alle darin angegebenen Werte aufweisen.

## So werden die Kosten berechnet {#basis}

Das Gateway verwendet den Preis, der zum Zeitpunkt der Anfrage galt. Eine spätere Preisänderung wirkt sich nicht auf alte Datensätze aus. Das Feld `Basis` eines Datensatzes gibt an, wie der Betrag ermittelt wurde:

| Basis       | Bedeutung                                                                                                                     |
| ----------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `measured`  | Vom Anbieter gemeldete Tokenzahlen, multipliziert mit dem Preis der Route.                                                    |
| `provider`  | Der Anbieter hat die Kosten gemeldet, wie etwa OpenRouter, oder eine Person hat die Anfrage abgerechnet.                      |
| `estimated` | Der Anbieter hat keine Tokenzahlen gemeldet. Das Gateway hat seine eigene Schätzung vor der Anfrage verwendet.                |
| `free`      | Die Route ist kostenlos.                                                                                                      |
| `unknown`   | Der Preis oder eine Mengenangabe fehlt. `Unpriced` zählt diese Anfragen. Ihre Kosten sind nicht in der Gesamtsumme enthalten. |

Eine Schätzung geht von 4 Byte pro Eingabetoken und maximal 256 Ausgabetoken aus. Bei einer langen Antwort kann sie daher viel zu niedrig ausfallen. OpenAI-kompatible Streams melden Tokenzahlen nur, wenn diese in der Anfrage angefordert werden. Senden Sie dieses Feld bei jeder Streaming-Chat-Anfrage mit:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

Die Eingabe- und Ausgabezahlen umfassen auch zwischengespeicherte Token und Reasoning-Token. Wenn für eine Route kein `CachedUSD` oder `ReasoningUSD` festgelegt ist, verwendet das Gateway für die jeweiligen Token den normalen Preis.

## Eine Anfrage mit unklaren Kosten abrechnen {#settle}

Eine Anfrage gilt als nicht abgerechnet, wenn das Gateway ihre endgültigen Kosten nicht kennt. Mögliche Ursachen sind ein Verbindungsabbruch, eine Zeitüberschreitung nach dem Senden der Anfrage, ein abgebrochener Stream, eine blockierte Antwort oder ein gestoppter Gateway-Prozess. Der Status lautet `uncertain`, und die Reservierung für die Anfrage bleibt in allen Budgets bestehen.

1. Öffnen Sie in der Konsole **Anfragen** und wählen Sie den Filter **Nicht abgerechnet**. Mit der CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Suchen Sie die Anfrage in den Nutzungsdatensätzen des Anbieters. Gehen Sie nicht davon aus, dass eine fehlgeschlagene Anfrage keine Kosten verursacht hat.
3. Wählen Sie unter **Nutzung** die Option **Anfrage abrechnen**. Geben Sie die Anfrage-ID und den überprüften Rechnungsbetrag in USD ein. In der CLI ist `ChargeUSD` eine Dezimalzahl als Zeichenfolge. `Input` und `Output` sind optionale Tokenzahlen:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

Der Status ändert sich in `reconciled`. Die Kosten werden dem Budgetzeitraum zugerechnet, in dem die Anfrage begonnen hat. Geben Sie `0` nur ein, wenn der Anbieter bestätigt, dass er nichts berechnet hat.

## Mit einer Anbieterrechnung vergleichen {#statements}

Eine Abrechnung gibt den Betrag an, den ein Anbieter einem Konto für einen Zeitraum in Rechnung gestellt hat. Das Gateway zeigt die Differenz zwischen diesem Betrag und seinen eigenen Aufzeichnungen an.

1. Ermitteln Sie den Namen des Kontos: Öffnen Sie die Registerkarte **Nutzungsdatensätze** oder verwenden Sie `usage.list`. Der Wert hat das Format `<provider>/<account>`. Wenn für den Anbieterschlüssel kein `Account` festgelegt ist, ist der zweite Teil der Name des Schlüssels.
2. Wählen Sie auf der Registerkarte **Rechnungsabgleich** die Option **Abrechnung eingeben**. Mit der CLI:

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

3. Um den Vergleich erneut anzuzeigen, wählen Sie **Abrechnung vergleichen** oder verwenden Sie `billing.get` mit demselben Konto, demselben Anbieter, demselben Zeitraum und derselben Währung.

`DeltaMicroUSD` ist der Abrechnungsbetrag abzüglich des vom Gateway ermittelten Betrags. Wenn die Differenz positiv ist, suchen Sie nach Anfragen, die nicht über das Gateway liefen, nach Anfragen ohne Preisangabe und nach falschen Preisen. Die einzige unterstützte Währung ist `USD`.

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
| `Project`         | Die OpenAI-Projekt-ID. Verwenden Sie ein Projekt, das ausschließlich von diesem Konto genutzt wird.                                  |
| `TokenEnv`        | Name der Umgebungsvariablen mit einem OpenAI-Administratorschlüssel. Der Name muss mit `STORE_` beginnen.                            |
| `Days`            | Anzahl der vollständigen UTC-Tage, für die Kosten abgerufen werden, von 1 bis 31. `USAGE_TTL` muss mindestens einen Tag länger sein. |
| `IntervalMinutes` | Mindestabstand zwischen zwei Abrufen für denselben Tag in Minuten, von 15 bis 1440.                                                  |

Alle Personen mit der Berechtigung `view` im Arbeitsbereich können die Kosten des gesamten Projekts sehen.

Für einen einzelnen UTC-Tag gibt `billing.get` auch `Sync` zurück. `Sync.Failed` ist `true`, solange seit dem letzten Versuch kein Abruf erfolgreich war. Die letzte korrekte Abrechnung bleibt dann erhalten. Ein späterer Abruf kann eine Abrechnung ersetzen, die Sie für denselben Tag eingegeben haben.

## Aufbewahrung

Das Gateway bewahrt Nutzungsdatensätze 365 Tage und Anfragedetails 30 Tage lang auf. Nicht abgerechnete Anfragen bleiben erhalten, bis Sie sie abrechnen. Mit den Einstellungen [`USAGE_TTL` und `REQUEST_TTL`](/de/guide/gateway/settings) können Sie diese Fristen ändern.

## Nächste Schritte

- Mit [Richtlinien und Budgets](/de/guide/gateway/policies) stoppen Sie Anfragen, wenn ein Budget ausgeschöpft ist.
- Unter [Anfragen und Überwachung](/de/guide/gateway/monitoring) richten Sie eine Benachrichtigung ein, die gesendet wird, bevor ein Budget ausgeschöpft ist.
