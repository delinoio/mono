# Fehlerbehebung

Suchen Sie die Meldung, den Status oder den Code, den Sie sehen. Jeder Eintrag nennt die Ursache und die Lösung.

Zwei Hilfsmittel beantworten die meisten Fragen zu abgelehnten Anfragen:

- Der Header `X-Delino-Gateway-Code` der Antwort nennt den Fehler. Die [Inferenz-API](/de/guide/gateway/inference-api#errors) listet alle Codes auf.
- Eine [Simulation](/de/guide/gateway/routing#simulate) zeigt, warum die einzelnen Routen abgelehnt wurden.

## Das Gateway startet nicht {#start}

`serve` gibt bei allen Problemen dieselbe Meldung aus: `gateway failed. Check the installation settings, database and listener`. Prüfen Sie die folgenden Ursachen in dieser Reihenfolge:

1. **Datenbank:** Stellen Sie mit `psql "$DATABASE_URL"` vom selben Host oder Container aus eine Verbindung her. Die Rolle muss eine Tabelle erstellen können. In einem Container ist `127.0.0.1` nicht der Host.
2. **Installationsschlüssel:** Dieser Befehl muss `32` ausgeben:

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   Der Schlüssel muss außerdem derselbe sein, mit dem der Datenbankinhalt erstellt wurde. Jeder andere Schlüssel führt zur selben Meldung.

3. **Lauschadresse:** Möglicherweise verwendet ein anderer Prozess den in `ADDR` angegebenen Port.
4. **Aufbewahrungsfristen:** `REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL` und `IDEMPOTENCY_TTL` müssen positiv sein und die Einheit `h`, `m` oder `s` haben. `30d` ist ungültig.
5. **Optionale Einstellungen:** Entfernen Sie `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `HYBRID`, `PUBLIC_ORIGIN`, `OPENAI_BILLING`, `STOP_ATTEMPTS`, `TRUSTED_PROXY`, `MODELS_DEV_URL` und die OTLP-Endpunkte und fügen Sie sie einzeln wieder hinzu. Der OIDC-Aussteller muss beim Start des Gateways antworten.

| Meldung                                                                                                  | Ursache und Lösung                                                                                                                                                          |
| -------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | Die Datenbank gehört zu einem anderen, älteren Produkt. Verwenden Sie eine leere Datenbank.                                                                                 |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | Die Einstellungen sind falsch, das Passwort ist kürzer als 12 Byte, die E-Mail-Adresse ist ungültig oder es gibt bereits einen Inhaber.                                     |
| `This Gateway build includes the API and CLI only.`                                                      | Die ausführbare Datei wurde ohne die Konsole erstellt. Verwenden Sie eine Release-Version oder [kompilieren Sie sie mit der Konsole](/de/guide/gateway/installation#build). |

`GET /readyz` gibt 503 zurück, wenn das Gateway seine Datenbank nicht lesen kann. Mit [Hybrid](/de/guide/gateway/cloud#hybrid) gibt es auch dann 503 zurück, wenn keine gültige Richtlinie vorliegt.

## CLI-Fehler

| Meldung                                                                       | Ursache und Lösung                                                                                                                                                                                                                                                                                                                                                                   |
| ----------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `gateway connection failed. Check the URL and action outcome before retrying` | Die Adresse ist falsch, der Server läuft nicht oder der Aufruf hat länger als zwei Minuten gedauert. Prüfen Sie vor dem Wiederholen einer Änderung, ob sie gespeichert wurde.                                                                                                                                                                                                        |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | Verwenden Sie `http://127.0.0.1:8080` statt `http://localhost:8080`. Verwenden Sie für einen anderen Host HTTPS.                                                                                                                                                                                                                                                                     |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | Der Befehl fordert nicht zur Eingabe eines Passworts auf. [Übergeben Sie es über eine Pipe](/de/guide/gateway/cli#session).                                                                                                                                                                                                                                                          |
| `sign in again or check the service account token`                            | Die Sitzung ist nach 12 Stunden abgelaufen, `DELINO_GATEWAY_TOKEN` ist leer oder das Token wurde widerrufen.                                                                                                                                                                                                                                                                         |
| `access denied. Check the workspace and role grants`                          | Ihre [Rolle](/de/guide/gateway/access#roles) erlaubt die Aktion nicht oder `DELINO_GATEWAY_WORKSPACE` fehlt oder ist falsch. Solange Hybrid aktiv ist, werden auch lokale Änderungen an der Richtlinie abgelehnt.                                                                                                                                                                    |
| `check the action name and input fields`                                      | Die Aktion existiert nicht, ein Feldname oder Wert ist falsch oder das JSON verweist auf ein nicht vorhandenes Objekt. Feldnamen beginnen mit einem Großbuchstaben. `message`, `field` und `hint` in derselben Zeile beschreiben das Problem. `field` ist der Pfad in der Eingabe, zum Beispiel `/Routes/0/Provider`. `delino-gateway actions <action>` zeigt die zulässigen Felder. |
| `refresh the current state before submitting changes`                         | Das Objekt existiert bereits oder die Konfiguration hat sich seit der Vorschau geändert. Lesen Sie den aktuellen Stand aus und versuchen Sie es erneut.                                                                                                                                                                                                                              |
| `input must be one JSON object`                                               | Die Eingabe ist leer, kein JSON oder eine Liste.                                                                                                                                                                                                                                                                                                                                     |

In einer neueren Version als 0.4.0 nennt ein `invalid_argument`-Fehler das Feld und das Problem, wenn Sie die Eingabe korrigieren können. Häufige Ursachen sind:

- `provider.set`: Die Basis-URL verwendet HTTP für einen nicht lokalen Host oder enthält eine Abfrage, oder der Anbieter hat einen Schlüssel und Sie haben die Basis-URL geändert.
- `provider.delete`: Eine Route oder ein Anbieterschlüssel verwendet den Anbieter noch.
- `alias.set`: Der Anbieter existiert nicht, der Anbieter erfordert einen Schlüssel und die Route hat keinen, der Anbieterschlüssel gehört zu einem anderen Anbieter oder der Alias kombiniert Mock-Routen mit echten Routen. Zwei Routen mit demselben Anbieter, Schlüssel, Modell und derselben Version werden ebenfalls abgelehnt.
- `policy.set`: Bei einem Fenster fehlt `TimeZone`, `Reset` hat nicht das Format `HH:MM` oder `Priorities` enthält eine Klasse, die in der Warteschlange nicht definiert ist.
- `monitor.configure`: Das Ziel ist für diesen Arbeitsbereich nicht in `WEBHOOKS` enthalten.
- `config.preview`: Das Dokument enthält ein Feld, dessen Name auf ein Secret hindeutet, etwa `api_key`, oder ein unbekanntes Feld.

## Eine Anwendung erhält einen Fehler

### 400 `invalid_request`

Das Gateway kennt die Felder jeder API und lehnt andere ab. Entfernen Sie Felder und Abfrageparameter, die nicht zur nativen API gehören. Eine häufige Ursache ist eine Anfrage ohne `model` in einem Arbeitsbereich ohne Standardalias. In Version 0.3.0 und früher sind die `client.beta`-Methoden des [Anthropic SDK](/de/guide/gateway/applications) eine weitere Ursache.

### 401 `authentication`

- Der virtuelle Schlüssel ist falsch, abgelaufen oder widerrufen. Ausgestellte Tokens beginnen mit `dgv_` oder `dge_`.
- Die Anwendung sendet zwei verschiedene Zugangsdaten, zum Beispiel in `Authorization` und `X-Api-Key`.
- Ein kurzlebiger Schlüssel eines Laufs erfordert den Header `X-Delino-Gateway-Run`. Ein gestoppter Lauf akzeptiert keine Anfragen.
- Ein Verwaltungstoken (`dgs_` oder `dgsa_`) funktioniert nicht für die Inferenz.

### 401 oder 403 `upstream_failure`

Der Anbieter hat den Anbieterschlüssel oder die Anfrage abgelehnt und keine andere Route konnte die Anfrage bedienen. Prüfen Sie den Schlüssel beim Anbieter und [speichern Sie das neue Secret](/de/guide/gateway/providers#rotate). `credential.list` zeigt an, ob der Schlüssel [gesperrt](/de/guide/gateway/routing#blocked-keys) ist.

### `credential_exhausted`

Das Konto beim Anbieter hat kein Guthaben, kein Kontingent oder kein Abonnement. Das ist kein Budget des Gateways. Beheben Sie das Problem mit dem Konto beim Anbieter und speichern Sie den Anbieterschlüssel erneut unter demselben Namen. Das Gateway verwendet ihn dann sofort.

### 402 `budget_exhausted`

Ein Budget oder eine Obergrenze für die gesamte Lebensdauer ist ausgeschöpft. Rufen Sie `policy.get` mit dem Schlüssel auf und prüfen Sie die **Budgetalarme** unter **Zustand**. Anfragen mit ungewissem Ausgang halten einen Teil des Budgets reserviert, [rechnen Sie sie](/de/guide/gateway/usage#settle) daher ab. Erhöhen Sie das Limit oder warten Sie auf den nächsten Zeitraum.

### 403 `permission_denied`

- Der Inhaber des virtuellen Schlüssels hat im Arbeitsbereich nicht mehr die Berechtigung `use`.
- Eine Inhalts- oder Toolregel hat die Anfrage blockiert. Die `Events` der Anfrage zeigen die Regel an.
- In der Schlüsselrichtlinie fehlt `TrustedCustomer` für den Kunden-Header oder die Richtlinie erlaubt die Prioritätsklasse nicht.
- Bei Verwendung von Hybrid ist die Richtlinie abgelaufen.

### 422 `no_eligible_route` {#denied}

Der Alias existiert nicht oder keine Route kann die Anfrage bedienen. Simulieren Sie die Anfrage und prüfen Sie die Gründe unter `Denied`:

| Grund                                                    | Lösung                                                                                                                                                                                                                                                                               |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Kein Eintrag in `Denied`                                 | Der Aliasname ist falsch.                                                                                                                                                                                                                                                            |
| `unsupported:/v1/...`                                    | Fügen Sie den Pfad zu `Operations` des Anbieters hinzu.                                                                                                                                                                                                                              |
| `unsupported:streaming`, `unsupported:tools` und weitere | Fügen Sie die Funktion zu `Features` der Route hinzu, sofern das Modell sie unterstützt.                                                                                                                                                                                             |
| `context_limit`                                          | Legen Sie `Context` für die Route fest. Ist der Wert bereits festgelegt, sind die Eingabe und die maximale Ausgabe zusammen zu groß.                                                                                                                                                 |
| `model_denied`, `provider_denied`                        | Die Richtlinie oder der virtuelle Schlüssel erlaubt die Route nicht. `Models` muss die Modell-ID des Anbieters enthalten, nicht den Alias.                                                                                                                                           |
| `region_denied`, `retention_denied`, `local_only`        | Die Zugriffsregeln passen nicht zu `Region`, `RetentionDays` oder dem Anbieter.                                                                                                                                                                                                      |
| `ip_denied`                                              | Die Clientadresse ist nicht in `CIDRs` enthalten. Hinter einem Proxy ist dies die Adresse des Proxys.                                                                                                                                                                                |
| `credential_grant_denied`                                | Der Anbieterschlüssel ist auf andere Benutzer, virtuelle Schlüssel oder Modelle beschränkt.                                                                                                                                                                                          |
| `credential_unavailable`                                 | Der Anbieterschlüssel fehlt oder sein Secret-Store hat in den letzten 30 Sekunden nicht geantwortet.                                                                                                                                                                                 |
| `pool_owner_denied`, `account_owner_denied`              | Der virtuelle Schlüssel und der [Pool oder das Konto](/de/guide/gateway/account-pools#rules) gehören verschiedenen Personen.                                                                                                                                                         |
| `key_holder_denied`                                      | Eine andere Person hat den virtuellen Schlüssel ausgestellt, rotiert oder abgeleitet, oder eine ältere Version hat ihn ausgestellt. [Rotieren Sie den Schlüssel](/de/guide/gateway/virtual-keys#rotate) selbst.                                                                      |
| `account_owner_unavailable`                              | Der Inhaber hat im Arbeitsbereich keine Berechtigung `use` oder hat sein Passwort wiederhergestellt. [Bestätigen Sie das Konto](/de/guide/gateway/account-pools#manage) nach einer Wiederherstellung erneut.                                                                         |
| `model_not_offered`                                      | Der Anbieter des Kontos führt das Modell nicht auf. Sehen Sie in `model.list` nach oder fügen Sie den Namen unter `Models` des [Pools](/de/guide/gateway/account-pools#pool) hinzu.                                                                                                  |
| `pool_without_accounts`                                  | Der Pool ist leer. [Verbinden Sie ein Konto](/de/guide/gateway/account-pools#connect).                                                                                                                                                                                               |
| `key_unavailable`                                        | Der Anbieterschlüssel ist [gesperrt](/de/guide/gateway/routing#blocked-keys). `Block` in `credential.list` zeigt den Grund und das Ende der Sperre an.                                                                                                                               |
| `quota_exhausted`                                        | Der Anbieter hat gemeldet, dass sein Kontingent ausgeschöpft ist. Warten Sie bis zum unter **Anbieterschlüssel** angegebenen Zeitpunkt der Zurücksetzung.                                                                                                                            |
| `provider_unhealthy`                                     | Das Modell ist mehrmals hintereinander ausgefallen. Das Gateway versucht es nach einer Wartezeit erneut, und eine erfolgreiche [Zustandsprüfung](/de/guide/gateway/routing#health) macht es früher wieder verfügbar. In Version 0.7.1 und früher gelingt das nur durch eine Prüfung. |
| `stale_model`                                            | Die letzte Synchronisierung der Modellliste ist fehlgeschlagen oder das Modell ist nicht mehr darin enthalten. [Synchronisieren](/de/guide/gateway/providers#models) Sie die Liste erneut.                                                                                           |
| `retired_model`                                          | Das Datum der Außerbetriebnahme ist überschritten. Binden Sie ein anderes Modell.                                                                                                                                                                                                    |

Wenn die Simulation eine Route findet, aber `Denial` einen Text wie `budget exhausted` oder `rate limit reached` enthält, lehnt ein Limit die Anfrage ab.

### 429

`rate_limit` geht auf das `RPM`- oder `TPM`-Limit des Gateways oder auf den Anbieter zurück. Liegt die Ursache beim Anbieter, zeigt das Anfrageprotokoll einen Versuch mit dem Status 429 an. Mit diesem Code antwortet das Gateway auch, solange alle Routen auf ein Anbieterlimit oder ein [nicht funktionsfähiges Modell](/de/guide/gateway/routing#health) warten. Warten Sie die in `Retry-After` angegebene Zeit ab. Erhöhen Sie bei `capacity` den Wert für `Concurrency` oder aktivieren Sie die [Warteschlange](/de/guide/gateway/policies#queue). Erhöhen Sie bei `queue_full` und `queue_expired` die Anzahl gleichzeitiger Anfragen oder die Limits der Warteschlange.

### 502 `uncertain` und 504 `timeout`

Möglicherweise hat der Anbieter die Arbeit bereits erledigt. Prüfen Sie die Nutzungsdaten beim Anbieter, bevor Sie die Anfrage erneut senden, und [rechnen Sie die Anfrage ab](/de/guide/gateway/usage#settle).

Wenn lange Antworten immer nach 120 Sekunden abbrechen, erhöhen Sie `TimeoutSeconds` im [Arbeitsbereich](/de/guide/gateway/configuration#settings) und auch in jeder Route des Alias.

### 503 `price_unknown`

Für die Route fehlt der Eingabe- oder Ausgabepreis oder die Anfrage enthält eine Datei, deren Kosten sich nicht schätzen lassen. Legen Sie die Preise in der Route oder im Modellkatalog fest. Lesen Sie bei einem kostenlosen Modell [Preise von null](/de/guide/gateway/providers#zero-prices).

### 503 `verification_failed`

Das Gateway kann seine Datenbank nicht verwenden oder wird gerade heruntergefahren. Prüfen Sie `GET /readyz`.

## Die Konsole

| Problem                                                                  | Ursache und Lösung                                                                                                                                                                                                                                              |
| ------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Nach dem Neuladen öffnet sich wieder die Anmeldeseite                    | Die Sitzung ist abgelaufen oder der Browser blockiert Cookies oder den Tab-Speicher. Jeder Browser-Tab hat eine eigene Sitzung. Nach einer Einladung, einem Zurücksetzen des Passworts oder einer OIDC-Anmeldung beendet das Neuladen immer die Sitzung im Tab. |
| **Kein Arbeitsbereich ausgewählt.**                                      | Sie haben keine Rolle, die einen Arbeitsbereich umfasst. Bitten Sie einen Administrator um eine Rolle.                                                                                                                                                          |
| **Daten veraltet. Aktualisieren Sie, um nach Änderungen zu suchen.**     | Die Seite ist älter als eine Minute. Wählen Sie **Aktualisieren**.                                                                                                                                                                                              |
| Eine Schaltfläche, die eine andere Person sieht, fehlt                   | Ihrer Rolle fehlt die Berechtigung.                                                                                                                                                                                                                             |
| **Nutzung** ist nach einem Test leer                                     | Mock-Anfragen erscheinen nicht in den Nutzungsdaten. Sehen Sie unter **Anfragen** nach.                                                                                                                                                                         |
| **Dieser Anbieter ist bereits vorhanden. Wählen Sie einen neuen Namen.** | Die Konsole ersetzt keinen Anbieter. Verwenden Sie [`provider.set`](/de/guide/gateway/providers) in der CLI.                                                                                                                                                    |

## Benachrichtigungen kommen nicht an

1. Öffnen Sie **Zustand** und dann **Alarmregeln & Webhooks**. Bei einer zurückgehaltenen Zustellung sind alle Versuche ausgeschöpft. Beheben Sie das Problem beim Empfänger und versuchen Sie erneut, das Ereignis zuzustellen.
2. Wenn es keine Zustellung gibt, ist die Bedingung nicht eingetreten oder die Regel galt erst danach. Eine Budgetregel sendet pro Budgetzeitraum ein Ereignis.
3. Stellen Sie sicher, dass `WEBHOOKS` bei allen Prozessen gleich ist.
4. Der Empfänger muss innerhalb von 10 Sekunden mit einem Status von 200 bis 299 antworten.

## Eigene Konten und KI-Agenten {#accounts}

| Problem                                                              | Ursache und Lösung                                                                                                                                                                                                                                        |
| -------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Result: unverified` nach `account connect`                          | Der Schlüssel ist gespeichert, aber es ist noch nicht bestätigt, dass der Anbieter ihn akzeptiert. Sehen Sie später mit `delino-gateway account status` nach oder fügen Sie `--test` hinzu, um eine echte Anfrage zu senden, die Kosten verursachen kann. |
| `Result: rejected` oder der Status `reconnect_needed`                | Der Anbieter hat den Schlüssel abgelehnt oder der Schlüssel ist abgelaufen. Erstellen Sie einen neuen Schlüssel und verwenden Sie `delino-gateway account reconnect <name>`.                                                                              |
| Der Befehl verlangt eine Erklärung und speichert nichts              | Lesen Sie die Bedingungen des Anbieters. Trifft die Erklärung auf Ihr Konto zu, fügen Sie `--own-account` hinzu.                                                                                                                                          |
| Die lokale Seite öffnet sich nicht                                   | Die Seite ist nur auf dem Computer erreichbar, auf dem der Befehl läuft, und nur 10 Minuten lang. Verwenden Sie auf einem entfernten Computer ein Terminal oder `--stdin`.                                                                                |
| Eines Ihrer Konten zeigt keinen Wert oder keinen verbrauchten Anteil | Das Modell hat keinen Preis oder der Tarif hat weder eine Gebühr noch ein `LimitUSD`. [Beschreiben Sie den Tarif](/de/guide/gateway/account-pools#plan).                                                                                                  |
| Der Agent sieht die Werkzeuge des Gateways nicht                     | Starten Sie den Client nach `delino mcp install` neu. Prüfen Sie die Anmeldung mit `delino-gateway whoami`. Der Server verwendet die gespeicherte Anmeldung und erhält eine Umgebungsvariable nur, wenn der Client sie weitergibt.                        |
| `this action needs a server with --allow <level>`                    | Die [Stufe](/de/guide/gateway/ai-agents#levels) des MCP-Servers ist zu niedrig. Wenn Sie der Änderung zustimmen, führen Sie `delino mcp install` mit dieser Stufe erneut aus.                                                                             |

## Hilfe erhalten

[Erstellen Sie ein GitHub-Issue](https://github.com/delinoio/mono/issues/new). Geben Sie die Version, die Anfrage-IDs, das erwartete Ergebnis, das tatsächliche Ergebnis und ein kleines Beispiel mit erfundenen Daten an. Geben Sie keine Tokens, Prompts, Anbieterschlüssel oder vollständigen Konfigurationen an.
