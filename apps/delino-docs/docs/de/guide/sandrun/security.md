# Sicherheit und Daten

SandRun steuert die Ausführung der Aufgaben, die auf Ihren Geräten erfolgt. Auf dieser Seite erfahren Sie, welche Daten wohin gelangen, wer sie lesen kann und wie Sie Zugangsdaten ersetzen.

## Wo Aufgaben ausgeführt werden

- Jeder Job und jede Sitzung läuft in einer eigenen virtuellen Maschine auf einem Gerät Ihrer OwnSand-Organisation. SandRun führt auf seinen Servern keinen Kundencode aus.
- SandRun verwendet eine Sandbox nur für einen einzigen Job oder eine einzige Sitzung und löscht sie anschließend zusammen mit ihrer Festplatte.
- Ein Runner kann eine Verbindung zum Internet herstellen. Er kann keine Verbindung zum Gerät oder zu dessen lokalem Netzwerk herstellen.
- Befehle und Jobs werden als `root` in der virtuellen Maschine ausgeführt, nicht auf dem Gerät.

## Welche Daten SandRun speichert

| Daten                                                                        | Speicherung durch SandRun                           |
| ---------------------------------------------------------------------------- | --------------------------------------------------- |
| Organisation, Mitglieder, Einladungen, Einstellungen und Runner-Profile      | Bis Sie diese oder die Organisation löschen         |
| OwnSand-API-Schlüssel und Zugangsdaten für Anbieter                          | Verschlüsselt, bis Sie sie ersetzen oder entfernen  |
| Persönliche API-Schlüssel und Einladungslinks                                | Nur ein Hashwert und die ersten Zeichen zur Anzeige |
| Anfragen und Runner: Zeitangaben, Status, Gerät, Repository-Name und Jobname | Mindestens 30 Tage nach ihrem Ende                  |
| Bezeichnungen von Entwicklungssitzungen                                      | Zusammen mit der Anfrage                            |
| Audit-Ereignisse                                                             | 90 Tage                                             |
| Befehle, Umgebungsvariablen, Ausgaben und Dateien                            | Werden nicht gespeichert                            |

Die Befehle, Ausgaben und Dateien von Entwicklungssitzungen werden über den SandRun-Dienst zum Gerät und zurück übertragen. Die Verbindungen sind verschlüsselt, aber SandRun verarbeitet die Daten zur Weiterleitung im Arbeitsspeicher. SandRun speichert oder protokolliert sie nicht. Verwenden Sie keine Geheimnisse in Namen oder Bezeichnungen.

## Daten bei anderen Diensten

- **GitHub Actions:** Der Runner sendet die Protokolle, Caches und Artefakte eines Jobs direkt an GitHub.
- **Agentensitzungen:** Das Agentenprogramm sendet die Inhalte der Sitzung, beispielsweise Dateien, Befehlsausgaben und Screenshots, an seinen Anbieter. Es gelten die Richtlinien des Anbieters.
- **OwnSand:** Exportierte Snapshots werden im Speicher von Delino abgelegt. Alle anderen Sandbox-Daten bleiben auf den Geräten.

## Zugangsdaten

| Zugangsdaten                             | Wer kann sie lesen?                                                                                                                  |
| ---------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| OwnSand-API-Schlüssel                    | Niemand, nachdem Sie ihn gespeichert haben. SandRun verwendet ihn zum Erstellen von Sandboxes. Er befindet sich nie in einem Runner. |
| Devin-API-Token                          | Niemand. Es befindet sich nie in einem Runner.                                                                                       |
| API-Schlüssel für ein Cursor-Dienstkonto | Code in einer Cursor-Sitzung                                                                                                         |
| Devin-Outpost-Token                      | Code in einer Devin-Sitzung                                                                                                          |
| GitHub-Registrierung eines Runners       | Code im Job. Die Registrierung gilt für einen einzigen Runner und einen einzigen Job.                                                |
| Persönlicher API-Schlüssel               | Die Person, die ihn erstellt hat, zum Zeitpunkt der Erstellung                                                                       |

Eine Entwicklungssitzung erhält von SandRun keine Zugangsdaten. Sie enthält nur das, was Sie hineinkopieren oder an sie übergeben.

## Wer kann was sehen?

- Alle Mitglieder der SandRun-Organisation können die Anfragen, die Repository- und Jobnamen, die Bezeichnungen von Entwicklungssitzungen und die Audit-Ereignisse sehen.
- Nur der Eigentümer einer Entwicklungssitzung kann darin Befehle ausführen und Dateien lesen. Diese Regel gilt auch für Administratoren.
- Mitglieder und API-Schlüssel der **OwnSand**-Organisation können in jeder Sandbox Befehle ausführen. Personen mit Administratorzugriff auf ein Gerät können die Sandboxes darauf auslesen. Gewähren Sie diesen Zugriff nur Personen, denen Sie sämtliche Aufgaben anvertrauen.

## Empfehlungen

1. Verwenden Sie für SandRun einen separaten OwnSand-API-Schlüssel, ein separates Anbieterkonto und einen separaten Outpost.
2. Speichern Sie keine Zugangsdaten in Vorlagen. Alle Aufgaben, die eine solche Vorlage verwenden, können die Zugangsdaten lesen.
3. Wählen Sie für persönliche API-Schlüssel eine kurze Gültigkeitsdauer und verwenden Sie für jedes Programm einen eigenen Schlüssel.
4. Führen Sie keine Jobs für öffentliche Repositorys aus, es sei denn, Sie akzeptieren, dass über einen Fork Code auf Ihren Geräten ausgeführt werden kann. Siehe [GitHub Actions](/de/guide/sandrun/github-actions).
5. Legen Sie für Cursor und Devin in den Einstellungen des jeweiligen Anbieters fest, wer Sitzungen starten darf.
6. Prüfen Sie regelmäßig die [Audit-Ereignisse](/de/guide/sandrun/organization).

## Zugangsdaten ersetzen

| Zugangsdaten               | Schritte                                                                                                                                                                                                                                   |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| OwnSand-API-Schlüssel      | Erstellen Sie in OwnSand einen neuen Schlüssel, wählen Sie unter **Integrationen** die Option **API-Schlüssel ersetzen** und widerrufen Sie anschließend den alten Schlüssel. Siehe [OwnSand-Verknüpfung](/de/guide/sandrun/ownsand-link). |
| Zugangsdaten für Anbieter  | Erstellen Sie beim Anbieter neue Zugangsdaten, wählen Sie für die Integration **Bearbeiten**, geben Sie den Wert ein und widerrufen Sie anschließend die alten Zugangsdaten.                                                               |
| Persönlicher API-Schlüssel | Erstellen Sie einen neuen Schlüssel, passen Sie Ihre Programme an und widerrufen Sie anschließend den alten Schlüssel. Siehe [Organisation](/de/guide/sandrun/organization).                                                               |
| GitHub App                 | Sie müssen nichts unternehmen. SandRun erstellt für jeden Runner eine neue Registrierung.                                                                                                                                                  |

Wenn Ihre Zugangsdaten anderen Personen bekannt geworden sind, widerrufen Sie sie zuerst. Die Ausführung von Aufgaben wird unterbrochen, bis Sie die neuen Zugangsdaten eingeben.

## Netzwerkzugriff

| Von                            | Zu                                                                                       |
| ------------------------------ | ---------------------------------------------------------------------------------------- |
| Ihrem Computer (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                          |
| Browser                        | `https://sandrun.delino.io`, `https://sandrun.api.delino.io` und der Delino-Anmeldeseite |
| Runner für GitHub Actions      | GitHub und den Servern, die Ihre Jobs verwenden                                          |
| Runner für Agentensitzungen    | Dem Anbieter, Ihrem Git-Host und den Servern, die die Sitzung verwendet                  |

SandRun stellt nie eine direkte Verbindung zu Ihrem Netzwerk her. Es verwendet die Verbindung, die der OwnSand-Geräteagent geöffnet hat.

## Ein Sicherheitsproblem melden

Erstellen Sie kein öffentliches Issue. [Senden Sie eine private Meldung auf GitHub](https://github.com/delinoio/mono/security/advisories/new).
