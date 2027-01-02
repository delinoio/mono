# macOS-Geräte

Ein Mac führt Linux-Sandboxen und macOS-Sandboxen mit dem Virtualization-Framework von Apple aus.

## Voraussetzungen

| Element        | Voraussetzung                                                                                         |
| -------------- | ----------------------------------------------------------------------------------------------------- |
| Mac            | Apple-Chip. Für Intel-Macs gibt es keinen Agenten                                                     |
| Hostsystem     | macOS 15 oder höher                                                                                   |
| Berechtigungen | Ein Administratorkonto. Der Dienst wird als root ausgeführt                                           |
| Speicherplatz  | Platz für die Basis-Images und die Festplatten aller Sandboxen                                        |
| Netzwerk       | Ausgehende Verbindungen zu den Hosts in der [Firewall-Tabelle](/de/guide/ownsand/networking#firewall) |

Sie benötigen weder Firecracker noch einen anderen Hypervisor.

## Agenten installieren

Sie können das signierte macOS-Paket (`ownsand-agent-darwin-arm64.pkg`) oder die eigenständige Binärdatei (`ownsand-agent-darwin-arm64`) aus der neuesten [Version des Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) installieren.

### Mit dem macOS-Paket installieren

1. Führen Sie [Schritt 1](/de/guide/ownsand/quickstart#create-an-organization) und [Schritt 2](/de/guide/ownsand/quickstart#link-billing) der Schnellstartanleitung aus, um Ihre Organisation auszuwählen und ein Abrechnungskonto zu verknüpfen.
2. Laden Sie `ownsand-agent-darwin-arm64.pkg` herunter und öffnen Sie das Paket auf dem Startvolume, während Sie mit einem Administratorkonto angemeldet sind. Das Installationsprogramm legt den Agenten unter `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` ab und richtet den `launchd`-Dienst (`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`) ein. Es fügt `ownsand-agent` nicht zu `PATH` hinzu und registriert den Mac nicht; eine bestehende Registrierung sowie Sandboxes, Images und Snapshots bleiben bei einer Neuinstallation oder Reparatur mit derselben oder einer neueren Version erhalten.
3. Registrieren Sie den Mac mit `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll`.
4. Installieren Sie mindestens ein Basis-Image aus den folgenden Abschnitten. Da das Paket `ownsand-agent` nicht zu `PATH` hinzufügt, verwenden Sie in den folgenden Befehlen für `image install`, `version`, `image build` und `status` statt `ownsand-agent` den vollständigen Pfad `/Library/PrivilegedHelperTools/io.delino.ownsand-agent`.
5. Überprüfen Sie das Gerät mit `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`, öffnen Sie dann in der Konsole **Geräte**, wählen Sie den Mac aus und legen Sie seine Limits fest.

Um eine Paketinstallation später zu entfernen, führen Sie `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` als Administrator aus (`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`).

### Eigenständige Binärdatei installieren

1. Führen Sie [Schritt 1](/de/guide/ownsand/quickstart#create-an-organization) und [Schritt 2](/de/guide/ownsand/quickstart#link-billing) der Schnellstartanleitung aus, um Ihre Organisation auszuwählen und ein Abrechnungskonto zu verknüpfen.
2. Laden Sie `ownsand-agent-darwin-arm64` und `SHA256SUMS` aus der neuesten [Version des Geräteagenten](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) herunter.
3. Überprüfen Sie die Datei und installieren Sie sie:

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   Der erste Befehl gibt `ownsand-agent-darwin-arm64: OK` aus. Die Datei hat eine Developer-ID-Signatur und ist notariell beglaubigt. Signieren Sie sie nicht erneut, da die Signatur die Berechtigung zum Starten virtueller Maschinen enthält.

4. Führen Sie den folgenden Befehl aus und lassen Sie das Terminal geöffnet. Öffnen Sie den Link innerhalb von 10 Minuten auf Ihrem Smartphone oder Computer. Melden Sie sich an, wählen Sie die Organisation aus, überprüfen Sie den Namen des Mac und geben Sie den Code aus dem Terminal ein, um die Registrierung zu genehmigen:

   ```sh
   sudo ownsand-agent enroll
   ```

5. Installieren Sie mindestens ein Basis-Image wie in den folgenden Abschnitten beschrieben.
6. Installieren und starten Sie den Dienst:

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Überprüfen Sie das Gerät mit `sudo ownsand-agent status`. Der Verbindungsstatus lautet `connected`.
8. Öffnen Sie in der Konsole **Geräte**, wählen Sie den Mac aus und legen Sie seine Limits fest.

## Linux-Basis-Image hinzufügen

Um das [von Delino bereitgestellte Image](/de/guide/ownsand/base-images#download-the-linux-image) zu verwenden, führen Sie `sudo ownsand-agent image install` (oder `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install` beim macOS-Paket) aus und überspringen Sie die beiden folgenden Schritte. Wenn Sie stattdessen ein kleines Image erstellen möchten, gehen Sie wie folgt vor:

1. Erstellen Sie auf diesem Mac oder einem anderen Computer ein `arm64`-Image. Dafür benötigen Sie Git, Go 1.26.1 oder höher und Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Kopieren Sie das Image in das Verzeichnis für die Zustandsdaten:

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

Um eine vollständige Linux-Distribution zu verwenden, erstellen Sie ein [größeres Linux-Image](/de/guide/ownsand/larger-linux-image).

## macOS-Basis-Image hinzufügen {#macos-base-image}

Der Agent installiert macOS in einem neuen Festplatten-Image. Wenn Sie kein Wiederherstellungs-Image bereitstellen, lädt er die neueste macOS-Version, die dieser Mac unterstützt, von Apple herunter. Ihre Organisation ist für die Einhaltung der Lizenzbedingungen von macOS verantwortlich.

Wenn Sie das macOS-Paket installiert haben, verwenden Sie in den folgenden Befehlen für `version` und `image build` `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` anstelle von `ownsand-agent`.

1. Kompilieren Sie das Gast-Hilfsprogramm aus dem Quellcode Ihrer Agentenversion. Der Agent installiert es im Image. Für diesen Schritt benötigen Sie Git und Go 1.26.1 oder höher.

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

Während der Erstellung wird der Fortschritt in Form von JSON-Zeilen ausgegeben. Am Ende erscheint die Meldung `Built the macOS base image`. Der laufende Agent meldet das neue Image an OwnSand. Sie müssen ihn nicht neu starten.

| Option           | Standardwert                                                     | Bedeutung                                                        |
| ---------------- | ---------------------------------------------------------------- | ---------------------------------------------------------------- |
| `--os`           | `macos` auf einem Mac                                            | Gastbetriebssystem                                               |
| `--ipsw`         | Neueste unterstützte Version von Apple herunterladen             | Datei des Wiederherstellungs-Images                              |
| `--guest-binary` | `ownsand-guest` im Verzeichnis des Agenten, dann im `PATH`       | Gast-Hilfsprogramm für macOS auf `arm64`                         |
| `--disk-gib`     | `64`                                                             | Größe der Festplatte des Images                                  |
| `--cpus`         | `4`                                                              | vCPUs der virtuellen Maschine für die Image-Erstellung           |
| `--memory-mib`   | `8192`, aber höchstens die Hälfte des Arbeitsspeichers des Hosts | Arbeitsspeicher der virtuellen Maschine für die Image-Erstellung |

Eine macOS-Sandbox benötigt eine Festplatte, die mindestens so groß ist wie die Festplatte des Images. Erstellen Sie bei Verwendung des Standardwerts macOS-Sandboxen mit mindestens 64 GiB Festplattenspeicher. Das Wiederherstellungs-Image kann auch eine Mindestanzahl an vCPUs und eine Mindestgröße des Arbeitsspeichers voraussetzen.

Eine macOS-Sandbox führt Befehle als root aus und verfügt über kein Benutzerkonto, mit dem Sie sich anmelden können. Bei der Image-Erstellung werden der Ruhezustand, die Spotlight-Indizierung und die automatische Suche nach macOS-Updates deaktiviert. Sie können macOS im Gastsystem nicht aktualisieren. Um eine neue Version zu erhalten, erstellen Sie das Image erneut.

## Dienst {#service}

| Aufgabe                | Befehl                                                                                                                   |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| Starten                | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                   |
| Stoppen                | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                  |
| Neu starten            | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                             |
| Protokoll lesen        | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                           |
| Agentenstatus abfragen | `sudo ownsand-agent status` (oder `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` beim macOS-Paket) |

Der Dienst startet beim Hochfahren des Mac, noch bevor sich ein Benutzer anmeldet. Konfigurieren Sie den Mac so, dass er nicht in den Ruhezustand wechselt. Im Ruhezustand ist der Mac offline.

**Warnung:** Wenn Sie den Dienst stoppen oder neu starten, werden standardmäßig alle Sandboxen auf dem Mac beendet, auch [pausierte Sandboxen](/de/guide/ownsand/sandboxes#pause). Lassen Sie vor geplanten Wartungsarbeiten [das Gerät leerlaufen](/de/guide/ownsand/manage-devices#drain).

## Einschränkungen

- Auf einem Mac können sich gleichzeitig höchstens zwei macOS-Sandboxen befinden. Pausierte Sandboxen zählen mit, Linux-Sandboxen dagegen nicht.
- Der Agent verbindet Sandboxen über ein eigenes Netzwerkprogramm mit dem Netzwerk. Er erstellt auf dem Mac weder Netzwerkschnittstellen noch Firewall-Regeln.
- Ein macOS-Snapshot lässt sich nur auf einem Mac ausführen, der das Hardwaremodell des Snapshots unterstützt.

## Nächste Schritte

- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Updates und Entfernung.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): eine vorbereitete macOS-Festplatte aufbewahren.
