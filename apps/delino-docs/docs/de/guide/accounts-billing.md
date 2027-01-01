# Konten und Abrechnung

Sie verwenden ein einziges Delino-Konto für alle gehosteten Delino-Dienste und verwalten Abrechnungskonten, Guthaben und Rechnungen in [Delino Accounts](https://accounts.delino.io).

## Grundbegriffe

- Ein einziges Delino-Konto identifiziert Sie in [Delino Console](https://console.delino.io) und [Delino Accounts](https://accounts.delino.io).
- Eine Organisation hat eine gemeinsame Mitgliederliste für alle Produkte. OwnSand verwaltet Geräte und Sandboxen. SandRun verwaltet Runner-Profile und Integrationen.
- Ein **Abrechnungskonto** enthält im Voraus bezahlte Credits (1 USD entspricht 1.000 Credits) und hat eigene Mitglieder. Es übernimmt die Kosten für die Organisationen, die Sie damit verknüpfen.
- **Guthaben** ist Geld, das Sie im Voraus bezahlen. Die Nutzung durch die verknüpften Organisationen verringert das Guthaben.

Ein Abrechnungskonto hat eigene Mitglieder und Rollen, die von denen der Organisationen unabhängig sind. Ein Teammitglied kann das Abrechnungskonto erst sehen, nachdem Sie es dazu eingeladen haben.

Ein Abrechnungskonto kann die Kosten für mehrere Organisationen übernehmen. Jede Organisation verknüpft OwnSand, SandRun, SandFlow und Gateway Cloud mit einem Konto.

## Wofür Kosten anfallen

| Produkt                         | Gebühren von Delino                                                                                                                                                                                              |
| ------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                         | Relay-Datenverkehr, Speicherung exportierter Snapshots und API-Aufrufe. Siehe [Preise und Nutzung](/de/guide/accounts-billing/prices).                                                                           |
| SandRun                         | 5 Credits pro CI-Job, der auf einem SandRun-Runner startet. OwnSand wird separat abgerechnet.                                                                                                                    |
| SandCrew und SandFlow           | 1 Credit pro erfolgreichem SandFlow-Schritt für Befehl, Agent, Folgenachricht, Sandbox-Bereitstellung, Sandbox-Ausführung oder Snapshot. Zusätzlich können Gebühren für OwnSand und den Modellanbieter anfallen. |
| Gateway Cloud                   | 0,1 Credits pro erfolgreicher [Modellanfrage](/de/guide/gateway/cloud). Sie bezahlen die Anbieter direkt.                                                                                                        |
| SandFlow-Ausführungsverlauf     | 30 Credits pro GiB und Monat für erfolgreiche und abgebrochene Ausführungen, die in R2 archiviert sind.                                                                                                          |
| Delino Gateway, selbst gehostet | Keine. Ein Abrechnungskonto ist nicht erforderlich.                                                                                                                                                              |

[DeliDev](/de/guide/delidev) nutzt die Dienste der ausgewählten Organisation. Auch die [Einrichtung eines Computers für Lino](/de/guide/lino/computer) nutzt OwnSand. Prüfen Sie vor Arbeitsbeginn, welche Organisation ausgewählt ist. Sie benötigen nicht für jede App ein eigenes Abrechnungskonto.

Für ein Abrechnungskonto ist ein Abonnement erforderlich, das 10 USD pro Monat kostet. Mit jeder Zahlung erhalten Sie bis zu 10.000 Credits, sodass Sie den Abonnementpreis für die Nutzung der Dienste einsetzen können. Es gibt weder einen kostenlosen Tarif noch einen Testzeitraum.

Die Preise verstehen sich zuzüglich Steuern. Paddle ist der eingetragene Verkäufer (Merchant of Record). Paddle wickelt Zahlungen ab, schlägt Steuern auf und stellt Rechnungen aus.

## Abrechnung einrichten {#set-up-billing}

Sie benötigen ein Delino-Konto. Um eine Organisation zu verknüpfen, müssen Sie Inhaber der Organisation sowie Inhaber oder Administrator des Abrechnungskontos sein.

1. Melden Sie sich bei [Delino Accounts](https://accounts.delino.io) an und öffnen Sie **Abrechnung**.
2. Wählen Sie **Abrechnungskonto erstellen**, geben Sie einen Namen ein und wählen Sie **Erstellen**. Die Seite des neuen Abrechnungskontos öffnet sich. Sie sind der Inhaber des Kontos.
3. Wählen Sie unter **Übersicht** die Option **Abonnement abschließen**. Schließen Sie die Zahlung auf der Zahlungsseite von Paddle ab.
4. Warten Sie, bis das Abonnement den Status **Aktiv** hat. Die Seite wird aktualisiert, sobald Paddle die Zahlung bestätigt. Das Guthaben erscheint unter **Kontostand**, manchmal erst kurz nach der Statusänderung.
5. Öffnen Sie für OwnSand, SandRun, SandFlow und Gateway Cloud im Abrechnungskonto den Bereich **Organisationen**. Geben Sie den Slug der Organisation ein und wählen Sie **Dienste verknüpfen**. Dadurch werden alle vier Dienste zusammen verknüpft. Für neue kostenpflichtige Vorgänge sind ein aktives Abonnement und Guthaben erforderlich.

Falls nur einige Dienste verknüpft sind, wiederholen Sie Schritt 5 für die übrigen Dienste. Zahlt ein anderes Konto für einen Dienst, bitten Sie dessen Inhaber oder einen Administrator, die Verknüpfung zuerst aufzuheben.

Öffnen Sie in der [OwnSand-Konsole](https://console.delino.io/products/ownsand) die Organisation, dann **Einstellungen** und anschließend **Abrechnung & Nutzung**. Produktlinks öffnen Ihre persönliche Organisation. Um mit einem Team zu arbeiten, wählen Sie zuerst dessen Organisation in Delino Console aus und öffnen Sie das Produkt dann dort.

Unter **Abrechnung & Nutzung** sehen Sie jetzt den Status **Aktiv**, den Namen des Abrechnungskontos und den Kontostand. In Delino Accounts erscheint die Organisation unter **Organisationen**.

Wenn für die Organisation die Meldung **Diese Organisation ist gesperrt** angezeigt wird, hat das Abrechnungskonto kein aktives Abonnement oder kein Guthaben. Siehe [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment).

## Verknüpfung ändern oder entfernen {#change-link}

Öffnen Sie für OwnSand, SandRun, SandFlow und Gateway Cloud den Bereich **Organisationen** in Delino Accounts. Geben Sie den Slug der Organisation ein und wählen Sie **Verknüpfung der Dienste aufheben**, bevor Sie ein Team übertragen oder löschen. Um das zahlende Abrechnungskonto zu wechseln, verknüpfen Sie die Dienste vom neuen Abrechnungskonto aus.

Der Inhaber oder ein Administrator des Abrechnungskontos kann die Verknüpfung der Organisation aufheben. Dies entfernt alle ihre Verknüpfungen mit diesem Konto.

OwnSand sperrt die Organisation sofort. Wird die Verknüpfung mit einem Abrechnungskonto weniger als 30 Tage nach der letzten Aufhebung erneut aufgehoben, wird die Organisation sofort ausgesetzt. Andernfalls hat eine Organisation mit aktiver Abrechnung 72 Stunden Zeit, bevor sie ausgesetzt wird.

Die Nutzung vor dem Wechsel wird weiterhin über das bisherige Abrechnungskonto abgerechnet.

Der neue Inhaber muss ein eigenes Abrechnungskonto oder ein Abrechnungskonto verknüpfen, bei dem er Administrator ist.

## Seiten in diesem Abschnitt

| Aufgabe                                                                                      | Seite                                                                           |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- |
| Anmelden, Sprache ändern                                                                     | [Delino-Konto](/de/guide/accounts-billing/account)                              |
| Personen einladen, Rollen ändern, Abrechnungskonto übertragen oder löschen                   | [Mitglieder und Rollen](/de/guide/accounts-billing/members)                     |
| Abonnement starten oder kündigen, Guthaben aufladen, Rechnung öffnen                         | [Abonnement und Guthaben](/de/guide/accounts-billing/credit)                    |
| Kosten schätzen, monatliche Nutzung einsehen                                                 | [Preise und Nutzung](/de/guide/accounts-billing/prices)                         |
| Erfahren, was ohne Guthaben nicht mehr funktioniert und wie Sie die Nutzung wieder aufnehmen | [Wenn das Guthaben aufgebraucht ist](/de/guide/accounts-billing/non-payment)    |
| Ursache einer Fehlermeldung finden                                                           | [Fehlerbehebung bei der Abrechnung](/de/guide/accounts-billing/troubleshooting) |
