# OwnSand

OwnSand macht aus den Geräten Ihres Teams eine private Sandbox-Cloud. Benutzer und Programme können auf diesen Geräten isolierte Sandboxes erstellen, nutzen und löschen.

## Für wen sich OwnSand eignet

Verwenden Sie OwnSand, wenn Sie kurzlebige, isolierte Maschinen auf Ihrer eigenen Hardware benötigen, zum Beispiel für Testumgebungen, Programmieragenten oder Jobs, die nicht vertrauenswürdigen Code ausführen. [SandRun](/de/guide/sandrun) nutzt OwnSand, um GitHub-Actions-Jobs und Entwicklungssitzungen auszuführen.

OwnSand stellt keine Computer bereit. Sie müssen mindestens ein Linux-, macOS- oder Windows-Gerät hinzufügen, bevor Sie eine Sandbox erstellen können.

## So funktioniert OwnSand

- Eine **Organisation** umfasst Geräte, Sandboxes, Mitglieder und API-Schlüssel. Zwischen Organisationen wird nichts geteilt.
- Ein **Gerät** ist ein Rechner, auf dem der OwnSand-Geräteagent läuft. Es gehört zu genau einer Organisation.
- Die **Steuerungsebene** ist der Dienst, den Delino hostet. Sie wählt für jede Sandbox ein Gerät aus und prüft die Zugriffsberechtigungen. Sie führt selbst keine Sandboxes aus.
- Ein **Basis-Image** ist die Festplatte, von der eine neue Sandbox startet. Sie installieren oder erstellen es, und es bleibt auf dem Gerät.
- Eine **Sandbox** ist eine virtuelle Maschine auf einem Gerät. Sie verbleibt auf diesem Gerät, bis sie beendet wird.
- Ein **Snapshot** sichert den Inhalt der Festplatte einer Sandbox. Eine **Vorlage** gibt einem Snapshot einen Namen, damit Sie daraus Sandboxes erstellen können.

Sie bedienen OwnSand über die [Konsole](https://console.delino.io/products/ownsand), das Befehlszeilentool `delino` oder das Go SDK. Über die Konsole können Sie weder Befehle in einer Sandbox ausführen noch Dateien anzeigen. Verwenden Sie dafür das Befehlszeilentool oder das SDK.

## Lebensdauer einer Sandbox

Beim Erstellen einer Sandbox legen Sie deren Zeitlimits fest. Die **Leerlauf-TTL** beendet eine Sandbox, die niemand nutzt. Die **maximale TTL** beendet sie zu einem festen Zeitpunkt, spätestens 7 Tage nach ihrer Erstellung. Sobald eines der Zeitlimits erreicht ist, löscht OwnSand die Sandbox und ihre Festplatte. Die maximale TTL ist optional. Ohne sie kann eine Sandbox so lange laufen, bis Sie sie löschen oder ihre Leerlauf-TTL abläuft.

## Unterstützte Geräte

| Gerät   | Sandboxes      | Anforderungen                                                                         |
| ------- | -------------- | ------------------------------------------------------------------------------------- |
| Linux   | Linux          | `amd64` oder `arm64` mit Zugriff auf `/dev/kvm`                                       |
| macOS   | Linux, macOS   | Apple Silicon mit macOS 15 oder neuer                                                 |
| Windows | Linux, Windows | Windows Server oder Windows 11 Pro, Enterprise oder Education mit aktiviertem Hyper-V |

- Eine Sandbox hat dieselbe Prozessorarchitektur wie ihr Gerät. OwnSand emuliert keine andere Architektur.
- Auf einem Mac können höchstens zwei macOS-Sandboxes gleichzeitig laufen.
- Windows-Sandboxes benötigen ein x64-Gerät. In dieser Version haben sie keinen Netzwerkzugriff.

## Einschränkungen dieser Version

- Delino stellt nur ein Linux-Basis-Image bereit. Die Basis-Images für macOS und Windows erstellen Sie selbst.
- Eine Sandbox akzeptiert keine eingehenden Verbindungen aus dem Netzwerk. Sie können sie nur über Befehle und Dateien nutzen.
- Befehle erhalten keine Standardeingabe, daher funktionieren interaktive Programme nicht.
- Wenn Sie den Geräteagenten stoppen oder neu starten, werden alle Sandboxes auf dem Gerät beendet, auch pausierte Sandboxes.
- Eine Sandbox kann nicht auf ein anderes Gerät verschoben werden.
- Das TypeScript SDK ist noch nicht veröffentlicht.

## OwnSand einrichten

- [Schnellstart](/de/guide/ownsand/quickstart): Vom leeren Konto bis zum Befehl in einer Sandbox auf einem Linux-Gerät.
- [Linux-Geräte](/de/guide/ownsand/linux-devices), [macOS-Geräte](/de/guide/ownsand/macos-devices) und [Windows-Geräte](/de/guide/ownsand/windows-devices): Anforderungen und Installation.
- [Basis-Images](/de/guide/ownsand/base-images): Was die einzelnen Images enthalten und wie Sie sie erstellen oder ersetzen.
- [Größere Linux-Images](/de/guide/ownsand/larger-linux-image): Eine Linux-Distribution mit Paketmanager verwenden.
- [Geräte verwalten](/de/guide/ownsand/manage-devices): Limits, Leeren von Geräten, Updates und Entfernen von Geräten.

## Sandboxes verwenden

- [Sandboxes](/de/guide/ownsand/sandboxes): Optionen beim Erstellen, Zustände, Zeitlimits, Pausieren und Fortsetzen.
- [Befehle und Dateien](/de/guide/ownsand/commands-and-files): Befehle ausführen und Dateien kopieren.
- [Snapshots und Vorlagen](/de/guide/ownsand/snapshots-and-templates): Eine vorbereitete Sandbox speichern und neue Sandboxes daraus starten.
- [Netzwerk](/de/guide/ownsand/networking): Netzwerkmodi, Verbindungen und Firewall-Regeln.

## Verwaltung und Referenz

- [Organisationen und Zugriff](/de/guide/ownsand/organizations): Mitglieder, Rollen und API-Schlüssel.
- [Befehlszeilentool](/de/guide/ownsand/cli), [Geräteagent](/de/guide/ownsand/agent) und [Go SDK](/de/guide/ownsand/go-sdk).
- [Sicherheit und Daten](/de/guide/ownsand/security): Welche Daten wo gespeichert werden und wie Sie Zugangsdaten ersetzen.
- [Fehlerbehebung](/de/guide/ownsand/troubleshooting): Meldungen, Ursachen und Lösungen.

Unter [Konten und Abrechnung](/de/guide/accounts-billing) finden Sie die Preise für OwnSand.
