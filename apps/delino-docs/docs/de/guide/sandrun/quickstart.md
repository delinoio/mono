# Schnellstart

In dieser Anleitung richten Sie SandRun ein und führen einen Befehl in einer Entwicklungssitzung aus. Für eine Entwicklungssitzung benötigen Sie weder eine GitHub-Organisation noch einen Agentenanbieter. Damit ist sie der schnellste Weg, den gesamten Ablauf zu testen.

## Voraussetzungen

Sie benötigen:

- Eine OwnSand-Organisation mit einem Linux-Gerät, das online ist. Auf dem Gerät muss das Linux-Basisimage vorhanden sein, und die Ressourcenlimits müssen 2 vCPUs, 2048 MiB Arbeitsspeicher und 10 GiB Speicherplatz zulassen. Im [OwnSand-Schnellstart](/de/guide/ownsand/quickstart) erfahren Sie, wie Sie ein Gerät hinzufügen und ein Abrechnungskonto verknüpfen.
- Die Rolle „Inhaber“ oder „Administrator“ in der OwnSand-Organisation, um einen API-Schlüssel zu erstellen.
- `git` auf Ihrem Computer.

## 1. Organisation erstellen

1. Öffnen Sie die [SandRun-Konsole](https://sandrun.delino.io) und wählen Sie **Mit Delino anmelden**.
2. Wählen Sie **Organisation erstellen**, geben Sie einen Namen ein und wählen Sie **Erstellen**.

Sie sind der Inhaber der neuen Organisation. Auf der Seite **Übersicht** finden Sie die Karte **SandRun einrichten** mit den nächsten Schritten.

## 2. OwnSand verknüpfen

1. Öffnen Sie in der [OwnSand-Konsole](https://ownsand.delino.io) den Bereich **API-Schlüssel**, wählen Sie **API-Schlüssel erstellen** und kopieren Sie den Schlüssel. Er beginnt mit `osk_`.
2. Öffnen Sie in der SandRun-Konsole den Bereich **Integrationen** und wählen Sie **OwnSand verknüpfen**.
3. Geben Sie die **OwnSand-Organisations-ID** und den **OwnSand-API-Schlüssel** ein und wählen Sie **Verknüpfen**. Die Organisations-ID ist die UUID, die in der Adresse der OwnSand-Konsole auf `/orgs/` folgt.

Die Verknüpfung hat den Status **Aktiv**, und auf der Seite **Übersicht** werden Ihre Geräte unter **Gerätepool** aufgeführt.

## 3. Runner-Profil erstellen

1. Öffnen Sie den Bereich **Runner-Profile** und wählen Sie **Runner-Profil erstellen**.
2. Geben Sie die folgenden Werte ein und behalten Sie die übrigen Standardwerte bei:

   | Feld                      | Wert                                           |
   | ------------------------- | ---------------------------------------------- |
   | **Name**                  | `linux-dev`                                    |
   | **Workload-Typ**          | **Entwicklungssitzung**                        |
   | **Gastbetriebssystem**    | **Linux**                                      |
   | **Arbeitsbereichspfad**   | `/root/work`                                   |
   | **Quelle**                | **OwnSand-Basisimage des Gastbetriebssystems** |
   | **vCPUs**                 | `2`                                            |
   | **Arbeitsspeicher (MiB)** | `2048`                                         |
   | **Speicherplatz (GiB)**   | `10`                                           |

3. Wählen Sie **Profil erstellen**.

Das Linux-Basisimage von OwnSand enthält nur die grundlegenden Befehle von BusyBox. Für diese Anleitung reicht das aus. Für die praktische Arbeit sollten Sie [ein größeres Image erstellen](/de/guide/sandrun/images).

## 4. Persönlichen API-Schlüssel erstellen

1. Öffnen Sie den Bereich **API-Schlüssel** und wählen Sie **API-Schlüssel erstellen**.
2. Geben Sie einen Namen ein, wählen Sie unter **Läuft ab nach** einen Zeitraum aus und wählen Sie **Schlüssel erstellen**.
3. Kopieren Sie den Schlüssel. Die Konsole zeigt ihn nur einmal an. Er beginnt mit `sandrun_`.

## 5. CLI installieren

Laden Sie die passende Datei für Ihren Computer von der [Release-Seite der SandRun-CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) herunter. Der Dateiname hat das Format `sandrun-<system>-<architecture>`. Das Release enthält außerdem die Datei `SHA256SUMS`, mit der Sie den Download überprüfen können.

Installieren Sie die Datei unter Linux und macOS wie folgt:

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

Benennen Sie unter Windows die Datei `sandrun-windows-<architecture>.exe` in `sandrun.exe` um und verschieben Sie sie in ein Verzeichnis, das in Ihrer Umgebungsvariablen `PATH` aufgeführt ist.

`sandrun version` gibt die Versionsnummer aus.

## 6. Schlüssel an die CLI übergeben

Die Organisations-ID ist die UUID, die in der Adresse der SandRun-Konsole auf `/orgs/` folgt.

In Bash:

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

In zsh, der Standard-Shell von macOS, unterscheidet sich nur die erste Zeile:

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

In PowerShell 7.1 oder höher:

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

`sandrun org use` speichert die Organisations-ID als Standardwert. Die Variable mit dem Schlüssel ist nur im aktuellen Terminal verfügbar.

## 7. Befehl ausführen

1. Listen Sie die Profile für Entwicklungssitzungen auf. Die Ausgabe enthält `linux-dev`.

   ```sh
   sandrun session profiles
   ```

2. Erstellen Sie eine Entwicklungssitzung und warten Sie, bis sie läuft:

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   Der Befehl gibt die Sitzungsdetails aus. Der Status lautet `REQUEST_STATE_RUNNING`. Kopieren Sie den Wert von `dev_session_id`.

3. Wechseln Sie in ein Verzeichnis eines Git-Repositorys und kopieren Sie dessen Dateien in die Sitzung:

   ```sh
   sandrun session sync <session-id>
   ```

   Die letzte Zeile der Ausgabe zeigt die Anzahl der Dateien an, zum Beispiel `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Führen Sie einen Befehl aus. Er startet im Arbeitsbereich und listet daher Ihre Dateien auf.

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. Löschen Sie die Sitzung:

   ```sh
   sandrun session delete <session-id>
   ```

Wenn ein Schritt nicht das erwartete Ergebnis liefert, lesen Sie den Abschnitt [Fehlerbehebung](/de/guide/sandrun/troubleshooting).

## Nächste Schritte

- Unter [Runner-Images](/de/guide/sandrun/images) erfahren Sie, wie Sie Ihre Tools zum Image hinzufügen.
- Unter [GitHub Actions](/de/guide/sandrun/github-actions) erfahren Sie, wie Sie eine GitHub-Organisation verbinden.
- Unter [Agentensitzungen](/de/guide/sandrun/agent-sessions) erfahren Sie, wie Sie Cursor oder Devin verbinden.
- Mit dem [MCP-Server](/de/guide/sandrun/mcp) kann ein Programmieragent Entwicklungssitzungen verwenden.
