# Sitzungen verwalten

Öffnen Sie **Sitzungen** → **Meine Sitzungen** und wählen Sie eine Bezeichnung aus. Unter **Alle Sitzungen** sehen Sie auch die Bezeichnungen, Inhaber, Anbieter, Status und Zeitangaben der Sitzungen anderer Mitglieder. Nur Sie können Ihr Transkript lesen und Ihre Sitzung steuern, auch wenn ein anderes Mitglied Administrator ist.

## Einen Durchgang überwachen

Ändern Sie in den Chatoptionen unter **Berechtigungen** die Einstellung von **Automatisch genehmigen** zu **Vor der Tool-Ausführung nachfragen**, um nachfolgende Anfragen zu prüfen. Prüfen Sie die vorgeschlagene Aktion und wählen Sie eine der vom Agenten angebotenen Antworten aus. Im Transkript werden auch automatische Genehmigungen erfasst. Eine Rückfrage ist keine Sicherheitsbarriere: Die Sandbox beschränkt, worauf der Code zugreifen kann.

Verwenden Sie die Steuerelemente des Agenten für Modell und Modus, sofern verfügbar. Für eine schreibgeschützte Sitzung gilt eine feste Richtlinie. Berechtigungen und Modus lassen sich nicht auswählen. **Stoppen** unterbricht den Durchgang, nicht die Sitzung. Bereits vorgenommene Änderungen werden dadurch nicht rückgängig gemacht.

Um Browserbenachrichtigungen zu erhalten, aktivieren Sie diese unter **Einstellungen** und erteilen Sie dem Browser die entsprechende Berechtigung. Diese Einstellung gilt in diesem Browser für Ihr Konto organisationsübergreifend. Wiederholen Sie den Vorgang in jedem Browser, den Sie verwenden.

## Eine pausierte Sitzung fortsetzen

Nach Ablauf der [Wartezeit bis zur Pause](/de/guide/sandcrew/setup) wird eine Sitzung pausiert, die auf Ihre nächste Nachricht oder Ihre Entscheidung über eine Berechtigungsanfrage wartet. Sie belegt weiterhin Speicherplatz auf der Festplatte. Ein Gerät, das den Arbeitsspeicherzustand auf der Festplatte speichert, gibt CPU- und Arbeitsspeicherkapazität frei. Auf anderen Geräten verbleibt die pausierte Maschine im Arbeitsspeicher.

Senden Sie eine Nachricht oder beantworten Sie die ausstehende Anfrage. Wird die Sitzung gerade noch pausiert, speichert SandCrew Ihre Eingabe und fordert die Fortsetzung nach Abschluss des Pausenvorgangs an. **Fortsetzung in der Warteschlange** bedeutet, dass auf dem ursprünglichen Gerät freie Kapazität verfügbar sein muss. Sie müssen die Nachricht nicht erneut senden.

## Arbeit sichern oder neu beginnen

Für Sitzungen gibt es keine feste Höchstdauer, aber pausierte Sitzungen können ablaufen. Speichern Sie Ihre Dateien vor dem Löschzeitpunkt außerhalb der Sandbox. Nach Ablauf der Aufbewahrungsfrist entfernt SandCrew die Sandbox und beendet die Sitzung.

Das Transkript einer beendeten Sitzung bleibt erhalten. Wählen Sie **Neue Sitzung aus dem Chatverlauf starten** und beschreiben Sie, was als Nächstes zu tun ist. Der neue Arbeitsbereich enthält die Datei `.sandcrew/previous-session.md` mit Nachrichten, Plänen, Tool-Titeln, Änderungen und Berechtigungsprotokollen, nicht jedoch die ursprünglichen Dateien oder die Rohausgaben der Tools. Checken Sie Ihre gesicherte Arbeit erneut aus.

**Sitzung löschen** entfernt die Sitzung und ihr Transkript dauerhaft. Verwenden Sie diese Funktion nicht, um Ihre Arbeit zu unterbrechen.
