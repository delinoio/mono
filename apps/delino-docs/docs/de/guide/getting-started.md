# Erste Schritte

Wählen Sie das passende Produkt für Ihre Aufgabe aus, bereiten Sie Ihr Konto und Ihre Hardware vor und fahren Sie dann mit der Anleitung zu diesem Produkt fort.

## Produkt auswählen

| Aufgabe                                                   | Produkt                                                                |
| --------------------------------------------------------- | ---------------------------------------------------------------------- |
| Modellanfragen über einen einzigen Endpunkt senden        | [Delino Gateway](/de/guide/gateway)                                    |
| Isolierte Sandboxes auf Ihren Geräten erstellen           | [OwnSand](/de/guide/ownsand)                                           |
| CI-Jobs oder Entwicklungssitzungen auf Geräten ausführen  | Zuerst [OwnSand](/de/guide/ownsand), dann [SandRun](/de/guide/sandrun) |
| Einen Coding-Agenten in eine Desktopanwendung integrieren | [BYOA](/de/guide/byoa)                                                 |

## Voraussetzungen prüfen

| Produkt        | Delino-Konto | Abrechnungskonto | Weitere Voraussetzungen                                                                                                           |
| -------------- | ------------ | ---------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | Nein         | Nein             | Ein Linux-Host und eine PostgreSQL-Datenbank                                                                                      |
| OwnSand        | Ja           | Ja               | Ein Linux-, macOS- oder Windows-Computer mit Unterstützung für Hardwarevirtualisierung                                            |
| SandRun        | Ja           | Über OwnSand     | Eine OwnSand-Organisation mit mindestens einem Gerät. Für GitHub-Actions-Jobs ist außerdem eine GitHub-Organisation erforderlich. |
| BYOA           | Nein         | Nein             | Ein installierter Coding-Agent. Um eine Anwendung zu entwickeln, außerdem Rust, Node.js und Tauri 3                               |

Für ein Abrechnungskonto ist ein Abonnement für 10 USD pro Monat erforderlich. Mehr zum Abrechnungskonto erfahren Sie unter [Konten und Abrechnung](/de/guide/accounts-billing), die Preise finden Sie unter [Preise und Nutzung](/de/guide/accounts-billing/prices).

Wenn Sie Delino Gateway oder BYOA ausgewählt haben, fahren Sie jetzt mit der [Anleitung für Delino Gateway](/de/guide/gateway) oder der [Anleitung für BYOA](/de/guide/byoa) fort. Die folgenden Abschnitte gelten für OwnSand und SandRun.

## Anmelden {#sign-in}

Melden Sie sich bei [Delino Console](https://console.delino.io) an. Ihre persönliche Organisation wird automatisch erstellt.

Nach der Anmeldung zeigt die Konsole Ihre Organisationen an. Informationen zu den Anmeldemethoden finden Sie unter [Delino-Konto](/de/guide/accounts-billing/account).

## Organisation erstellen oder einer Organisation beitreten {#organization}

Alle Produkte einer Organisation nutzen dieselbe Mitgliederliste. OwnSand verwaltet Geräte und Sandboxes. SandRun verwaltet Runner-Profile und Integrationen. Produktlinks öffnen Ihre persönliche Organisation. Wählen Sie für die Teamarbeit zuerst die Teamorganisation in Delino Console und öffnen Sie dort das Produkt.

- Wählen Sie für ein Team **Organisation erstellen** und geben Sie einen Namen und eine URL ein. Sie werden Inhaber.
- Unter **Einstellungen** → **Mitglieder** gibt der Inhaber oder ein Administrator des Teams die E-Mail-Adresse des Mitglieds ein und teilt den Einladungslink. Der Empfänger muss sich mit dieser bestätigten primären E-Mail-Adresse anmelden und die Einladung innerhalb von 7 Tagen annehmen.
- Der Inhaber hat Administratorzugriff auf alle Produkte. Unter **Einstellungen** → **Berechtigungen** gewährt er allen anderen Mitgliedern, auch Administratoren der Organisation, Zugriff auf jedes einzelne Produkt.

Eine OwnSand-Organisation benötigt von Anfang an ein Abrechnungskonto. Ohne Abrechnungskonto lässt OwnSand keine neuen Geräte, Sandboxes oder Snapshots zu. So bereiten Sie es vor:

1. Erstellen Sie in [Delino Accounts](https://accounts.delino.io) ein Abrechnungskonto und schließen Sie das Abonnement ab.
2. Öffnen Sie in der OwnSand-Konsole **Einstellungen**, dann **Abrechnung & Nutzung** und wählen Sie **Abrechnungskonto verknüpfen**.

Die vollständige Anleitung finden Sie unter [Konten und Abrechnung](/de/guide/accounts-billing#set-up-billing).

## Befehlszeilentools installieren

Die meisten Aufgaben können Sie in Delino Console erledigen. Laden Sie bei Bedarf diese Tools herunter.

- **OwnSand-Geräteagent:** Auf jedem Computer, auf dem Sandboxes ausgeführt werden.
- **Delino CLI:** Für Skripte, Dateiübertragungen, Entwicklungssitzungen und den SandRun-MCP-Server.
- **Delino Gateway:** Auf dem Server, auf dem das Gateway ausgeführt wird.

Unter [Downloads](/de/guide/getting-started/downloads) finden Sie die Dateien und erfahren, wie Sie sie überprüfen, installieren, aktualisieren und entfernen.

## Mit einem Produkt fortfahren

1. **OwnSand:** [Ein Gerät hinzufügen und eine Sandbox erstellen](/de/guide/ownsand).
2. **SandRun:** [Runner-Profil erstellen](/de/guide/sandrun).
3. **Delino Gateway:** [Das Gateway starten und eine Testanfrage senden](/de/guide/gateway).
4. **BYOA:** [Eine kleine Anwendung erstellen, die einen Agenten ausführt](/de/guide/byoa/quickstart).

## Hilfe erhalten {#get-help}

Um ein Problem zu melden, [erstellen Sie ein GitHub-Issue](https://github.com/delinoio/mono/issues/new). GitHub-Issues sind öffentlich. Geben Sie folgende Informationen an:

- Das Produkt und seine Version oder den Namen der Konsole.
- Das Betriebssystem und die Prozessorarchitektur, wenn Sie ein Befehlszeilentool oder einen Agenten verwenden.
- Die ausgeführten Schritte, das erwartete Ergebnis und das tatsächliche Ergebnis.
- Die vollständige Fehlermeldung.

Geben Sie keine API-Schlüssel, Tokens, Einladungslinks, Rechnungen oder sonstigen vertraulichen Daten an.

Erstellen Sie bei einem Sicherheitsproblem kein öffentliches Issue. [Senden Sie stattdessen einen privaten Bericht auf GitHub](https://github.com/delinoio/mono/security/advisories/new).
