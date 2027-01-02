# Windows-Geräte

Ein Windows-Gerät führt Linux-Sandboxen und Windows-Sandboxen mit Hyper-V aus.

## Voraussetzungen

| Komponente     | Voraussetzung                                                                                               |
| -------------- | ----------------------------------------------------------------------------------------------------------- |
| Windows        | Windows Server oder Windows 11 Pro, Enterprise oder Education. Windows 11 Home enthält kein Hyper-V         |
| Prozessor      | x64 oder Arm64 (`amd64` oder `arm64`). Windows-Sandboxes und das Erstellen des Windows-Images erfordern x64 |
| Hyper-V        | Aktiviert                                                                                                   |
| Berechtigungen | Eine Eingabeaufforderung mit Administratorrechten für alle Agentenbefehle. Der Dienst läuft als `SYSTEM`    |
| Netzwerk       | Ausgehende Verbindungen zu den Hosts in der [Firewall-Tabelle](/de/guide/ownsand/networking#firewall)       |

Um Hyper-V zu aktivieren, öffnen Sie PowerShell als Administrator, führen Sie den Befehl für Ihre Edition aus und starten Sie den Computer neu.

Unter Windows 11:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Unter Windows Server:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Agenten installieren

Führen Sie alle Schritte in PowerShell als Administrator aus.

1. Führen Sie [Schritt 1](/de/guide/ownsand/quickstart#create-an-organization) und [Schritt 2](/de/guide/ownsand/quickstart#link-billing) der Schnellstartanleitung aus, um Ihre Organisation auszuwählen und ein Abrechnungskonto zu verknüpfen.
2. Laden Sie `ownsand-agent-windows-amd64.exe` (oder `ownsand-agent-windows-arm64.exe` unter Windows auf Arm) und `SHA256SUMS` aus dem neuesten [Release des Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) herunter.
3. Vergleichen Sie den Hashwert mit dem Eintrag in `SHA256SUMS`. Ersetzen Sie unter Windows auf Arm in diesem und im nächsten Schritt `ownsand-agent-windows-amd64.exe` durch `ownsand-agent-windows-arm64.exe`:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Benennen Sie die Datei um und verschieben Sie sie in einen Ordner, den nur Administratoren ändern können. In den nächsten Schritten wird `ownsand-agent.exe` im aktuellen Ordner verwendet.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. Führen Sie diesen Befehl aus und lassen Sie das Terminal geöffnet. Öffnen Sie den Link innerhalb von 10 Minuten auf Ihrem Smartphone oder Computer. Melden Sie sich an, wählen Sie die Organisation aus, überprüfen Sie den Gerätenamen und geben Sie den Code aus dem Terminal ein, um die Registrierung zu bestätigen:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Installieren Sie mindestens eines der in den nächsten Abschnitten beschriebenen Basisimages.
7. Installieren und starten Sie den Dienst:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Überprüfen Sie das Gerät mit `.\ownsand-agent.exe status`. Der Verbindungsstatus lautet `connected` und das Ergebnis der Prüfung `hyper-v` lautet `passed`.
9. Öffnen Sie in der Konsole **Geräte**, wählen Sie das Gerät aus und legen Sie dessen Limits fest.

`service install` installiert den Wiederherstellungs-Launcher (`ownsand-service.exe`) und eine versionierte Kopie des Agenten in `C:\Program Files\OwnSand Agent`. Der Dienst startet den Launcher, und bei Updates wird die Agent-Nutzlast ersetzt.

## Linux-Basisimage hinzufügen

Um das [von Delino bereitgestellte Image](/de/guide/ownsand/base-images#download-the-linux-image) zu verwenden, führen Sie `.\ownsand-agent.exe image install` aus und fahren Sie bei Bedarf mit dem [Windows-Basisimage](#windows-base-image) fort.

Sie können auch mit einem Shellskript ein kleines Image erstellen. Führen Sie das Skript unter Linux, auf einem Mac oder in WSL mit Docker aus und verwenden Sie die Architektur `amd64` (oder `arm64` unter Windows auf Arm):

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Kopieren Sie anschließend `vmlinux` und `rootfs.ext4` auf das Gerät. Öffnen Sie PowerShell als Administrator, wechseln Sie in den Ordner mit den beiden Dateien und führen Sie die folgenden Befehle aus:

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Registrieren Sie das Gerät, bevor Sie diesen Ordner erstellen, da bei der Registrierung das Zustandsverzeichnis mit den richtigen Zugriffsrechten angelegt wird.

Um eine vollständige Linux-Distribution zu verwenden, erstellen Sie ein [größeres Linux-Image](/de/guide/ownsand/larger-linux-image).

## Windows-Basisimage hinzufügen {#windows-base-image}

Der Agent erstellt das Image aus einer Windows-Installations-ISO für x64. Sie stellen die ISO-Datei bereit. Ihre Organisation ist für die Einhaltung der Windows-Lizenzbedingungen verantwortlich. Delino stellt weder eine ISO-Datei noch einen Product Key bereit.

1. Kompilieren Sie auf einem Computer mit Git und Go 1.26.1 oder höher das Hilfsprogramm für das Gastsystem aus dem Quellcode Ihrer Agentenversion. Führen Sie dazu in einer `bash`-Shell die folgenden Befehle aus:

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Kopieren Sie `ownsand-guest.exe` in den Ordner des Agenten.
3. Erstellen Sie das Image:

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

Am Ende gibt der Befehl `Built the Windows base image` aus. Der laufende Agent meldet das neue Image an OwnSand. Sie müssen ihn nicht neu starten.

| Option           | Standardwert                                              | Bedeutung                                                    |
| ---------------- | --------------------------------------------------------- | ------------------------------------------------------------ |
| `--os`           | `windows` auf einem Windows-Gerät                         | Gastbetriebssystem                                           |
| `--iso`          | Kein Standardwert, erforderlich                           | Installations-ISO                                            |
| `--edition`      | `1`                                                       | Index oder Name der Windows-Edition in der ISO-Datei         |
| `--guest-binary` | `ownsand-guest.exe` im Ordner des Agenten, dann in `PATH` | Hilfsprogramm für das Gastsystem mit x64-Windows             |
| `--disk-gib`     | `32`, mindestens `16`                                     | Größe des Datenträgers für das Image                         |
| `--cpus`         | `2`                                                       | vCPUs der virtuellen Maschine zur Image-Erstellung           |
| `--memory-mib`   | `4096`                                                    | Arbeitsspeicher der virtuellen Maschine zur Image-Erstellung |

Eine ISO-Datei kann mehrere Editionen enthalten, beispielsweise eine mit und eine ohne Desktop. Um die Indizes aufzulisten, binden Sie die ISO-Datei ein und führen Sie den folgenden Befehl mit dem entsprechenden Laufwerkbuchstaben aus:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Eine Windows-Sandbox führt Befehle als `LocalSystem` aus. Eine Sandbox auf Basis eines Images einer Windows-Clientedition benötigt mindestens 2 vCPUs und 4096 MiB Arbeitsspeicher.

**Warnung:** Windows-Sandboxen haben in dieser Version keinen Netzwerkzugriff. In der Konsole wählt das Formular **Sandbox erstellen** für das Windows-Basis-Image und für Windows-Snapshots **Kein Netzwerk** aus. Bei einer Vorlage aus einer Windows-Sandbox wählen Sie **Kein Netzwerk** selbst aus. Verwenden Sie in der CLI `--network none`. OwnSand lehnt Windows-Sandboxen mit ausgehendem Netzwerkzugriff ab.

## Dienst {#service}

| Aufgabe               | Befehl                                                       |
| --------------------- | ------------------------------------------------------------ |
| Starten               | `sc.exe start ownsand-agent`                                 |
| Beenden               | `sc.exe stop ownsand-agent`                                  |
| Protokoll lesen       | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Agentenstatus abrufen | `.\ownsand-agent.exe status`                                 |

Der Dienst startet mit Windows und wird 5 Sekunden nach einem Fehler neu gestartet. Wenn er sein Protokoll nicht öffnen kann, schreibt er einen Fehler mit der Quelle `ownsand-agent` in das Windows-Anwendungsereignisprotokoll.

**Warnung:** Wenn Sie den Dienst beenden oder neu starten, werden standardmäßig alle Sandboxen auf dem Gerät beendet, einschließlich [pausierter Sandboxen](/de/guide/ownsand/sandboxes#pause). Lassen Sie vor geplanten Arbeiten [das Gerät leerlaufen](/de/guide/ownsand/manage-devices#drain).

## Limits

- Der Datenträger einer Linux-Sandbox darf höchstens 2040 GiB groß sein.
- Hyper-V benötigt eine gerade Anzahl von MiB für den Arbeitsspeicher. Wenn Sie eine ungerade Anzahl anfordern, rechnet OwnSand 1 MiB mehr auf das Gerätelimit an.
- Snapshots von Sandboxen auf Windows-Geräten enthalten nur den Datenträger, nicht den Arbeitsspeicher.

## Nächste Schritte

- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Updates und Entfernen von Geräten.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): einen vorbereiteten Datenträger aufbewahren.
