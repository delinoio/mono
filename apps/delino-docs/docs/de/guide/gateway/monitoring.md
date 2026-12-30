# Anfragen und Monitoring

Das Gateway zeichnet auf, wie es jede Anfrage verarbeitet hat, in welchem Zustand jedes Modell ist und welche Verwaltungsvorgänge es gab. Es kann Warnmeldungen an Ihre Systeme senden. Den Text einer Anfrage speichert es in diesen Aufzeichnungen nie.

## Eine Anfrage untersuchen

Öffnen Sie in der Konsole **Anfragen**. Die Liste bietet die Filter **Alle**, **Fehlgeschlagen**, **Nicht abgerechnet** und **Aus Cache**. Wählen Sie eine Anfrage aus, um die einzelnen Versuche anzuzeigen. Um eine Anfrage aus dem Protokoll einer Anwendung zu öffnen, wählen Sie **Nach ID suchen** und geben Sie die zugehörige `X-Request-ID` ein.

Mit der CLI:

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| Feld                         | Bedeutung                                                                                           |
| ---------------------------- | --------------------------------------------------------------------------------------------------- |
| `Alias`, `Provider`, `Model` | Der angeforderte Name und die ausgewählte Route.                                                    |
| `Status`                     | Siehe nächste Tabelle.                                                                              |
| `Attempts`                   | Jeder Versuch mit Anbieterschlüssel, Status, Code, Dauer und nächstem Anbieter.                     |
| `Attempts[].Reason`          | Grund für die Auswahl der Route: `eligible`, `session` oder der Name einer Routingregel.            |
| `Events`                     | Inhalts- und Toolregeln, die etwas maskiert oder blockiert haben.                                   |
| `Estimated`, `MicroUSD`      | Die geschätzten und die abgerechneten Kosten in Mikro-US-Dollar.                                    |
| `FirstMS`, `DurationMS`      | Zeit bis zur ersten Ausgabe und Gesamtdauer.                                                        |
| `Hit`, `Shadow`, `Mock`      | Ob die Antwort aus dem Cache stammt, die Anfrage eine Schattenkopie oder der Anbieter ein Mock ist. |

| Status                 | Bedeutung                                                                                 |
| ---------------------- | ----------------------------------------------------------------------------------------- |
| `queued`, `running`    | Die Anfrage wartet auf freie Kapazität oder wird verarbeitet.                             |
| `completed`            | Der Anbieter hat geantwortet.                                                             |
| `failed`               | Alle zulässigen Versuche sind fehlgeschlagen.                                             |
| `denied`               | Das Gateway hat die Anfrage abgelehnt. Kein Anbieter hat sie erhalten.                    |
| `cancelled`, `expired` | Die Anfrage hat die Warteschlange ohne einen Versuch verlassen.                           |
| `uncertain`            | Das Ergebnis ist unbekannt. [Rechnen Sie die Anfrage ab](/de/guide/gateway/usage#settle). |
| `reconciled`           | Jemand hat eine Anfrage mit unbekanntem Ergebnis abgerechnet.                             |

Eine abgelehnte Anfrage zeigt nicht an, warum die einzelnen Routen abgelehnt wurden. [Simulieren](/de/guide/gateway/routing#simulate) Sie dieselbe Anfrage, um die Gründe zu sehen. Eine Anfrage mit einem unbekannten virtuellen Schlüssel oder einem ungültigen Format erscheint nicht in der Liste.

## Den Zustand der Modelle überwachen

Öffnen Sie **Zustand**. Auf der Registerkarte **Dienstzustand** sehen Sie für jede Kombination aus Anbieter und Modell mit echtem Datenverkehr in den letzten 30 Tagen eine Zeile mit der täglichen Verfügbarkeit und den Vorfällen. Verwenden Sie in der CLI `status.get`.

| Zustand    | Bedeutung                                                     |
| ---------- | ------------------------------------------------------------- |
| `healthy`  | Die letzte Anfrage war erfolgreich.                           |
| `degraded` | Die letzte Anfrage ist fehlgeschlagen. Ein Vorfall ist offen. |
| `stale`    | In der letzten Stunde gab es keine Anfrage.                   |

Nur Serverfehler, Verbindungsabbrüche und Zeitüberschreitungen zählen hier als Fehler. Eine abgelehnte Anfrage oder ein Problem mit dem Anbieterschlüssel zählt nicht als Fehler.

Die Seite **Zustand** zeigt die Ergebnisse echter Anfragen. Ob das Gateway eine Route nicht mehr verwendet, entscheidet es nach anderen Regeln. Siehe [Zustand und Wiederherstellung](/de/guide/gateway/routing#health). Diesen Zustand sehen Sie unter **Anbieter**.

## Warnmeldungen an einen Webhook senden {#alerts}

1. Der Betreiber registriert das Ziel in der [Einstellung `WEBHOOKS`](/de/guide/gateway/settings#webhooks).
2. Wählen Sie unter **Zustand** die Option **+ Monitoring konfigurieren** und geben Sie die Regeln als JSON ein. Mit der CLI:

   ```bash
   printf '%s\n' '{
     "Rules": [
       {"Name": "budget 80", "Kind": "budget", "Threshold": 80, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "provider down", "Kind": "incident", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "retirement", "Kind": "retirement", "Threshold": 30, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "cost spike", "Kind": "anomaly", "Dimension": "key", "Metric": "cost", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5}
     ],
     "Publish": []
   }' | delino-gateway rpc monitor.configure --input -
   ```

Dieser Vorgang ersetzt alle Regeln und alle öffentlichen Statuseinträge. Lesen Sie diese zuerst mit `monitor.get` aus. Sie benötigen die Berechtigung `manage`.

| Art          | `Threshold`                                                                                                                                          |
| ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `budget`     | Prozentsatz eines Budgets, höchstens 100. Er gilt für jedes Budget und jedes Budgetfenster.                                                          |
| `incident`   | Anzahl aufeinanderfolgender Fehler eines Modells. Die Regel sendet für jeden Vorfall ein Ereignis.                                                   |
| `retirement` | Anzahl der Tage bis zur Außerbetriebnahme eines Modells, das ein Alias verwendet.                                                                    |
| `anomaly`    | Faktor größer als 1. Vergleicht die aktuelle Stunde mit derselben Stunde der vier Vorwochen.                                                         |
| `pool`       | Prozentsatz der Konten eines Pools, die nicht antworten können. Mit `"Metric": "depletion"`: Stunden, bis das Kontingent des Pools aufgebraucht ist. |
| `credential` | Tage bis zum Ablauf eines Anbieterschlüssels. Die Regel sendet auch ein Ereignis, wenn ein Konto einen neuen Schlüssel benötigt.                     |
| `renewal`    | Tage bis zum Ende des Abrechnungszeitraums. Die Regel sendet pro Zeitraum ein Ereignis.                                                              |

Legen Sie für `anomaly` auch `Dimension` (`workspace`, `key`, `provider` oder `model`) und `Metric` (`requests`, `tokens`, `cost` oder `error_rate`) fest. Ohne Daten aus den Vorwochen sendet die Regel nichts.

Die Arten `pool`, `credential` und `renewal` überwachen [Ihre eigenen Konten](/de/guide/gateway/account-pools#alerts). Sie erfordern eine neuere Version als 0.4.0.

### Einen Webhook empfangen {#receive}

Das Gateway sendet eine HTTPS-`POST`-Anfrage mit einem JSON-Body:

```json
{
  "ID": "01a2ab43-7825-7079-844b-a0188f3db9b6",
  "Workspace": "<workspace-id>",
  "Scope": "openai/<upstream-model>",
  "Rule": {
    "Name": "provider down",
    "Kind": "incident",
    "Dimension": "",
    "Metric": "",
    "Threshold": 3,
    "Destination": "ops",
    "MaxAttempts": 5
  },
  "Start": "2027-01-15T03:04:05Z",
  "Baseline": 0,
  "Observed": 3
}
```

- `X-Delino-Gateway-Signature` besteht aus `sha256=` und dem hexadezimalen HMAC-SHA256 des unveränderten Bodys, berechnet mit dem Secret des Webhooks. Prüfen Sie diese Signatur anhand des unveränderten Bodys, bevor Sie ihn parsen oder verwenden.
- Deduplizieren Sie Zustellungen nach erfolgreicher Signaturprüfung anhand des Felds `ID` im signierten Body. Der Header `X-Delino-Gateway-Event-ID` enthält für Routing und Protokolle denselben Wert, ist aber nicht von der Signatur abgedeckt. Verwenden Sie diesen Header nicht als Deduplizierungsschlüssel.
- Antworten Sie innerhalb von 10 Sekunden mit einem Statuscode von 200 bis 299. Das Gateway folgt keinen Weiterleitungen.

Wenn eine Zustellung fehlschlägt, versucht es das Gateway nach 1 Sekunde erneut, dann nach 2 Sekunden, dann nach 4 Sekunden und so weiter. Nach `MaxAttempts` Versuchen hält es das Ereignis zurück. Um es mit derselben ID erneut zu senden, öffnen Sie unter **Zustand** den Bereich **Alarmregeln & Webhooks** und wählen Sie **Per Ereignis-ID wiederholen** oder verwenden Sie `monitor.replay` mit der `ID`.

In Versionen nach 0.6.4 behält das Gateway ein zurückgehaltenes Ereignis 30 Tage lang. Danach verwirft es das Ereignis, und Sie können es nicht erneut senden. Das Feld `Discarded` von `monitor.get` zählt diese Ereignisse.

### Warnmeldungen ohne Webhook aufzeichnen {#recorded-alerts}

Lassen Sie `Destination` und `MaxAttempts` weg, um die Warnmeldungen einer Regel im Gateway zu speichern. Das Gateway sendet dann für diese Regel keine ausgehenden Anfragen. Hierfür benötigen Sie Version 0.3.0 oder höher.

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

Lesen Sie die Warnmeldungen im Feld `Alerts` von `monitor.get` aus. Das Gateway bewahrt eine Warnmeldung 30 Tage lang auf und speichert pro Arbeitsbereich höchstens die 1.000 neuesten. Die Konsole zeigt sie nicht an.

## Einen Status veröffentlichen {#public-status}

`GET /status` zeigt ohne Authentifizierung nur die Einträge an, die Sie veröffentlichen. Standardmäßig ist die Liste leer. Fügen Sie in der Monitoring-Konfiguration für jedes Modell einen Eintrag hinzu:

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

Die Antwort enthält die Bezeichnung und die ausgewählten Felder. Verwenden Sie in einer Bezeichnung keine internen Namen.

In Versionen nach 0.7.4 wird der `availability`-Prozentwert jedes Tages auf zwei Nachkommastellen abgerundet.

In Versionen nach 0.6.4 lehnt `monitor.configure` ein neues `Label` ab, das ein anderer Arbeitsbereich bereits veröffentlicht.

## Metriken und Traces erfassen {#metrics}

- `GET /metrics` gibt Zähler im Prometheus-Format zurück. Sie zählen ab dem Start eines einzelnen Gateway-Prozesses, rufen Sie sie daher für jeden Prozess ab.

  | Metrik                                          | Bedeutung                                   |
  | ----------------------------------------------- | ------------------------------------------- |
  | `delino_gateway_requests_total`                 | Beendete Anfragen.                          |
  | `delino_gateway_errors_total`                   | Beendete Anfragen, die fehlgeschlagen sind. |
  | `delino_gateway_request_duration_seconds_total` | Summe der Dauer aller Anfragen.             |

  Das Label `traffic` hat den Wert `live` oder `mock`. Es gibt keine Labels für Arbeitsbereiche, Schlüssel oder Modelle.

- Um für jede Anfrage einen Trace-Span zu exportieren, legen Sie einen [OTLP-Endpunkt](/de/guide/gateway/settings#telemetry) fest. Der Span enthält die Anfrage-ID und der Dienstname lautet `delino-gateway`.
- Der Server schreibt sein Protokoll in die Standardfehlerausgabe, mit einer Zeile für jede Anfrage und jeden Verwaltungsvorgang. Die Zeilen enthalten Anfrage-IDs und Codes, aber keine Inhalte oder Zugangsdaten.

`/metrics` erfordert keine Authentifizierung. Machen Sie den Endpunkt nicht in einem öffentlichen Netzwerk zugänglich.

## Nächste Schritte

- [Nutzung und Kosten](/de/guide/gateway/usage) erläutert die Beträge.
- [Fehlerbehebung](/de/guide/gateway/troubleshooting) erläutert die Fehlercodes.
