# In DeliDev arbeiten

## Einem Agenten antworten

Der **Posteingang** listet SandCrew-Sitzungen auf, die eine Eingabe benötigen, gerade pausiert werden oder bereits pausiert sind. Öffnen Sie eine Sitzung, um Nachrichten zu lesen, Tool-Aufrufe und Dateiänderungen zu prüfen und ausstehende Berechtigungsanfragen zu beantworten. Senden Sie eine Nachricht oder teilen Sie Ihre Entscheidung mit, um eine [pausierte Sitzung fortzusetzen](/de/guide/sandcrew/sessions). **Stoppen** funktioniert auch, während ein Agent auf eine Genehmigung wartet.

Unter **Sitzungen** sehen Sie nur Ihre eigenen Sitzungen. Wählen Sie **Neue Sitzung**, wählen Sie Claude Code oder OpenAI Codex und ein zulässiges Profil aus und geben Sie die erste Nachricht ein. DeliDev startet Sitzungen mit automatischer Genehmigung. [Prüfen Sie zuerst, worauf die Sandbox Lesezugriff hat](/de/guide/sandcrew/secrets). Wenn kein Profil vorhanden ist, folgen Sie der [Anleitung zur Einrichtung von SandCrew](/de/guide/sandcrew/setup).

## Einen Lauf prüfen

Öffnen Sie **Läufe**, um SandRun-Anfragen anzuzeigen, auch bereits beendete. Um eine Anfrage in der Warteschlange abzubrechen, wählen Sie sie aus und bestätigen Sie den Abbruch. Dadurch verhindern Sie, dass SandRun der Anfrage einen Runner zuweist. Bei einem GitHub Actions-Job brechen Sie den Job auch in GitHub ab. Siehe [Warteschlange verwalten](/de/guide/sandrun/queue).

## Eine Sandbox verwalten

Öffnen Sie **Umgebungen**, um Geräte und [OwnSand-Sandboxen](/de/guide/ownsand/sandboxes) zu prüfen. Wählen Sie eine laufende Sandbox aus, um sie zu pausieren, oder eine pausierte Sandbox, um sie fortzusetzen. Verwalten Sie eine Programmiersitzung unter **Sitzungen**, nicht über die Sandbox-Liste.

## Eine fehlende Organisation finden

Prüfen Sie Ihr Konto und bitten Sie den Inhaber um die [Produktfreigabe](/de/guide/getting-started/console) für die betreffende Ansicht. Wenn Sie Delino Console vom Arbeitsbereich aus öffnen, gelangen Sie zur ausgewählten Organisation. Ist keine Organisation ausgewählt, öffnet der Produktlink Ihre persönliche Organisation. Prüfen Sie, mit welchem Konto Sie im Browser angemeldet sind, wenn Sie ein anderes Team sehen.
