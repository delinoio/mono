# Pools aus eigenen Konten

Ein Pool fasst mehrere Anbieterkonten zusammen, die Ihnen gehören, zum Beispiel zwei Abonnements. Ein einziger Alias nutzt sie alle. Erreicht ein Konto ein Limit, arbeitet das Gateway mit einem anderen Konto des Pools weiter.

Die `account`-Befehle und die Seite **Konten** erfordern Version 0.6.0 oder höher. Die Aktionen für Konten und Pools erfordern Version 0.5.0 oder höher. Alle diese Funktionen stehen in Ihrer eigenen Installation und in [Gateway Cloud](/de/guide/gateway/cloud). Fügen Sie für Gateway Cloud den `account`-Befehlen `--cloud` hinzu und verwenden Sie `cloud rpc` statt `rpc`.

## Regeln für ein Konto {#rules}

Ein Konto in einem Pool muss Ihr eigenes sein. Wenn Sie es verbinden, erklären Sie, dass die beiden folgenden Aussagen zutreffen:

- Das Konto gehört Ihnen.
- Die Bedingungen des Anbieters erlauben Ihnen, das Konto über ein Gateway zu nutzen.

Das Gateway zeichnet auf, wer diese Erklärung wann abgegeben hat. Es kann sie nicht prüfen, lesen Sie daher zuerst die Bedingungen. Der Anbieter kann seine Regeln ändern oder ein Konto sperren, das sie nicht einhält.

- Nur Ihre eigenen virtuellen Schlüssel und die virtuellen Schlüssel der von Ihnen erstellten Dienstkonten können das Konto nutzen. Niemand sonst kann es nutzen, auch kein Administrator und nicht der Inhaber der Installation. Diese Personen können nur den Status sehen und das Konto entfernen.
- Das Gateway verwendet nur dokumentierte APIs des Anbieters mit einem API-Schlüssel, den Sie für diesen Zweck erstellen. Es verwendet nie die gespeicherte Anmeldung eines anderen Werkzeugs.

### Abonnements mit einer Vorlage {#subscriptions}

| Dienst                      | API-Formate               | Regeln des Anbieters                                                                                                                                  |
| --------------------------- | ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `opencode-go`               | Chat, Responses, Messages | Für die üblichen Anfragen von Coding-Agenten. Das Gateway sendet die Sitzungs-ID und den `User-Agent` Ihres Clients, wie OpenCode Go es verlangt.     |
| `minimax-m-plan`            | Chat, Responses, Messages | Für die individuelle, interaktive Nutzung in Werkzeugen, die das Format von OpenAI oder Anthropic unterstützen. Geben Sie den Schlüssel nicht weiter. |
| `kimi-code`, `kimi-code-cn` | Chat, Responses, Messages | Nur für die interaktive Nutzung. Ändern Sie den `User-Agent` Ihres Clients nicht und geben Sie anderen Personen keinen Zugriff.                       |
| `synthetic`                 | Chat, Messages            | Teilen Sie das Konto nicht.                                                                                                                           |
| `stepfun-step-plan`         | Chat, Messages            | Für Coding-Werkzeuge und Agenten.                                                                                                                     |
| `ollama-cloud`              | Chat, Responses, Messages | Erstellen Sie nicht mehrere Konten, um ein Limit zu umgehen.                                                                                          |

Für den GLM Coding Plan von Z.AI sowie den Coding Plan und den Token Plan von Alibaba Cloud gibt es keine Vorlagen. Diese Anbieter erlauben die Tarife nur in den von ihnen aufgeführten Werkzeugen oder erlauben keine eigenen Anwendungen.

Ein Pool kann auch ein Konto enthalten, das pro Token abgerechnet wird, zum Beispiel `openai` oder `openrouter`. Standardmäßig nutzt das Gateway ein solches Konto nur, wenn kein Abonnement antworten kann.

## Konto verbinden {#connect}

`account connect` selbst benötigt nur die Berechtigung `manage_keys`. Die Suche in Schritt 1, die kostenlose Prüfung, der Status und die anderen `account`-Befehle benötigen zusätzlich `view`. Der Alias benötigt `manage`, der virtuelle Schlüssel `manage` und `use`. [Speichern Sie zuerst eine Anmeldung](/de/guide/gateway/cli#saved-login).

1. Suchen Sie den Dienst und lesen Sie die Richtlinie des Anbieters unter der Adresse in `Policy`:

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. Verbinden Sie das Konto. Der Befehl fragt nach Ihrer Erklärung, öffnet die Seite, auf der Sie den Schlüssel erstellen, und liest den Schlüssel ein, ohne ihn anzuzeigen:

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   Der Befehl fügt die fehlenden Anbieter hinzu, speichert den Schlüssel einmal für alle API-Formate des Dienstes und nimmt das Konto in den Pool auf. Schlägt ein Schritt fehl, ändert sich nichts. Danach wartet der Befehl bis zu 30 Sekunden auf eine kostenlose Prüfung des Schlüssels.

3. Wiederholen Sie Schritt 2 für jedes Konto mit einem anderen `--name`.
4. Binden Sie einen Alias an den Pool. Wenn Sie später ein weiteres Konto verbinden, nutzt der Alias es ohne Änderung.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. [Verbinden Sie einen Coding-Agenten](/de/guide/gateway/applications#coding-agents) mit dem Alias oder [stellen Sie einen virtuellen Schlüssel aus](/de/guide/gateway/virtual-keys). Stellen Sie den Schlüssel selbst aus: Ein Schlüssel, den eine andere Person für Sie ausgestellt hat, kann Ihre Konten nicht nutzen.

Öffnen Sie in der Konsole **Konten** und wählen Sie **+ Konto verbinden**. Das Formular bietet nur die Abonnements an. Verwenden Sie für andere Dienste die CLI. Um einen Alias an den Pool zu binden, wählen Sie im [Aliasformular](/de/guide/gateway/routing#bind) unter **Weiterleiten an** die Option **Konto-Pool**.

### Ergebnis der Prüfung {#result}

| Ergebnis     | Bedeutung                                                                                                                                                                                                                                       |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | Der Anbieter hat den Schlüssel akzeptiert.                                                                                                                                                                                                      |
| `unverified` | Der Schlüssel ist gespeichert, aber es ist noch nicht erkennbar, ob der Anbieter ihn akzeptiert. Sehen Sie später mit `account status` nach. Ohne die Berechtigung `view` kann der Befehl den Schlüssel nicht prüfen und zeigt dieses Ergebnis. |
| `rejected`   | Der Schlüssel ist gespeichert, aber der Anbieter hat ihn abgelehnt. [Ersetzen Sie den Schlüssel](#manage).                                                                                                                                      |
| `failed`     | Das Gateway hat nichts gespeichert. Die Ausgabe nennt den Grund.                                                                                                                                                                                |

`--test` sendet eine kurze echte Anfrage mit dem Konto. Das kann Kosten verursachen und erfordert die Berechtigungen `view`, `manage` und `use`. Wählen Sie das Modell mit `--test-model`. Lehnt der Anbieter den Schlüssel ab, ist das Ergebnis `rejected` und der nächste Schritt `reconnect`.

Die Ausgabe nennt auch die nächsten Schritte. `add_models` bedeutet, dass das Gateway kein Modell des Kontos kennt. Erlaubt der Anbieter `/v1/models`, bietet dieser Schritt `model.sync` an. Fügen Sie bei einem anderen Anbieter jedes Modell mit seinem Preis über [`model.set`](/de/guide/gateway/providers#models) hinzu.

### Möglichkeiten, den Schlüssel zu übergeben {#key-input}

Der Befehl nimmt den Schlüssel nie als Argument an, gibt ihn nie aus und schreibt ihn nie in eine Datei. Ohne Option verwendet er die erste verfügbare Möglichkeit aus dieser Tabelle:

| Möglichkeit                   | Verhalten                                                                                                                                                                                                                                                                                                             |
| ----------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_PROVIDER_KEY` | Liest den Schlüssel aus der Umgebungsvariable.                                                                                                                                                                                                                                                                        |
| Terminal oder `--open`        | Zeigt die Adresse der Seite an, auf der Sie den Schlüssel erstellen, und liest den Schlüssel ein, ohne ihn anzuzeigen. `--open` öffnet die Seite außerdem.                                                                                                                                                            |
| `--stdin`                     | Liest einen Schlüssel aus einer Pipe, zum Beispiel aus einem Secret-Manager.                                                                                                                                                                                                                                          |
| `--oauth`                     | Nur für `openrouter`: Sie genehmigen bei OpenRouter einen neuen Schlüssel und kopieren keinen Schlüssel.                                                                                                                                                                                                              |
| `--local-form`                | Öffnet auf `127.0.0.1` eine Seite, auf der Sie den Schlüssel einfügen. Sie hat eine zufällige Adresse, nimmt eine einzige Übermittlung an und schließt sich nach 10 Minuten. Ein KI-Agent kann den Schlüssel dort nicht sehen. Unter Linux können in Versionen nach 0.7.4 nur Ihr Benutzer und root die Seite öffnen. |

Im Terminal oder auf der Seite bestätigen Sie die Erklärung zum Konto selbst. Fügen Sie bei den anderen Möglichkeiten `--own-account` hinzu. `--no-browser` gibt eine Adresse aus, ohne sie zu öffnen.

Für OpenRouter können Sie ein Ausgabenlimit und eine Gültigkeitsdauer für den neuen Schlüssel vorschlagen:

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit` und `--key-expiration` legen nur Werte für die Anmeldung bei OpenRouter fest. In Versionen nach 0.7.3 lehnt der Befehl sie ab, wenn der Schlüssel auf einem anderen Weg bereitgestellt wird, und speichert nichts.

Fügen Sie auf einem entfernten Computer `--no-callback` hinzu und geben Sie den Code ein, den OpenRouter anzeigt.

### Mehrere Konten verbinden {#batch}

`--batch` liest bis zu 64 Konten eines Dienstes aus der Standardeingabe. Der Befehl prüft zuerst alle Zeilen und verbindet dann die Konten einzeln.

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

Jede Zeile hat die Form `<name>=<key>` oder enthält ein JSON-Objekt:

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

Erstellen Sie die Datei an einem geschützten Ort und löschen Sie sie danach.

In Versionen nach 0.7.3 führt der Befehl nach einem Abbruch keine weiteren Aufrufe aus und listet jedes verbleibende Konto als `failed` mit dem Code `not_attempted` auf.

## Pool ändern {#pool}

Öffnen Sie in der Konsole **Konten** und wählen Sie **Pool bearbeiten**. Mit der CLI ersetzt `pool.set` den gesamten Pool:

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **Stufe:** Das Gateway nutzt ein Konto einer höheren Stufe nur, wenn kein Konto einer niedrigeren Stufe antworten kann. Eine Sitzung kehrt zurück, sobald eine niedrigere Stufe wieder verfügbar ist. Der Standardwert ist 0 für ein Abonnement und 1 für ein Konto, das pro Token abgerechnet wird.
- **Modelle:** Anbieter können dasselbe Modell unterschiedlich benennen. `Models` ordnet einem Namen für Ihre Routen die Namen der Anbieter zu. Ein Konto verwendet den ersten Namen, den sein Anbieter anbietet.
- **Limits:** Ein Pool kann 64 Konten und 256 Namen in `Models` enthalten. Eine Stufe ist eine Zahl von 0 bis 100.

`Strategy` wählt innerhalb einer Stufe das Konto für eine neue Sitzung:

| Strategie                  | Bezeichnung in der Konsole        | Zuerst genutztes Konto                                                                                                                                                                         |
| -------------------------- | --------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `reset_soonest` (Standard) | **Früheste Zurücksetzung zuerst** | Das Konto, dessen [Nutzungsfenster](#usage) am frühesten zurückgesetzt wird und noch Kontingent übrig hat. Ein Konto mit einem aufgebrauchten Fenster steht in seiner Stufe an letzter Stelle. |
| `balanced`                 | **Ausgewogen**                    | Das Konto, das am längsten nicht genutzt wurde.                                                                                                                                                |
| `ordered`                  | **Listenreihenfolge**             | Das erste Konto in der Liste.                                                                                                                                                                  |

Um die Listenreihenfolge in der Konsole zu ändern, wählen Sie unter **Pool bearbeiten** die Option **Listenreihenfolge** und verwenden Sie dann **Nach oben** und **Nach unten**. Dafür ist Version 0.10.1 oder neuer erforderlich. Mit der CLI entspricht die Listenreihenfolge der Reihenfolge von `Members`.

Eine bestehende [Sitzung](/de/guide/gateway/routing#sessions) bleibt bei ihrem Konto, solange dieses antworten kann. [Fallback](/de/guide/gateway/routing#fallback) und [gesperrte Schlüssel](/de/guide/gateway/routing#blocked-keys) funktionieren wie bei anderen Routen. Alle API-Formate eines Kontos teilen sich dessen Kontingent und dessen Sperre.

Ein Konto kann mehrere Anbieter haben, einen für jede Basis-URL des Dienstes. Das Gateway verwendet den ersten Anbieter, der das Modell anbietet, den der virtuelle Schlüssel und die Limits erlauben und der als funktionsfähig gilt. Fällt dieser Anbieter aus, kann der nächste Anbieter des Kontos die Anfrage beantworten.

Eine Route mit `Pool` kann auch `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features` und Preise haben. Sie kann `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version` und `RetentionDays` nicht haben. Ein Alias mit `LocalOnly` kann keinen Pool verwenden.

Ein Alias kann die Pools mehrerer Personen enthalten. Jede Person erreicht nur den eigenen Pool. Nur der Inhaber kann einen Pool erstellen oder ändern, ein Administrator kann ihn aber löschen. Wenn Sie [eine Sicherung wiederherstellen](/de/guide/gateway/backup-upgrade#restore), bleiben die Pools anderer Personen in ihrem aktuellen Zustand.

## Tarif und Nutzung ansehen {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

In der Konsole zeigt **Konten** dieselben Daten: die verfügbaren Konten, das nächste Zurücksetzen, die Nutzung jedes Fensters und den Vergleich mit der Tarifgebühr.

| Status              | Bedeutung                                                                                                                                                  |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `active`            | Das Konto kann Anfragen beantworten.                                                                                                                       |
| `waiting_for_reset` | Ein Limit des Anbieters endet zu dem in `Until` angegebenen Zeitpunkt.                                                                                     |
| `exhausted`         | Es ist kein Kontingent übrig und der Anbieter hat keinen Zeitpunkt genannt. Das Gateway versucht es zum Zeitpunkt in `Until` erneut.                       |
| `reconnect_needed`  | Der Anbieter hat den Schlüssel abgelehnt, der Schlüssel ist abgelaufen oder Sie müssen das Konto erneut bestätigen. [Ersetzen Sie den Schlüssel](#manage). |
| `unknown`           | Das Konto wurde noch nicht genutzt und es liegt kein Bericht des Anbieters vor.                                                                            |

### Offizielle und geschätzte Fenster {#windows}

Ein Nutzungsfenster ist ein Limit eines Tarifs für 5 Stunden, einen Tag, eine Woche oder einen Monat.

- **Offiziell:** Bei OpenCode Go und MiniMax M Plan liest das Gateway mit Ihrem Schlüssel die dokumentierte Nutzungs-API des Anbieters. Es fragt sie alle 5 Minuten ab, während Sie das Konto nutzen, und sonst alle 30 Minuten. Zeigt der Bericht, dass kein Kontingent übrig ist, nutzt das Gateway das Konto bis zum Zurücksetzen nicht.
- **Geschätzt:** Bei den anderen Tarifen summiert das Gateway Ihre Nutzung zu Listenpreisen seit Beginn des Fensters und vergleicht die Summe mit `LimitUSD`. Ihre Nutzung in anderen Werkzeugen kann es nicht sehen. Eine Schätzung sperrt nie ein Konto. Sie ändert nur die Reihenfolge im Pool und kann eine Warnmeldung auslösen. Ohne `LimitUSD` ist der verbrauchte Anteil unbekannt.

### Tarif beschreiben {#plan}

Das Gateway benötigt den Tarif und ein Verlängerungsdatum, um die Gebühr mit Ihrer Nutzung zu vergleichen. Fügen Sie `account connect` die Optionen `--plan Go --renews 2027-01-15` hinzu oder ändern Sie den Tarif später. Dieser Aufruf benötigt keinen Schlüssel:

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search` zeigt unter `Plans` die bekannten Tarife eines Dienstes mit Gebühr und Fenstern. Verwenden Sie für einen anderen Tarif `--fee` und bei einem Abrechnungszeitraum von mehr als einem Monat zusätzlich `--cycle-months`.
- Mit `credential.set` können Sie auch `Windows` angeben. Jedes Fenster hat ein `Kind` (`five_hour`, `daily`, `weekly` oder `monthly`), einen `Anchor` (`first_use`, `rolling`, `calendar` oder `cycle`) und optional ein `LimitUSD`.
- `--key-expires` speichert das Ablaufdatum des Anbieterschlüssels für eine Warnmeldung.

Der Wert zu Listenpreisen ist keine Forderung des Anbieters. Ein Tarif ohne Listenpreis, zum Beispiel Kimi Code, zeigt keinen Wert an, bis Sie die Preise mit `model.set` festlegen.

### Daten mit einem Programm lesen {#data}

`account.usage` liefert dieselben Daten als JSON. Beim Konto einer anderen Person ist `Details` `null`. Beim Pool einer anderen Person ist `DepletedAt` `null`, und in Versionen nach 0.7.4 ist auch `NextReset` `null`.

```bash
delino-gateway rpc account.usage --json
```

| Feld                     | Bedeutung                                                                                                                                                                                                                                                                                                                                                         |
| ------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD`   | Wert Ihrer Nutzung zu Listenpreisen seit `Details.Since`. Vom Anbieter gemeldete Kosten sind nicht enthalten. Der Wert ist `null`, wenn keine der Anfragen einen Listenpreis hatte.                                                                                                                                                                               |
| `Details.Ratio`          | `ListValueUSD` geteilt durch die Gebühr.                                                                                                                                                                                                                                                                                                                          |
| `Details.ModelListAt`    | Zeitpunkt, zu dem ein Anbieter zuletzt seine Modelle für den aktuellen Schlüssel aufgelistet hat. Der Wert ist `null`, wenn es für diesen Schlüssel noch keine Liste gab.                                                                                                                                                                                         |
| `DepletedAt` eines Pools | Zeitpunkt, zu dem kein Konto mehr ein verfügbares Kontingent hat, wenn Sie im gleichen Tempo weitermachen. Der Wert ist `null`, wenn vorher ein Nutzungsfenster zurückgesetzt wird oder ein gesperrtes Konto wieder verfügbar ist oder wenn Daten fehlen. Ein Zeitpunkt in der Vergangenheit bedeutet, dass das Kontingent wahrscheinlich schon aufgebraucht ist. |

## Warnmeldung erhalten {#alerts}

Diese Regeln zeichnen eine Warnmeldung auf, wenn die Hälfte eines Pools nicht antworten kann, wenn das Kontingent voraussichtlich innerhalb von 24 Stunden aufgebraucht ist, 7 Tage vor Ablauf eines Schlüssels und 3 Tage vor einer Verlängerung:

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure` ersetzt alle Regeln und alle öffentlichen Statuseinträge. Lesen Sie diese zuerst mit `monitor.get` aus und nehmen Sie Ihre vorhandenen Einträge aus `Rules` und `Publish` in die Eingabe auf. Lesen Sie die Warnmeldungen mit `monitor.get` oder fügen Sie einen [Webhook](/de/guide/gateway/monitoring#alerts) hinzu. Die Regel der Art `credential` zeichnet auch dann eine Warnmeldung auf, wenn ein Konto einen neuen Schlüssel benötigt.

## Schlüssel ersetzen oder Konto entfernen {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect` ersetzt den Schlüssel, hebt die Sperre auf und behält den Pool und den Tarif bei. Es gibt dieselben [Möglichkeiten, den Schlüssel zu übergeben](#key-input), außer `--batch`. Wählen Sie in der Konsole **Neu verbinden**.
- `remove` löscht den Schlüssel aus dem Gateway und das Konto aus seinen Pools. Beim Anbieter bleibt der Schlüssel gültig. Löschen Sie ihn daher auch dort.
- Nach einer Passwortwiederherstellung fordert das Gateway Sie auf, jedes Konto erneut zu bestätigen. Verwenden Sie `reconnect` mit `--own-account`.

## Nächste Schritte

- [Coding-Agenten verbinden](/de/guide/gateway/applications#coding-agents) zeigt, wie Sie den Alias in Claude Code, Codex oder OpenCode nutzen.
- [Mit einem KI-Agenten betreiben](/de/guide/gateway/ai-agents) zeigt, wie ein Agent Konten verbindet, ohne die Schlüssel zu sehen.
- [Fehlerbehebung](/de/guide/gateway/troubleshooting#denied) erklärt, warum ein Konto oder ein Pool eine Anfrage nicht beantwortet hat.
