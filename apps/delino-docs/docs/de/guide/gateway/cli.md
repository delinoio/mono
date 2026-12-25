# Befehlsreferenz

`delino-gateway` vereint den Server und das Verwaltungswerkzeug in einer ausführbaren Datei. `init` und die Option `ExpiresAt` von `service.create` erfordern eine neuere Version als 0.2.1. Die anderen Befehle sind in Version 0.2.1 verfügbar.

## Befehle

| Befehl                                                                | Funktion                                                                                                  |
| --------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                | Startet den Server. Er liest die [Einstellungen](/de/guide/gateway/settings).                             |
| `delino-gateway bootstrap <email>`                                    | Erstellt einmalig den Inhaber einer neuen Installation. Stellt eine direkte Verbindung zur Datenbank her. |
| `delino-gateway init [<directory>]`                                   | Erstellt eine [Docker-Compose-Installation](/de/guide/gateway/docker-compose).                            |
| `delino-gateway login <email>`                                        | Meldet Sie an und gibt eine persönliche Sitzung aus.                                                      |
| `delino-gateway rpc <action> [--input <file>]`                        | Führt eine [Verwaltungsaktion](#actions) aus.                                                             |
| `delino-gateway cloud login`                                          | Meldet Sie bei [Gateway Cloud](/de/guide/gateway/cloud) an und gibt ein Zugriffstoken aus.                |
| `delino-gateway cloud rpc <action> [--input <file>]`                  | Führt eine Verwaltungsaktion in Gateway Cloud aus.                                                        |
| `delino-gateway cloud register <name>`                                | Registriert eine Installation für Hybrid.                                                                 |
| `delino-gateway cloud list`                                           | Listet Ihre Installationen auf.                                                                           |
| `delino-gateway cloud get <id> [<before-unix>]`                       | Zeigt die Richtlinie, den Status und die Nutzung einer Installation an.                                   |
| `delino-gateway cloud publish <id> <expected-version> --input <file>` | Veröffentlicht eine Richtlinie.                                                                           |
| `delino-gateway cloud rotate <id>`                                    | Ersetzt die Zugangsdaten einer Installation.                                                              |
| `delino-gateway cloud revoke <id>`                                    | Beendet eine Registrierung endgültig.                                                                     |
| `delino-gateway version`                                              | Gibt die Version aus.                                                                                     |
| `delino-gateway help`                                                 | Gibt die Liste der Befehle aus.                                                                           |

`-h`, `--help` und `--version` nach einem Befehl geben nur die Hilfe oder die Version aus. Der Befehl wird nicht ausgeführt.

## Optionen

| Option             | Standardwert                                      | Bedeutung                                                                                                                               |
| ------------------ | ------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                              | Datei mit einem einzelnen JSON-Objekt von bis zu 32 MiB. `-` liest die Standardeingabe. Nur für `rpc`, `cloud rpc` und `cloud publish`. |
| `--json`           | Aus                                               | Gibt das Ergebnis und Fehler als JSON aus.                                                                                              |
| `--url <url>`      | `DELINO_GATEWAY_URL` oder `http://127.0.0.1:8080` | Adresse des Gateways. Für `cloud`-Befehle ist der Standardwert `https://gateway.api.delino.io`.                                         |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`                        | Arbeitsbereich für die Aktion. Bei `cloud rpc` funktioniert nur die Option.                                                             |

Die Adresse muss HTTPS verwenden. HTTP funktioniert nur mit einer Loopback-IP-Adresse wie `127.0.0.1`. Der Name `localhost` wird abgelehnt.

## Umgebungsvariablen

| Variable                        | Bedeutung                                                                                                        |
| ------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`            | Adresse des Gateways für `login` und `rpc`.                                                                      |
| `DELINO_GATEWAY_TOKEN`          | Token einer persönlichen Sitzung oder eines Dienstkontos für `rpc`.                                              |
| `DELINO_GATEWAY_WORKSPACE`      | Arbeitsbereichs-ID für `rpc`.                                                                                    |
| `DELINO_GATEWAY_PASSWORD`       | Passwort für `bootstrap` und `login`. Ist die Variable nicht gesetzt, übergeben Sie das Passwort über eine Pipe. |
| `DELINO_GATEWAY_CLOUD_TOKEN`    | Zugriffstoken für die `cloud`-Befehle.                                                                           |
| `DELINO_GATEWAY_LOGTO_ENDPOINT` | Anmeldeendpunkt für `cloud login`.                                                                               |
| `DELINO_GATEWAY_LOGTO_APP_ID`   | Anwendungs-ID für `cloud login`.                                                                                 |
| `NO_COLOR`                      | Jeder beliebige Wert deaktiviert die farbige Darstellung von Fehlern.                                            |

Der Befehl fragt im Terminal nie nach einem Passwort und speichert Sitzungen nie in einer Datei.

## Sitzung im Terminal behalten {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

Die Sitzung läuft nach 12 Stunden ab. `login` wählt Ihren ersten Arbeitsbereich aus. Um alle Ihre Arbeitsbereiche aufzulisten, verwenden Sie `delino-gateway rpc identity.list`. Verwenden Sie für Programme das Token eines [Dienstkontos](/de/guide/gateway/access#service-accounts).

## Ausgabe und Exit-Status

- Ergebnisse werden auf der Standardausgabe ausgegeben, Fehler auf der Standardfehlerausgabe.
- Ohne `--json` beginnt die Ausgabe mit der `Request ID` des Vorgangs und zeigt ein Feld pro Zeile an. Bei einer leeren Liste wird `No results.` ausgegeben.
- Der Exit-Status ist 0 bei Erfolg und 1 bei jedem Fehler.
- Für jeden Aufruf gilt ein Zeitlimit von zwei Minuten. Der Befehl wiederholt einen Aufruf nie.

Wenn die Verbindung während einer Änderung abbricht, prüfen Sie den aktuellen Zustand oder das [Auditprotokoll](/de/guide/gateway/access#audit), bevor Sie die Änderung erneut senden.

## Verwaltungsaktionen {#actions}

Senden Sie die Felder als ein einzelnes JSON-Objekt. Die Feldnamen beginnen mit einem Großbuchstaben. Eine Listenaktion gibt alle Einträge des Arbeitsbereichs zurück. Es gibt keine Paginierung.

Die Spalte **Berechtigung** gibt die erforderliche [Berechtigung](/de/guide/gateway/access#roles) im Arbeitsbereich an.

### Anbieter und Modelle

| Aktion              | Berechtigung  | Eingabe                                                                                               |
| ------------------- | ------------- | ----------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                               |
| `provider.list`     | `view`        | Keine                                                                                                 |
| `provider.set`      | `manage_keys` | [Anbieterfelder](/de/guide/gateway/providers#fields), `CreateOnly`                                    |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                |
| `credential.list`   | `view`        | Keine                                                                                                 |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` oder `Ref` sowie [Einschränkungen](/de/guide/gateway/providers#restrict) |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                     |
| `model.list`        | `view`        | `Provider`                                                                                            |
| `model.status`      | `view`        | `Provider`                                                                                            |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `Context`, `Features`, `RetiresAt`, `Replacement`          |
| `model.compare`     | `view`        | `Models`: Liste mit 2 bis 32 Objekten mit `Provider` und `ID`                                         |
| `model.retirements` | `view`        | `Days` von 0 bis 3650, `Provider`                                                                     |

### Aliase, Richtlinien und Konfiguration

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
| `backup.create`        | `manage_keys`              | `Password`                                                                                                           |
| `backup.restore`       | `manage` und `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                            |

### Virtuelle Schlüssel und Ausführungen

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
| `billing.set`                                | `manage`     | Die Felder von `billing.get` sowie `MicroUSD`                       |
| `budget.alerts`, `status.get`, `monitor.get` | `view`       | Keine                                                               |
| `monitor.configure`                          | `manage`     | `Rules`, `Publish`                                                  |
| `monitor.replay`                             | `manage`     | `ID`                                                                |
| `audit.list`                                 | `manage`     | Keine. Ohne Arbeitsbereich nur für den Inhaber der Installation.    |

### Konten und Zugriff

Diese Aktionen erfordern keinen Arbeitsbereich. Das Gateway prüft Ihre Rolle in der Organisation oder im Team, die bzw. das in der Eingabe angegeben ist.

| Aktion                          | Wer kann die Aktion ausführen?                 | Eingabe                                             |
| ------------------------------- | ---------------------------------------------- | --------------------------------------------------- |
| `login`                         | Alle                                           | `Email`, `Password`                                 |
| `accept`, `reset`               | Eine Person mit dem Einmaltoken                | `Token`, `Password`                                 |
| `oidc.login`                    | Eine Person mit einem verknüpften Konto        | `Token`                                             |
| `oidc.link`                     | Ihr Konto                                      | `Token`                                             |
| `identity.list`, `session.list` | Ihr Konto                                      | Keine                                               |
| `session.revoke`                | Ihr Konto                                      | `ID`                                                |
| `organization.create`           | Inhaber der Installation                       | `Name`                                              |
| `team.create`                   | `manage` für die Organisation                  | `Name`, `Organization`                              |
| `workspace.create`              | `manage` für das Team                          | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` für den Geltungsbereich         | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` für den Geltungsbereich         | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` für den Geltungsbereich         | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` für beide Teams                 | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` für den Geltungsbereich         | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | Der Ersteller oder Personen mit `manage_roles` | `ID`                                                |
| `recover`                       | Inhaber der Installation                       | `User`                                              |
| `hybrid.status`                 | Inhaber der Installation                       | Keine                                               |
| `hybrid.replay`                 | Inhaber der Installation                       | `ID`                                                |

Ein Dienstkonto kann `identity.list` ausführen, aber keine der anderen Aktionen in dieser Tabelle.

## Verwaltungs-API direkt aufrufen {#api}

Die Konsole und die CLI verwenden dieselbe API. Ein Programm kann sie mit HTTP und JSON aufrufen:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` ist das Eingabeobjekt als JSON-Zeichenfolge. Eine Nachricht darf bis zu 16 MiB groß sein.
- Eine erfolgreiche Antwort enthält `requestId` und `resultJson`. Dekodieren Sie `resultJson` als JSON.
- Bei einem Fehler enthält `code` einen [Connect](https://connectrpc.com/docs/protocol/#error-codes)-Code und `message` den Gateway-Code. Der Header `X-Request-ID` enthält die Anfrage-ID.

| `code`                | `message`                 | Bedeutung                                                                                   |
| --------------------- | ------------------------- | ------------------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Unbekannte Aktion, unbekanntes Feld oder unzulässiger Wert.                                 |
| `unauthenticated`     | `authentication_required` | Das Token fehlt, ist falsch oder abgelaufen.                                                |
| `permission_denied`   | `permission_denied`       | Die Rolle erlaubt die Aktion nicht oder das Objekt gehört zu einem anderen Geltungsbereich. |
| `already_exists`      | `conflict`                | Das Objekt existiert bereits oder sein Zustand lässt die Änderung nicht zu.                 |
| `failed_precondition` | `preview_required`        | Die Bestätigung stimmt nicht mit dem aktuellen Zustand überein.                             |
| `not_found`           | `resource_unavailable`    | Das Objekt existiert nicht.                                                                 |
| `unavailable`         | `provider_unavailable`    | Die Modellliste des Anbieters konnte nicht gelesen werden.                                  |
| `unavailable`         | `state_unavailable`       | Die Datenbank ist nicht verfügbar. Die Änderung wurde möglicherweise gespeichert.           |
