# Befehlsreferenz

`delino-gateway` ist Server und Verwaltungswerkzeug in einer ausführbaren Datei. `init` und das Feld `ExpiresAt` von `service.create` kamen in Version 0.3.0 hinzu. Diese Funktionen erfordern Version 0.4.0 oder höher: `setup`, `whoami`, `logout`, die Optionen `--save` und `--token`, die Aktionen für Preisprüfungen sowie die Felder `CachedUSD`, `CacheWriteUSD`, `Tiers` und `Clear`. `actions` sowie die Aktionen für Konten und Pools erfordern Version 0.5.0 oder höher. `account` und `skill` erfordern Version 0.6.0 oder höher. `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` erfordert Version 0.7.0 oder höher.

## Befehle

| Befehl                                                                 | Funktion                                                                                                      |
| ---------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | Startet den Server. Liest die [Einstellungen](/de/guide/gateway/settings).                                    |
| `delino-gateway bootstrap <email>`                                     | Legt einmalig den Inhaber einer neuen Installation an. Der Befehl verbindet sich direkt mit der Datenbank.    |
| `delino-gateway init [<directory>]`                                    | Erstellt eine [Docker-Compose-Installation](/de/guide/gateway/docker-compose).                                |
| `delino-gateway login <email>`                                         | Meldet Sie an und gibt eine persönliche Sitzung aus.                                                          |
| `delino-gateway whoami`                                                | Prüft die [gespeicherte Anmeldung](#saved-login) und zeigt das zugehörige Konto und den Arbeitsbereich an.    |
| `delino-gateway logout`                                                | Beendet die Sitzung und löscht die gespeicherte Anmeldung.                                                    |
| `delino-gateway rpc <action> [--input <file>]`                         | Führt eine [Verwaltungsaktion](#actions) aus.                                                                 |
| `delino-gateway actions [<action>]`                                    | Listet die Verwaltungsaktionen auf oder zeigt das Eingabeschema und ein Beispiel einer Aktion.                |
| `delino-gateway setup <client> --model <alias>`                        | Richtet [Claude Code, Codex oder OpenCode](/de/guide/gateway/applications#coding-agents) für einen Alias ein. |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | Verbindet eines [Ihrer eigenen Konten](/de/guide/gateway/account-pools#connect).                              |
| `delino-gateway account list`                                          | Listet die Konten mit ihrem Status und dem nächsten Schritt auf.                                              |
| `delino-gateway account status [<name>]`                               | Zeigt den Tarif, die Nutzungsfenster und alle nächsten Schritte.                                              |
| `delino-gateway account reconnect <name>`                              | Ersetzt den Schlüssel eines Kontos.                                                                           |
| `delino-gateway account remove <name>`                                 | Löscht ein Konto aus dem Gateway.                                                                             |
| `delino-gateway account help`                                          | Gibt alle Optionen der `account`-Befehle aus.                                                                 |
| `delino mcp [--allow <level>]`                                         | Führt den [MCP-Server](/de/guide/gateway/ai-agents) für einen KI-Agenten aus.                                 |
| `delino mcp install <client>`                                          | Registriert den MCP-Server in Claude Code, Codex oder OpenCode.                                               |
| `delino-gateway skill`                                                 | Gibt den [Agenten-Skill](/de/guide/gateway/ai-agents#skill) aus.                                              |
| `delino-gateway skill install <client>`                                | Installiert den Agenten-Skill für einen Client.                                                               |
| `delino-gateway cloud login`                                           | Meldet Sie bei [Gateway Cloud](/de/guide/gateway/cloud) an und gibt ein Zugriffstoken aus.                    |
| `delino-gateway cloud whoami`                                          | Prüft die gespeicherte Anmeldung für Gateway Cloud.                                                           |
| `delino-gateway cloud logout`                                          | Widerruft und löscht die gespeicherte Anmeldung für Gateway Cloud.                                            |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Führt eine Verwaltungsaktion in Gateway Cloud aus.                                                            |
| `delino-gateway cloud register <name>`                                 | Registriert eine Installation für Hybrid.                                                                     |
| `delino-gateway cloud list`                                            | Listet Ihre Installationen auf.                                                                               |
| `delino-gateway cloud get <id> [<before-unix>]`                        | Zeigt die Richtlinie, den Status und die Nutzung einer Installation an.                                       |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | Veröffentlicht eine Richtlinie.                                                                               |
| `delino-gateway cloud rotate <id>`                                     | Ersetzt die Zugangsdaten einer Installation.                                                                  |
| `delino-gateway cloud revoke <id>`                                     | Beendet eine Registrierung dauerhaft.                                                                         |
| `delino-gateway version`                                               | Gibt die Version aus.                                                                                         |
| `delino-gateway help`                                                  | Gibt die Liste der Befehle aus.                                                                               |

Nach einem `delino-gateway`-Befehl geben `-h`, `--help` und `--version` nur die Hilfe oder die Version aus, und der Befehl wird nicht ausgeführt. `delino mcp` unterstützt `-h` und `--help`, jedoch nicht `--version`.

`<client>` ist `claude-code`, `codex` oder `opencode`. Fügen Sie für Gateway Cloud den Befehlen `setup`, `account`, `delino mcp` und `delino mcp install` die Option `--cloud` hinzu.

## Optionen

| Option             | Standardwert                                                                              | Bedeutung                                                                                                                                                                                                    |
| ------------------ | ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--input <file>`   | `{}`                                                                                      | Datei mit einem einzelnen JSON-Objekt von bis zu 64 MiB. `-` liest die Standardeingabe. Nur für `rpc`, `cloud rpc` und `cloud publish`. Das Gateway begrenzt außerdem die [Anfrage](#api), die es überträgt. |
| `--save`           | Aus                                                                                       | Speichert die Anmeldung. Nur für `login` und `cloud login`.                                                                                                                                                  |
| `--token`          | Aus                                                                                       | Liest das Token eines Dienstkontos aus der Standardeingabe. Nur für `login` und `cloud login` zusammen mit `--save`.                                                                                         |
| `--cloud`          | Aus                                                                                       | Verwendet Gateway Cloud und die zugehörige Anmeldung. Nur für `setup`, `account`, `delino mcp` und `delino mcp install`.                                                                                     |
| `--dry-run`        | Aus                                                                                       | Zeigt die Änderungen an und schreibt nichts. Nur für `init`, `setup`, `delino mcp install` und `skill install`.                                                                                              |
| `--undo`           | Aus                                                                                       | Stellt den vorherigen Zustand wieder her. Nur für `setup`, `delino mcp install` und `skill install`.                                                                                                         |
| `--json`           | Aus                                                                                       | Gibt das Ergebnis und Fehler als JSON aus. Nur für `delino-gateway`-Befehle; `delino mcp install` verwendet `--output json`, und `delino mcp` unterstützt keine JSON-Ausgabe.                                |
| `--url <url>`      | `DELINO_GATEWAY_URL`, der Server der gespeicherten Anmeldung oder `http://127.0.0.1:8080` | Adresse des Gateways. Für `cloud`-Befehle und mit `--cloud` ist die Standardadresse `https://gateway.api.delino.io`.                                                                                         |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE` oder der Arbeitsbereich der gespeicherten Anmeldung            | Arbeitsbereich für die Aktion. Die `cloud`-Befehle verwenden die Variable nicht.                                                                                                                             |

Die Adresse muss HTTPS verwenden. HTTP funktioniert nur mit einer Loopback-IP-Adresse wie `127.0.0.1`. Der Name `localhost` wird abgelehnt.

## Umgebungsvariablen

| Variable                               | Bedeutung                                                                                                                                                                                          |
| -------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`                   | Adresse Ihrer Installation für `login`, `rpc` und die anderen Verwaltungsbefehle.                                                                                                                  |
| `DELINO_GATEWAY_TOKEN`                 | Token einer persönlichen Sitzung oder eines Dienstkontos für Befehle wie `rpc`, `actions`, `account` und `delino mcp`. Ohne die Variable verwenden sie die [gespeicherte Anmeldung](#saved-login). |
| `DELINO_GATEWAY_WORKSPACE`             | ID des Arbeitsbereichs für diese Befehle.                                                                                                                                                          |
| `DELINO_GATEWAY_PASSWORD`              | Passwort für `bootstrap` und `login`. Ist die Variable nicht gesetzt, übergeben Sie das Passwort per Pipe.                                                                                         |
| `DELINO_GATEWAY_KEY`                   | Virtueller Schlüssel für `setup`.                                                                                                                                                                  |
| `DELINO_GATEWAY_PROVIDER_KEY`          | Anbieterschlüssel für `account connect` und `account reconnect`.                                                                                                                                   |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | Zugriffstoken oder Diensttoken für die `cloud`-Befehle und für `--cloud`.                                                                                                                          |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | ID Ihrer Organisation in Gateway Cloud. Die CLI sendet sie mit den Anfragen an Gateway Cloud.                                                                                                      |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | Endpunkt für die Anmeldung mit `cloud login`.                                                                                                                                                      |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | Anwendungs-ID für `cloud login`.                                                                                                                                                                   |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain` (Standard) oder `file`. Speicherort für eine [gespeicherte Anmeldung](#saved-login).                                                                                                    |
| `NO_COLOR`                             | Jeder beliebige Wert deaktiviert die farbige Darstellung von Fehlermeldungen.                                                                                                                      |

Der Befehl fragt im Terminal nie nach einem Passwort. Er speichert eine Anmeldung nur mit `--save`.

## Anmeldung speichern {#saved-login}

Mit `--save` verwenden spätere Befehle die Anmeldung, den zugehörigen Server und den Arbeitsbereich ohne Umgebungsvariablen:

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

Eine persönliche Sitzung endet nach 12 Stunden. Speichern Sie für einen KI-Agenten oder ein anderes Programm das Token eines [Dienstkontos](/de/guide/gateway/access#service-accounts). Der Befehl liest das Token aus der Standardeingabe:

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- Die CLI speichert die Anmeldung im Schlüsselbund des Betriebssystems. Steht kein nutzbarer Schlüsselbund zur Verfügung, schreibt sie das Token unverschlüsselt in die Datei `delino-gateway/logins.json` in Ihrem Konfigurationsverzeichnis, beispielsweise `~/.config`, und weist Sie darauf hin. Nur Ihr Benutzerkonto kann die Datei lesen.
- Ist der Schlüsselbund auf einem Computer gesperrt, etwa bei einer geplanten Aufgabe, setzen Sie bei der Anmeldung `DELINO_GATEWAY_LOGIN_STORE=file`.
- Die CLI sendet das Token nur an die URL, für die Sie es gespeichert haben. `DELINO_GATEWAY_TOKEN` hat Vorrang vor einer gespeicherten Anmeldung.
- `whoami` prüft die Anmeldung und zeigt den Server, das Konto, den Arbeitsbereich und das Ablaufdatum an. Ein Token wird nie angezeigt.
- `logout` beendet die Sitzung auf dem Server und löscht die gespeicherte Anmeldung. Das Token eines Dienstkontos wird dabei nicht widerrufen.
- `cloud login`, `cloud whoami` und `cloud logout` tun dasselbe für [Gateway Cloud](/de/guide/gateway/cloud#sign-in).

## Sitzung im Terminal beibehalten {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

Die Sitzung läuft nach 12 Stunden ab. `login` wählt Ihren ersten Arbeitsbereich aus. Mit `delino-gateway rpc identity.list` können Sie alle Ihre Arbeitsbereiche auflisten. Verwenden Sie für Programme das Token eines [Dienstkontos](/de/guide/gateway/access#service-accounts).

## Ausgabe und Exit-Status

- Ergebnisse werden in die Standardausgabe geschrieben, Fehler in die Standardfehlerausgabe.
- Ohne `--json` beginnt die Ausgabe mit der `Request ID` des Vorgangs und zeigt ein Feld pro Zeile an. Bei einer leeren Liste wird `No results.` ausgegeben.
- Ist eine Eingabe falsch, enthält der Fehler eine `message`, das `field` und oft einen `hint`. `field` ist ein Pfad in der Eingabe, zum Beispiel `/Routes/0/Provider`.
- Der Exit-Status ist bei Erfolg 0 und bei jedem Fehler 1.
- Für jeden Aufruf gilt ein Zeitlimit von zwei Minuten. Der Befehl wiederholt einen Aufruf nie.

Wenn die Verbindung während einer Änderung abbricht, prüfen Sie den aktuellen Zustand oder das [Audit-Protokoll](/de/guide/gateway/access#audit), bevor Sie die Änderung erneut senden.

## Verwaltungsaktionen {#actions}

Senden Sie die Felder als einzelnes JSON-Objekt. Die Feldnamen beginnen mit einem Großbuchstaben. Eine Listenaktion gibt alle Einträge des Arbeitsbereichs ohne Paginierung zurück.

Die Spalte **Berechtigung** gibt die erforderliche [Berechtigung](/de/guide/gateway/access#roles) im Arbeitsbereich an.

Das Gateway kann seine Aktionen selbst beschreiben. Beide Befehle verwenden Ihre [gespeicherte Anmeldung](#saved-login) oder `DELINO_GATEWAY_TOKEN`. Der erste Befehl listet alle Aktionen mit ihrer Berechtigung auf, der zweite zeigt das Eingabeschema und ein Beispiel einer Aktion:

```bash
delino-gateway actions
delino-gateway actions alias.set
```

Mit `--json` zeigt die Beschreibung auch, welche Felder ein Secret enthalten und ob eine Aktion verfügbar und destruktiv ist.

### Anbieter und Modelle

| Aktion              | Berechtigung  | Eingabe                                                                                                                                                                                                   |
| ------------------- | ------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                                   |
| `provider.list`     | `view`        | Keine                                                                                                                                                                                                     |
| `provider.set`      | `manage_keys` | [Anbieterfelder](/de/guide/gateway/providers#fields), `CreateOnly`                                                                                                                                        |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                                    |
| `credential.list`   | `view`        | Keine                                                                                                                                                                                                     |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` oder `Ref` und [Einschränkungen](/de/guide/gateway/providers#restrict). Für [Ihr eigenes Konto](/de/guide/gateway/account-pools#plan) auch `OwnAccount`, `Plan`, `ExpiresAt` |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                                    |
| `account.connect`   | `manage_keys` | `Service`, `Name`, `Pool`, `Secret` oder `Ref`, `OwnAccount`, `Tier`, `Plan`, `ExpiresAt`                                                                                                                 |
| `account.usage`     | `view`        | Keine                                                                                                                                                                                                     |
| `pool.list`         | `view`        | Keine                                                                                                                                                                                                     |
| `pool.set`          | `manage_keys` | `Name`, `Strategy`, `Members`, `Models`                                                                                                                                                                   |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                                    |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                                                                                                                         |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                                |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                                |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated`, `Replacement`, `Clear`                                                |
| `model.review`      | `view`        | `Provider`, `All`. Listet die wartenden [Preisänderungen](/de/guide/gateway/providers#price-review) auf                                                                                                   |
| `model.resolve`     | `manage`      | `Provider`, `ID`, `Proposal`, `Decision`: `accept` oder `keep`                                                                                                                                            |
| `model.compare`     | `view`        | `Models`: Liste mit 2 bis 32 Objekten mit `Provider` und `ID`                                                                                                                                             |
| `model.retirements` | `view`        | `Days` von 0 bis 3650, `Provider`                                                                                                                                                                         |

### Aliasse, Richtlinien und Konfiguration

| Aktion                 | Berechtigung               | Eingabe                                                                                                              |
| ---------------------- | -------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                     | Keine                                                                                                                |
| `alias.set`            | `manage`                   | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                                   |
| `alias.delete`         | `manage`                   | `Name`                                                                                                               |
| `simulate`, `estimate` | `use`                      | `Key`, `Model`, `Text` oder `Body` sowie `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                     | `Key`, `Customer`                                                                                                    |
| `policy.set`           | `manage`                   | `Key` oder `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                                  |
| `config.get`           | `view`                     | Keine                                                                                                                |
| `config.preview`       | `manage`                   | `YAML`                                                                                                               |
| `config.apply`         | `manage` und `manage_keys` | `YAML`, `Confirmation`                                                                                               |
| `config.history`       | `view`                     | Keine                                                                                                                |
| `config.rollback`      | `manage` und `manage_keys` | `Version`, `Confirmation`                                                                                            |
| `config.import`        | `manage`                   | `YAML`                                                                                                               |
| `cache.invalidate`     | `manage`                   | Keine                                                                                                                |
| `backup.create`        | `view` und `manage_keys`   | `Password`                                                                                                           |
| `backup.restore`       | `manage` und `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                            |

### Virtuelle Schlüssel und Läufe

| Aktion                    | Berechtigung       | Eingabe                                                                               |
| ------------------------- | ------------------ | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`             | Keine                                                                                 |
| `key.issue`               | `manage` und `use` | `Name`, `Owner`, `Models`, `Providers`, `Requests`, `Tokens`, `MicroUSD`, `ExpiresAt` |
| `key.update`              | `manage`           | `KeyID` und die zu ändernden Felder                                                   |
| `key.rotate`              | `manage` und `use` | `KeyID`, `OverlapSeconds`                                                             |
| `key.schedule`            | `manage` und `use` | `KeyID`, `At`, `Destination`, `OverlapSeconds`                                        |
| `key.cancel`              | `manage`           | `KeyID`                                                                               |
| `key.derive`              | `manage` und `use` | `KeyID`, `ExpiresAt`, `Name`, `RunID` und die Limits von `key.issue`                  |
| `key.revoke`              | `manage`           | `KeyID`, `VersionID`                                                                  |
| `run.start`               | `use`              | `KeyID`, `ParentID`, `Runtime`, `Requests`, `Tokens`, `MicroUSD`                      |
| `run.list`                | `view`             | Keine                                                                                 |
| `run.get`                 | `view`             | `RunID`                                                                               |
| `tool.record`             | `use`              | `RunID`, `RequestID`, `CallID`, `Name`, `DurationMS`, `Outcome`, `Rule`               |
| `run.stop`, `run.confirm` | `manage`           | `RunID`                                                                               |

### Anfragen, Nutzung und Überwachung

| Aktion                                       | Berechtigung | Eingabe                                                             |
| -------------------------------------------- | ------------ | ------------------------------------------------------------------- |
| `request.list`                               | `view`       | Keine                                                               |
| `request.get`                                | `view`       | `ID`                                                                |
| `playground`                                 | `use`        | `Token`, `Models`, `Text`, `Confirm`                                |
| `shadow.compare`                             | `view`       | `From`, `To`                                                        |
| `video.cancel`                               | `manage`     | `ID`, `Key`, `RunID`                                                |
| `usage.get`, `usage.list`                    | `view`       | `From`, `To`, `GroupBy` und [Filter](/de/guide/gateway/usage#group) |
| `usage.reconcile`                            | `manage`     | `ID`, `ChargeUSD`, `Input`, `Output`                                |
| `billing.get`                                | `view`       | `Account`, `Provider`, `From`, `To`, `Currency`                     |
| `billing.set`                                | `manage`     | Die Felder von `billing.get` und `MicroUSD`                         |
| `budget.alerts`, `status.get`, `monitor.get` | `view`       | Keine                                                               |
| `monitor.configure`                          | `manage`     | `Rules`, `Publish`                                                  |
| `monitor.replay`                             | `manage`     | `ID`                                                                |
| `audit.list`                                 | `manage`     | Keine. Ohne Arbeitsbereich nur für den Inhaber der Installation.    |

### Konten und Zugriff

Diese Aktionen erfordern keinen Arbeitsbereich. Das Gateway prüft Ihre Rolle in der in der Eingabe angegebenen Organisation oder im angegebenen Team.

| Aktion                          | Wer kann die Aktion ausführen?             | Eingabe                                             |
| ------------------------------- | ------------------------------------------ | --------------------------------------------------- |
| `login`                         | Alle                                       | `Email`, `Password`                                 |
| `accept`, `reset`               | Person mit dem Einmaltoken                 | `Token`, `Password`                                 |
| `oidc.login`                    | Person mit einem verknüpften Konto         | `Token`                                             |
| `oidc.link`                     | Ihr Konto                                  | `Token`                                             |
| `identity.list`, `session.list` | Ihr Konto                                  | Keine                                               |
| `action.describe`               | Jede angemeldete Person                    | `Action`                                            |
| `session.revoke`                | Ihr Konto                                  | `ID`                                                |
| `organization.create`           | Inhaber der Installation                   | `Name`                                              |
| `team.create`                   | `manage` für die Organisation              | `Name`, `Organization`                              |
| `workspace.create`              | `manage` für das Team                      | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` für den Geltungsbereich     | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` für den Geltungsbereich     | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` für den Geltungsbereich     | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` für beide Teams             | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` für den Geltungsbereich     | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | Ersteller oder Personen mit `manage_roles` | `ID`                                                |
| `recover`                       | Inhaber der Installation                   | `User`                                              |
| `hybrid.status`                 | Inhaber der Installation                   | Keine                                               |
| `hybrid.replay`                 | Inhaber der Installation                   | `ID`                                                |

Ein Dienstkonto kann `identity.list` und `action.describe` verwenden, aber keine der anderen Aktionen in dieser Tabelle.

## Verwaltungs-API direkt aufrufen {#api}

Die Konsole und die CLI verwenden dieselbe API. Ein Programm kann sie über HTTP und JSON aufrufen:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` ist das Eingabeobjekt als JSON-Zeichenfolge. Eine Nachricht darf bis zu 16 MiB groß sein. Eine Nachricht für `backup.restore` darf bis zu 64 MiB groß sein, wenn sie unkomprimiert ist und von einem angemeldeten Aufrufer stammt.
- Eine erfolgreiche Antwort enthält `requestId` und `resultJson`. Dekodieren Sie `resultJson` als JSON.
- Bei einem Fehler enthält `code` einen [Connect](https://connectrpc.com/docs/protocol/#error-codes)-Code und `message` den Gateway-Code. Der Header `X-Request-ID` enthält die Anfrage-ID.
- Bei einer falschen Eingabe enthalten die Fehlerdetails einen Text, das `field` und oft einen `hint`.

| `code`                | `message`                 | Bedeutung                                                                                                            |
| --------------------- | ------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Unbekannte Aktion, unbekanntes Feld oder unzulässiger Wert.                                                          |
| `unauthenticated`     | `authentication_required` | Das Token fehlt, ist falsch oder abgelaufen.                                                                         |
| `permission_denied`   | `permission_denied`       | Die Rolle erlaubt die Aktion nicht oder das Objekt gehört zu einem anderen Geltungsbereich.                          |
| `already_exists`      | `conflict`                | Das Objekt existiert bereits, oder sein Zustand lässt die Änderung nicht zu.                                         |
| `failed_precondition` | `preview_required`        | Die Bestätigung stimmt nicht mit dem aktuellen Zustand überein.                                                      |
| `resource_exhausted`  | `request_too_large`       | Die Anfrage überschreitet ihre Größenbegrenzung. Nichts wurde geändert.                                              |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` kann kein Archiv zurückgeben, das die Größenbegrenzungen einhält.                                    |
| `resource_exhausted`  | `rate_limited`            | Zu viele Passwort-, Einladungs- oder Wiederherstellungsversuche. Warten Sie die in `Retry-After` angegebene Zeit ab. |
| `not_found`           | `resource_unavailable`    | Das Objekt existiert nicht.                                                                                          |
| `unavailable`         | `provider_unavailable`    | Die Modellliste des Anbieters konnte nicht gelesen werden.                                                           |
| `unavailable`         | `state_unavailable`       | Die Datenbank ist nicht verfügbar. Die Änderung wurde möglicherweise gespeichert.                                    |
