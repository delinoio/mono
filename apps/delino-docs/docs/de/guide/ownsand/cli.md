# Kommandozeilentool

Mit `ownsand` können Sie Sandboxes über ein Terminal, ein Skript oder einen CI-Job erstellen und verwenden.

## Installation {#install}

1. Laden Sie die Datei für Ihr System und `SHA256SUMS` aus dem neuesten [Release der OwnSand-CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true) herunter.

   | System  | Dateien                                                  |
   | ------- | -------------------------------------------------------- |
   | Linux   | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS   | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. Vergleichen Sie den Hashwert der Datei mit ihrem Eintrag in `SHA256SUMS`. Führen Sie unter Linux `sha256sum --check --ignore-missing SHA256SUMS` aus. Führen Sie unter macOS `shasum -a 256 <file>` aus.
3. Legen Sie die Datei unter dem Namen `ownsand` in einem Verzeichnis ab, das in `PATH` aufgeführt ist. Unter Linux und macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. Führen Sie `ownsand help` aus. Der Befehl gibt die Liste der verfügbaren Befehle aus.

Die CLI aktualisiert sich nicht selbst und bietet keinen Befehl zur Anzeige ihrer Version. Installieren Sie zum Aktualisieren die neuere Datei.

## Anmelden {#sign-in}

Die CLI verwendet einen [API-Schlüssel](/de/guide/ownsand/organizations#api-keys) der Organisation:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

Der letzte Befehl zeigt die Geräte der Organisation an. In PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

Einige Befehle erfordern einen angemeldeten Benutzer und lehnen einen API-Schlüssel mit `permission_denied` ab. In den folgenden Tabellen sind sie mit **Benutzer** gekennzeichnet. Die CLI bietet dafür den Befehl `ownsand login`, der jedoch die Einstellungen `OWNSAND_LOGTO_ENDPOINT` und `OWNSAND_LOGTO_APP_ID` benötigt. Delino veröffentlicht in dieser Version keine Werte dafür. Verwenden Sie für diese Aufgaben die Konsole.

## Befehle {#commands}

Jeder Befehl akzeptiert `--help`. Verwenden Sie die vollständigen IDs, die in der CLI und der Konsole angezeigt werden.

### Sandboxes und Dateien

| Befehl                                           | Optionen                                                                                      |
| ------------------------------------------------ | --------------------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | Siehe [Erstellungsoptionen](/de/guide/ownsand/sandboxes#options). `--wait` (Standard: `true`) |
| `ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                       |
| `ownsand sandbox get <sandbox-id>`               |                                                                                               |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                               |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                               |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                               |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                     |
| `ownsand file read <sandbox-id> <path>`          | `--to` (Standard: Standardausgabe)                                                            |
| `ownsand file write <sandbox-id> <path>`         | `--from` (Standard: Standardeingabe), `--mode` (Standard: `0644`)                             |

Die Option `--state` von `sandbox list` akzeptiert die Werte `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` oder `unreachable`. Unter [Befehle und Dateien](/de/guide/ownsand/commands-and-files) finden Sie Erläuterungen zu `exec` und `file`.

### Snapshots und Vorlagen

| Befehl                                  | Optionen                                               |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot` (erforderlich), `--name` (erforderlich)   |
| `ownsand template list`                 | `--page-size`, `--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### Geräte

| Befehl                                       | Zugriff       | Optionen                                                                                                                                                                          |
| -------------------------------------------- | ------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ownsand device list`                        | API-Schlüssel | `--state` (`online`, `offline` oder `removed`), `--page-size`, `--page-token`                                                                                                     |
| `ownsand device get <device-id>`             | API-Schlüssel |                                                                                                                                                                                   |
| `ownsand device set-limits <device-id>`      | Benutzer      | `--vcpu`, `--memory` (MiB) und `--disk` (GiB) sind erforderlich. `--vcpu-overcommit` (100 bis 400 in 25er-Schritten) behält den aktuellen Wert bei, wenn Sie die Option weglassen |
| `ownsand device remove <device-id>`          | Benutzer      |                                                                                                                                                                                   |
| `ownsand enrollment-token create`            | Benutzer      | `--ttl` (Standard: `1h`, höchstens `24h`)                                                                                                                                         |
| `ownsand enrollment-token list`              | Benutzer      | `--page-size`, `--page-token`                                                                                                                                                     |
| `ownsand enrollment-token revoke <token-id>` | Benutzer      |                                                                                                                                                                                   |
| `ownsand agent-version get`                  | API-Schlüssel |                                                                                                                                                                                   |
| `ownsand agent-version set`                  | Benutzer      | `--mode` (`follow-default`, `pin` oder `hold`), `--version` (nur mit `pin`)                                                                                                       |

`device get --format json` zeigt die Hypervisor-Prüfungen eines Geräts mit den zugehörigen Details an.

### Organisation

| Befehl                                             | Zugriff       | Optionen                                                             |
| -------------------------------------------------- | ------------- | -------------------------------------------------------------------- |
| `ownsand billing status`                           | API-Schlüssel | Mit einem API-Schlüssel werden weder Guthaben noch Nutzung angezeigt |
| `ownsand org list`                                 | Benutzer      | `--page-size`, `--page-token`                                        |
| `ownsand org create`                               | Benutzer      | `--name` (erforderlich)                                              |
| `ownsand org get`                                  | Benutzer      |                                                                      |
| `ownsand org transfer <user-id>`                   | Benutzer      |                                                                      |
| `ownsand org delete`                               | Benutzer      |                                                                      |
| `ownsand member list`                              | Benutzer      | `--page-size`, `--page-token`                                        |
| `ownsand member invite`                            | Benutzer      | `--role` (`member` oder `admin`, Standard: `member`)                 |
| `ownsand member invitations`                       | Benutzer      | `--page-size`, `--page-token`                                        |
| `ownsand member revoke-invitation <invitation-id>` | Benutzer      |                                                                      |
| `ownsand member accept`                            | Benutzer      | `--secret-file` (Standard: Standardeingabe)                          |
| `ownsand member set-role <user-id>`                | Benutzer      | `--role` (erforderlich)                                              |
| `ownsand member remove <user-id>`                  | Benutzer      |                                                                      |
| `ownsand api-key create`                           | Benutzer      | `--name` (erforderlich)                                              |
| `ownsand api-key list`                             | Benutzer      | `--page-size`, `--page-token`                                        |
| `ownsand api-key revoke <api-key-id>`              | Benutzer      |                                                                      |
| `ownsand login`, `ownsand logout`                  |               | Siehe [Anmelden](#sign-in)                                           |

**Warnung:** Die Befehle `delete`, `remove` und `revoke` fragen nicht nach einer Bestätigung.

## Globale Optionen und Variablen {#global-flags}

| Option                | Variable            | Standard                        | Bedeutung                                                                                                               |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | keiner                          | API-Schlüssel. Dafür gibt es keine Option                                                                               |
| `--org <id>`          | `OWNSAND_ORG`       | keiner                          | Organisations-ID                                                                                                        |
| `--format text\|json` |                     | `text`                          | Ausgabeformat                                                                                                           |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` oder `relay`. Siehe [Direktverbindung und Relay](/de/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | aus                             | Diagnosemeldungen auf die Standardfehlerausgabe schreiben                                                               |
| `--no-color`          | `NO_COLOR`          | Farbe ist aktiviert             | Farbausgabe deaktivieren                                                                                                |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Adresse der OwnSand-API                                                                                                 |

Eine Option hat Vorrang vor der zugehörigen Variable. Die Diagnosemeldungen von `--verbose` enthalten keine Anmeldedaten, Befehle, Ausgaben oder Dateiinhalte.

## Ausgabe in Skripten {#scripts}

- Mit `--format json` gibt die CLI ein einzelnes JSON-Objekt aus. Feldnamen haben die Form `sandbox_id`, Zustände die Form `SANDBOX_STATE_RUNNING`. Große Ganzzahlen wie `memory_mib` sind Zeichenfolgen.
- Listen enthalten höchstens 50 Einträge, mit `--page-size` bis zu 200. Wenn es weitere Ergebnisse gibt, enthält das JSON-Objekt das Feld `next_page_token`. Im Textformat gibt die CLI `More results: pass --page-token <token>` aus. Übergeben Sie diesen Wert an `--page-token`.
- Ergebnisse werden auf die Standardausgabe geschrieben. Meldungen und Fehler werden auf die Standardfehlerausgabe geschrieben.

Dieses Beispiel löscht alle laufenden Sandboxes mit dem Label `owner=ci` auf der ersten Seite der Liste:

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
```

### Exit-Status

| Status | Bedeutung                                                                                   |
| ------ | ------------------------------------------------------------------------------------------- |
| `0`    | Erfolg                                                                                      |
| `1`    | Der Vorgang ist fehlgeschlagen. Die Meldung auf der Standardfehlerausgabe gibt den Grund an |
| `2`    | Ungültiger Befehl oder ungültige Option. Die CLI hat keine Anfrage gesendet                 |
| `130`  | Sie haben Strg+C gedrückt                                                                   |

`sandbox exec` hat [einen eigenen Exit-Status](/de/guide/ownsand/commands-and-files#exit-status).

## Nächste Schritte

- [Sandboxes](/de/guide/ownsand/sandboxes): Erstellungsoptionen und Zustände.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Fehlermeldungen.
