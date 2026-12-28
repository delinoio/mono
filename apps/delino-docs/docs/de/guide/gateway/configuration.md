# Arbeitsbereichskonfiguration

Alle Anbieter, Aliasse und Richtlinien eines Arbeitsbereichs bilden zusammen ein Konfigurationsdokument. Sie können es als YAML exportieren, Änderungen vor dem Anwenden prüfen und zu einer früheren Revision zurückkehren. Einige Einstellungen sind nur in diesem Dokument verfügbar.

Das Dokument enthält keine Secrets. Anbieterschlüssel und virtuelle Schlüssel sind nicht darin enthalten.

## Konfiguration in der Konsole ändern

1. Öffnen Sie **Konfiguration**. Die Karte **Deklarative Arbeitsbereichs-YAML** zeigt das aktuelle Dokument. Wählen Sie **YAML kopieren** und bearbeiten Sie den Text in Ihrem Editor.
2. Wählen Sie **YAML-Vorschau**, fügen Sie den Text ein und wählen Sie erneut **YAML-Vorschau**. Das Gateway prüft das Dokument und listet die geänderten Pfade auf.
3. Prüfen Sie jeden Pfad. Wählen Sie dann **Revision anwenden**.

Zum Anwenden und Zurücksetzen benötigen Sie die Berechtigungen `manage` und `manage_keys`.

**Warnung:** Die YAML-Datei ersetzt die gesamte Konfiguration. Anbieter und Aliasse, die im Text fehlen, werden gelöscht.

## Konfiguration mit der CLI ändern

Sie benötigen `jq`. JSON ist gültiges YAML, daher können Sie die Ausgabe von `config.get` direkt bearbeiten.

1. Speichern Sie die aktuelle Konfiguration und bearbeiten Sie die Datei:

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. Zeigen Sie eine Vorschau der Änderung an:

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. Wenden Sie dieselbe Datei mit der Bestätigung aus der Vorschau an:

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

Wenn sich die Datei oder die aktive Konfiguration seit der Vorschau geändert hat, lehnt das Gateway die Bestätigung mit dem Code `failed_precondition` ab. Erstellen Sie eine neue Vorschau.

## Beispiel

Dieses Dokument enthält einen Mock-Anbieter, einen Alias, ein Tagesbudget von 10 USD und eine Warteschlange:

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

Für das Dokument gelten diese Regeln:

- Es ist ein einziges YAML-Mapping von bis zu 1 MiB, ohne Anker, Aliasse, benutzerdefinierte Tags oder doppelte Namen.
- Der Wert von `Name` eines Anbieters oder Alias muss mit seinem Schlüssel übereinstimmen.
- Unbekannte Felder und Felder, deren Name auf ein Secret hindeutet, wie `api_key`, werden abgelehnt.
- Sie können einen Anbieter mit einem Anbieterschlüssel weder entfernen noch seine `BaseURL` ändern. Widerrufen Sie zuerst den Schlüssel.

## Einstellungen des Arbeitsbereichs {#settings}

| Einstellung                    | Standardwert | Bedeutung                                                                                                                                                                                                       |
| ------------------------------ | ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | Keine        | [Anbieter](/de/guide/gateway/providers#fields) nach Name.                                                                                                                                                       |
| `Aliases`                      | Keine        | [Aliasse](/de/guide/gateway/routing#route-fields) nach Name.                                                                                                                                                    |
| `Pools`                        | Keine        | [Pools aus eigenen Konten](/de/guide/gateway/account-pools#pool) nach Name. Den Pool einer anderen Person können Sie weder hinzufügen noch ändern.                                                              |
| `DefaultAlias`                 | Keiner       | Alias für Anfragen [ohne Modell](/de/guide/gateway/inference-api#model).                                                                                                                                        |
| `Policy`                       | Keine        | [Richtlinie](/de/guide/gateway/policies) des Arbeitsbereichs.                                                                                                                                                   |
| `Keys`, `Customers`            | Keine        | Richtlinien nach ID des virtuellen Schlüssels und nach Kunden-ID.                                                                                                                                               |
| `Queue`                        | Aus          | [Warteschlange](/de/guide/gateway/policies#queue) für Anfragen, die das Limit für gleichzeitige Anfragen überschreiten.                                                                                         |
| `Health.Failures`              | 3            | Anzahl aufeinanderfolgender Fehler, nach denen ein Modell als [nicht funktionsfähig](/de/guide/gateway/routing#health) gilt.                                                                                    |
| `Health.Recoveries`            | 1            | Anzahl aufeinanderfolgender Erfolge, nach denen das Modell wieder als funktionsfähig gilt.                                                                                                                      |
| `Health.ProbeInterval`         | 0 (aus)      | Zeit zwischen Prüfungen in Nanosekunden.                                                                                                                                                                        |
| `Health.KeyCooldown`           | 1 Minute     | Basisdauer der Sperre eines [gesperrten Anbieterschlüssels](/de/guide/gateway/routing#blocked-keys) und der Wartezeit eines [nicht funktionsfähigen Modells](/de/guide/gateway/routing#health) in Nanosekunden. |
| `TimeoutSeconds`               | 120          | Zeitlimit für eine Anfrage einschließlich aller Versuche. Jede Route hat zusätzlich [ihr eigenes Limit](/de/guide/gateway/inference-api#limits).                                                                |
| `FirstSeconds`                 | 0 (aus)      | Maximale Zeit bis zur ersten Ausgabe eines Versuchs.                                                                                                                                                            |
| `IdleSeconds`                  | 0 (aus)      | Maximale Zeit zwischen zwei Ausgaben eines Streams.                                                                                                                                                             |
| `StoreResults`, `CacheSeconds` | Aus          | [Ergebnis-Cache](#cache).                                                                                                                                                                                       |
| `ResourceSeconds`              | 0 (aus)      | Maximale Zugriffsdauer für [Dateien, Batches, Videos und gespeicherte Antworten](/de/guide/gateway/inference-api#resources).                                                                                    |
| `ShadowAlias`, `ShadowPercent` | Aus          | [Schattenverkehr](#shadow).                                                                                                                                                                                     |
| `AllowUnknownPrice`            | `false`      | Erlaubt Routen ohne Preis. Budgets können diese Anfragen erst berücksichtigen, wenn Sie sie [abrechnen](/de/guide/gateway/usage#settle).                                                                        |

Die Konsole und die CLI bieten keine andere Möglichkeit, `DefaultAlias`, `Queue`, `Health`, die Zeitlimits, den Cache und den Schattenverkehr einzustellen. Legen Sie diese Einstellungen in diesem Dokument fest.

## Verlauf und Zurücksetzen {#rollback}

`config.apply` und das Zurücksetzen fügen jeweils eine Revision hinzu. Änderungen über die Formulare der Konsole oder über Aktionen wie `alias.set` tun das nicht. Wenn Sie einen vollständigen Verlauf benötigen, nehmen Sie alle Änderungen über das Dokument vor.

Öffnen Sie in der Konsole die Registerkarte **Revisionen & Rollback**, wählen Sie in der Zeile einer Revision **Rollback-Vorschau**, prüfen Sie die Änderungen und wählen Sie **Konfiguration zurücksetzen**. Mit der CLI:

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

Beim Zurücksetzen wird eine neue Revision mit dem alten Inhalt hinzugefügt. Das Zurücksetzen schlägt fehl, wenn der alte Inhalt nicht mehr passt, etwa weil ein benötigter Anbieterschlüssel widerrufen wurde.

## Import aus LiteLLM {#litellm}

Das Gateway kann die Modellliste einer LiteLLM-Konfiguration lesen und Routen vorschlagen. Dabei ändert es nichts.

1. Erstellen Sie eine Kopie der LiteLLM-Datei und entfernen Sie die Secrets.
2. Öffnen Sie unter **Konfiguration** die Registerkarte **Import & Backups** und wählen Sie **LiteLLM-Import prüfen**. Mit der CLI:

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. Prüfen Sie `Routes` und `Warnings`. Der Import liest `model_name`, `model`, `api_base`, `custom_llm_provider` und `fallbacks`. Die übrigen Einstellungen werden aufgelistet, aber nicht konvertiert.
4. Fügen Sie die Anbieter, die Anbieterschlüssel und die Preise hinzu. Binden Sie dann die Aliasse.

## Ergebnis-Cache {#cache}

Der Cache kann eine identische Anfrage ohne Aufruf beim Anbieter beantworten. Er ist standardmäßig deaktiviert, da er Antworten speichert. Die gespeicherten Daten werden mit dem Installationsschlüssel verschlüsselt.

1. Legen Sie in der Arbeitsbereichskonfiguration `StoreResults: true` und einen positiven Wert für `CacheSeconds` fest.
2. Legen Sie für jede Route, die den Cache verwenden darf, eine `Version` fest.

Eine Antwort wird nur gespeichert, wenn beide folgenden Bedingungen erfüllt sind:

- Die Operation ist `/v1/chat/completions` oder `/v1/embeddings`, jeweils ohne Streaming.
- Die Anfrage war erfolgreich und ist keine Schattenanfrage.

Ein Cache-Treffer setzt denselben Anfrageinhalt, denselben virtuellen Schlüssel, denselben Kunden, denselben Lauf, dieselben Labels, dieselbe Route und eine unveränderte Konfiguration voraus. Die Antwort enthält den Header `X-Delino-Gateway-Cache: hit`. Ein Treffer verursacht keine Kosten, zählt aber bei den Limits als Anfrage.

Jede Änderung der Konfiguration leert den Cache. Um ihn manuell zu leeren, wählen Sie unter **Richtlinien** die Option **Cache leeren** oder verwenden Sie `cache.invalidate`.

## Schattenverkehr {#shadow}

Beim Schattenverkehr wird eine Kopie eines Teils der Anfragen an einen zweiten Alias gesendet, um Modelle anhand realer Eingaben zu vergleichen. Die Anwendung erhält nur die Antwort des ersten Alias.

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**Warnung:** Schattenanfragen sind echte Anfragen. Der Anbieter stellt sie in Rechnung und sie werden auf die Limits des virtuellen Schlüssels und des Arbeitsbereichs angerechnet. Der zweite Anbieter sieht die Eingaben Ihrer Nutzer.

Das Gateway kopiert nur Textchats an `/v1/chat/completions` ohne Tools, Bilder, Websuche oder gespeicherte Antworten. Entweder müssen beide Aliasse echt oder beide Mock-Aliasse sein.

Um die Ergebnisse zu vergleichen, öffnen Sie **Anfragen** und dann **Shadow-Vergleich** oder verwenden Sie `shadow.compare` mit den optionalen Zeitangaben `From` und `To`. Das Ergebnis enthält für beide Gruppen die Anzahl der Anfragen, die Erfolgsquote, die durchschnittliche Dauer, die Tokenanzahl und die Kosten. Es bewertet nicht die Qualität der Antworten, und die Schattenantworten werden nicht gespeichert.

## Nächste Schritte

- [Sicherung und Upgrade](/de/guide/gateway/backup-upgrade) erklärt, wie Sie die Konfiguration zusammen mit den Nutzungsdaten sichern.
