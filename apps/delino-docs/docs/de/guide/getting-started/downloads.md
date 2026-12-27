# Downloads

Die Befehlszeilentools und der OwnSand-Geräteagent sind jeweils als einzelne ausführbare Datei auf GitHub Releases verfügbar. Auf dieser Seite erfahren Sie, wie Sie die Dateien auswählen, überprüfen, installieren, aktualisieren und entfernen.

## Datei auswählen

Der Befehl `byoa` wird auf dieser Seite nicht behandelt. Seine Installation ist im [BYOA-Leitfaden](/de/guide/byoa/command-line) beschrieben.

Jedes Tool hat eigene Releases. Der Name eines Releases setzt sich aus dem Namen des Tools, dem Zeichen `@` und der Versionsnummer zusammen, zum Beispiel `delino-cli@<version>`. Das Label **Latest** auf GitHub kennzeichnet nur das neueste Release aller Tools. Wählen Sie daher das Release des benötigten Tools aus.

| Tool                | Releases                                                                                   | Lizenz                                     |
| ------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI          | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Apache License 2.0                         |
| OwnSand-Geräteagent | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway      | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Apache License 2.0                         |

Die Delino CLI rufen Sie mit dem Befehl `delino` auf. Sie enthält die Befehle für OwnSand (`delino ownsand`) und SandRun (`delino sandrun`). Sie ersetzt die separaten Tools `ownsand` und `sandrun`, für die keine neuen Versionen mehr erscheinen.

Verwenden Sie `amd64` für Intel- und AMD-Prozessoren. Verwenden Sie `arm64` für Apple Silicon und andere 64-Bit-ARM-Prozessoren.

| System           | Delino CLI                 | OwnSand-Geräteagent               |
| ---------------- | -------------------------- | --------------------------------- |
| Linux, `amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `delino-darwin-amd64`      | Nicht verfügbar                   |
| macOS, `arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

Delino Gateway ist nur für Linux verfügbar:

- **Archiv:** `delino-gateway-v<version>-linux-amd64.tar.gz` oder `delino-gateway-v<version>-linux-arm64.tar.gz`. Das Archiv enthält die ausführbare Datei `delino-gateway` und die Lizenzdateien.
- **Container-Image:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker wählt die Architektur aus.

Jedes Release enthält außerdem die Lizenzdateien und `SHA256SUMS`, die Liste der Prüfsummen. Diese Tools sind weder über Homebrew oder WinGet noch über ein Linux-Paketrepository verfügbar.

## Datei und Prüfsummen herunterladen

Laden Sie die Datei für Ihr System und `SHA256SUMS` aus demselben Release in dasselbe Verzeichnis herunter. Sie können dafür den Browser oder einen Befehl verwenden. In diesem Beispiel wird die Delino CLI für einen Mac mit Apple Silicon heruntergeladen. Ersetzen Sie `<version>` durch die Versionsnummer auf der Release-Seite:

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

In PowerShell unter Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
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

Der Befehl muss den Namen Ihrer Datei und `OK` ausgeben, zum Beispiel `delino-darwin-arm64: OK`. Wenn er `FAILED` ausgibt, löschen Sie die Datei und laden Sie sie erneut herunter.

Geben Sie unter Windows in der ersten Zeile den Namen Ihrer Datei an:

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

Der letzte Befehl muss `True` ausgeben.

## Installation unter Linux und macOS

Installieren Sie die Datei unter einem kurzen Namen in einem Verzeichnis, das in Ihrer Umgebungsvariablen `PATH` aufgeführt ist. Der Name der heruntergeladenen Datei spielt nach diesem Schritt keine Rolle mehr.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

Verwenden Sie für die anderen Dateien denselben Befehl:

| Heruntergeladene Datei   | Installieren als               |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Entpacken Sie für Delino Gateway zuerst das Archiv:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Um die Installation zu überprüfen, öffnen Sie ein neues Terminal und führen Sie einen der folgenden Befehle aus:

```sh
delino version
ownsand-agent version
```

`delino help` gibt die Liste der Befehle und Dienste aus.

### macOS und Gatekeeper {#gatekeeper}

Die macOS-Dateien sind mit einer Apple Developer ID signiert und von Apple notarisiert. Wenn Sie eine Datei über einen Browser herunterladen, kennzeichnet macOS sie als Download. Gatekeeper überprüft sie bei der ersten Ausführung. Die Dateien bestehen diese Prüfung, sodass Sie weder die Kennzeichnung entfernen noch eine Sicherheitseinstellung ändern müssen. Bei der ersten Ausführung kann eine Internetverbindung erforderlich sein, da macOS den Notarisierungsnachweis bei Apple abfragt.

Wenn macOS meldet, dass die Datei nicht überprüft werden kann, wählen Sie nicht **Dennoch öffnen** aus. Vergleichen Sie die Prüfsumme erneut und stellen Sie sicher, dass die Datei von der Release-Seite stammt.

Wenn im Terminal `permission denied` angezeigt wird, ist die Datei nicht ausführbar. Verwenden Sie den oben angegebenen Befehl `install` oder führen Sie `chmod +x` für die Datei aus.

## Installation unter Windows

Die folgenden Befehle installieren die Delino CLI für Ihr Benutzerkonto und fügen das Installationsverzeichnis Ihrem `Path` hinzu:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Öffnen Sie ein neues Terminal und führen Sie `delino help` aus. Wenn Sie die Datei später aktualisieren, fügen Sie das Verzeichnis nicht erneut zu `Path` hinzu.

Die Windows-Dateien haben keine Codesignatur. Daher kann Windows eine Warnung anzeigen, wenn Sie eine über einen Browser heruntergeladene Datei öffnen. Überprüfen Sie zuerst die Prüfsumme. Um die Download-Kennzeichnung zu entfernen, führen Sie `Unblock-File` für die Datei aus.

Der Geräteagent wird als Windows-Dienst ausgeführt. Die Installation ist im [OwnSand-Leitfaden](/de/guide/ownsand) beschrieben.

## Den Tools Zugriff gewähren {#access}

Die Delino CLI verwendet für jeden Dienst einen eigenen API-Schlüssel:

- **OwnSand:** Erstellen Sie in der [OwnSand-Konsole](https://console.delino.io/products/ownsand) unter **API-Schlüssel** einen Organisationsschlüssel und legen Sie ihn als Wert von `OWNSAND_API_KEY` fest.
- **SandRun:** Erstellen Sie in der [SandRun-Konsole](https://console.delino.io/products/sandrun) unter **API-Schlüssel** einen persönlichen Schlüssel und legen Sie ihn als Wert von `SANDRUN_API_KEY` fest. Dieser Schlüssel funktioniert nur für Entwicklungssitzungen und den MCP-Server.

In Bash liest der folgende Befehl den Schlüssel ein, ohne ihn anzuzeigen:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

Die CLI bietet außerdem den Befehl `delino login`, mit dem Sie sich bei allen Diensten gleichzeitig anmelden. In den veröffentlichten Dateien funktioniert er aber noch nicht: Er bricht mit einer Fehlermeldung ab, die mit `logto: the tenant endpoint and the application ID are required` beginnt. Verwenden Sie einen API-Schlüssel oder führen Sie die Aufgabe in der Konsole aus.

## Aktualisieren {#update}

Die Befehlszeilentools aktualisieren sich nicht selbst und benachrichtigen Sie nicht über neue Versionen. Um ein Tool zu aktualisieren, laden Sie die neue Datei herunter, überprüfen Sie sie und installieren Sie sie über die alte Datei.

Um den Geräteagenten unter Linux zu aktualisieren, installieren Sie die neue Datei und starten Sie den Dienst neu:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Warnung:** Ein Neustart des Agenten beendet alle laufenden Sandboxes auf dem Gerät. Warten Sie, bis auf dem Gerät keine Sandbox mehr läuft. Die **Richtlinie für die Agent-Version** in den Einstellungen der OwnSand-Organisation legt fest, welche Version die Geräte der Organisation installieren. Mehr zum Agenten finden Sie im [OwnSand-Leitfaden](/de/guide/ownsand).

Lesen Sie vor dem Aktualisieren von Delino Gateway den [Leitfaden zu Delino Gateway](/de/guide/gateway).

## Deinstallieren {#uninstall}

1. Löschen Sie die ausführbare Datei. Unter Linux und macOS:

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   Löschen Sie unter Windows die Datei `delino.exe` aus dem Verzeichnis `%LOCALAPPDATA%\Programs\Delino`.

2. Löschen Sie das Einstellungsverzeichnis, falls es vorhanden ist:

   | System  | Verzeichnis                            |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

3. Öffnen Sie in der Konsole **API-Schlüssel** und widerrufen Sie den Schlüssel, den das Tool verwendet hat.

Entfernen Sie vor der Deinstallation des Geräteagenten das Gerät in der OwnSand-Konsole. Mehr zu Geräten finden Sie im [OwnSand-Leitfaden](/de/guide/ownsand).

## Nächste Schritte

- [OwnSand einrichten](/de/guide/ownsand).
- [SandRun einrichten](/de/guide/sandrun).
- [Delino Gateway starten](/de/guide/gateway).
