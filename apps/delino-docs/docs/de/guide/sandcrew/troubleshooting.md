# Fehlerbehebung bei SandCrew

## Kein Runner-Profil verfügbar

Überprüfen Sie die Organisation und bitten Sie den Inhaber oder den SandCrew-Administrator, [ein geeignetes Profil zuzulassen](/de/guide/sandcrew/setup). Wenn das Profil als fehlend angezeigt wird, entfernen Sie es aus der Liste der zugelassenen Profile und wählen Sie ein vorhandenes Profil aus. Falls Ihre Auswahl während der Bearbeitung des Formulars verschwunden ist, treffen Sie vor dem Start eine neue Auswahl.

## Der Agent kann nicht gestartet werden

- **Fehlende Zugangsdaten:** Überprüfen Sie den ausgewählten Anbieter unter **Einstellungen**. Persönliche Zugangsdaten haben Vorrang vor funktionierenden gemeinsamen Zugangsdaten. Ersetzen Sie abgelaufene Zugangsdaten oder löschen Sie sie, um die gemeinsamen Zugangsdaten zu verwenden.
- **Agentenoptionen konnten nicht geladen werden:** Wiederholen Sie die Abfrage oder starten Sie mit den Standardeinstellungen des Anbieters.
- **Sitzungslimit erreicht** (`resource_exhausted`): Speichern Sie die Arbeit, die Sie noch benötigen, und löschen Sie eine nicht mehr genutzte Sitzung oder bitten Sie einen Administrator, das Limit zu überprüfen.
- **Keine Antwort nach dem Start:** Überprüfen Sie zuerst **Meine Sitzungen**. Versuchen Sie es mit denselben Werten im selben Formular erneut. Wenn Sie die Felder ändern, kann eine weitere Sitzung erstellt werden.

## Die Sitzung kommt nicht voran

**In der Warteschlange** bedeutet, dass die Sitzung auf ein passendes Gerät wartet. Bitten Sie das Team, die Kapazität und die [Warteschlangenlimits des Profils](/de/guide/sandrun/queue) zu überprüfen. Wenn die Wartezeit beim ersten Start abläuft, starten Sie eine neue Sitzung. Wenn die Wartezeit beim Fortsetzen abläuft, bleibt die Sitzung pausiert. Wählen Sie **Erneut versuchen, die Sitzung fortzusetzen**, sobald auf dem ursprünglichen Gerät wieder Kapazität verfügbar ist.

Der Status **Getrennt** bedeutet, dass das Gerät vorübergehend offline ist. Warten Sie, bis die Verbindung wiederhergestellt ist. Wenn SandCrew meldet, dass das Gerät verloren gegangen oder die Wiederherstellung fehlgeschlagen ist, ist die Sitzung beendet. [Starten Sie eine neue Sitzung auf Grundlage des Transkripts](/de/guide/sandcrew/sessions) und stellen Sie Ihre Dateien von dem Ort wieder her, an dem Sie sie gespeichert haben.

## Hilfe erhalten

Wenn das Problem weiterhin besteht, senden Sie eine E-Mail an [support@delino.io](mailto:support@delino.io). Geben Sie die Sitzungs-ID, die Fehlermeldung und die Schritte an, die zu dem Problem geführt haben. Fügen Sie keine Zugangsdaten, Secrets oder Prompts bei. Allgemeine Hinweise zur Problemberichterstattung finden Sie unter [Hilfe erhalten](/de/guide/getting-started#get-help).
