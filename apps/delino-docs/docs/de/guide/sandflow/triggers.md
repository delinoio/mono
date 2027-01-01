# Auslöser und Gedächtnis

## Startzeitpunkt festlegen

Bearbeiten Sie einen Workflow und überprüfen Sie die Organisation, das Linux-Profil und den Agenten. Lassen Sie beide Felder für Auslöser leer, wenn der Workflow nur manuell gestartet werden soll. Auch bei aktivierten Auslösern können Sie eine Ausführung manuell starten.

- **Intervall in Sekunden:** Geben Sie einen Wert zwischen 60 und 31.536.000 Sekunden (365 Tage) ein. Nach einer Verzögerung fasst der Zeitplaner verpasste Intervalle zu einem einzigen geplanten Start zusammen. Wenn ein Lauf des Workflows noch ausgeführt wird, auf eine Eingabe oder Genehmigung wartet oder pausiert ist, vermerkt der Zeitplaner, dass der Start übersprungen wurde, und prüft beim nächsten Intervall erneut. Manuelle und ereignisgesteuerte Starts bleiben möglich, solange ein früherer Lauf noch nicht abgeschlossen ist.
- **Startereignis:** Geben Sie einen Namen ein. Eine authentifizierte `StartRun`-Anfrage muss mit diesem Namen übereinstimmen. Geben Sie jeder Zustellung eine eigene Anfrage-ID, eine UUID v7 in Kleinbuchstaben, und verwenden Sie dieselbe ID, wenn Sie dieselbe Zustellung erneut versuchen. Dadurch wird eine Ausführung gestartet. **Ereignis senden** auf der [Zeitleiste](/de/guide/sandflow/runs) hingegen beantwortet einen Schritt in einer bestehenden Ausführung.

Ein Zeitplan erteilt keine Berechtigung zum Ausführen von Befehlen. Der Manager eines Ziels hat nur Lesezugriff und fragt vor dem Auslösen von Befehlen oder dem Beauftragen von Agenten nach, sofern Sie die unbeaufsichtigte Delegation nicht ausdrücklich aktivieren. Prüfen Sie vorher die Einschränkungen und Berechtigungen für die delegierten Aufgaben. Fügen Sie bei einem Skript überall dort [Genehmigungsaufrufe](/de/guide/sandflow/typescript) ein, wo eine Entscheidung erforderlich ist.

## Kontext zwischen Ausführungen beibehalten

Öffnen Sie **Gedächtnis** und speichern Sie eine Markdown-Notiz, beispielsweise mit dem Datum des letzten Berichts. Speichern Sie darin keine Secrets. Nur zielbasierte Workflows erhalten die Notiz, TypeScript-Workflows nicht. Jede Ausführung beginnt mit einer Kopie der Definition und des Gedächtnisses. Änderungen daran wirken sich auf zukünftige Ausführungen aus. Der Zielmanager liest die Notiz und kann sie bei Abschluss ersetzen, sofern sich die Revision nicht geändert hat.

Durchsuchen Sie den **Versionsverlauf**, um einen früheren Wert zu finden. Wenn jemand die Revision in einem anderen Tab geändert hat, kopieren Sie Ihre lokalen Änderungen, bevor Sie den Entwurf verwerfen, und übertragen Sie sie anschließend auf den neuen Text. Mit **Gedächtnis löschen** entfernen Sie alle Revisionen. Ein leeres Dokument können Sie nicht speichern. Die Aufzeichnungen bestehender Ausführungen bleiben erhalten.

Für Workflow- und Auslösernamen sind jeweils 200 UTF-8-Bytes zulässig, für den Quellcode 128 KiB und für die Einschränkungen 16 KiB. Für jede JSON-Eingabe und jedes Gedächtnisdokument sind 64 KiB zulässig. Suchanfragen im Revisionsverlauf dürfen 512 Bytes umfassen.
