# Netzwerk

Auf dieser Seite erfahren Sie, welche Ziele eine Sandbox erreichen kann, wie Ihr Computer eine Verbindung zu einer Sandbox herstellt und welche Verbindungen Ihre Firewall zulassen muss.

## Netzwerkmodi einer Sandbox {#modes}

Sie wählen den Modus beim Erstellen der Sandbox aus und können ihn später nicht mehr ändern.

| Modus             | CLI                  | Auswirkung                                                                              |
| ----------------- | -------------------- | --------------------------------------------------------------------------------------- |
| **Ausgehend**     | `--network outbound` | Die Sandbox kann Verbindungen ins Internet herstellen. Dies ist die Standardeinstellung |
| **Kein Netzwerk** | `--network none`     | Die Sandbox hat keine Netzwerkschnittstelle                                             |

Befehle und Dateioperationen funktionieren in beiden Modi, da sie das Netzwerk der Sandbox nicht verwenden.

- Windows-Sandboxes unterstützen nur `none`.
- Linux- und macOS-Sandboxes unterstützen beide Modi auf allen Geräten, auf denen sie ausgeführt werden können.
- Verwenden Sie `none` für Code, der keine Daten nach außen senden darf, oder wenn Sie Snapshots mit [Arbeitsspeicherzustand](/de/guide/ownsand/snapshots-and-templates#contents) erstellen möchten.

Sie können keine Liste zulässiger Adressen festlegen. Wenn eine Sandbox nur bestimmte Dienste erreichen darf, verwenden Sie einen eigenen Proxy oder eine eigene Firewall außerhalb des Geräts.

## Welche Ziele eine Sandbox im Modus „Ausgehend“ nicht erreichen kann {#blocked}

OwnSand blockiert für jede Sandbox folgende Ziele:

- alle Adressen des Geräts selbst,
- private und lokale Netzwerke wie `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `127.0.0.0/8` und `169.254.0.0/16`,
- Multicast- und reservierte Adressbereiche sowie die privaten und lokalen IPv6-Adressbereiche,
- alle Netzwerke, die das Gerät direkt oder über eine andere Route als die Standardroute erreicht. Dazu gehören das lokale Netzwerk und Netzwerke hinter einem VPN,
- auf einem Linux-Gerät mit einer Agent-Version nach 0.4.3 jedes Ziel, das eine IPv4-Routingregel (`ip rule`) nennt und an eine andere Routingtabelle mit eigener Standardroute weiterleitet,
- alle anderen Sandboxes.

Die Sperre gilt auch für Cloud-Metadatenadressen wie `169.254.169.254`. Wenn sich die Routen des Geräts ändern, passt OwnSand die Regeln an. OwnSand überprüft die Routen alle 30 Sekunden. Schlägt eine Überprüfung auf einem Mac oder einem Windows-Gerät fehl, haben die Sandboxes dort keine ausgehenden Verbindungen, bis eine spätere Überprüfung gelingt. Ein Linux-Gerät behält die bisherigen Regeln.

Ein VPN, das den gesamten Datenverkehr des Geräts durch seinen Tunnel leitet, blockiert den Internetzugang der Sandboxes nicht. Die Sandboxes verwenden dann ebenfalls diesen Tunnel.

**DNS:** Eine Sandbox verwendet den Nameserver des Geräts über einen von OwnSand bereitgestellten DNS-Dienst. Sie kann daher interne Namen Ihres Netzwerks auflösen, aber keine Verbindungen zu privaten Adressen herstellen.

## Keine eingehenden Verbindungen {#inbound}

Eine Sandbox hat keine Adresse, die andere Computer erreichen können. OwnSand bietet für Sandboxes weder Portweiterleitung noch öffentliche URLs. Um einen Server in einer Sandbox zu testen, führen Sie den Client mit `delino ownsand sandbox exec` in derselben Sandbox aus.

## Wie Ihr Computer eine Sandbox erreicht {#connections}

Die CLI und das SDK verwenden zwei Verbindungen:

1. **Steuerung:** Sie rufen die OwnSand-API über HTTPS auf, beispielsweise um eine Sandbox zu erstellen.
2. **Daten:** Befehle, deren Ausgabe und Dateien werden an das Gerät übertragen.

Für die Datenübertragung versuchen sie zunächst, eine direkte Verbindung zum Gerät herzustellen. Dabei handelt es sich um einen verschlüsselten WebRTC-Datenkanal über UDP zwischen Ihrem Computer und dem Gerät. Beide Seiten verwenden den STUN-Dienst von OwnSand, um ihre öffentlichen Adressen zu ermitteln. In den meisten Netzwerken muss kein Port für eingehende Verbindungen geöffnet werden.

Wenn die direkte Verbindung fehlschlägt, verwenden sie das Relay. Das Relay leitet die Daten per HTTPS über Server von Delino weiter. Delino kann die Daten auf diesem Übertragungsweg verarbeiten, speichert sie aber nicht und schreibt sie auch nicht in Protokolle. Das Relay wird [pro GiB abgerechnet](/de/guide/accounts-billing/prices). Um das Relay nie zu verwenden, setzen Sie für die CLI `OWNSAND_TRANSPORT=peer-to-peer` oder im Go SDK `ownsand.TransportPeerToPeer`.

## Firewall-Regeln {#firewall}

Ein Gerät benötigt nur ausgehende Verbindungen:

| Ziel                                       | Port     | Verwendungszweck                                                   |
| ------------------------------------------ | -------- | ------------------------------------------------------------------ |
| `ownsand-relay.api.delino.io`              | TCP 443  | Gerätesteuerung und Relay. Erforderlich                            |
| `ownsand-relay.api.delino.io`              | UDP 3478 | STUN für direkte Verbindungen                                      |
| Beliebig                                   | UDP      | Direkte Verbindungen zu den Computern, die die Sandboxes verwenden |
| `releases.delino.io`                       | TCP 443  | Liste der Agentenversionen und das Linux-Image für `image install` |
| `github.com` und `*.githubusercontent.com` | TCP 443  | Herunterladen von Agentenupdates                                   |
| `*.r2.cloudflarestorage.com`               | TCP 443  | Export und Download von Snapshots                                  |
| Apple-Server                               | TCP 443  | Erstellen eines macOS-Images ohne `--ipsw`                         |

Ein Computer, der Sandboxes verwendet, benötigt folgende Verbindungen:

| Ziel                          | Port     | Verwendungszweck                                             |
| ----------------------------- | -------- | ------------------------------------------------------------ |
| `ownsand.api.delino.io`       | TCP 443  | OwnSand-API. Erforderlich                                    |
| `ownsand-relay.api.delino.io` | TCP 443  | Relay. Erforderlich, wenn die direkte Verbindung fehlschlägt |
| `ownsand-relay.api.delino.io` | UDP 3478 | STUN für direkte Verbindungen                                |
| Beliebig                      | UDP      | Direkte Verbindungen zu den Geräten                          |

Wenn Sie UDP blockieren, funktioniert alles über das Relay. Wenn sich das Gerät und der Computer im selben Netzwerk befinden und UDP zwischen ihnen zulässig ist, bleiben die Daten in diesem Netzwerk.

**HTTP/2 ist erforderlich.** Die Verbindung von einem Gerät zu `ownsand-relay.api.delino.io` muss durchgängig HTTP/2 verwenden. Ein Proxy, der die TLS-Verbindung entschlüsselt und nur HTTP/1.1 unterstützt, funktioniert nicht, und das Gerät bleibt offline.

## Nächste Schritte

- [Sicherheit und Daten](/de/guide/ownsand/security): Welche Daten die einzelnen Komponenten von OwnSand einsehen können.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Hilfe bei fehlgeschlagenen Verbindungen.
