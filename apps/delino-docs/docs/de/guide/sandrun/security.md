# Sicherheit und Daten

SandRun steuert die Arbeit, Ihre Geräte führen sie aus. Auf dieser Seite erfahren Sie, wohin welche Daten gelangen, wer sie lesen kann und wie Sie Zugangsdaten ersetzen.

## Wo die Arbeit ausgeführt wird

- Jeder Job und jede Sitzung wird in einer eigenen virtuellen Maschine auf einem Gerät Ihrer OwnSand-Organisation ausgeführt. SandRun führt auf seinen Servern keinen Kundencode aus.
- SandRun verwendet eine Sandbox nur für einen einzigen Job oder eine einzige Sitzung und löscht sie anschließend zusammen mit ihrer Festplatte.
- Ein Runner kann eine Verbindung zum Internet herstellen. Er kann keine Verbindung zum Gerät oder zu dessen lokalem Netzwerk herstellen.
- Befehle und Jobs werden als `root` in der virtuellen Maschine ausgeführt, nicht auf dem Gerät.

## Was SandRun speichert

| Daten                                                                   | Speicherung durch SandRun                           |
| ----------------------------------------------------------------------- | --------------------------------------------------- |
| Organisation, Mitglieder, Einladungen, Einstellungen und Runner-Profile | Bis Sie sie oder die Organisation löschen           |
| OwnSand-API-Schlüssel und Zugangsdaten für Anbieter                     | Verschlüsselt, bis Sie sie ersetzen oder entfernen  |
| Persönliche API-Schlüssel und Einladungslinks                           | Nur ein Hashwert und die ersten Zeichen zur Anzeige |
| Anfragen und Runner: Zeiten, Status, Gerät, Repository-Name und Jobname | Mindestens 30 Tage nach ihrem Ende                  |
| Bezeichnungen von Entwicklungssitzungen                                 | Zusammen mit der Anfrage                            |
| Audit-Ereignisse                                                        | 90 Tage                                             |
| Befehle, Umgebungsvariablen, Ausgaben und Dateien                       | Werden nicht gespeichert                            |

Die Befehle, Ausgaben und Dateien von Entwicklungssitzungen werden über den SandRun-Dienst zum Gerät und zurück übertragen. Die Verbindungen sind verschlüsselt, aber SandRun verarbeitet die Daten zur Weiterleitung im Arbeitsspeicher. SandRun speichert und protokolliert diese Daten nicht. Verwenden Sie keine geheimen Informationen in Namen oder Bezeichnungen.

## Daten bei anderen Diensten

- **GitHub Actions:** Der Runner sendet die Protokolle, Caches und Artefakte eines Jobs direkt an GitHub.
- **Agentensitzungen:** Das Agentenprogramm sendet die Sitzungsinhalte, beispielsweise Dateien, Befehlsausgaben und Screenshots, an seinen Anbieter. Es gelten die Richtlinien des Anbieters.
- **OwnSand:** Exportierte Snapshots werden bei Delino gespeichert. Alle anderen Sandbox-Daten verbleiben auf den Geräten.

## Zugangsdaten

| Zugangsdaten                          | Wer sie lesen kann                                                                                                             |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| OwnSand-API-Schlüssel                 | Niemand, nachdem Sie ihn gespeichert haben. SandRun verwendet ihn zum Erstellen von Sandboxes. Er gelangt nie in einen Runner. |
| Umgebungsschlüssel für Claude Code    | Niemand. Ein Runner erhält Zugangsdaten für nur eine Sitzung.                                                                  |
| Devin-API-Token                       | Niemand. Es gelangt nie in einen Runner.                                                                                       |
| API-Schlüssel des Cursor-Dienstkontos | Niemand. Er gelangt nie in einen Runner.                                                                                       |
| Cursor-Sitzungstoken                  | Code in dieser Cursor-Sitzung. Es gilt nur für diese Sitzung.                                                                  |
| Devin-Outpost-Token                   | Code in einer Devin-Sitzung                                                                                                    |
| GitHub-Registrierung eines Runners    | Code im Job. Die Registrierung gilt für einen einzigen Runner und einen einzigen Job.                                          |
| Persönlicher API-Schlüssel            | Die Person, die ihn erstellt hat, zum Zeitpunkt der Erstellung                                                                 |

Eine Entwicklungssitzung erhält keine Zugangsdaten von SandRun. Sie enthält nur das, was Sie hineinkopieren oder an sie übergeben.

## Wer was sehen kann

- Alle Mitglieder der SandRun-Organisation können die Anfragen, die Repository- und Jobnamen, die Bezeichnungen der Entwicklungssitzungen und die Audit-Ereignisse sehen.
- Nur der Eigentümer einer Entwicklungssitzung kann darin Befehle ausführen und Dateien lesen. Diese Regel gilt auch für Administratoren.
- Mitglieder und API-Schlüssel der **OwnSand**-Organisation können in jeder Sandbox Befehle ausführen. Personen mit Administratorzugriff auf ein Gerät können die darauf befindlichen Sandboxes auslesen. Gewähren Sie diesen Zugriff nur Personen, denen Sie sämtliche Arbeiten anvertrauen.

## Empfehlungen

1. Verwenden Sie für SandRun einen separaten OwnSand-API-Schlüssel, ein separates Anbieterkonto und einen separaten Outpost.
2. Speichern Sie keine Zugangsdaten in Vorlagen. Alle Jobs und Sitzungen, die die Vorlage verwenden, können diese Daten lesen.
3. Wählen Sie für persönliche API-Schlüssel kurze Gültigkeitszeiträume und verwenden Sie für jedes Programm einen eigenen Schlüssel.
4. Führen Sie keine Jobs für öffentliche Repositorys aus, es sei denn, Sie nehmen in Kauf, dass über einen Fork Code auf Ihren Geräten ausgeführt werden kann. Siehe [GitHub Actions](/de/guide/sandrun/github-actions).
5. Schränken Sie bei Claude Code, Cursor und Devin in den Einstellungen des jeweiligen Anbieters ein, wer Sitzungen starten darf.
6. Prüfen Sie regelmäßig die [Audit-Ereignisse](/de/guide/sandrun/organization).

## Zugangsdaten ersetzen

| Zugangsdaten               | Schritte                                                                                                                                                                                                                                   |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| OwnSand-API-Schlüssel      | Erstellen Sie in OwnSand einen neuen Schlüssel, wählen Sie unter **Integrationen** die Option **API-Schlüssel ersetzen** und widerrufen Sie anschließend den alten Schlüssel. Siehe [OwnSand-Verknüpfung](/de/guide/sandrun/ownsand-link). |
| Zugangsdaten für Anbieter  | Erstellen Sie beim Anbieter neue Zugangsdaten, wählen Sie für die Integration **Bearbeiten**, geben Sie den neuen Wert ein und widerrufen Sie anschließend die alten Zugangsdaten.                                                         |
| Persönlicher API-Schlüssel | Erstellen Sie einen neuen Schlüssel, passen Sie Ihre Programme an und widerrufen Sie anschließend den alten Schlüssel. Siehe [Organisation](/de/guide/sandrun/organization).                                                               |
| GitHub App                 | Sie müssen nichts tun. SandRun erstellt für jeden Runner eine neue Registrierung.                                                                                                                                                          |

Wenn andere Personen Kenntnis von Zugangsdaten erlangt haben, widerrufen Sie diese zuerst. Die Arbeit wird unterbrochen, bis Sie die neuen Zugangsdaten eingegeben haben.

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
