# Entwicklungssitzungen

Eine Entwicklungssitzung ist eine Sandbox für einen einzelnen Benutzer. Sie kopieren Ihre Arbeitsdateien hinein, führen Builds und Tests auf einem anderen System aus und laden die Ergebnisse herunter. So können Sie beispielsweise einen macOS-Build von einem Linux-Computer aus testen.

Sie nutzen Entwicklungssitzungen mit der [CLI](/de/guide/sandrun/cli), dem [MCP-Server](/de/guide/sandrun/mcp) für Coding-Agenten oder dem [Go SDK](/de/guide/sandrun/go-sdk). In der Konsole können Sie Sitzungen auflisten, pausieren, fortsetzen und löschen, aber keine Befehle, Ausgaben oder Dateien einsehen.

SandRun-Entwicklungssitzungen werden aus Kompatibilitätsgründen weiterhin unterstützt. Verwenden Sie für neue Entwicklungsworkflows direkt [OwnSand-Sandboxes](/de/guide/ownsand/sandboxes), [SandCrew-Sitzungen](/de/guide/sandcrew) oder [SandFlow-Workflows](/de/guide/sandflow).

## Bevor Sie beginnen

- Ein Administrator muss ein Runner-Profil mit dem Workload-Typ **Entwicklungssitzung** erstellen. Das zugehörige Image muss die Tools für Ihr Projekt enthalten. Siehe [Runner-Profile](/de/guide/sandrun/profiles) und [Runner-Images](/de/guide/sandrun/images).
- Sie benötigen die Delino-CLI und einen persönlichen API-Schlüssel. Im [Schnellstart](/de/guide/sandrun/quickstart) wird beides erklärt.
- Für `sync` benötigen Sie `git` auf Ihrem Computer und ein Verzeichnis in einem Git-Repository.

Die Beispiele verwenden das Profil `macos-dev` mit dem Arbeitsbereichspfad `/Users/Shared/work`.

## Sitzung erstellen

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

`session profiles` listet die Profile mit ihrem System, ihren Ressourcen, ihrem Arbeitsbereichspfad und ihren Zeitlimits auf. `session create` gibt die Sitzung mit ihrer `dev_session_id` und ihrem Status aus.

- Ohne `--wait` endet der Befehl sofort, und die Sitzung befindet sich in der Regel noch in der Warteschlange.
- Mit `--wait` endet der Befehl, sobald die Sitzung läuft oder endet oder die angegebene Zeit abgelaufen ist. Der Exit-Code ist `1`, wenn die Sitzung zu diesem Zeitpunkt nicht läuft. Eine noch wartende Sitzung bleibt in der Warteschlange. Um erneut zu warten, führen Sie `delino sandrun session wait --timeout 10m <session-id>` aus.
- Die Bezeichnung dient nur zur Anzeige und darf höchstens 100 Zeichen lang sein.
- Damit ein erneuter Versuch keine zweite Sitzung erstellt, zum Beispiel nach einem Verbindungsabbruch, übergeben Sie beim ersten Versuch und bei jeder Wiederholung dieselbe UUID v7 als `--client-request-id`. Ein erneuter Versuch mit derselben ID, demselben Profil und derselben Bezeichnung gibt die erste Sitzung zurück. Mit einem anderen Profil oder einer anderen Bezeichnung lehnt SandRun die ID ab.

Eine Sitzung kann folgende Status haben:

| Status          | Bedeutung                                                                                                                                                                             |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `queued`        | Die Sitzung wartet auf freie Kapazität auf einem Gerät.                                                                                                                               |
| `starting`      | SandRun bereitet die Sandbox vor.                                                                                                                                                     |
| `running`       | Sie können Befehle ausführen und Dateien kopieren.                                                                                                                                    |
| `pausing`       | SandRun pausiert die Sitzung.                                                                                                                                                         |
| `paused`        | Die Sitzung ist pausiert. Dateien und Prozesse bleiben erhalten, aber Sie können keine Befehle ausführen und keine Dateien kopieren.                                                  |
| `resume-queued` | Sie haben die Sitzung fortgesetzt, und sie wartet, bis ihr Gerät sie weiter ausführen kann.                                                                                           |
| `resuming`      | Die Sitzung wird fortgesetzt.                                                                                                                                                         |
| `ended`         | Sie haben die Sitzung gelöscht, oder sie hat ein Zeitlimit erreicht.                                                                                                                  |
| `canceled`      | Die Sitzung wurde vor dem Start gelöscht oder ihr Profil wurde entfernt.                                                                                                              |
| `expired`       | Die Sitzung hat die maximale Wartezeit in der Warteschlange überschritten.                                                                                                            |
| `failed`        | Die Sandbox konnte nicht gestartet werden, kein Gerät kann das Profil ausführen, eine pausierte Sitzung konnte nicht wiederhergestellt werden oder die Sandbox ist verloren gegangen. |

`delino sandrun session get <session-id>` zeigt den Status in der Form `REQUEST_STATE_RUNNING` an. Bei einer beendeten Sitzung gibt `end_reason` den Grund an. Unter [Warteschlange und Runner](/de/guide/sandrun/queue) werden alle Gründe erklärt.

## Dateien in die Sitzung kopieren

Öffnen Sie das Repository und führen Sie folgenden Befehl aus:

```sh
delino sandrun session sync <session-id>
```

Um ein anderes Verzeichnis zu kopieren, geben Sie dessen Pfad nach der Sitzungs-ID an. Der Inhalt des Verzeichnisses wird in den Arbeitsbereichspfad des Profils kopiert. Verwenden Sie für jede Sitzung nur ein lokales Verzeichnis. Wenn Sie ein zweites Verzeichnis kopieren, löscht `sync` die Dateien des ersten Verzeichnisses.

SandRun kopiert die von Git versionierten Dateien sowie nicht versionierte Dateien, die Git nicht ignoriert. Beim nächsten Aufruf von `sync` werden nur die Änderungen übertragen.

| Element                                                | Verhalten von sync                                                                   |
| ------------------------------------------------------ | ------------------------------------------------------------------------------------ |
| Geänderte und neue Dateien                             | Kopiert sie. Sie müssen sie nicht vorher committen.                                  |
| Dateien, die Sie lokal gelöscht haben                  | Löscht sie im Arbeitsbereich.                                                        |
| Ignorierte Dateien wie `.env` oder `node_modules`      | Kopiert sie nicht.                                                                   |
| Das Verzeichnis `.git`                                 | Kopiert es nicht. Git-Befehle im Arbeitsbereich finden Ihr Repository daher nicht.   |
| Submodule und verschachtelte Repositorys               | Überspringt sie mit einer Warnung. Ein Skript in der Sitzung muss sie herunterladen. |
| Dateien, die ein Befehl im Arbeitsbereich erstellt hat | Behält sie bei, zum Beispiel Build-Ausgaben.                                         |
| Kopierte Dateien, die ein Befehl geändert hat          | Stellt sie erst wieder her, wenn Sie die lokale Datei ändern.                        |
| Symbolische Links                                      | Erstellt Links.                                                                      |
| Ausführungsberechtigung                                | Behält sie bei.                                                                      |

Ein Aufruf von `sync` kann höchstens 100 MiB pro geänderter Datei und 2 GiB für alle geänderten Dateien zusammen kopieren. Wenn eine Datei zu groß ist, kopiert `sync` nichts und listet die Datei auf.

Ein macOS-Gastsystem unterscheidet nicht zwischen Namen, die sich nur in der Groß- und Kleinschreibung unterscheiden. `sync` bricht vor dem Kopieren ab, wenn zwei Pfade dort denselben Namen hätten.

In einer Sitzung kann immer nur ein `sync`-Vorgang gleichzeitig laufen. Wenn Sie einen `sync`-Vorgang abbrechen und der nächste eine Sperre meldet, führen Sie `delino sandrun session sync --force <session-id>` aus. Tun Sie dies nur, wenn kein anderer `sync`-Vorgang läuft.

## Befehle ausführen

Geben Sie den Befehl nach `--` an:

```sh
delino sandrun session exec <session-id> -- make test
```

Der Befehl startet im Arbeitsbereich. Seine Ausgabe erscheint in Ihrem Terminal, und die CLI wird mit dem Exit-Code des Befehls beendet.

| Option              | Wirkung                                                                                                                      |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `--cwd <directory>` | Startet den Befehl in einem anderen Verzeichnis: mit einem absoluten Pfad oder einem Pfad im Arbeitsbereich.                 |
| `--env KEY=VALUE`   | Legt eine Umgebungsvariable fest. Sie können die Option mehrmals verwenden.                                                  |
| `--timeout 10m`     | Stoppt den Befehl nach dieser Zeit. Die CLI wird dann mit dem Exit-Code `124` beendet. Standardmäßig gibt es kein Zeitlimit. |

SandRun startet das Programm direkt, ohne Shell. Für Pipes, Variablen oder mehrere Befehle starten Sie eine Shell:

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

Hinweise:

- Befehle werden auf Linux- und macOS-Gastsystemen als `root` ausgeführt.
- Ein Befehl erhält keine Standardeingabe. Programme, die Eingaben erwarten, funktionieren nicht. Verwenden Sie deren nicht interaktive Optionen, zum Beispiel `--yes`.
- **Warnung:** Andere Benutzer Ihres Computers können die Werte von `--env` in der Prozessliste sehen. Der [MCP-Server](/de/guide/sandrun/mcp) kann Variablen ohne dieses Risiko übergeben.
- Der Befehl, seine Variablen und das Verzeichnis dürfen zusammen höchstens 256 KiB groß sein.

### Befehle mit langer Laufzeit

Ein Befehl läuft unabhängig von Ihrem Terminal. Wenn Sie Strg+C drücken oder die Verbindung abbricht, läuft der Befehl in der Sandbox weiter. Nach Strg+C gibt die CLI den Befehl aus, mit dem Sie sich wieder mit der Ausgabe verbinden:

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

`attach` zeigt die Ausgabe ab den angegebenen Positionen an und wird mit dem Exit-Code des Befehls beendet. Die Sandbox speichert jeweils die letzten 8 MiB der Standardausgabe und der Standardfehlerausgabe bis 10 Minuten nach dem Ende des Befehls. Wenn ein Teil nicht mehr verfügbar ist, gibt die CLI eine Warnung aus und wird mit dem Exit-Code `255` beendet.

Um einen Befehl zu stoppen, verwenden Sie `--timeout`, beenden Sie den Prozess mit einem weiteren `exec`-Aufruf oder löschen Sie die Sitzung.

## Ergebnisse herunterladen

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

Der erste Pfad befindet sich auf dem Gastsystem: ein absoluter Pfad oder ein Pfad im Arbeitsbereich. Der zweite Pfad befindet sich auf Ihrem Computer. Sie können eine Datei oder ein Verzeichnis herunterladen. Der Inhalt eines Verzeichnisses auf dem Gastsystem wird zum Inhalt des lokalen Verzeichnisses.

**Warnung:** Wenn der lokale Pfad bereits existiert, wird er beim Herunterladen ersetzt. Ein lokales Verzeichnis wird vollständig ersetzt, die Inhalte werden nicht zusammengeführt.

Wenn Sie ein Verzeichnis herunterladen, behält SandRun die Arbeitsdateien und den Git-Verlauf bei und entfernt die Git-Einstellungen und Hooks des Gastsystems. Der Befehl gibt eine Warnung aus, wenn er ein Git-Verzeichnis ändert. Remote-URLs und Einstellungen zur Branch-Nachverfolgung des Gastsystems werden entfernt. Eine Git-Konfigurationsdatei oder einen Hooks-Pfad können Sie nicht direkt herunterladen.

Die Limits liegen bei 500 MiB pro Datei und 2 GiB insgesamt. Um mehr herunterzuladen, komprimieren Sie die Dateien in der Sitzung oder teilen Sie sie dort auf.

## Sitzung pausieren und fortsetzen

```sh
delino sandrun session pause <session-id>
```

Beim Pausieren bleiben die Dateien und die laufenden Befehle der Sitzung erhalten. Die Befehle laufen weiter, wenn Sie die Sitzung fortsetzen:

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

Wählen Sie in der Konsole auf der Seite **Entwicklungssitzungen** die Option **Pausieren** oder **Fortsetzen**. Nur der Inhaber einer Sitzung kann sie pausieren und fortsetzen.

- Beide Befehle kehren sofort zurück. Sie können die Sitzung fortsetzen, wenn ihr Status `paused` ist.
- Eine fortgesetzte Sitzung wartet mit der Priorität und der maximalen Wartezeit ihres Profils in der Warteschlange. Sie kann nur auf dem Gerät weiterlaufen, auf dem sich ihre Sandbox befindet.
- Läuft vorher die maximale Wartezeit ab, ist die Sitzung wieder `paused`, und Sie können `resume` erneut ausführen. `wait` endet nicht, solange die Sitzung `paused` ist. Legen Sie daher `--timeout` fest.
- Die **Leerlauf-TTL** läuft während der Pause nicht weiter, die **Maximale TTL** dagegen schon.
- Eine pausierte Sitzung zählt weiterhin für das Sitzungslimit pro Nutzer. Mit den Standardeinstellungen des Geräteagenten belegt sie außerdem weiterhin ihre vCPUs und ihren Arbeitsspeicher auf dem Gerät und geht verloren, wenn das Gerät oder der Agent neu startet. Siehe [Pausieren und fortsetzen in OwnSand](/de/guide/ownsand/sandboxes#pause).

## Sitzung löschen

```sh
delino sandrun session delete <session-id>
```

Dadurch werden alle Dateien der Sitzung gelöscht und alle laufenden Befehle gestoppt. Sie können auch in der Konsole auf der Seite **Entwicklungssitzungen** die Option **Löschen** auswählen.

Wenn Sie die Sitzung nicht löschen, löscht OwnSand sie, sobald eines der folgenden Limits des Profils erreicht ist:

- die **Leerlauf-TTL**, wenn während dieser Zeit kein Befehl läuft und niemand Dateien kopiert
- die **Maximale TTL** ab der Erstellung der Sandbox, auch wenn gerade ein Befehl läuft oder die Sitzung pausiert ist. Ein Profil kann auch keine maximale TTL haben.

Eine Sitzung endet nicht, wenn Sie das Terminal schließen. Um Ihre Sitzungen anzuzeigen, führen Sie `delino sandrun session list` aus. Die Zeitlimits einer Sitzung lassen sich nicht verlängern.

## Wer kann eine Sitzung nutzen?

| Aktion                                                | Sitzungsinhaber | Organisationsinhaber und Administratoren | Andere Mitglieder |
| ----------------------------------------------------- | --------------- | ---------------------------------------- | ----------------- |
| Befehle ausführen, Dateien kopieren und herunterladen | Ja              | Nein                                     | Nein              |
| Sitzung pausieren und fortsetzen                      | Ja              | Nein                                     | Nein              |
| Sitzung, Bezeichnung, Status und Inhaber sehen        | Ja              | Ja                                       | Ja                |
| Sitzung löschen                                       | Ja              | Ja                                       | Nein              |

`delino sandrun session list --all` zeigt die Sitzungen aller Mitglieder an. Ein Administrator kann unter **Einstellungen** die Anzahl der Sitzungen pro Benutzer begrenzen. Wenn Sie dieses Limit erreichen, schlägt `session create` mit der Meldung `the per-user dev session limit of the organization is reached` fehl.

## Beispiel: Einen Linux-Build von einem Mac aus testen

Dieses Bash-Skript erstellt eine Sitzung, führt die Tests aus, lädt den Bericht herunter und löscht die Sitzung in jedem Fall. Es benötigt `jq`.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## Nächste Schritte

- Der [MCP-Server](/de/guide/sandrun/mcp) stellt einem Coding-Agenten dieselben Funktionen zur Verfügung.
- Die [CLI-Referenz](/de/guide/sandrun/cli) listet alle Exit-Codes und die JSON-Ausgabe auf.
