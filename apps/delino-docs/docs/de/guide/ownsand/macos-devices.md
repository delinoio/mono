# macOS-Geräte

Ein Mac führt Linux- und macOS-Sandboxes mit Apples Virtualization-Framework aus.

## Voraussetzungen

| Komponente     | Voraussetzung                                                                                         |
| -------------- | ----------------------------------------------------------------------------------------------------- |
| Mac            | Apple Silicon. Für Intel-Macs gibt es keinen Agenten                                                  |
| Hostsystem     | macOS 15 oder höher                                                                                   |
| Berechtigungen | Ein Administratorkonto. Der Dienst läuft als root                                                     |
| Speicherplatz  | Platz für die Basis-Images und die Festplatten aller Sandboxes                                        |
| Netzwerk       | Ausgehende Verbindungen zu den Hosts in der [Firewall-Tabelle](/de/guide/ownsand/networking#firewall) |

Sie benötigen weder Firecracker noch einen anderen Hypervisor.

## Agenten installieren

1. Führen Sie [Schritt 1](/de/guide/ownsand/quickstart#create-an-organization) und [Schritt 2](/de/guide/ownsand/quickstart#link-billing) des Schnellstarts aus, um Ihre Organisation auszuwählen und ein Abrechnungskonto zu verknüpfen.
2. Laden Sie `ownsand-agent-darwin-arm64` und `SHA256SUMS` aus dem neuesten [Release des Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) herunter.
3. Überprüfen und installieren Sie die Datei:

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   Der erste Befehl gibt `ownsand-agent-darwin-arm64: OK` aus. Die Datei ist mit einer Developer ID signiert und von Apple notarisiert. Signieren Sie sie nicht erneut, denn die Signatur enthält die Berechtigung zum Starten virtueller Maschinen.

4. Öffnen Sie in der Konsole **Registrierungstoken** und wählen Sie **Token erstellen**. Starten Sie dann die Registrierung des Mac, fügen Sie das Token ein und drücken Sie die Eingabetaste:

   ```sh
   sudo ownsand-agent enroll
   ```

5. Installieren Sie mindestens eines der in den folgenden Abschnitten beschriebenen Basis-Images.
6. Installieren und starten Sie den Dienst:

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Überprüfen Sie das Gerät mit `sudo ownsand-agent status`. Der Verbindungsstatus lautet `connected`.
8. Öffnen Sie in der Konsole **Geräte**, wählen Sie den Mac aus und legen Sie seine Limits fest.

## Linux-Basis-Image hinzufügen

Um das [von Delino bereitgestellte Image](/de/guide/ownsand/base-images#download-the-linux-image) zu verwenden, führen Sie `sudo ownsand-agent image install` aus und überspringen die beiden folgenden Schritte. So erstellen Sie stattdessen ein kleines Image:

1. Erstellen Sie auf diesem Mac oder einem anderen Computer ein `arm64`-Image. Dafür benötigen Sie Git, Go 1.26 oder höher und Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Kopieren Sie das Image in das Zustandsverzeichnis:

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

Um eine vollständige Linux-Distribution zu verwenden, erstellen Sie ein [größeres Linux-Image](/de/guide/ownsand/larger-linux-image).

## macOS-Basis-Image hinzufügen {#macos-base-image}

Der Agent installiert macOS in einem neuen Festplatten-Image. Er lädt die neueste von diesem Mac unterstützte macOS-Version von Apple herunter, sofern Sie kein Wiederherstellungs-Image bereitstellen. Ihre Organisation ist für die Einhaltung der Lizenzbedingungen von macOS verantwortlich.

1. Erstellen Sie das Gast-Hilfsprogramm aus dem Quellcode Ihrer Agentenversion. Der Agent installiert es im Image. Für diesen Schritt benötigen Sie Git und Go 1.26 oder höher.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. Erstellen Sie das Image:

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

Während der Erstellung wird der Fortschritt als JSON-Zeilen ausgegeben. Am Ende erscheint `Built the macOS base image`. Der laufende Agent meldet das neue Image an OwnSand. Sie müssen ihn nicht neu starten.

| Option           | Standardwert                                                       | Bedeutung                                                  |
| ---------------- | ------------------------------------------------------------------ | ---------------------------------------------------------- |
| `--os`           | `macos` auf einem Mac                                              | Gastbetriebssystem                                         |
| `--ipsw`         | Neueste unterstützte Version von Apple herunterladen               | Datei mit dem Wiederherstellungs-Image                     |
| `--guest-binary` | `ownsand-guest` im Verzeichnis des Agenten, dann in `PATH`         | Gast-Hilfsprogramm für macOS auf `arm64`                   |
| `--disk-gib`     | `64`                                                               | Festplattengröße des Images                                |
| `--cpus`         | `4`                                                                | vCPUs der virtuellen Maschine für die Erstellung           |
| `--memory-mib`   | `8192`, höchstens jedoch die Hälfte des Arbeitsspeichers des Hosts | Arbeitsspeicher der virtuellen Maschine für die Erstellung |

Die Festplatte einer macOS-Sandbox darf nicht kleiner als die des Images sein. Erstellen Sie macOS-Sandboxes beim Standardwert mit mindestens 64 GiB Festplattenspeicher. Das Wiederherstellungs-Image kann auch eine Mindestanzahl an vCPUs und eine Mindestgröße des Arbeitsspeichers voraussetzen.

Eine macOS-Sandbox führt Befehle als root aus und hat kein Benutzerkonto für die Anmeldung. Bei der Erstellung werden der Ruhezustand, die Spotlight-Indizierung und die automatische Suche nach macOS-Updates deaktiviert. Sie können macOS im Gastsystem nicht aktualisieren. Um eine neue Version zu erhalten, erstellen Sie das Image erneut.

## Dienst {#service}

| Aufgabe               | Befehl                                                                                 |
| --------------------- | -------------------------------------------------------------------------------------- |
| Starten               | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist` |
| Anhalten              | `sudo launchctl bootout system/io.delino.ownsand-agent`                                |
| Neu starten           | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                           |
| Protokoll lesen       | `sudo tail -f /Library/Logs/ownsand-agent.log`                                         |
| Agentenstatus abrufen | `sudo ownsand-agent status`                                                            |

Der Dienst startet beim Hochfahren des Mac, noch bevor sich ein Benutzer anmeldet. Stellen Sie den Mac so ein, dass er nicht in den Ruhezustand wechselt. Im Ruhezustand ist der Mac offline.

**Warnung:** Wenn Sie den Dienst anhalten oder neu starten, werden alle Sandboxes auf dem Mac beendet. [Leeren Sie das Gerät](/de/guide/ownsand/manage-devices#drain) vor geplanten Wartungsarbeiten.

## Einschränkungen

- Auf einem Mac können gleichzeitig höchstens zwei macOS-Sandboxes vorhanden sein. Pausierte Sandboxes zählen mit, Linux-Sandboxes nicht.
- Der Agent verbindet die Sandboxes über sein eigenes Netzwerkprogramm mit dem Netzwerk. Er erstellt auf dem Mac weder eine Netzwerkschnittstelle noch eine Firewall-Regel.
- Ein macOS-Snapshot lässt sich nur auf einem Mac ausführen, der das Hardwaremodell des Snapshots unterstützt.

## Nächste Schritte

- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Updates und Entfernen.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): eine vorbereitete macOS-Festplatte aufbewahren.
