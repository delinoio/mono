# Ausführungen überprüfen und wiederherstellen

Öffnen Sie **Ausführungen**, wählen Sie die Ausführung aus und klappen Sie unter **Zeitachse** den betroffenen Schritt auf. Vergleichen Sie Versuche, Zeiten, Geräte, Fehler und Ergebnisse. Überprüfen Sie zugehörige parallele Schritte und Teilschritte. Mit **Unterhaltung öffnen** öffnen Sie die SandCrew-Sitzung in der Organisation, die für diesen Versuch verwendet wurde.

## Warten auf Eingaben oder freie Kapazitäten

Prüfen Sie bei einem Timer oder einer ausstehenden Abfrage, wann die Ausführung das nächste Mal fortgesetzt werden soll. Wenn sich Aufgaben in der Warteschlange befinden, prüfen Sie die [Runner-Kapazität](/de/guide/sandrun/queue). Wenn eine Genehmigung erforderlich ist, prüfen Sie die Anfrage und genehmigen Sie sie oder lehnen Sie sie ab. Wenn ein Ereignis erwartet wird, wählen Sie genau den Schritt aus, der darauf wartet, und verwenden Sie **Ereignis senden** mit gültigem JSON. Eine Ausführung im Endzustand kann keine weiteren Eingaben annehmen.

## Ein Schritt wurde angehalten

1. Prüfen Sie den Fehler und die gegebenenfalls erfasste Ausgabe. Ein Exit-Code ungleich null, eine Zeitüberschreitung, eine fehlende Ausgabe oder eine Ausgabe von mehr als 512 KiB können dazu führen, dass ein Befehl fehlschlägt. Auch für die Ausgabe eines Agenten gilt eine Obergrenze von 512 KiB. Wenn das Skript nicht gestartet werden kann, überprüfen Sie SJE auf dem Linux-Image.
2. Prüfen Sie, ob eine externe Aktion bereits ausgeführt wurde. Wenn Sie die Aktion gefahrlos wiederholen können, wählen Sie beim angehaltenen Schritt **Erneut versuchen**. Erfolgreiche parallele Schritte werden nicht wiederholt.
3. Wenn die Aktion erfolgreich war, wählen Sie stattdessen **Ergebnis eingeben**. Geben Sie das überprüfte Ergebnis als JSON mit einer Größe von bis zu 64 KiB ein. Ein erfolgreicher Befehl kann beispielsweise `{"exitCode":0,"stdout":"Linux","stderr":""}` zurückgeben. Bei einem Agenten darf `text` nicht leer sein und `sessionId` muss leer sein. Der Fehler bleibt im Verlauf erhalten und der neue Versuch wird als manuell gekennzeichnet.

Sie können keine Entscheidung eines Managers oder Skripts eingeben. Wenn die [Wiedergabe](/de/guide/sandflow/typescript) fehlschlägt, weil der Code nicht deterministisch ist, korrigieren Sie den Workflow und starten Sie eine neue Ausführung. Änderungen wirken sich nicht auf die Definition eines laufenden Workflows aus. **Ausführung abbrechen** verhindert die Zuweisung weiterer Aufgaben, stoppt aber keine bereits übermittelten Aufgaben und kann externe Auswirkungen nicht rückgängig machen.

## Hilfe erhalten

Wenn das Problem weiterhin besteht, senden Sie eine E-Mail an [support@delino.io](mailto:support@delino.io). Geben Sie die Workflow- und Ausführungs-IDs, den fehlgeschlagenen Schritt und die Fehlermeldung an. Fügen Sie keine Zugangsdaten, Secrets oder privaten Workflow-Eingaben bei. Allgemeine Hinweise zur Problemberichterstattung finden Sie unter [Hilfe erhalten](/de/guide/getting-started#get-help).
