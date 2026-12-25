# Konten und Abrechnung

Sie verwenden ein einziges Delino-Konto für alle gehosteten Delino-Dienste. Abrechnungskonten, Guthaben und Rechnungen verwalten Sie unter [Delino Accounts](https://accounts.delino.io).

## Abrechnungskonten

Ein Abrechnungskonto enthält vorausbezahltes Guthaben in US-Dollar. Es kann für mehrere Organisationen bezahlen, und jede Organisation hat höchstens ein Abrechnungskonto.

- **Abonnement:** Die Dienste erfordern ein aktives Abonnement für $10 pro Monat. Jede Zahlung fügt bis zu $10 Guthaben hinzu.
- **Aufladungen:** Sie können jeweils $25 bis $10,000 hinzufügen. Sie können auch die automatische Aufladung aktivieren.
- **Ablauf:** Guthaben verfällt 12 Monate nach dem Kauf. Die OwnSand-Nutzung verbraucht zuerst das Guthaben, das am frühesten verfällt.
- **Steuern:** Die Preise enthalten keine Steuern. Paddle verarbeitet die Zahlungen und berechnet die Steuern zusätzlich.

Eigentümer und Admins des Abrechnungskontos können andere Personen per E-Mail einladen.

## Abrechnung einrichten

1. Melden Sie sich bei [Delino Accounts](https://accounts.delino.io) an und wählen Sie **Abrechnungskonto erstellen**.
2. Öffnen Sie das Abrechnungskonto und starten Sie das Abonnement.
3. Öffnen Sie in der [OwnSand-Konsole](https://ownsand.delino.io) **Einstellungen** und dann **Abrechnung & Nutzung**. Verknüpfen Sie das Abrechnungskonto. Sie müssen Eigentümer der Organisation sowie Eigentümer oder Admin des Abrechnungskontos sein.

## OwnSand-Preise

| Nutzung                                                                                                          | Preis                     |
| ---------------------------------------------------------------------------------------------------------------- | ------------------------- |
| Vom Delino-Relay gesendete Daten                                                                                 | $0.09 pro GiB             |
| Speicher für exportierte Snapshots                                                                               | $0.03 pro GiB und Monat   |
| API-Aufrufe, die einen Befehl starten, eine Datei lesen oder schreiben oder eine Ressource erstellen oder ändern | $4.50 pro Million Aufrufe |
| API-Aufrufe, die Ressourcen wie Geräte und Sandboxes nur abrufen oder auflisten                                  | $0.36 pro Million Aufrufe |

OwnSand berechnet nichts für Geräte, Mitglieder oder die Laufzeit von Sandboxes. Es gibt kein kostenloses Kontingent und keine Testphase. Daten, die direkt zwischen Ihrem Computer und einem Gerät übertragen werden, nutzen das Relay nicht.

SandRun berechnet Ihnen in dieser Version nichts. Ein selbst gehostetes Delino Gateway benötigt kein Abrechnungskonto.

## Wenn das Guthaben aufgebraucht ist

Eine Organisation benötigt ein verknüpftes Abrechnungskonto, ein aktives Abonnement und ein Guthaben über $0.

1. Fehlt eine dieser Voraussetzungen, lehnt OwnSand sofort neue Sandboxes, Snapshots, Vorlagen und Geräte ab. Ihre laufenden Sandboxes laufen weiter.
2. Nach 3 Tagen pausiert OwnSand die laufenden Sandboxes. Außerdem lehnt es Befehle und Dateiübertragungen ab.
3. Wenn Guthaben und Abonnement wieder in Ordnung sind, hebt OwnSand die Einschränkungen auf. Es setzt die Sandboxes fort, die es pausiert hat.

Um den Status zu prüfen, führen Sie `ownsand billing status` aus oder öffnen Sie **Abrechnung & Nutzung** in der Konsole.
