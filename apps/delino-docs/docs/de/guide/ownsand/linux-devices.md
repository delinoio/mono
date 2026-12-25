# Linux-Geräte

Auf einem Linux-Gerät läuft jede Sandbox als Firecracker-MicroVM auf KVM. Diese Seite beschreibt die Anforderungen und erklärt, welche Änderungen der Agent am Gerät vornimmt. Die Installationsschritte findest du im [Schnellstart](/de/guide/ownsand/quickstart#install-the-agent).

## Anforderungen

| Komponente       | Anforderung                                                                                     |
| ---------------- | ----------------------------------------------------------------------------------------------- |
| Prozessor        | `amd64` oder `arm64` mit Hardwarevirtualisierung                                                |
| KVM              | Lese- und Schreibzugriff auf `/dev/kvm`                                                         |
| Firecracker      | `v1.17.0`, im `PATH` des Dienstes                                                               |
| Netzwerktools    | `ip` und `nft` für Sandboxes mit ausgehendem Netzwerkzugriff                                    |
| Berechtigungen   | Der Dienst läuft als Root. Er benötigt Zugriff auf KVM, Netzwerkgeräte und Firewallregeln       |
| Dienstverwaltung | `systemd` für die mitgelieferte Dienstdefinition                                                |
| Speicherplatz    | Platz für das Basis-Image und die volle Festplattengröße aller gleichzeitig laufenden Sandboxes |

Der Agent startet auch mit einer anderen Firecracker-Version, weist aber in seiner Statusanzeige darauf hin, dass er mit `v1.17.0` getestet wurde.

Die Festplatte jeder Sandbox ist eine Kopie des Basis-Images. Ein Dateisystem mit Copy-on-Write-Unterstützung für Dateien, etwa XFS mit Reflinks oder Btrfs, beschleunigt diesen Kopiervorgang. Bei anderen Dateisystemen kopiert der Agent die Daten.

## Installation vorbereiten

Bevor du den Schritten im Schnellstart folgst, stelle Folgendes sicher:

1. Das Gerät kann Verbindungen zu den Hosts in der [Firewall-Tabelle](/de/guide/ownsand/networking#firewall) aufbauen. Es benötigt keinen offenen Port für eingehende Verbindungen.
2. Keine Netzwerkschnittstelle des Geräts verwendet eine Adresse aus dem Bereich `172.30.0.0/16`. Der Agent reserviert diesen Bereich für die Verbindungen zu seinen Sandboxes. Wenn eine Adresse bereits belegt ist, können Sandboxes mit ausgehendem Netzwerkzugriff nicht starten. Sandboxes ohne Netzwerk sind davon nicht betroffen.
3. Die Uhr des Geräts ist richtig eingestellt. OwnSand lehnt Befehle ab, wenn die Uhr des Geräts und die Uhr des Aufrufers um einige Minuten voneinander abweichen.

## Dienst {#service}

`sudo ownsand-agent service install` schreibt die Datei `/etc/systemd/system/ownsand-agent.service`. Der Befehl verwendet den Pfad der ausführbaren Datei, die du gestartet hast. Installiere den Agenten daher zuerst an seinem endgültigen Speicherort. Um die Dienstdefinition anzuzeigen, ohne Änderungen vorzunehmen, führe `ownsand-agent service print` aus.

| Aufgabe                | Befehl                                      |
| ---------------------- | ------------------------------------------- |
| Starten und aktivieren | `sudo systemctl enable --now ownsand-agent` |
| Stoppen                | `sudo systemctl stop ownsand-agent`         |
| Neu starten            | `sudo systemctl restart ownsand-agent`      |
| Protokoll anzeigen     | `sudo journalctl -u ownsand-agent`          |
| Agentenstatus anzeigen | `sudo ownsand-agent status`                 |

`systemd` startet den Agenten 5 Sekunden nach dessen Beendigung neu. Wenn das Gerät nicht registriert ist, startet es den Agenten nicht neu.

**Warnung:** Wenn du den Dienst stoppst oder neu startest, werden alle Sandboxes auf dem Gerät beendet. Versetze das Gerät vor geplanten Arbeiten [in den Drain-Modus](/de/guide/ownsand/manage-devices#drain).

## Andere Pfade verwenden

Der Agent liest seine Einstellungen aus Umgebungsvariablen. Lege sie für den Befehl `service install` fest, der sie in die Dienstdefinition übernimmt. In diesem Beispiel werden alle Agentendaten auf einer anderen Festplatte gespeichert:

```sh
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent enroll
sudo OWNSAND_AGENT_STATE_DIR=/srv/ownsand-agent ownsand-agent service install
sudo systemctl daemon-reload
sudo systemctl enable --now ownsand-agent
```

Verwende für alle späteren Agentenbefehle wie `status` denselben Wert. Die [Agentenreferenz](/de/guide/ownsand/agent#environment-variables) listet alle Variablen auf, zum Beispiel `OWNSAND_AGENT_FIRECRACKER_BINARY` für eine Firecracker-Datei, die nicht im `PATH` liegt.

## Änderungen am Netzwerk des Geräts

Für Sandboxes mit ausgehendem Netzwerkzugriff nimmt der Agent folgende Änderungen vor:

- Er erstellt für jede Sandbox ein Netzwerkgerät. Dessen Name beginnt mit `osb-`.
- Er aktiviert die IPv4-Weiterleitung.
- Er verwaltet eine eigene `nftables`-Tabelle mit dem Namen `inet ownsand`. Die Tabelle ermöglicht den Sandboxes den Internetzugriff und blockiert den Zugriff auf das Gerät und private Netzwerke. Der Agent ändert keine anderen Tabellen.
- Er leitet DNS-Anfragen der Sandboxes an den ersten Nameserver in der Datei `/etc/resolv.conf` des Geräts weiter.

Der Agent prüft alle 30 Sekunden, ob seine Tabelle vorhanden ist, und erstellt sie erneut, falls ein anderes Programm sie entfernt hat. Wenn deine eigenen Firewallregeln weitergeleiteten Datenverkehr verwerfen, erlaube den Datenverkehr von den `osb-*`-Geräten.

## Nächste Schritte

- [Basis-Images](/de/guide/ownsand/base-images): die Dateien, von denen Linux-Sandboxes starten.
- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Updates und Entfernung.
