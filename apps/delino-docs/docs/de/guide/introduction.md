# Einführung

Delino entwickelt Tools für Entwicklerteams, die KI-Workloads, Sandboxes und CI-Jobs auf eigener Hardware ausführen. Delino Gateway, OwnSand und BYOA funktionieren jeweils unabhängig voneinander. SandRun nutzt OwnSand zur Ausführung seiner Aufgaben.

## Produkte

| Produkt                                             | Zweck                                                                                                                                   |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/de/guide/gateway)                 | Stellen Sie Ihren Anwendungen einen zentralen Endpunkt für Ihre Modellanbieter bereit. Sie verwalten die Routen, Schlüssel und Budgets. |
| [OwnSand](/de/guide/ownsand)                        | Verwandeln Sie Ihre Linux-, macOS- und Windows-Geräte in eine private Sandbox-Cloud.                                                    |
| [SandRun](/de/guide/sandrun)                        | Führen Sie GitHub Actions-Jobs, Sitzungen mit Coding-Agenten und Entwicklungssitzungen auf den Geräten Ihrer OwnSand-Organisation aus.  |
| [BYOA](/de/guide/byoa)                              | Integrieren Sie einen Coding-Agenten in eine Desktop-Anwendung, der die Zugangsdaten und den Tarif des jeweiligen Benutzers nutzt.      |
| [Konten und Abrechnung](/de/guide/accounts-billing) | Nutzen Sie ein gemeinsames Konto für die gehosteten Dienste und bezahlen Sie deren Nutzung mit im Voraus erworbenem Guthaben.           |

### Delino Gateway

Verwenden Sie Delino Gateway, wenn mehrere Anwendungen oder Teams auf Modellanbieter zugreifen. Jede Anwendung erhält einen Arbeitsbereichsschlüssel und ruft ein Modell über einen Alias auf. Sie können den Anbieter, das Modell oder die Zugangsdaten hinter einem Alias ändern, ohne die Anwendungen anpassen zu müssen. Außerdem können Sie Budgets festlegen und jede Anfrage einsehen.

Delino Gateway ist als Vorabversion für Entwickler verfügbar. Sie hosten es auf einem Linux-Server mit einer PostgreSQL-Datenbank. Delino bietet mit [Gateway Cloud](/de/guide/gateway) auch eine gehostete Vorabversion an, für die Sie ein Delino-Konto benötigen.

### OwnSand

Verwenden Sie OwnSand, wenn Personen oder Programme vorübergehend isolierte Maschinen benötigen und Sie über Computer mit freien Kapazitäten verfügen. Jede Sandbox ist eine virtuelle Maschine auf einem Ihrer Geräte. Sie können Sandboxes über die Konsole, das Befehlszeilentool oder ein SDK erstellen, nutzen und löschen.

Delino hostet die Steuerungsebene. Sie wählt für jede Sandbox ein Gerät aus und regelt den Zugriff. Die Sandboxes selbst laufen immer auf Ihren Geräten.

### SandRun

Verwenden Sie SandRun, wenn Ihre Geräte eine Warteschlange mit Aufgaben abarbeiten sollen: CI-Jobs, Coding-Agenten und Builds auf einem anderen Betriebssystem. SandRun erstellt für jeden Job und jede Sitzung eine eigene OwnSand-Sandbox und löscht sie, sobald die Arbeit abgeschlossen ist.

### BYOA

Verwenden Sie BYOA von Delino ("Bring Your Own Agent"), wenn Sie eine Desktop-Anwendung entwickeln, die einen Coding-Agenten wie Codex oder Claude Code ausführen soll. BYOA findet den Agenten auf dem Computer des Benutzers, startet ihn und zeigt seine Berechtigungsanfragen an. Es umfasst ein Befehlszeilentool, ein Tauri-Plugin und React-Komponenten.

## Wie die Produkte zusammenarbeiten

- Delino Gateway funktioniert eigenständig. Für ein selbst gehostetes Gateway benötigen Sie kein Delino-Konto.
- OwnSand funktioniert ebenfalls eigenständig. Sie benötigen ein Delino-Konto, eine Organisation, ein Abrechnungskonto und mindestens ein Gerät.
- SandRun nutzt OwnSand. Es verwaltet eine gemeinsame Warteschlange für alle Aufgaben, sodass ein CI-Job und eine Agentensitzung dieselben Geräte nutzen können.
- BYOA funktioniert eigenständig. Sie benötigen dafür kein Delino-Konto.

### Beispiel: ein Linux-Server und zwei Macs

Ein Team hat einen Linux-Server und zwei Macs. Es möchte diese für CI, für Coding-Agenten und zum Testen einer Desktop-App nutzen.

1. Ein Administrator erstellt eine OwnSand-Organisation, verknüpft ein Abrechnungskonto und fügt die drei Computer als Geräte hinzu. Er legt fest, wie viel von den Ressourcen jedes Computers die Sandboxes nutzen dürfen.
2. Der Administrator erstellt eine SandRun-Organisation, verknüpft sie mit der OwnSand-Organisation und verbindet sie mit GitHub.
3. Der Administrator erstellt Runner-Profile, beispielsweise `linux-build` mit hoher Priorität und `mac-test` mit niedrigerer Priorität.
4. Ein Entwickler pusht einen Commit. Der Workflow verwendet das Label `sandrun-linux-build`, sodass SandRun auf dem Linux-Server eine Sandbox erstellt und den Job darin ausführt.
5. Ein Coding-Agent auf einem Laptop muss eine Änderung unter macOS testen. Er erstellt eine Entwicklungssitzung, kopiert das Projekt in die Sandbox und führt die Tests auf einem der Macs aus.
6. Die Macs sind ausgelastet. Die nächsten Anfragen warten in derselben Warteschlange, und SandRun startet zuerst die Anfrage mit der höchsten Priorität.
7. Das Team betreibt außerdem Delino Gateway auf einem eigenen Server. Die Coding-Agenten verwenden einen gemeinsamen Modellalias, und der Administrator legt ein Budget für sie fest. SandRun und OwnSand benötigen das Gateway nicht und umgekehrt.

Am Monatsende zeigt das Abrechnungskonto die OwnSand-Nutzung für all diese Aufgaben an. OwnSand berechnet keine Gebühren für Geräte, Mitglieder oder die Laufzeit von Sandboxes. Siehe [Preise und Nutzung](/de/guide/accounts-billing/prices).

## Wo Ihre Daten bleiben

| Daten                                                | Speicherort                                                                                                                                                              |
| ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Gateway-Datenbank, Identitäten, Anbieterschlüssel    | Ihre Delino Gateway-Installation.                                                                                                                                        |
| Prompts und Sitzungen eines Agenten in BYOA          | Auf dem Computer des Benutzers und beim Modellanbieter des Agenten. Delino erhält keine Daten.                                                                           |
| Sandbox-Festplatten und lokale Snapshots             | Auf dem Gerät, auf dem die Sandbox läuft.                                                                                                                                |
| Exportierte Snapshots                                | In einem von Delino verwalteten Speicher. Ein Snapshot verlässt ein Gerät nur, wenn Sie ihn exportieren.                                                                 |
| Befehlsausgaben und Dateiinhalte                     | Werden direkt zwischen Ihrem Computer und dem Gerät übertragen, sofern das Netzwerk dies zulässt. Andernfalls leitet ein Delino-Relay sie weiter, ohne sie zu speichern. |
| Organisationen, Mitglieder, Geräte und Sandbox-Liste | Auf den von Delino gehosteten Steuerungsebenen von OwnSand und SandRun.                                                                                                  |
| Abrechnungskonten, Nutzung, Guthaben und Rechnungen  | In Delino Accounts. Polar verarbeitet die Zahlungen und speichert die Zahlungsdaten.                                                                                     |

## Quellcode und Lizenzen

Der Quellcode befindet sich im Repository [delinoio/mono](https://github.com/delinoio/mono).

| Komponente                                                  | Lizenz                                     |
| ----------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                              | Apache License 2.0                         |
| OwnSand CLI, SandRun CLI und die SDKs                       | Apache License 2.0                         |
| BYOA                                                        | Apache License 2.0                         |
| Webkonsolen                                                 | Apache License 2.0                         |
| Gehostete Server                                            | Functional Source License (`FSL-1.1-ALv2`) |
| OwnSand-Geräteagent und sein Hilfsprogramm in einer Sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Für jede unter der Functional Source License veröffentlichte Version gilt zwei Jahre nach ihrer Bereitstellung durch Delino die Apache License 2.0. Die Lizenzdatei der jeweiligen Version enthält die vollständigen Bedingungen.

## Nächste Schritte

- Unter [Erste Schritte](/de/guide/getting-started) erfahren Sie, wie Sie ein Produkt auswählen und Ihr Konto vorbereiten.
