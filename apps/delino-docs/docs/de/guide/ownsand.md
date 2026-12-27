# OwnSand

OwnSand verwandelt die Geräte Ihres Teams in eine private Sandbox-Cloud. Personen und Programme können auf diesen Geräten isolierte Sandboxen erstellen, verwenden und löschen.

## Für wen eignet sich OwnSand?

Verwenden Sie OwnSand, wenn Sie kurzlebige, isolierte Maschinen auf Ihrer eigenen Hardware benötigen, etwa für Testumgebungen, Coding-Agenten oder Jobs, die nicht vertrauenswürdigen Code ausführen. [SandRun](/de/guide/sandrun) verwendet OwnSand, um GitHub-Actions-Jobs und Entwicklungssitzungen auszuführen.

OwnSand stellt keine Computer bereit. Sie müssen mindestens ein Gerät mit Linux, macOS oder Windows hinzufügen, bevor Sie eine Sandbox erstellen können.

## So funktioniert OwnSand

- Eine **Organisation** umfasst Geräte, Sandboxen, Mitglieder und API-Schlüssel. Zwischen Organisationen wird nichts gemeinsam genutzt.
- Ein **Gerät** ist eine Maschine, auf der der OwnSand-Geräteagent läuft. Es gehört zu genau einer Organisation.
- Die **Steuerungsebene** ist der Dienst, den Delino hostet. Sie wählt für jede Sandbox ein Gerät aus und prüft die Zugriffsrechte. Sie führt selbst keine Sandboxen aus.
- Ein **Basis-Image** ist der Datenträger, von dem eine neue Sandbox startet. Sie installieren oder erstellen das Image, und es verbleibt auf dem Gerät.
- Eine **Sandbox** ist eine virtuelle Maschine auf einem Gerät. Sie verbleibt auf diesem Gerät, bis sie beendet wird.
- Ein **Snapshot** speichert den Datenträger einer Sandbox. Eine **Vorlage** gibt einem Snapshot einen Namen, damit Sie daraus Sandboxen erstellen können.

Sie verwenden OwnSand über die [Konsole](https://console.delino.io/products/ownsand), das Befehlszeilentool `delino` oder das Go SDK. Über die Konsole können Sie weder Befehle in einer Sandbox ausführen noch deren Dateien anzeigen. Verwenden Sie dafür das Befehlszeilentool oder das SDK.

## Lebensdauer einer Sandbox

Die Zeitlimits einer Sandbox legen Sie beim Erstellen fest. Die **Inaktivitäts-TTL** beendet eine Sandbox, die niemand verwendet. Die **maximale TTL** beendet sie zu einem festen Zeitpunkt, spätestens 7 Tage nach der Erstellung. Sobald eine Sandbox eines der beiden Limits erreicht, löscht OwnSand sie zusammen mit ihrem Datenträger. Die maximale TTL ist optional. Ohne sie kann eine Sandbox so lange laufen, bis Sie sie löschen oder ihre Inaktivitäts-TTL abläuft.

## Unterstützte Geräte

| Gerät   | Sandboxen      | Anforderungen                                                                         |
| ------- | -------------- | ------------------------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` oder `arm64` mit Zugriff auf `/dev/kvm`                                       |
| macOS   | Linux, macOS   | Apple-Chip mit macOS 15 oder neuer                                                    |
| Windows | Linux, Windows | Windows Server oder Windows 11 Pro, Enterprise oder Education mit aktiviertem Hyper-V |

- Eine Sandbox hat dieselbe Prozessorarchitektur wie ihr Gerät. OwnSand emuliert keine andere Architektur.
- Auf einem Mac können höchstens zwei macOS-Sandboxen gleichzeitig laufen.
- Windows-Sandboxen benötigen ein x64-Gerät. In dieser Version haben sie keinen Netzwerkzugriff.

## Einschränkungen dieser Version

- Delino stellt nur ein Linux-Basis-Image bereit. Die Basis-Images für macOS und Windows erstellen Sie selbst.
- Eine Sandbox akzeptiert keine eingehenden Netzwerkverbindungen. Sie können sie nur über Befehle und Dateien verwenden.
- Ein Befehl erhält keine Standardeingabe. Daher funktionieren interaktive Programme nicht.
- Wenn Sie den Geräteagenten stoppen oder neu starten, werden alle laufenden Sandboxen und standardmäßig auch [pausierte Sandboxen](/de/guide/ownsand/sandboxes#pause) beendet.
- Eine Sandbox wechselt nicht auf ein anderes Gerät.
- Das TypeScript SDK ist nicht veröffentlicht.

## OwnSand einrichten

- [Schnellstart](/de/guide/ownsand/quickstart): Vom leeren Konto bis zur Ausführung eines Befehls in einer Sandbox auf einem Linux-Gerät.
- [Linux-Geräte](/de/guide/ownsand/linux-devices), [macOS-Geräte](/de/guide/ownsand/macos-devices) und [Windows-Geräte](/de/guide/ownsand/windows-devices): Anforderungen und Installation.
- [Basis-Images](/de/guide/ownsand/base-images): Was die einzelnen Images enthalten und wie Sie sie erstellen oder ersetzen.
- [Größere Linux-Images](/de/guide/ownsand/larger-linux-image): Eine Linux-Distribution mit Paketmanager verwenden.
- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Auslaufenlassen laufender Sandboxen, Updates und Entfernen von Geräten.

## Sandboxen verwenden

- [Sandboxen](/de/guide/ownsand/sandboxes): Optionen beim Erstellen, Zustände, Zeitlimits, Pausieren und Fortsetzen.
- [Befehle und Dateien](/de/guide/ownsand/commands-and-files): Befehle ausführen und Dateien kopieren.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): Eine vorbereitete Sandbox speichern und neue Sandboxen daraus starten.
- [Netzwerk](/de/guide/ownsand/networking): Netzwerkmodi, Verbindungen und Firewallregeln.

## Verwaltung und Referenz

- [Organisationen und Zugriff](/de/guide/ownsand/organizations): Mitglieder, Rollen und API-Schlüssel.
- [Befehlszeilentool](/de/guide/ownsand/cli), [Geräteagent](/de/guide/ownsand/agent) und [Go SDK](/de/guide/ownsand/go-sdk).
- [Sicherheit und Daten](/de/guide/ownsand/security): Welche Daten wo gespeichert werden und wie Sie Zugangsdaten ersetzen.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Meldungen, Ursachen und Lösungen.

Unter [Konten und Abrechnung](/de/guide/accounts-billing) finden Sie die Preise für OwnSand.
