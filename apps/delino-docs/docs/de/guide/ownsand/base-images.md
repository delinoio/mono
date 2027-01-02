# Basis-Images

Ein Basis-Image ist die Festplatte, von der eine neue Sandbox startet. Jedes Gerät hat höchstens ein Basis-Image für Linux, eines für macOS und eines für Windows. Delino stellt ein signiertes Linux-Image bereit, das `ownsand-agent image install` herunterlädt. Die Images für macOS und Windows erstellen Sie selbst. Die Images bleiben auf dem Gerät und OwnSand kopiert kein Basis-Image von einem Gerät auf ein anderes.

## Verfügbare Images

| Image   | Geräte                | Quelle                                                                                                     | Mindestgröße der Sandbox-Festplatte |
| ------- | --------------------- | ---------------------------------------------------------------------------------------------------------- | ----------------------------------- |
| Linux   | Linux, macOS, Windows | `ownsand-agent image install`, ein Build-Skript im Quellcode-Repository oder ein eigenes Festplattenabbild | Größe des Images                    |
| macOS   | macOS                 | [`ownsand-agent image build`](/de/guide/ownsand/macos-devices#macos-base-image)                            | Standardmäßig 64 GiB                |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/de/guide/ownsand/windows-devices#windows-base-image)                        | Standardmäßig 32 GiB                |

Wenn Sie eine Sandbox erstellen, kopiert OwnSand das Image auf eine Festplatte der angeforderten Größe, und das Dateisystem in der Sandbox wächst auf diese Größe an. Die Festplatte einer Sandbox darf nicht kleiner als das Image sein.

## Das Linux-Image {#linux-image}

Das Linux-Image besteht aus zwei Dateien:

- `vmlinux` ist ein unkomprimierter Linux-Kernel für den Prozessor des Geräts.
- `rootfs.ext4` ist ein Festplattenabbild mit einem einzigen ext4-Dateisystem und ohne Partitionstabelle. Unter `/sbin/init` befindet sich das OwnSand-Hilfsprogramm für das Gastsystem.

Der Agent liest die Dateien aus den folgenden Verzeichnissen. Um andere Pfade zu verwenden, setzen Sie die Variablen `OWNSAND_AGENT_LINUX_KERNEL` und `OWNSAND_AGENT_LINUX_ROOTFS`.

| Gerät   | Verzeichnis                                                |
| ------- | ---------------------------------------------------------- |
| Linux   | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS   | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Das Image herunterladen {#download-the-linux-image}

Führen Sie auf dem Gerät diesen Befehl aus. Unter Windows führen Sie `.\ownsand-agent.exe image install` in PowerShell als Administrator aus.

```sh
sudo ownsand-agent image install
```

Der Agent lädt das Image für den Prozessor des Geräts herunter, überprüft es und gibt `Linux base image ready` aus. Wenn das Gerät bereits ein Linux-Image hat, behält `ownsand-agent image install` es bei und aktualisiert es nicht direkt. Um ein älteres Image zu aktualisieren (beispielsweise um die Unterstützung für das Einfrieren des Gastdateisystems bei reinen Festplatten-Snapshots unter Firecracker zu erhalten), ersetzen oder entfernen Sie zuerst die alten Dateien.

Das Image ist ein Debian-System mit Bash, `apt-get`, Git, `curl` und TLS-Zertifikaten. Eine daraus erstellte Sandbox benötigt mindestens 1 GiB Festplattenspeicher.

### Das kleine Image erstellen

Das Skript `build-image.sh` erstellt beide Dateien mit Docker. Es läuft unter Linux, unter macOS und in WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- Das Root-Dateisystem ist standardmäßig 256 MiB groß. Mit dem dritten Argument ändern Sie die Größe.
- Verwenden Sie die Architektur des Geräts. Ein Build für die andere Architektur ist ebenfalls möglich, aber Docker benötigt dafür eine Emulation, und der Build dauert länger.
- Der Kernel-Quellcode bleibt in `~/.cache/ownsand-kernel` und wird bei späteren Builds wiederverwendet. Um ein anderes Verzeichnis zu verwenden, setzen Sie `OWNSAND_KERNEL_CACHE`.

Das kleine Image enthält nur BusyBox. Es hat weder Bash noch einen Paketmanager, gemeinsam genutzte Bibliotheken oder TLS-Zertifikate. Programme, die gemeinsam genutzte Bibliotheken benötigen, starten darin nicht. Verwenden Sie für die meisten Aufgaben ein [größeres Linux-Image](/de/guide/ownsand/larger-linux-image).

### Eigenschaften von Linux-Sandboxes

Folgendes gilt für alle Linux-Images:

- Befehle werden als `root` ausgeführt. Das Hilfsprogramm für das Gastsystem ist der Init-Prozess, daher laufen `systemd` und dessen Dienste nicht. Starten Sie die benötigten Dienste mit einem eigenen Befehl.
- Der Hostname lautet `sandbox`.
- `/tmp`, `/run` und `/dev/shm` liegen im Arbeitsspeicher. Dateien darin belegen Arbeitsspeicher der Sandbox und sind in einem Snapshot der Festplatte nicht enthalten.
- Die Kernel-Version ist 6.18. Die Images enthalten keine nachladbaren Kernel-Module, daher funktionieren Docker und andere Container-Engines in einer Sandbox nicht.

## Ein Image ersetzen {#replace-an-image}

Ein neues Image wird nur für neue Sandboxes verwendet. Bestehende Sandboxes, Snapshots und Vorlagen behalten ihre eigenen Festplatten.

Um das Linux-Image auf einem Linux-Gerät zu ersetzen, kopieren Sie die neue Datei in das Verzeichnis der alten Datei und benennen Sie sie dann um. So liest eine Sandbox, die im selben Moment startet, nie eine unvollständige Datei.

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Um ein macOS- oder Windows-Image zu ersetzen, führen Sie `ownsand-agent image build` erneut aus. Der Agent behält das alte Image, bis das neue einmal gestartet wurde und vollständig ist. Wenn der Build fehlschlägt, bleibt das alte Image in Gebrauch.

Nachdem Sie das erste Image eines Typs hinzugefügt haben, meldet der Agent es ohne Neustart an OwnSand. Bis die Meldung eintrifft, schlägt das Erstellen einer Sandbox mit der Fehlermeldung `the device has not built the base image` fehl.

## Dasselbe Image auf mehreren Geräten verwenden

OwnSand wählt ein Gerät aus, das über das angeforderte Basis-Image verfügt, vergleicht aber nicht die Inhalte der Images. Wenn die Geräte unterschiedliche Linux-Images haben, kann eine Sandbox mit jedem dieser Images starten.

- Kopieren Sie dieselben Dateien `vmlinux` und `rootfs.ext4` auf alle Geräte mit derselben Architektur.
- Alternativ können Sie aus einer vorbereiteten Sandbox eine [Vorlage](/de/guide/ownsand/snapshots-and-templates) erstellen und ihren Snapshot exportieren. Andere Geräte mit demselben Betriebssystem und derselben Architektur laden ihn dann bei Bedarf herunter.

## Nächste Schritte

- [Größere Linux-Images](/de/guide/ownsand/larger-linux-image): Erstellen Sie ein Image auf Basis einer Linux-Distribution.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): Installieren Sie Tools in einer Sandbox und behalten Sie das Ergebnis.
