# Linux-Geräte

Ein Linux-Gerät führt jede Sandbox als Firecracker-MicroVM auf KVM aus. Auf dieser Seite finden Sie die Anforderungen und erfahren, welche Änderungen der Agent am Gerät vornimmt. Die Installationsschritte finden Sie im [Schnellstart](/de/guide/ownsand/quickstart#install-the-agent).

## Anforderungen

| Komponente        | Anforderung                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------------ |
| Prozessor         | `amd64` oder `arm64` mit Hardwarevirtualisierung                                                       |
| KVM               | Lese- und Schreibzugriff auf `/dev/kvm`                                                                |
| Firecracker       | `v1.17.0`, im `PATH` des Dienstes. Eine statisch gelinkte ausführbare Datei wie die Release-Datei      |
| Netzwerktools     | `ip` und `nft` für Sandboxes mit ausgehendem Netzwerkzugriff                                           |
| Berechtigungen    | Der Dienst läuft als root. Ein Benutzer mit nur Linux-Capabilities reicht nicht aus                    |
| Benutzer-IDs      | Die Benutzer- und Gruppen-IDs `2000000000` bis `2000016383` sind frei und nur für Sandboxes vorgesehen |
| Statusverzeichnis | Ein Dateisystem, das die Ausführung von Programmen, Hardlinks und Gerätedateien erlaubt                |
| Dienstverwaltung  | `systemd` für die mitgelieferte Dienstdefinition                                                       |
| Speicherplatz     | Platz für das Basis-Image und die virtuellen Festplatten aller Sandboxes gleichzeitig in voller Größe  |

Der Agent startet auch mit anderen Firecracker-Versionen, weist dann aber in der Statusanzeige darauf hin, dass er mit `v1.17.0` getestet wurde.

Die virtuelle Festplatte jeder Sandbox ist eine Kopie des Basis-Images. Ein Dateisystem, das Copy-on-Write für Dateien unterstützt, etwa XFS mit Reflinks oder Btrfs, beschleunigt diesen Kopiervorgang. Auf anderen Dateisystemen kopiert der Agent die Daten. Dort benötigen Sie beim Wiederherstellen eines Snapshots mit [Arbeitsspeicherzustand](/de/guide/ownsand/snapshots-and-templates#contents) außerdem freien Speicherplatz für eine Kopie des Arbeitsspeichers.

## Installation vorbereiten

Bevor Sie den Schritten im Schnellstart folgen, stellen Sie Folgendes sicher:

1. Das Gerät kann Verbindungen zu den Hosts in der [Firewall-Tabelle](/de/guide/ownsand/networking#firewall) herstellen. Es benötigt keinen offenen Port für eingehende Verbindungen.
2. Keine Netzwerkschnittstelle des Geräts verwendet eine Adresse aus dem Bereich `172.30.0.0/16`. Der Agent reserviert diesen Bereich für die Verbindungen zu seinen Sandboxes. Wenn eine Adresse bereits verwendet wird, können Sandboxes mit ausgehendem Netzwerkzugriff nicht starten. Sandboxes ohne Netzwerk sind davon nicht betroffen.
3. Die Uhr des Geräts ist richtig eingestellt. OwnSand lehnt Befehle ab, wenn die Uhrzeiten auf dem Gerät und beim Aufrufer um mehrere Minuten voneinander abweichen.

## Firecracker-Jail {#jail}

Der Agent führt den Firecracker-Prozess jeder Sandbox in einem eigenen Jail aus:

- Der Prozess läuft unter einer eigenen Benutzer- und Gruppen-ID aus dem reservierten Bereich, nicht als root.
- Ein `chroot` beschränkt den Zugriff des Prozesses auf ein privates Verzeichnis mit den Dateien seiner Sandbox.
- Bei einer Sandbox mit dem Netzwerkmodus `none` hat auch der Prozess keinen Netzwerkzugriff.

Der Agent richtet das Jail selbst ein. Sie benötigen daher das Programm `jailer` von Firecracker nicht. Wenn der Agent das Jail nicht einrichten kann, startet die Sandbox nicht.

Der Agent verwendet ab Version 0.4.0 Jails. Wenn Sie den Dienst so konfiguriert haben, dass er unter einem anderen Benutzer mit Linux-Capabilities läuft, stellen Sie ihn vor dem Update wieder auf root um.

## Dienst {#service}

`sudo ownsand-agent service install` schreibt die Datei `/etc/systemd/system/ownsand-agent.service`. Der Befehl verwendet den Pfad der ausführbaren Datei, die Sie gestartet haben. Installieren Sie den Agenten daher zuerst am endgültigen Speicherort. Um die Dienstdefinition anzuzeigen, ohne Änderungen vorzunehmen, führen Sie `ownsand-agent service print` aus.

| Aufgabe                     | Befehl                                      |
| --------------------------- | ------------------------------------------- |
| Starten und aktivieren      | `sudo systemctl enable --now ownsand-agent` |
| Stoppen                     | `sudo systemctl stop ownsand-agent`         |
| Neu starten                 | `sudo systemctl restart ownsand-agent`      |
| Protokoll anzeigen          | `sudo journalctl -u ownsand-agent`          |
| Status des Agenten anzeigen | `sudo ownsand-agent status`                 |

`systemd` startet den Agenten 5 Sekunden nach dem Beenden neu, sofern das Gerät registriert ist.

**Warnung:** Wenn Sie den Dienst stoppen oder neu starten, werden standardmäßig alle Sandboxes auf dem Gerät beendet, auch [pausierte Sandboxes](/de/guide/ownsand/sandboxes#pause). Lassen Sie vor geplanten Arbeiten [die Sandboxes auf dem Gerät auslaufen](/de/guide/ownsand/manage-devices#drain).

## Andere Pfade verwenden

Der Agent liest seine Einstellungen aus Umgebungsvariablen. Setzen Sie diese beim Ausführen von `service install`. Der Befehl übernimmt sie in die Dienstdefinition. In diesem Beispiel werden alle Daten des Agenten auf einer anderen Festplatte gespeichert. Hängen Sie diese Festplatte nicht mit `noexec` oder `nodev` ein.

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Verwenden Sie denselben Wert bei allen späteren Befehlen für den Agenten, etwa bei `status`. Die [Agentenreferenz](/de/guide/ownsand/agent#environment-variables) listet alle Variablen auf, zum Beispiel `OWNSAND_AGENT_FIRECRACKER_BINARY` für eine Firecracker-Datei, die nicht im `PATH` liegt.

## Änderungen am Netzwerk des Geräts

Für Sandboxes mit ausgehendem Netzwerkzugriff nimmt der Agent folgende Änderungen vor:

- Er erstellt für jede Sandbox ein Netzwerkgerät. Dessen Name beginnt mit `osb-`.
- Er aktiviert die IPv4-Weiterleitung, falls sie ausgeschaltet ist, solange Sandboxes mit ausgehendem Zugriff laufen, und stellt danach die vorherige Einstellung wieder her. Während der Agent sie eingeschaltet hat, blockiert er neues Routing zwischen den anderen Netzwerkschnittstellen des Geräts. Wenn das Gerät Datenverkehr weiterleiten muss, zum Beispiel für ein VPN oder eine Container-Laufzeit, setzen Sie `net.ipv4.ip_forward=1` dauerhaft, bevor Sie Sandboxes erstellen.
- Er verwaltet eine eigene `nftables`-Tabelle namens `inet ownsand`. Die Tabelle ermöglicht Sandboxes den Internetzugriff und blockiert den Zugriff auf das Gerät und auf private Netzwerke. Andere Tabellen verändert der Agent nicht.
- Er leitet DNS-Anfragen von Sandboxes an den ersten Nameserver in der Datei `/etc/resolv.conf` des Geräts weiter.

Der Agent prüft alle 30 Sekunden, ob seine Tabelle vorhanden ist, und erstellt sie erneut, falls ein anderes Programm sie entfernt hat. Wenn Ihre eigenen Firewall-Regeln weitergeleiteten Datenverkehr verwerfen, lassen Sie Datenverkehr von den `osb-*`-Geräten zu.

## Nächste Schritte

- [Basis-Images](/de/guide/ownsand/base-images): Die Dateien, von denen Linux-Sandboxes starten.
- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Updates und Entfernung.
