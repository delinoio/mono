# Erste Schritte

Wählen Sie das passende Produkt für Ihre Aufgabe aus, bereiten Sie Ihr Konto und Ihre Hardware vor und fahren Sie dann mit der Anleitung für das jeweilige Produkt fort.

## Produkt auswählen

| Aufgabe                                                                 | Produkt                                                                |
| ----------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| Modellanfragen über einen einzigen Endpunkt senden                      | [Delino Gateway](/de/guide/gateway)                                    |
| Ein gehostetes Gateway verwenden oder ein hybrides Gateway verwalten    | [Gateway Cloud](/de/guide/gateway/cloud)                               |
| Isolierte Sandboxen auf Ihren Geräten erstellen                         | [OwnSand](/de/guide/ownsand)                                           |
| CI-Jobs oder Entwicklungssitzungen auf Geräten ausführen                | Zuerst [OwnSand](/de/guide/ownsand), dann [SandRun](/de/guide/sandrun) |
| Einen Programmieragenten mit einer Aufgabe in einer Sandbox beauftragen | [SandCrew](/de/guide/sandcrew)                                         |
| Aufgaben planen oder auf eine Genehmigung warten                        | [SandFlow](/de/guide/sandflow)                                         |
| Agenten und Geräte vom Desktop aus verwalten                            | [DeliDev](/de/guide/delidev)                                           |
| Persönliche Notizen speichern und Erinnerungen im Blick behalten        | [Lino](/de/guide/lino) für Benutzer mit Zugriff                        |
| Einen Programmieragenten in eine Desktopanwendung integrieren           | [BYOA](/de/guide/byoa)                                                 |

## Voraussetzungen prüfen

| Produkt        | Delino-Konto | Abrechnungskonto       | Weitere Voraussetzungen                                                                                                                                                                                                                                 |
| -------------- | ------------ | ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | Nein         | Nein                   | Ein Linux-Host und eine PostgreSQL-Datenbank                                                                                                                                                                                                            |
| Gateway Cloud  | Ja           | Für gehostete Inferenz | Ihre eigenen Anbieterzugangsdaten für gehostete Inferenz oder ein lokales Gateway für den Hybridmodus                                                                                                                                                   |
| OwnSand        | Ja           | Ja                     | Ein Linux-, macOS- oder Windows-Computer mit Unterstützung für Hardwarevirtualisierung                                                                                                                                                                  |
| SandRun        | Ja           | Über OwnSand           | Eine OwnSand-Organisation mit mindestens einem Gerät. Für GitHub-Actions-Jobs sind außerdem eine GitHub-Organisation und [verknüpfte Dienste](/de/guide/accounts-billing#set-up-billing) erforderlich.                                                  |
| SandCrew       | Ja           | Über OwnSand           | Zugangsdaten eines Anbieters sowie entweder ein freigegebenes SandRun-Profil für Entwicklungssitzungen oder eine OwnSand-Sandbox (über CLI oder MCP)                                                                                                    |
| SandFlow       | Ja           | Über OwnSand           | [Verknüpfte Dienste](/de/guide/accounts-billing#set-up-billing), ein Linux-Runner-Profil (mit der SJE-JavaScript-Laufzeitumgebung im Linux-Image für TypeScript-Workflows) oder direkt OwnSand sowie eine SandCrew-Einrichtung für Aufgaben mit Agenten |
| DeliDev        | Ja           | Je nach Produkt        | Ein Installationsprogramm für die Desktop-App und Zugriff auf die Produkte, die Sie verwenden                                                                                                                                                           |
| Lino           | Ja           | Für KI-Aufgaben        | Ein Lino-Build. Für die Einrichtung eines Computers für KI-Aufgaben ist die Abrechnung über OwnSand erforderlich.                                                                                                                                       |
| BYOA           | Nein         | Nein                   | Ein installierter Programmieragent. Zum Erstellen einer Anwendung sind außerdem Rust, Node.js und Tauri 3 erforderlich.                                                                                                                                 |

Für ein Abrechnungskonto ist ein Abonnement für 10 US-Dollar pro Monat erforderlich. Unter [Konten und Abrechnung](/de/guide/accounts-billing) finden Sie eine Beschreibung des Abrechnungskontos und unter [Preise und Nutzung](/de/guide/accounts-billing/prices) eine Preisübersicht.

Wenn Sie Gateway selbst hosten oder BYOA verwenden, gehen Sie direkt zur jeweiligen Produktanleitung. Informationen zu gehosteten Produkten finden Sie unter [Zugriff auf Delino Console](/de/guide/getting-started/console). Führen Sie die Schritte zur Einrichtung der Abrechnung nur aus, wenn Ihre Organisation OwnSand, SandRun, SandFlow oder die gehostete Inferenz von Gateway Cloud verwendet.

## Anmelden {#sign-in}

Melden Sie sich bei [Delino Console](https://console.delino.io) an. Delino erstellt automatisch Ihre persönliche Organisation.

Nach der Anmeldung öffnet die Konsole Ihre persönliche Organisation. Informationen zu den Anmeldemethoden finden Sie unter [Delino-Konto](/de/guide/accounts-billing/account).

## Eine Organisation erstellen oder ihr beitreten {#organization}

Eine Organisation hat eine gemeinsame Mitgliederliste für alle Produkte. OwnSand verwaltet Geräte und Sandboxen. SandRun verwaltet Runner-Profile und Integrationen. Produktlinks öffnen Ihre persönliche Organisation. Wenn Sie mit einem Team arbeiten möchten, wählen Sie zuerst dessen Organisation in Delino Console aus und öffnen Sie dann dort das Produkt.

- Wählen Sie für ein Team **Organisation erstellen** aus und geben Sie einen Namen und eine URL ein. Sie werden Inhaber der Organisation.
- Unter **Einstellungen** → **Mitglieder** gibt der Inhaber oder ein Administrator der Teamorganisation die E-Mail-Adresse des Mitglieds ein und teilt den Einladungslink. Der Empfänger muss sich mit dieser bestätigten primären E-Mail-Adresse anmelden und die Einladung innerhalb von 7 Tagen annehmen.
- Der Inhaber hat Administratorzugriff auf alle Produkte. Allen anderen Mitgliedern, einschließlich der Organisationsadministratoren, gewährt der Inhaber unter **Einstellungen** → **Berechtigungen** für jedes Produkt einzeln Zugriff.

Eine OwnSand-Organisation benötigt von Anfang an ein Abrechnungskonto. Ohne dieses Konto lehnt OwnSand neue Geräte, Sandboxen und Snapshots ab. So richten Sie die Abrechnung ein:

1. Erstellen Sie in [Delino Accounts](https://accounts.delino.io) ein Abrechnungskonto und schließen Sie das Abonnement ab.
2. Öffnen Sie in Delino Accounts im Abrechnungskonto den Bereich **Organisationen**. Geben Sie den Slug der Organisation ein und wählen Sie **Dienste verknüpfen**.

Die vollständige Anleitung finden Sie unter [Konten und Abrechnung](/de/guide/accounts-billing#set-up-billing).

## Befehlszeilentools installieren

Die meisten Aufgaben können Sie in Delino Console erledigen. Laden Sie die folgenden Tools bei Bedarf herunter.

- **OwnSand-Geräteagent:** Auf jedem Computer, auf dem Sandboxen ausgeführt werden.
- **[Delino CLI](/de/guide/getting-started/cli):** Für Skripte, Dateiübertragungen, Entwicklungssitzungen, SandCrew-Sitzungen, SandFlow-Workflows und den Delino-MCP-Server.
- **Delino Gateway:** Auf dem Server, auf dem das Gateway ausgeführt wird.

Unter [Downloads](/de/guide/getting-started/downloads) finden Sie eine Liste der Dateien und erfahren, wie Sie sie überprüfen, installieren, aktualisieren und entfernen.

## Mit einem Produkt fortfahren

1. **OwnSand:** [Ein Gerät hinzufügen und eine Sandbox erstellen](/de/guide/ownsand).
2. **SandRun:** [Ein Runner-Profil erstellen](/de/guide/sandrun).
3. **Delino Gateway:** [Das Gateway starten und eine Testanfrage senden](/de/guide/gateway).
4. **BYOA:** [Eine kleine Anwendung erstellen, die einen Agenten ausführt](/de/guide/byoa/quickstart).
5. **SandCrew:** [Ein Profil freigeben und einen Programmieragenten verbinden](/de/guide/sandcrew/setup).
6. **SandFlow:** [Einen Workflow ausführen](/de/guide/sandflow).
7. **DeliDev:** [Die Desktop-App installieren](/de/guide/delidev/installation).
8. **Lino:** [Ihre erste Notiz speichern](/de/guide/lino).
9. **Gateway Cloud:** [Gehostete Inferenz oder den Hybridmodus einrichten](/de/guide/gateway/cloud).

## Hilfe erhalten {#get-help}

Um ein Problem zu melden oder Hilfe anzufordern, senden Sie eine E-Mail an [support@delino.io](mailto:support@delino.io). Geben Sie folgende Informationen an:

- Das Produkt und seine Version oder den Namen der Konsole.
- Das Betriebssystem und die Prozessorarchitektur, falls Sie ein Befehlszeilentool oder einen Agenten verwenden.
- Die ausgeführten Schritte, das erwartete Ergebnis und das tatsächliche Ergebnis.
- Die vollständige Fehlermeldung.

Geben Sie keine API-Schlüssel, Token, Einladungslinks, Rechnungen oder sonstigen privaten Daten an.

Melden Sie ein Sicherheitsproblem nicht öffentlich und nicht per regulärer Support-E-Mail. [Senden Sie stattdessen einen privaten Bericht auf GitHub](https://github.com/delinoio/mono/security/advisories/new).
