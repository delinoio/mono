# SandFlow

SandFlow führt eine Abfolge von Befehlen, Gesprächen mit Agenten und Entscheidungen aus. Verwenden Sie ein Ziel, wenn ein Agent den nächsten Schritt auswählen soll. Verwenden Sie TypeScript, wenn Sie eine bestimmte Reihenfolge oder eine nachvollziehbare Entscheidungsregel benötigen.

## Ersten Workflow ausführen

1. Öffnen Sie [SandFlow](https://console.delino.io/products/sandflow) für persönliche Aufgaben oder wählen Sie das Team in der [Delino Console](https://console.delino.io) aus. Bitten Sie den Inhaber um Zugriff auf das Produkt. SandFlow startet Ausführungen nur, wenn die Organisation mit einem Abrechnungskonto verknüpft ist, das ein aktives Abonnement und Guthaben hat. [Richten Sie deshalb zuerst die Abrechnung ein](/de/guide/accounts-billing#set-up-billing). Jeder erfolgreiche Schritt für Befehl, Agent, Folgeschritt, Sandbox-Bereitstellung, Sandbox-Ausführung oder Snapshot kostet 1 Credit, und die Speicherung archivierter Ausführungen kostet 30 Credits pro GiB und 730 Stunden. Verwenden Sie ein [Profil für Linux-Entwicklungssitzungen](/de/guide/sandrun/profiles) mit verfügbarer Kapazität in OwnSand. Für die Arbeit mit Agenten [geben Sie das Profil frei und verbinden Sie einen Anbieter](/de/guide/sandcrew/setup).
2. Wählen Sie **Neu**. Geben Sie dem Workflow einen Namen, wählen Sie den Zielmodus und dann das Profil und den Agenten aus. Geben Sie als Ziel „Nenne das Betriebssystem des Runners“ und als Einschränkung „Verwende ausschließlich uname -s“ ein.
3. Lassen Sie die unbeaufsichtigte Delegierung deaktiviert und beide Auslöser leer. Wählen Sie **Speichern**. Geben Sie `{}` als JSON-Eingabe ein und wählen Sie **Ausführung starten**.
4. Öffnen Sie die Ausführung, prüfen Sie die vorgeschlagenen Aktionen und genehmigen Sie nur den erwarteten Befehl. Prüfen Sie die Ausgabe in der Zeitleiste. Wenn Sie einen Vorschlag ablehnen, wird die zugehörige Gruppe von Aktionen übersprungen und die Entscheidung an den Manager zurückgemeldet.

In der ausgewählten Organisation haben nur Sie Zugriff auf den Workflow, das Gedächtnis und den Verlauf. Auch Produktadministratoren haben keinen Zugriff darauf. Für die Ausführung werden Ihre Berechtigungen und die Geräte der Organisation verwendet. Das Schließen des Tabs beendet die Ausführung nicht.

- [Schreiben Sie einen TypeScript-Workflow](/de/guide/sandflow/typescript) mit expliziten Entscheidungen und parallelen Schritten.
- [Konfigurieren Sie Auslöser und Gedächtnis](/de/guide/sandflow/triggers) für wiederkehrende Aufgaben.
- [Prüfen Sie Ausführungen und stellen Sie sie wieder her](/de/guide/sandflow/runs), ohne eine bereits abgeschlossene Aktion zu wiederholen.
