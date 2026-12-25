# Konten und Abrechnung

Sie verwenden ein einziges Delino-Konto für alle gehosteten Delino-Dienste. Abrechnungskonten, Guthaben und Rechnungen verwalten Sie in [Delino Accounts](https://accounts.delino.io). Derzeit ist OwnSand der einzige Dienst, für dessen Nutzung Gebühren anfallen.

## Begriffe

- Ein **Delino-Konto** identifiziert eine Person. Damit melden Sie sich bei Delino Accounts, der OwnSand-Konsole und der SandRun-Konsole an.
- Eine **Organisation** gehört zu einem Dienst. Eine OwnSand-Organisation umfasst Geräte und Sandboxes. Eine SandRun-Organisation umfasst Runner-Profile und Integrationen.
- Ein **Abrechnungskonto** enthält im Voraus bezahltes Guthaben in US-Dollar und hat eigene Mitglieder. Es deckt die Kosten der damit verknüpften OwnSand-Organisationen.
- **Guthaben** ist Geld, das Sie vor der Nutzung eingezahlt haben. Die Nutzung durch die verknüpften Organisationen verringert das Guthaben.

Für diese drei Konten- und Organisationstypen gelten jeweils eigene Mitgliedschaften und Rollen. Ein Mitglied einer OwnSand-Organisation kann deren Abrechnungskonto nur sehen, wenn Sie die Person auch zum Abrechnungskonto einladen.

Ein Abrechnungskonto kann die Kosten mehrerer Organisationen decken. Jede Organisation hat höchstens ein Abrechnungskonto.

## Welche Kosten fallen an?

| Produkt                         | Gebühren von Delino                                                                                                                    |
| ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                         | Relay-Datenverkehr, Speicherung exportierter Snapshots und API-Aufrufe. Siehe [Preise und Nutzung](/de/guide/accounts-billing/prices). |
| SandRun                         | In dieser Version keine. OwnSand berechnet für die Sandboxes und API-Aufrufe von SandRun die üblichen Preise.                          |
| Delino Gateway, selbst gehostet | Keine. Ein Abrechnungskonto ist nicht erforderlich.                                                                                    |

Für das Abrechnungskonto ist ein Abonnement für 10 US-Dollar pro Monat erforderlich. Mit jeder Zahlung erhalten Sie bis zu 10 US-Dollar Guthaben, sodass Sie den Abonnementpreis für die Nutzung ausgeben können. Es gibt weder einen kostenlosen Tarif noch einen Testzeitraum.

Die Preise verstehen sich zuzüglich Steuern. Paddle ist der rechtliche Verkäufer (Merchant of Record): Paddle wickelt die Zahlungen ab, schlägt die Steuern auf und stellt die Rechnungen aus.

## Abrechnung einrichten {#set-up-billing}

Sie benötigen ein Delino-Konto. Um eine Organisation zu verknüpfen, müssen Sie Inhaber der OwnSand-Organisation und Inhaber oder Administrator des Abrechnungskontos sein.

1. Melden Sie sich bei [Delino Accounts](https://accounts.delino.io) an und öffnen Sie **Abrechnung**.
2. Wählen Sie **Abrechnungskonto erstellen**, geben Sie einen Namen ein und wählen Sie **Erstellen**. Die Seite des neuen Abrechnungskontos öffnet sich. Sie sind der Inhaber.
3. Wählen Sie unter **Übersicht** die Option **Abonnement starten**. Schließen Sie die Zahlung im Checkout von Paddle ab.
4. Warten Sie, bis das Abonnement den Status **Aktiv** anzeigt. Die Seite wird aktualisiert, sobald Paddle die Zahlung bestätigt. Das Guthaben erscheint unter **Kontostand**, manchmal erst kurz nach der Statusänderung.
5. Öffnen Sie in der [OwnSand-Konsole](https://ownsand.delino.io) die Organisation, dann **Einstellungen** und anschließend **Abrechnung und Nutzung**.
6. Wählen Sie **Abrechnungskonto verknüpfen**, wählen Sie das Abrechnungskonto aus und klicken Sie auf **Verknüpfen**.

Unter **Abrechnung und Nutzung** werden jetzt der Status **Aktiv**, der Name des Abrechnungskontos und der Kontostand angezeigt. In Delino Accounts erscheint die Organisation unter **Organisationen**.

Wenn bei der Organisation die Meldung **Diese Organisation ist gesperrt** angezeigt wird, hat das Abrechnungskonto kein aktives Abonnement oder kein Guthaben. Siehe [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment).

## Verknüpfung ändern oder entfernen

Eine bereits verknüpfte Organisation kann nicht mit einem anderen Abrechnungskonto verknüpft werden. So wechseln Sie das Abrechnungskonto:

1. Öffnen Sie in der OwnSand-Konsole **Einstellungen** und anschließend **Abrechnung und Nutzung**.
2. Wählen Sie **Verknüpfung mit dem Abrechnungskonto aufheben** und bestätigen Sie den Vorgang. OwnSand sperrt die Organisation sofort.
3. Wählen Sie **Abrechnungskonto verknüpfen** und wählen Sie das neue Abrechnungskonto aus. Wenn es über ein aktives Abonnement und Guthaben verfügt, hebt OwnSand die Sperre auf.

Die Nutzung vor dem Wechsel wird weiterhin dem bisherigen Abrechnungskonto zugerechnet.

Auch bei einer Übertragung der Inhaberschaft der Organisation wird die Verknüpfung aufgehoben. Der neue Inhaber muss ein eigenes Abrechnungskonto oder ein Abrechnungskonto verknüpfen, bei dem er Administrator ist.

## Seiten in diesem Abschnitt

| Aufgabe                                                                                      | Seite                                                                           |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- |
| Anmelden, Sprache ändern                                                                     | [Delino-Konto](/de/guide/accounts-billing/account)                              |
| Personen einladen, Rollen ändern, ein Abrechnungskonto übertragen oder löschen               | [Mitglieder und Rollen](/de/guide/accounts-billing/members)                     |
| Abonnement starten oder kündigen, Guthaben aufladen, eine Rechnung öffnen                    | [Abonnement und Guthaben](/de/guide/accounts-billing/credit)                    |
| Kosten schätzen, monatliche Nutzung einsehen                                                 | [Preise und Nutzung](/de/guide/accounts-billing/prices)                         |
| Erfahren, was ohne Guthaben nicht mehr funktioniert und wie Sie die Nutzung wieder aufnehmen | [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment)    |
| Ursache einer Fehlermeldung ermitteln                                                        | [Fehlerbehebung bei der Abrechnung](/de/guide/accounts-billing/troubleshooting) |
