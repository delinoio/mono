# SandCrew

SandCrew führt Claude Code oder OpenAI Codex in einer Sandbox auf einem Gerät Ihrer Organisation aus. Sie können in einem Browser oder in [DeliDev](/de/guide/delidev) Nachrichten senden, Dateiänderungen überprüfen und dem Agenten antworten. Sie müssen den Browser nicht geöffnet lassen.

## Eine Sitzung ausprobieren

1. Öffnen Sie [SandCrew](https://console.delino.io/products/sandcrew) für persönliche Aufgaben. Wenn Sie im Team arbeiten, wählen Sie zuerst die Organisation in der [Delino Console](https://console.delino.io) aus. Wenn dies die erste Sitzung ist, [bereiten Sie einen Runner und die Zugangsdaten für den Anbieter vor](/de/guide/sandcrew/setup).
2. Wählen Sie **Neue Sitzung**, wählen Sie den Agenten aus und überprüfen Sie das Runner-Profil. Geben Sie der Sitzung eine für das Team sichtbare Bezeichnung. Wählen Sie ein Modell oder einen Modus aus, sofern der Agent eine Auswahl anbietet.
3. Lassen Sie **Sitzungs-Secrets** leer. Probieren Sie als erste Nachricht Folgendes aus: „Erstelle eine Datei namens greeting.txt mit dem Inhalt Hello und zeige mir dann die Änderung.“ Starten Sie die Sitzung.
4. Warten Sie, bis der Runner gestartet ist. Überprüfen Sie die Werkzeugaufrufe und die Dateiänderung im Chat. Bitten Sie um eine Überarbeitung oder wählen Sie **Stoppen**, um die laufende Bearbeitung zu unterbrechen.

**In neuen Sitzungen werden Werkzeuganfragen automatisch genehmigt.** Verwenden Sie einen Arbeitsbereich, den Sie anschließend verwerfen können. Darin ausgeführter Code kann die Zugangsdaten für den Anbieter und alle ausgewählten Secrets lesen. Lesen Sie den Abschnitt [Zugangsdaten und Secrets](/de/guide/sandcrew/secrets), bevor Sie einem Agenten Zugriff auf einen anderen Dienst gewähren.

Der Arbeitsbereich ist anfangs leer. SandCrew checkt für Sie weder ein Repository aus noch erstellt es einen Pull Request. Teilen Sie dem Agenten mit, was er auschecken und wo er die Arbeit außerhalb der Sandbox speichern soll, bevor Sie die Sitzung beenden.

- [Sitzungen verwalten](/de/guide/sandcrew/sessions), um Berechtigungen zu ändern, die Arbeit fortzusetzen oder ein Gesprächsprotokoll wiederzuverwenden.
- [Probleme mit einer Sitzung beheben](/de/guide/sandcrew/troubleshooting), wenn sich die Sitzung nicht starten oder fortsetzen lässt.
- [SandFlow verwenden](/de/guide/sandflow), um die Arbeit von Agenten mit Befehlen und Entscheidungen zu kombinieren.
