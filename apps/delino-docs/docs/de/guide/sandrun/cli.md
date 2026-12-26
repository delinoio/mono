# CLI-Referenz

Mit dem Befehl `sandrun` können Sie Entwicklungssitzungen über ein Terminal oder ein Skript nutzen. Er enthält auch den [MCP-Server](/de/guide/sandrun/mcp) für Coding-Agenten.

Diese Seite beschreibt Version `0.1`.

## Installation und Aktualisierung

Laden Sie die Datei für Ihr System von der Seite mit den [SandRun-CLI-Releases](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) herunter:

| System  | Dateien                                                  |
| ------- | -------------------------------------------------------- |
| Linux   | `sandrun-linux-amd64`, `sandrun-linux-arm64`             |
| macOS   | `sandrun-darwin-amd64`, `sandrun-darwin-arm64`           |
| Windows | `sandrun-windows-amd64.exe`, `sandrun-windows-arm64.exe` |

Jedes Release enthält außerdem die Datei `SHA256SUMS`. Prüfen Sie unter Linux den Download im selben Verzeichnis:

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

Verwenden Sie unter macOS `shasum -a 256 --ignore-missing -c SHA256SUMS`.

Installieren Sie anschließend die Datei. Unter Linux und macOS:

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
```

Die CLI aktualisiert sich nicht automatisch. Installieren Sie für eine Aktualisierung die Datei eines neueren Releases. Um die CLI zu entfernen, löschen Sie die Datei und das Konfigurationsverzeichnis.

## Authentifizierung

Die CLI benötigt einen [persönlichen API-Schlüssel](/de/guide/sandrun/organization) in der Umgebungsvariablen `SANDRUN_API_KEY`. Für den Schlüssel gibt es keine Befehlszeilenoption, da andere Benutzer des Computers die Befehlszeilen lesen können.

Ein persönlicher API-Schlüssel funktioniert nur für `sandrun session` und `sandrun mcp`. Alle anderen Befehle, die Daten lesen oder ändern, erfordern eine Anmeldung mit `sandrun login`. Dafür ist eine Anwendungs-ID erforderlich, die Delino in dieser Version nicht veröffentlicht. Daher bricht `sandrun login` mit folgender Fehlermeldung ab:

```text
error: logto: the tenant endpoint and the application ID are required (SANDRUN_LOGTO_ENDPOINT and SANDRUN_LOGTO_APP_ID)
```

Verwenden Sie für diese Aufgaben die [Konsole](https://sandrun.delino.io):

| Befehle                                | Seite in der Konsole                     |
| -------------------------------------- | ---------------------------------------- |
| `org create`, `org list`, `org delete` | **Organisationen** und **Einstellungen** |
| `org-settings`                         | **Einstellungen**                        |
| `member`                               | **Mitglieder**                           |
| `ownsand`, `github`                    | **Integrationen**                        |
| `profile`                              | **Runner-Profile**                       |
| `request`, `runner`, `status`          | **Anfragen**, **Runner**, **Übersicht**  |
| `api-key`                              | **API-Schlüssel**                        |

## Organisation auswählen

Die CLI verwendet den ersten verfügbaren Wert aus dieser Liste:

1. die Option `--org <organization-id>`
2. die Umgebungsvariable `SANDRUN_ORG`
3. die mit `sandrun org use <organization-id>` gespeicherte ID

Wenn Sie einen API-Schlüssel verwenden, wählen Sie die Organisation aus, in der Sie den Schlüssel erstellt haben. Bei einer anderen Organisation zeigt die CLI `not_found: organization not found` an.

## Globale Optionen

| Option                | Wirkung                                                                                  |
| --------------------- | ---------------------------------------------------------------------------------------- |
| `--org <id>`          | Wählt die Organisation aus.                                                              |
| `--output text\|json` | Wählt das Ausgabeformat aus. Der Standardwert ist `text`.                                |
| `--no-color`          | Deaktiviert die Farbausgabe.                                                             |
| `--verbose`           | Schreibt Debug-Protokolle in die Standardfehlerausgabe.                                  |
| `--api-url <url>`     | Verwendet eine andere API-Adresse. Der Standardwert ist `https://sandrun.api.delino.io`. |

Sie können globale Optionen vor oder nach dem Befehl angeben. Geben Sie sie bei Befehlen mit dem Trennzeichen `--` vor diesem Zeichen an.

## Sitzungsbefehle

| Befehl                                                               | Funktion                                                                                        |
| -------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `sandrun session profiles`                                           | Listet die Runner-Profile für Entwicklungssitzungen auf.                                        |
| `sandrun session create [flags] <profile-name>`                      | Erstellt eine Sitzung und gibt sie aus.                                                         |
| `sandrun session wait [flags] <session-id>`                          | Wartet, bis die Sitzung läuft oder endet.                                                       |
| `sandrun session list [flags]`                                       | Listet Ihre noch nicht beendeten Sitzungen auf.                                                 |
| `sandrun session get <session-id>`                                   | Gibt eine einzelne Sitzung aus.                                                                 |
| `sandrun session sync [flags] <session-id> [<local-dir>]`            | Kopiert einen Git-Arbeitsbaum in den Arbeitsbereich. Der Standard ist das aktuelle Verzeichnis. |
| `sandrun session exec [flags] <session-id> -- <command> [arguments]` | Führt einen Befehl aus.                                                                         |
| `sandrun session attach [flags] <session-id> <exec-id>`              | Zeigt die Ausgabe und das Ergebnis eines mit `exec` gestarteten Befehls an.                     |
| `sandrun session download <session-id> <guest-path> <local-path>`    | Kopiert eine Datei oder ein Verzeichnis auf Ihren Computer.                                     |
| `sandrun session pause <session-id>`                                 | Pausiert eine Sitzung.                                                                          |
| `sandrun session resume <session-id>`                                | Stellt eine pausierte Sitzung in die Warteschlange, um sie fortzusetzen.                        |
| `sandrun session delete <session-id>`                                | Löscht eine Sitzung oder bricht sie ab, solange sie noch wartet.                                |

| Befehl   | Option                    | Standardwert   | Wirkung                                                         |
| -------- | ------------------------- | -------------- | --------------------------------------------------------------- |
| `create` | `--label <text>`          | —              | Ein Anzeigename mit höchstens 100 Zeichen                       |
| `create` | `--wait <duration>`       | kein Warten    | Wartet, bis die Sitzung läuft oder endet                        |
| `wait`   | `--timeout <duration>`    | unbegrenzt     | Beendet das Warten nach dieser Zeit                             |
| `list`   | `--all`                   | aus            | Schließt die Sitzungen anderer Mitglieder ein                   |
| `list`   | `--include-ended`         | aus            | Schließt beendete Sitzungen ein                                 |
| `sync`   | `--force`                 | aus            | Entfernt die Sperre eines abgebrochenen `sync`-Vorgangs         |
| `exec`   | `--cwd <directory>`       | Arbeitsbereich | Das Arbeitsverzeichnis des Befehls                              |
| `exec`   | `--env KEY=VALUE`         | —              | Eine Umgebungsvariable. Sie können die Option mehrfach angeben. |
| `exec`   | `--timeout <duration>`    | unbegrenzt     | Beendet den Befehl nach dieser Zeit                             |
| `attach` | `--stdout-offset <bytes>` | `0`            | Das erste anzuzeigende Byte der Standardausgabe                 |
| `attach` | `--stderr-offset <bytes>` | `0`            | Das erste anzuzeigende Byte der Standardfehlerausgabe           |

Eine Zeitdauer ist eine Zahl mit einer Einheit, zum Beispiel `30s`, `10m`, `2h` oder `1h30m`. Verwenden Sie für Tage eine ganze Zahl, zum Beispiel `2d`.

Unter [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions) erfahren Sie, wie Sie die Befehle verwenden.

## Weitere Befehle

| Befehl                              | Funktion                                                                                                                               |
| ----------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun mcp [--pass-env <name>]`   | Startet den [MCP-Server](/de/guide/sandrun/mcp).                                                                                       |
| `sandrun org use <organization-id>` | Speichert die Standardorganisation. Bei Verwendung eines API-Schlüssels speichert die CLI die ID ohne Prüfung.                         |
| `sandrun version`                   | Gibt die Version aus.                                                                                                                  |
| `sandrun help`                      | Listet alle Befehle auf. Verwenden Sie `--help`, um die Optionen eines Befehls anzuzeigen, zum Beispiel `sandrun session exec --help`. |

## Umgebungsvariablen

| Variable             | Verwendung                                     |
| -------------------- | ---------------------------------------------- |
| `SANDRUN_API_KEY`    | Der persönliche API-Schlüssel                  |
| `SANDRUN_ORG`        | Die Organisations-ID                           |
| `SANDRUN_API_URL`    | Die API-Adresse, entspricht `--api-url`        |
| `SANDRUN_CONFIG_DIR` | Das Verzeichnis für gespeicherte Einstellungen |
| `NO_COLOR`           | Deaktiviert die Farbausgabe                    |

Das Standardverzeichnis für gespeicherte Einstellungen ist `~/.config/sandrun` unter Linux, `~/Library/Application Support/sandrun` unter macOS und `%AppData%\sandrun` unter Windows. Es enthält die gespeicherte Organisation. Die CLI speichert den API-Schlüssel nicht.

## Exit-Codes

| Code  | Bedeutung                                                                         |
| ----- | --------------------------------------------------------------------------------- |
| `0`   | Erfolg                                                                            |
| `1`   | Der Vorgang ist fehlgeschlagen oder eine Sitzung lief am Ende der Wartezeit nicht |
| `2`   | Die Befehlszeile ist fehlerhaft                                                   |
| `130` | Sie haben `exec` oder `attach` unterbrochen                                       |

Im Textformat geben `session exec` und `session attach` den Exit-Code des Befehls oder einen der folgenden Codes zurück:

| Code      | Bedeutung                                                                                 |
| --------- | ----------------------------------------------------------------------------------------- |
| `124`     | Die mit `--timeout` festgelegte Zeitüberschreitung hat den Befehl beendet.                |
| `125`     | Die Sitzung endete vor dem Befehl.                                                        |
| `127`     | Der Befehl konnte nicht gestartet werden, zum Beispiel weil das Programm nicht existiert. |
| `128` + n | Das Signal n hat den Befehl beendet.                                                      |
| `255`     | Die Verbindung ist fehlgeschlagen oder ein Teil der Ausgabe ist verloren gegangen.        |

Ein Befehl kann diese Codes auch selbst zurückgeben. Um das genaue Ergebnis in einem Skript zu ermitteln, verwenden Sie das JSON-Format.

## JSON-Ausgabe

Mit `--output json` schreibt jeder Befehl JSON in die Standardausgabe. Fehler werden als Text in die Standardfehlerausgabe geschrieben.

Listen enthalten ein Feld mit einem Array:

```sh
sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` und `session attach` geben pro Zeile ein Objekt aus. Wenn ein Befehl ausgeführt wurde, gibt die CLI in diesem Format den Exit-Code `0` zurück. Lesen Sie `exit_code` aus, um das Ergebnis des Befehls zu ermitteln.

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| Ereignis           | Bedeutung                                                                                                                        |
| ------------------ | -------------------------------------------------------------------------------------------------------------------------------- |
| `started`          | Der Befehl wurde gestartet.                                                                                                      |
| `stdout`, `stderr` | Ein Teil der Ausgabe in `data` mit seiner Position in `offset`                                                                   |
| `output_truncated` | Ein Teil der Ausgabe ist nicht mehr verfügbar.                                                                                   |
| `exited`           | Der Befehl wurde beendet. Das Ereignis enthält `exit_code` oder `signal` sowie `timed_out`.                                      |
| `failed`           | Der Befehl konnte nicht gestartet werden. `reason` und `message` geben die Ursache an.                                           |
| `sandbox_ended`    | Die Sitzung endete vor dem Befehl.                                                                                               |
| `stream_error`     | Die Verbindung ist fehlgeschlagen, aber der Befehl läuft möglicherweise noch. Verwenden Sie `attach` mit den jeweiligen Offsets. |
