# Windows-Geräte

Ein Windows-Gerät führt Linux-Sandboxes und Windows-Sandboxes mit Hyper-V aus.

## Voraussetzungen

| Element        | Voraussetzung                                                                                            |
| -------------- | -------------------------------------------------------------------------------------------------------- |
| Windows        | Windows Server oder Windows 11 Pro, Enterprise oder Education. Windows 11 Home enthält kein Hyper-V      |
| Prozessor      | x64. Windows-Sandboxes und die Erstellung des Windows-Images funktionieren unter Windows auf Arm nicht   |
| Hyper-V        | Aktiviert                                                                                                |
| Berechtigungen | Eine Eingabeaufforderung mit Administratorrechten für alle Agentenbefehle. Der Dienst läuft als `SYSTEM` |
| Netzwerk       | Ausgehende Verbindungen zu den Hosts in der [Firewall-Tabelle](/de/guide/ownsand/networking#firewall)    |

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

1. Führen Sie [Schritt 1](/de/guide/ownsand/quickstart#create-an-organization) und [Schritt 2](/de/guide/ownsand/quickstart#link-billing) des Schnellstarts aus, um Ihre Organisation auszuwählen und ein Abrechnungskonto zu verknüpfen.
2. Laden Sie `ownsand-agent-windows-amd64.exe` und `SHA256SUMS` aus dem neuesten [Release des Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) herunter.
3. Vergleichen Sie den Hashwert mit dem Eintrag in `SHA256SUMS`:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Benennen Sie die Datei um und verschieben Sie sie in einen Ordner, den nur Administratoren ändern können. In den nächsten Schritten wird `ownsand-agent.exe` im aktuellen Ordner verwendet.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. Öffnen Sie in der Konsole **Registrierungstoken** und wählen Sie **Token erstellen** aus. Führen Sie dann den folgenden Befehl zur Geräteregistrierung aus, fügen Sie das Token ein und drücken Sie die Eingabetaste:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Installieren Sie mindestens eines der in den nächsten Abschnitten beschriebenen Basis-Images.
7. Installieren und starten Sie den Dienst:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Überprüfen Sie das Gerät mit `.\ownsand-agent.exe status`. Der Verbindungsstatus lautet `connected` und das Ergebnis der Prüfung `hyper-v` lautet `passed`.
9. Öffnen Sie in der Konsole **Geräte**, wählen Sie das Gerät aus und legen Sie seine Limits fest.

`service install` kopiert den Agenten nach `C:\Program Files\OwnSand Agent`. Der Dienst führt diese Kopie aus, und Updates ersetzen sie.

## Linux-Basis-Image hinzufügen

Um das [von Delino bereitgestellte Image](/de/guide/ownsand/base-images#download-the-linux-image) zu verwenden, führen Sie `.\ownsand-agent.exe image install` aus. Wenn Sie das Windows-Basis-Image benötigen, fahren Sie mit [dem Windows-Basis-Image](#windows-base-image) fort.

Sie können auch mit einem Shellskript ein kleines Image erstellen. Führen Sie es unter Linux, auf einem Mac oder in WSL mit Docker aus und verwenden Sie die Architektur `amd64`:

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

Registrieren Sie das Gerät, bevor Sie diesen Ordner erstellen, denn bei der Registrierung wird das Zustandsverzeichnis mit den richtigen Zugriffsrechten erstellt.

Um eine vollständige Linux-Distribution zu verwenden, erstellen Sie ein [größeres Linux-Image](/de/guide/ownsand/larger-linux-image).

## Windows-Basis-Image hinzufügen {#windows-base-image}

Der Agent erstellt das Image aus einer Windows-Installations-ISO für x64. Sie stellen die ISO-Datei bereit. Ihre Organisation ist für die Einhaltung der Windows-Lizenzbedingungen verantwortlich. Delino stellt weder eine ISO-Datei noch einen Product Key bereit.

1. Kompilieren Sie auf einem Computer mit Git und Go 1.26 oder höher das Hilfsprogramm für das Gastsystem aus dem Quellcode Ihrer Agentenversion. Führen Sie dazu in einer `bash`-Shell die folgenden Befehle aus:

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

| Option           | Standardwert                                                      | Bedeutung                                                    |
| ---------------- | ----------------------------------------------------------------- | ------------------------------------------------------------ |
| `--os`           | `windows` auf einem Windows-Gerät                                 | Gastbetriebssystem                                           |
| `--iso`          | Kein Standardwert, erforderlich                                   | Installations-ISO                                            |
| `--edition`      | `1`                                                               | Index oder Name der Windows-Edition in der ISO-Datei         |
| `--guest-binary` | `ownsand-guest.exe` im Ordner des Agenten, danach Suche in `PATH` | Hilfsprogramm für das Gastsystem unter Windows x64           |
| `--disk-gib`     | `32`, mindestens `16`                                             | Größe des Image-Datenträgers                                 |
| `--cpus`         | `2`                                                               | vCPUs der virtuellen Maschine zur Image-Erstellung           |
| `--memory-mib`   | `4096`                                                            | Arbeitsspeicher der virtuellen Maschine zur Image-Erstellung |

Eine ISO-Datei kann mehrere Editionen enthalten, beispielsweise eine Edition mit Desktop und eine ohne. Um die Indizes aufzulisten, binden Sie die ISO-Datei ein und führen Sie den folgenden Befehl mit dem entsprechenden Laufwerksbuchstaben aus:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Eine Windows-Sandbox führt Befehle als `LocalSystem` aus. Eine Sandbox aus dem Image einer Windows-Clientedition benötigt mindestens 2 vCPUs und 4096 MiB Arbeitsspeicher.

**Warnung:** Windows-Sandboxes haben in dieser Version keinen Netzwerkzugriff. Wählen Sie in der Konsole immer **Kein Netzwerk** aus oder verwenden Sie in der CLI `--network none`. OwnSand lehnt Windows-Sandboxes mit ausgehendem Netzwerkzugriff ab.

## Dienst {#service}

| Aufgabe                | Befehl                                                       |
| ---------------------- | ------------------------------------------------------------ |
| Starten                | `sc.exe start ownsand-agent`                                 |
| Beenden                | `sc.exe stop ownsand-agent`                                  |
| Protokoll lesen        | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Agentenstatus abfragen | `.\ownsand-agent.exe status`                                 |

Der Dienst startet mit Windows und wird 5 Sekunden nach einem Ausfall neu gestartet. Wenn er sein Protokoll nicht öffnen kann, schreibt er einen Fehler mit der Quelle `ownsand-agent` in das Windows-Anwendungsereignisprotokoll.

**Warnung:** Wenn Sie den Dienst beenden oder neu starten, werden alle Sandboxes auf dem Gerät beendet. [Leeren Sie das Gerät](/de/guide/ownsand/manage-devices#drain) vor geplanten Wartungsarbeiten.

## Einschränkungen

- Der Datenträger einer Linux-Sandbox ist höchstens 2040 GiB groß.
- Hyper-V benötigt eine Arbeitsspeichergröße mit einer geraden Anzahl von MiB. Wenn Sie eine ungerade Arbeitsspeichergröße anfordern, rechnet OwnSand 1 MiB mehr auf das Gerätelimit an.
- Snapshots von Sandboxes auf Windows-Geräten enthalten nur den Datenträger, nicht den Arbeitsspeicher.

## Nächste Schritte

- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Updates und Entfernen.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): einen vorbereiteten Datenträger aufbewahren.
