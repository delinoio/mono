# Konten und Abrechnung

Sie verwenden ein einziges Delino-Konto für alle gehosteten Delino-Dienste. Abrechnungskonten, Guthaben und Rechnungen verwalten Sie in [Delino Accounts](https://accounts.delino.io). Derzeit ist OwnSand der einzige Dienst, für dessen Nutzung Gebühren anfallen.

## Begriffe

- Ein Delino-Konto identifiziert Sie in [Delino Console](https://console.delino.io) und [Delino Accounts](https://accounts.delino.io).
- Alle Produkte einer Organisation nutzen dieselbe Mitgliederliste. OwnSand verwaltet Geräte und Sandboxes. SandRun verwaltet Runner-Profile und Integrationen.
- Ein **Abrechnungskonto** enthält Prepaid-Guthaben und hat eigene Mitglieder. Es bezahlt für die damit verknüpften OwnSand-Organisationen. 1 USD vor Steuern entspricht 1.000 Credits.
- **Guthaben** ist Geld, das Sie im Voraus bezahlen. Die Nutzung durch die verknüpften Organisationen verringert es.

Abrechnungskonten haben eigene Mitglieder und Rollen. Laden Sie das Teammitglied zum Abrechnungskonto ein, damit es das Konto sehen kann.

Ein Abrechnungskonto kann für mehrere Organisationen bezahlen, aber jede Organisation hat höchstens ein Abrechnungskonto.

## Welche Kosten fallen an?

| Produkt                         | Gebühren von Delino                                                                                                                    |
| ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                         | Relay-Datenverkehr, Speicherung exportierter Snapshots und API-Aufrufe. Siehe [Preise und Nutzung](/de/guide/accounts-billing/prices). |
| SandRun                         | In dieser Version keine. OwnSand berechnet für die Sandboxes und API-Aufrufe von SandRun die üblichen Preise.                          |
| Delino Gateway, selbst gehostet | Keine. Ein Abrechnungskonto ist nicht erforderlich.                                                                                    |

Für das Abrechnungskonto ist ein Abonnement für 10 US-Dollar pro Monat erforderlich. Mit jeder Zahlung erhalten Sie bis zu 10.000 Credits, sodass Sie den Abonnementpreis für die Nutzung ausgeben können. Es gibt weder einen kostenlosen Tarif noch einen Testzeitraum.

Die Preise verstehen sich zuzüglich Steuern. Polar ist der rechtliche Verkäufer (Merchant of Record): Polar wickelt die Zahlungen ab, schlägt die Steuern auf und stellt die Rechnungen aus.

## Abrechnung einrichten {#set-up-billing}

Sie benötigen ein Delino-Konto. Um eine Organisation zu verknüpfen, müssen Sie Inhaber der OwnSand-Organisation und Inhaber oder Administrator des Abrechnungskontos sein.

1. Melden Sie sich bei [Delino Accounts](https://accounts.delino.io) an und öffnen Sie **Abrechnung**.
2. Wählen Sie **Abrechnungskonto erstellen**, geben Sie einen Namen ein und wählen Sie **Erstellen**. Die Seite des neuen Abrechnungskontos öffnet sich, und Sie sind der Inhaber.
3. Wählen Sie unter **Übersicht** die Option **Abonnement abschließen**. Schließen Sie die Zahlung im Checkout von Polar ab.
4. Warten Sie, bis das Abonnement den Status **Aktiv** anzeigt. Die Seite wird aktualisiert, sobald Polar die Zahlung bestätigt. Der Betrag erscheint unter **Guthaben**, manchmal erst kurz nach der Statusänderung.
5. Öffnen Sie in der [OwnSand-Konsole](https://console.delino.io/products/ownsand) die Organisation, dann **Einstellungen** und anschließend **Abrechnung & Nutzung**. Produktlinks öffnen Ihre persönliche Organisation. Wählen Sie für die Teamarbeit zuerst die Teamorganisation in Delino Console und öffnen Sie dort das Produkt.
6. Wählen Sie **Abrechnungskonto verknüpfen**, wählen Sie das Abrechnungskonto aus und klicken Sie auf **Verknüpfen**.

Unter **Abrechnung & Nutzung** werden jetzt der Status **Aktiv**, der Name des Abrechnungskontos und der Kontostand angezeigt. In Delino Accounts erscheint die Organisation unter **Organisationen**.

Wenn bei der Organisation die Meldung **Diese Organisation ist gesperrt** angezeigt wird, hat das Abrechnungskonto kein aktives Abonnement oder kein Guthaben. Siehe [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment).

## Verknüpfung ändern oder entfernen

Eine bereits verknüpfte Organisation kann nicht mit einem anderen Abrechnungskonto verknüpft werden. So wechseln Sie das Abrechnungskonto:

1. Öffnen Sie in der OwnSand-Konsole **Einstellungen** und anschließend **Abrechnung & Nutzung**.
2. Wählen Sie **Verknüpfung mit Abrechnungskonto aufheben** und bestätigen Sie den Vorgang. OwnSand sperrt die Organisation sofort.
3. Wählen Sie **Abrechnungskonto verknüpfen** und wählen Sie das neue Abrechnungskonto aus. Wenn es über ein aktives Abonnement und Guthaben verfügt, hebt OwnSand die Sperre auf.

Die Nutzung vor dem Wechsel bleibt beim bisherigen Abrechnungskonto.

Auch wenn die Inhaberschaft der Organisation übertragen wird, wird die Verknüpfung aufgehoben. Der neue Inhaber muss ein eigenes Abrechnungskonto oder ein Abrechnungskonto verknüpfen, bei dem er Administrator ist.

## Seiten in diesem Abschnitt

| Aufgabe                                                                                      | Seite                                                                           |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- |
| Anmelden, Sprache ändern                                                                     | [Delino-Konto](/de/guide/accounts-billing/account)                              |
| Personen einladen, Rollen ändern, ein Abrechnungskonto übertragen oder löschen               | [Mitglieder und Rollen](/de/guide/accounts-billing/members)                     |
| Abonnement starten oder kündigen, Guthaben aufladen, eine Rechnung öffnen                    | [Abonnement und Guthaben](/de/guide/accounts-billing/credit)                    |
| Kosten schätzen, monatliche Nutzung einsehen                                                 | [Preise und Nutzung](/de/guide/accounts-billing/prices)                         |
| Erfahren, was ohne Guthaben nicht mehr funktioniert und wie Sie die Nutzung wieder aufnehmen | [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment)    |
| Ursache einer Fehlermeldung ermitteln                                                        | [Fehlerbehebung bei der Abrechnung](/de/guide/accounts-billing/troubleshooting) |
