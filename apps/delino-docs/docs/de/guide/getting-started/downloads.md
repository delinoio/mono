# Downloads

Die Befehlszeilentools und der OwnSand-Geräteagent stehen auf GitHub Releases jeweils als einzelne ausführbare Datei zur Verfügung. Auf dieser Seite erfahren Sie, wie Sie die Dateien auswählen, überprüfen, installieren, aktualisieren und entfernen.

## Datei auswählen

Diese Seite behandelt den Befehl `byoa` nicht. Die Installation ist im [BYOA-Leitfaden](/de/guide/byoa/command-line) beschrieben.

Jedes Tool hat eigene Releases. Der Name eines Releases besteht aus dem Namen des Tools, dem Zeichen `@` und der Versionsnummer, zum Beispiel `ownsand-cli@<version>`. Die Kennzeichnung **Latest** auf GitHub zeigt nur das neueste Release aller Tools an. Wählen Sie daher das Release des Tools aus, das Sie benötigen.

| Tool                | Releases                                                                                   | Lizenz                                     |
| ------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| OwnSand CLI         | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Apache-Lizenz 2.0                          |
| OwnSand-Geräteagent | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| SandRun CLI         | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Apache-Lizenz 2.0                          |
| Delino Gateway      | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache-Lizenz 2.0                          |

Verwenden Sie `amd64` für Intel- und AMD-Prozessoren. Verwenden Sie `arm64` für Apple-Chips und andere 64-Bit-ARM-Prozessoren.

| System           | OwnSand CLI                 | SandRun CLI                 | OwnSand-Geräteagent               |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux, `amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | Nicht verfügbar                   |
| macOS, `arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway ist nur für Linux verfügbar:

- **Archiv:** `delino-gateway-v<version>-linux-amd64.tar.gz` oder `delino-gateway-v<version>-linux-arm64.tar.gz`. Das Archiv enthält die ausführbare Datei `delino-gateway` und die Lizenzdateien.
- **Container-Image:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker wählt die Architektur aus.

Jedes Release enthält außerdem die Lizenzdateien und `SHA256SUMS`, die Liste der Prüfsummen. Diese Tools sind weder über Homebrew noch über WinGet oder ein Linux-Paket-Repository verfügbar.

## Datei und Prüfsummen herunterladen

Laden Sie die Datei für Ihr System und `SHA256SUMS` aus demselben Release in dasselbe Verzeichnis herunter. Sie können dafür den Browser oder einen Befehl verwenden. In diesem Beispiel wird die OwnSand CLI für einen Mac mit Apple-Chip heruntergeladen. Ersetzen Sie `<version>` durch die Versionsnummer von der Release-Seite:

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

In PowerShell unter Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Download überprüfen {#check}

Die Prüfsumme zeigt, dass die Datei vollständig ist und mit der im Release aufgeführten Datei übereinstimmt.

Unter Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

Unter macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

Der Befehl muss den Namen Ihrer Datei und `OK` ausgeben, zum Beispiel `ownsand-darwin-arm64: OK`. Wenn er `FAILED` ausgibt, löschen Sie die Datei und laden Sie sie erneut herunter.

Geben Sie unter Windows in der ersten Zeile den Namen Ihrer Datei an:

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

Der letzte Befehl muss `True` ausgeben.

## Unter Linux und macOS installieren

Installieren Sie die Datei unter einem kurzen Namen in einem Verzeichnis, das in Ihrem `PATH` aufgeführt ist. Der Name der heruntergeladenen Datei spielt nach diesem Schritt keine Rolle mehr.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

Verwenden Sie für die anderen Dateien denselben Befehl:

| Heruntergeladene Datei   | Installieren als               |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Entpacken Sie für Delino Gateway zuerst das Archiv:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Öffnen Sie zur Überprüfung der Installation ein neues Terminal und führen Sie einen der folgenden Befehle aus:

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` gibt die Liste der Befehle aus. Die OwnSand CLI hat keinen Befehl zur Ausgabe ihrer Versionsnummer.

### macOS und Gatekeeper {#gatekeeper}

Die macOS-Dateien sind mit einer Apple Developer ID signiert und von Apple notariell beglaubigt. Wenn ein Browser eine Datei herunterlädt, kennzeichnet macOS sie als Download und Gatekeeper überprüft sie bei der ersten Ausführung. Die Dateien bestehen diese Überprüfung, sodass Sie weder die Kennzeichnung entfernen noch eine Sicherheitseinstellung ändern müssen. Bei der ersten Ausführung ist unter Umständen eine Internetverbindung erforderlich, da macOS den Nachweis der notariellen Beglaubigung bei Apple abfragt.

Wenn macOS meldet, dass die Datei nicht überprüft werden kann, wählen Sie nicht **Dennoch öffnen**. Vergleichen Sie die Prüfsumme erneut und stellen Sie sicher, dass die Datei von der Release-Seite stammt.

Wenn das Terminal `permission denied` anzeigt, ist die Datei nicht ausführbar. Verwenden Sie den oben angegebenen Befehl `install` oder führen Sie `chmod +x` für die Datei aus.

## Unter Windows installieren

Diese Befehle installieren die OwnSand CLI für Ihr Benutzerkonto und fügen ihr Verzeichnis zu Ihrer Umgebungsvariablen `Path` hinzu:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Öffnen Sie ein neues Terminal und führen Sie `ownsand help` aus. Verschieben Sie für die SandRun CLI die Datei nach `$dir\sandrun.exe`. Fügen Sie das Verzeichnis nicht erneut zu `Path` hinzu.

Die Windows-Dateien haben keine Codesignatur. Daher kann Windows beim Öffnen einer Datei, die ein Browser heruntergeladen hat, eine Warnung anzeigen. Überprüfen Sie zuerst die Prüfsumme. Um die Download-Kennzeichnung zu entfernen, führen Sie `Unblock-File` für die Datei aus.

Der Geräteagent wird als Windows-Dienst ausgeführt. Die Installation ist im [OwnSand-Leitfaden](/de/guide/ownsand) beschrieben.

## Den Tools Zugriff gewähren {#access}

Die Befehlszeilentools verwenden einen API-Schlüssel:

- **OwnSand CLI:** Erstellen Sie in der [OwnSand-Konsole](https://ownsand.delino.io) unter **API-Schlüssel** einen Organisationsschlüssel und legen Sie ihn als Wert für `OWNSAND_API_KEY` fest.
- **SandRun CLI:** Erstellen Sie in der [SandRun-Konsole](https://sandrun.delino.io) unter **API-Schlüssel** einen persönlichen Schlüssel und legen Sie ihn als Wert für `SANDRUN_API_KEY` fest. Dieser Schlüssel funktioniert nur für Entwicklungssitzungen und den MCP-Server.

In Bash liest dieser Befehl den Schlüssel ein, ohne ihn anzuzeigen:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

Die Tools bieten auch die Befehle `ownsand login` und `sandrun login`. Diese funktionieren mit den veröffentlichten Dateien noch nicht: Sie brechen mit einer Fehlermeldung ab, die mit `logto: the tenant endpoint and the application ID are required` beginnt. Verwenden Sie einen API-Schlüssel oder führen Sie die Aufgabe in der Konsole aus.

## Aktualisieren {#update}

Die Befehlszeilentools aktualisieren sich nicht selbst und benachrichtigen Sie nicht über neue Versionen. Um ein Tool zu aktualisieren, laden Sie die neue Datei herunter, überprüfen Sie sie und überschreiben Sie bei der Installation die alte Datei.

Um den Geräteagenten unter Linux zu aktualisieren, installieren Sie die neue Datei und starten Sie den Dienst neu:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Warnung:** Ein Neustart des Agenten beendet alle laufenden Sandboxes auf dem Gerät. Warten Sie, bis auf dem Gerät keine Sandbox mehr läuft. Die **Versionsrichtlinie für Agenten** in den Einstellungen der OwnSand-Organisation legt fest, welche Version die Geräte der Organisation installieren. Der Agent ist im [OwnSand-Leitfaden](/de/guide/ownsand) beschrieben.

Lesen Sie vor der Aktualisierung von Delino Gateway den [Leitfaden zu Delino Gateway](/de/guide/gateway).

## Deinstallieren {#uninstall}

1. Löschen Sie die ausführbare Datei. Unter Linux und macOS:

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   Löschen Sie unter Windows `ownsand.exe` oder `sandrun.exe` aus `%LOCALAPPDATA%\Programs\Delino`.

2. Löschen Sie das Einstellungsverzeichnis des Tools, falls es vorhanden ist:

   | System  | OwnSand CLI                             | SandRun CLI                             |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. Öffnen Sie in der Konsole **API-Schlüssel** und widerrufen Sie den Schlüssel, den das Tool verwendet hat.

Entfernen Sie vor der Deinstallation des Geräteagenten das Gerät in der OwnSand-Konsole. Die Geräte sind im [OwnSand-Leitfaden](/de/guide/ownsand) beschrieben.

## Nächste Schritte

- [OwnSand einrichten](/de/guide/ownsand).
- [SandRun einrichten](/de/guide/sandrun).
- [Delino Gateway starten](/de/guide/gateway).
