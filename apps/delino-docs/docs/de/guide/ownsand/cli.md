# Befehlszeilentool

Mit dem Befehl `delino ownsand` können Sie Sandboxes über ein Terminal, ein Skript oder einen CI-Job erstellen und verwenden.

## Installation {#install}

1. Laden Sie die Datei für Ihr System und `SHA256SUMS` aus dem neuesten [Delino CLI-Release](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) herunter.

   | System  | Dateien                                                |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`, `delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

2. Vergleichen Sie den Hashwert der Datei mit ihrem Eintrag in `SHA256SUMS`. Führen Sie unter Linux `sha256sum --check --ignore-missing SHA256SUMS` aus. Führen Sie unter macOS `shasum -a 256 <file>` aus.
3. Legen Sie die Datei unter dem Namen `delino` in einem Verzeichnis in Ihrem `PATH` ab. Unter Linux und macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. Führen Sie `delino ownsand help` aus. Der Befehl gibt die Liste der Befehle aus.

Dieselbe Datei enthält auch die Befehle für [SandRun](/de/guide/sandrun/cli), [SandCrew](/de/guide/sandcrew) und [SandFlow](/de/guide/sandflow) sowie gemeinsame Befehle wie `delino mcp`, `delino whoami` und `delino version`. Die CLI aktualisiert sich nicht selbst. Installieren Sie zum Aktualisieren die neuere Datei.

## Anmelden {#sign-in}

Die CLI verwendet einen [API-Schlüssel](/de/guide/ownsand/organizations#api-keys) der Organisation oder einen persönlichen:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

Der letzte Befehl zeigt die Geräte der Organisation an. In PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

Einige Befehle erfordern einen angemeldeten Benutzer und weisen einen API-Schlüssel mit `permission_denied` zurück. In den folgenden Tabellen sind sie mit **Benutzer** gekennzeichnet. Die CLI bietet dafür den Befehl `delino login`, der jedoch die Einstellungen `DELINO_LOGTO_ENDPOINT` und `DELINO_LOGTO_APP_ID` benötigt. Delino veröffentlicht in dieser Version keine Werte dafür. Verwenden Sie für diese Aufgaben die Konsole.

## Befehle {#commands}

Jeder Befehl akzeptiert `--help`. Verwenden Sie als IDs die vollständigen IDs, die die CLI und die Konsole anzeigen.

### Sandboxes und Dateien

| Befehl                                                  | Optionen                                                                                      |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | Siehe [Erstellungsoptionen](/de/guide/ownsand/sandboxes#options). `--wait` (Standard: `true`) |
| `delino ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                       |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                               |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                               |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                               |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                               |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                     |
| `delino ownsand file read <sandbox-id> <path>`          | `--to` (Standard: Standardausgabe)                                                            |
| `delino ownsand file write <sandbox-id> <path>`         | `--from` (Standard: Standardeingabe), `--mode` (Standard: `0644`)                             |

Für `--state` bei `sandbox list` sind die Werte `queued`, `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` oder `unreachable` zulässig. Unter [Befehle und Dateien](/de/guide/ownsand/commands-and-files) werden `exec` und `file` erläutert.

### Warm-Pools

| Befehl                                      | Optionen                                                                                                                                                                        |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand pool create`                | `--name` (erforderlich), `--target-count` (`0` bis `50`, erforderlich) und [Erstellungsoptionen](/de/guide/ownsand/sandboxes#options) außer `--priority` und `--max-queue-wait` |
| `delino ownsand pool list`                  | `--page-size`, `--page-token`                                                                                                                                                   |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                                                 |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`, `--idle-ttl`, `--max-ttl`, `--clear-max-ttl`, `--label`, `--clear-labels`                                                                                     |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                                                 |

### Snapshots und Vorlagen

| Befehl                                         | Optionen                                               |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot` (erforderlich), `--name` (erforderlich)   |
| `delino ownsand template list`                 | `--page-size`, `--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### Geräte

| Befehl                                              | Zugriff       | Optionen                                                                                                                                                                            |
| --------------------------------------------------- | ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | API-Schlüssel | `--state` (`online`, `offline` oder `removed`), `--page-size`, `--page-token`                                                                                                       |
| `delino ownsand device get <device-id>`             | API-Schlüssel |                                                                                                                                                                                     |
| `delino ownsand device set-limits <device-id>`      | Benutzer      | `--vcpu`, `--memory` (MiB) und `--disk` (GiB) sind erforderlich. `--vcpu-overcommit` (100 bis 400 in Schritten von 25) behält den aktuellen Wert bei, wenn Sie die Option weglassen |
| `delino ownsand device remove <device-id>`          | Benutzer      |                                                                                                                                                                                     |
| `delino ownsand enrollment-token create`            | Benutzer      | `--ttl` (Standard: `1h`, höchstens `24h`)                                                                                                                                           |
| `delino ownsand enrollment-token list`              | Benutzer      | `--page-size`, `--page-token`                                                                                                                                                       |
| `delino ownsand enrollment-token revoke <token-id>` | Benutzer      |                                                                                                                                                                                     |
| `delino ownsand agent-version get`                  | API-Schlüssel |                                                                                                                                                                                     |
| `delino ownsand agent-version set`                  | Benutzer      | `--mode` (`follow-default`, `pin` oder `hold`), `--version` (nur mit `pin`)                                                                                                         |

`device get --output json` zeigt die Hypervisor-Prüfungen eines Geräts mit den zugehörigen Details an.

### Organisation

Verwalten Sie Teammitglieder in [Delino Console](https://console.delino.io) unter **Einstellungen** → **Mitglieder**. Nur der Inhaber kann Administratoren ernennen oder die Inhaberschaft übertragen. Administratoren können einfache Mitglieder entfernen. Der Inhaber hat Administratorzugriff auf alle Produkte. Unter **Einstellungen** → **Berechtigungen** gewährt er allen anderen Mitgliedern, auch Administratoren der Organisation, Zugriff auf jedes einzelne Produkt.

| Befehl                                                         | Zugriff       | Optionen                                                                                       |
| -------------------------------------------------------------- | ------------- | ---------------------------------------------------------------------------------------------- |
| `delino ownsand billing status`                                | API-Schlüssel | Bei Verwendung eines API-Schlüssels werden weder Guthaben noch Nutzung angezeigt               |
| `delino ownsand org list`                                      | Benutzer      | `--page-size`, `--page-token`                                                                  |
| `delino ownsand org get`                                       | Benutzer      |                                                                                                |
| `delino ownsand api-key create`                                | Benutzer      | `--name` (erforderlich). Nur API-Schlüssel der Organisation (Inhaber oder Administrator)       |
| `delino ownsand api-key list`                                  | Benutzer      | `--page-size`, `--page-token`. Nur API-Schlüssel der Organisation (Inhaber oder Administrator) |
| `delino ownsand api-key revoke <api-key-id>`                   | Benutzer      | Nur API-Schlüssel der Organisation (Inhaber oder Administrator)                                |
| `delino login`, `delino logout`, `delino whoami`, `delino mcp` |               | Gemeinsame CLI-Befehle; siehe [Anmelden](#sign-in)                                             |

Die `api-key`-Unterbefehle verwalten nur API-Schlüssel der Organisation. Verwenden Sie die Konsole, um persönliche API-Schlüssel zu verwalten.

**Warnung:** Die Befehle `delete`, `remove` und `revoke` fragen nicht nach einer Bestätigung.

## Globale Optionen und Variablen {#global-flags}

| Option                | Variable            | Standardwert                    | Bedeutung                                                                                                               |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | keiner                          | API-Schlüssel. Dafür gibt es keine Option                                                                               |
| `--org <id>`          | `OWNSAND_ORG`       | keiner                          | Organisations-ID                                                                                                        |
| `--output text\|json` |                     | `text`                          | Ausgabeformat                                                                                                           |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` oder `relay`. Siehe [Direktverbindung und Relay](/de/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | aus                             | Diagnosemeldungen in die Standardfehlerausgabe schreiben                                                                |
| `--no-color`          | `NO_COLOR`          | Farbe ist aktiviert             | Farbausgabe deaktivieren                                                                                                |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Adresse der OwnSand-API                                                                                                 |

Eine Option hat Vorrang vor der zugehörigen Variable. Die Diagnosemeldungen von `--verbose` enthalten keine Zugangsdaten, Befehle, Ausgaben oder Dateiinhalte.

## Ausgabe in Skripten {#scripts}

- Mit `--output json` gibt die CLI ein einzelnes JSON-Objekt aus. Die Ausnahme ist `sandbox exec`: Dieser Befehl [gibt für jedes Ereignis ein JSON-Objekt pro Zeile aus](/de/guide/ownsand/commands-and-files#run-a-command), und die letzte Zeile enthält das Ergebnis (`exited`, `failed`, `sandbox_ended` oder `data_path_error`). Feldnamen haben die Form `sandbox_id`, Zustände die Form `SANDBOX_STATE_RUNNING`. Große Ganzzahlen wie `memory_mib` sind Zeichenfolgen.
- Listen enthalten höchstens 50 Einträge, mit `--page-size` bis zu 200. Wenn es weitere Ergebnisse gibt, enthält das JSON-Objekt das Feld `next_page_token`. Im Textformat gibt die CLI `More results: pass --page-token <token>` aus. Übergeben Sie diesen Wert an `--page-token`.
- Ergebnisse gehen an die Standardausgabe, Meldungen und Fehler an die Standardfehlerausgabe.

Dieses Beispiel löscht alle laufenden Sandboxes mit dem Label `owner=ci` auf der ersten Seite der Liste:

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### Exit-Status

| Status | Bedeutung                                                                                |
| ------ | ---------------------------------------------------------------------------------------- |
| `0`    | Erfolg                                                                                   |
| `1`    | Der Vorgang ist fehlgeschlagen. Die Meldung in der Standardfehlerausgabe nennt den Grund |
| `2`    | Falscher Befehl oder falsche Option. Die CLI hat keine Anfrage gesendet                  |
| `130`  | Sie haben Strg+C gedrückt                                                                |

`sandbox exec` hat einen [eigenen Exit-Status](/de/guide/ownsand/commands-and-files#exit-status).

## Nächste Schritte

- [Sandboxes](/de/guide/ownsand/sandboxes): Erstellungsoptionen und Zustände.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Fehlermeldungen.
