# Einführung

Mit Delino können Sie Modellanbieter anbinden, Builds und Coding-Agenten auf Ihrer eigenen Hardware ausführen oder persönliche Notizen speichern und Aufgaben nachverfolgen. Wählen Sie zunächst das Produkt, das zu Ihrer Aufgabe passt.

## Produkte

| Produkt                                             | Zweck                                                                                                                               |
| --------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| [Delino Gateway](/de/guide/gateway)                 | Stellen Sie Anwendungen einen gemeinsamen Endpunkt für Ihre Modellanbieter bereit. Sie verwalten die Routen, Schlüssel und Budgets. |
| [OwnSand](/de/guide/ownsand)                        | Verwandeln Sie Ihre Linux-, macOS- und Windows-Geräte in eine private Sandbox-Cloud.                                                |
| [SandRun](/de/guide/sandrun)                        | Führen Sie GitHub-Actions-Jobs und Entwicklungssitzungen auf den Geräten Ihrer OwnSand-Organisation aus.                            |
| [SandCrew](/de/guide/sandcrew)                      | Arbeiten Sie mit einem Coding-Agenten in einer Sandbox und prüfen Sie Änderungen im Chat.                                           |
| [SandFlow](/de/guide/sandflow)                      | Kombinieren Sie Befehle, Agenten und Genehmigungen in einem wiederholbaren Workflow.                                                |
| [DeliDev](/de/guide/delidev)                        | Verwalten Sie Sitzungen, Ausführungen und Umgebungen von Ihrem Desktop aus.                                                         |
| [Lino](/de/guide/lino)                              | Speichern Sie Erinnerungen und verfolgen Sie Aufgaben (für Benutzer mit Lino-Zugriff).                                              |
| [BYOA](/de/guide/byoa)                              | Integrieren Sie einen Coding-Agenten in eine Desktopanwendung. Er nutzt die Anmeldung und den Tarif des Benutzers.                  |
| [Konten und Abrechnung](/de/guide/accounts-billing) | Nutzen Sie ein gemeinsames Konto für die gehosteten Dienste und bezahlen Sie die Nutzung mit im Voraus erworbenem Guthaben.         |

### Delino Gateway

Verwenden Sie Delino Gateway, wenn mehrere Anwendungen oder Teams auf Modellanbieter zugreifen. Jede Anwendung erhält einen Arbeitsbereichsschlüssel und ruft einen Modellalias auf. Sie können den Anbieter, das Modell oder die Zugangsdaten hinter einem Alias ändern, ohne die Anwendungen anpassen zu müssen. Außerdem können Sie Budgets festlegen und jede Anfrage einsehen.

Delino Gateway ist als Entwicklungsvorschau verfügbar. Sie hosten es auf einem Linux-Server mit einer PostgreSQL-Datenbank. Delino bietet auch eine gehostete Vorschau an: [Gateway Cloud](/de/guide/gateway/cloud). Dafür benötigen Sie ein Delino-Konto.

### OwnSand

Verwenden Sie OwnSand, wenn Personen oder Programme für kurze Zeit isolierte Maschinen benötigen und Sie über Computer mit freien Kapazitäten verfügen. Jede Sandbox ist eine virtuelle Maschine auf einem Ihrer Geräte. Sie können Sandboxes in der Konsole, mit dem Kommandozeilentool oder mit einem SDK erstellen, verwenden und löschen.

Delino hostet die Steuerungsebene, die für jede Sandbox ein Gerät auswählt und den Zugriff regelt. Die Sandboxes selbst laufen immer auf Ihren Geräten.

### SandRun

Verwenden Sie SandRun, wenn Ihre Geräte eine Warteschlange mit CI-Jobs und Builds für ein anderes Betriebssystem abarbeiten sollen. SandRun erstellt für jeden Job und jede Sitzung eine eigene OwnSand-Sandbox und löscht sie nach Abschluss der Arbeit.

### SandCrew und SandFlow

Verwenden Sie SandCrew für ein Gespräch mit einem einzelnen Agenten. Verwenden Sie SandFlow für einen Prozess, der mehrere Agenten, Befehle oder Entscheidungen erfordern kann. Planen Sie beispielsweise einen Workflow, der eine Prüfung ausführt und dann eine Genehmigung einholt, bevor ein Agent einen Fehler untersucht.

### DeliDev und Lino

Verwenden Sie DeliDev, um die Arbeit Ihres Teams über eine Desktop-App zu verwalten. Lino ist ein eigenständiger persönlicher Assistent. Er kann Inhalte speichern, ohne daraufhin etwas zu unternehmen. Richten Sie einen Computer ein, wenn Lino Aufgaben ausführen soll.

### BYOA

Verwenden Sie BYOA von Delino („Bring Your Own Agent“), wenn Sie eine Desktopanwendung entwickeln, die einen Coding-Agenten wie Codex oder Claude Code ausführen soll. BYOA findet den Agenten auf dem Computer des Benutzers, startet ihn und zeigt seine Berechtigungsanfragen an. Es umfasst ein Kommandozeilentool, ein Tauri-Plugin und React-Komponenten.

## So arbeiten die Produkte zusammen

- Delino Gateway funktioniert eigenständig. Für ein selbst gehostetes Gateway benötigen Sie kein Delino-Konto.
- OwnSand funktioniert ebenfalls eigenständig. Sie benötigen ein Delino-Konto, eine Organisation, ein Abrechnungskonto und mindestens ein Gerät.
- SandRun verwendet OwnSand. Es verwaltet alle Aufträge in einer gemeinsamen Warteschlange, sodass CI-Jobs und Entwicklungssitzungen dieselben Geräte nutzen können.
- SandCrew läuft auf OwnSand-Sandboxes oder in SandRun-Entwicklungssitzungen. SandFlow kann Befehle und Skripte auf OwnSand oder über SandRun ausführen und SandCrew-Agenten anfordern. Öffnen Sie das Produkt, das die Arbeit gestartet hat, um den Fortschritt zu sehen.
- In der [Delino Console](/de/guide/getting-started/console) verwalten Sie den Teamzugriff. Die [Delino CLI](/de/guide/getting-started/cli) ermöglicht Skripten den Zugriff auf OwnSand, SandRun, SandCrew, SandFlow und den gemeinsamen MCP-Server.
- BYOA funktioniert eigenständig. Es benötigt kein Delino-Konto.

### Beispiel: ein Linux-Server und zwei Macs

Ein Team verfügt über einen Linux-Server und zwei Macs. Es möchte die Geräte für CI, Coding-Agenten und Tests einer Desktop-App nutzen.

1. Der Inhaber erstellt in der Delino Console ein Team, [verknüpft ein Abrechnungskonto](/de/guide/accounts-billing#set-up-billing) für OwnSand und SandRun und fügt die drei Computer hinzu. Dabei legt er für jeden Computer Limits fest.
2. Der Inhaber gewährt einem Teammitglied Administratorzugriff auf SandRun. Der Administrator verbindet GitHub mit derselben Organisation.
3. Der Administrator erstellt Runner-Profile, beispielsweise `linux-build` mit hoher Priorität und `mac-test` mit niedrigerer Priorität.
4. Ein Entwickler pusht einen Commit. Der Workflow verwendet das Label `sandrun-linux-build`, daher erstellt SandRun eine Sandbox auf dem Linux-Server und führt den Job darin aus.
5. Ein Coding-Agent auf einem Laptop muss eine Änderung unter macOS testen. Er erstellt eine Entwicklungssitzung, kopiert das Projekt in die Sandbox und führt die Tests auf einem der Macs aus.
6. Die Macs sind ausgelastet, daher warten die nächsten Anfragen in derselben Warteschlange. SandRun startet zuerst die Anfrage mit der höchsten Priorität.
7. Das Team betreibt außerdem Delino Gateway auf einem eigenen Server. Die Coding-Agenten rufen einen gemeinsamen Modellalias auf, und der Administrator legt ein Budget für sie fest. SandRun und OwnSand benötigen das Gateway nicht, und das Gateway benötigt weder SandRun noch OwnSand.

Am Monatsende zeigt das Abrechnungskonto die OwnSand-Nutzung für all diese Arbeiten und die SandRun-Gebühren für CI-Jobs an. OwnSand berechnet keine Gebühren für Geräte, Mitglieder oder die Laufzeit von Sandboxes. Siehe [Preise und Nutzung](/de/guide/accounts-billing/prices).

## Wo Ihre Daten bleiben

| Daten                                                                       | Speicherort                                                                                                                                                                  |
| --------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Datenbank, Identitäten und Anbieterschlüssel des selbst gehosteten Gateways | Ihre Installation von Delino Gateway. Informationen zum gehosteten und hybriden Betrieb finden Sie unter [Gateway Cloud](/de/guide/gateway/cloud).                           |
| Prompts und Sitzungen eines BYOA-Agenten                                    | Auf dem Computer des Benutzers und beim Modellanbieter des Agenten. Delino erhält keine Daten.                                                                               |
| Sandbox-Datenträger und lokale Snapshots                                    | Auf dem Gerät, auf dem die Sandbox läuft.                                                                                                                                    |
| Exportierte Snapshots                                                       | In einem von Delino verwalteten Speicher. Ein Snapshot verlässt ein Gerät nur, wenn Sie ihn exportieren.                                                                     |
| Ausgaben interaktiver OwnSand-Befehle und Dateien                           | Sie werden direkt zwischen Ihrem Computer und dem Gerät übertragen, sofern das Netzwerk dies zulässt. Andernfalls leitet ein Delino-Relay sie weiter, ohne sie zu speichern. |
| SandCrew-Unterhaltungen und im Chat angezeigte Dateiänderungen              | SandCrew bewahrt das [Gesprächsprotokoll](/de/guide/sandcrew/sessions) auch nach dem Ende der Sandbox auf. Der Agent sendet außerdem Kontext an den Modellanbieter.          |
| Workflow-Definitionen, Gedächtnis und Schrittergebnisse von SandFlow        | SandFlow bewahrt den [Ausführungsverlauf](/de/guide/sandflow/runs) für den Inhaber des Workflows auf.                                                                        |
| Originale und generierte Dokumente in Lino                                  | Lino speichert sie in Ihrem Konto. Bei einer Modellanfrage können [Auszüge](/de/guide/lino/memories) an den Anbieter gesendet werden.                                        |
| Organisationen, Mitglieder, Geräte und Sandbox-Liste                        | Delino Accounts und die von Ihnen genutzten Produktdienste (OwnSand, SandRun, SandCrew, SandFlow, Gateway Cloud)                                                             |
| Abrechnungskonten, Nutzung, Guthaben und Rechnungen                         | Delino Accounts. Paddle wickelt Zahlungen ab und speichert die Zahlungsdaten.                                                                                                |

## Quellcode und Lizenzen

Den Quellcode finden Sie im Repository [delinoio/mono](https://github.com/delinoio/mono).

| Komponente                                                  | Lizenz                                     |
| ----------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway                                              | Apache License 2.0                         |
| Delino CLI und die SDKs                                     | Apache License 2.0                         |
| BYOA                                                        | Apache License 2.0                         |
| Webkonsolen, DeliDev- und Lino-Apps                         | Apache License 2.0                         |
| Gehostete Server                                            | Functional Source License (`FSL-1.1-ALv2`) |
| OwnSand-Geräteagent und sein Hilfsprogramm in einer Sandbox | Functional Source License (`FSL-1.1-ALv2`) |

Jede Version unter der Functional Source License wechselt zwei Jahre nach ihrer Bereitstellung durch Delino zur Apache License 2.0. Die vollständigen Bedingungen finden Sie in der Lizenzdatei der jeweiligen Version.

## Nächste Schritte

- Gehen Sie zu [Erste Schritte](/de/guide/getting-started), um ein Produkt auszuwählen und Ihr Konto vorzubereiten.
- Um ein Problem zu melden oder Hilfe anzufordern, senden Sie eine E-Mail an [support@delino.io](mailto:support@delino.io) oder lesen Sie [Hilfe erhalten](/de/guide/getting-started#get-help).
