# Sicherheit und Daten

SandRun steuert die Ausführung, Ihre Geräte führen die Arbeit aus. Auf dieser Seite erfahren Sie, wohin Ihre Daten gelangen, wer sie lesen kann und wie Sie Zugangsdaten ersetzen.

## Wo die Ausführung stattfindet

- Jeder Job und jede Sitzung läuft in einer eigenen virtuellen Maschine auf einem Gerät Ihrer OwnSand-Organisation. SandRun führt auf seinen Servern keinen Kundencode aus.
- SandRun verwendet eine Sandbox nur für einen einzigen Job oder eine einzige Sitzung und löscht sie anschließend zusammen mit ihrer Festplatte.
- Ein Runner kann eine Verbindung zum Internet herstellen, aber nicht zum Gerät oder dessen lokalem Netzwerk.
- Befehle und Jobs werden als `root` in der virtuellen Maschine ausgeführt, nicht auf dem Gerät.

## Was SandRun speichert

| Daten                                                                        | Speicherung durch SandRun                                     |
| ---------------------------------------------------------------------------- | ------------------------------------------------------------- |
| Einstellungen und Runner-Profile                                             | Bis Sie diese oder die Organisation löschen                   |
| Persönlicher API-Schlüssel                                                   | Nur ein Hashwert und die ersten Zeichen zur Anzeige           |
| Anfragen und Runner: Zeitangaben, Status, Gerät, Repository-Name und Jobname | Mindestens 30 Tage nach dem Ende der Anfrage oder des Runners |
| Labels von Entwicklungssitzungen                                             | Zusammen mit der Anfrage                                      |
| Audit-Ereignisse                                                             | 90 Tage                                                       |
| Befehle, Umgebungsvariablen, Ausgaben und Dateien                            | Werden nicht gespeichert                                      |

Die Befehle, Ausgaben und Dateien von Entwicklungssitzungen werden über den SandRun-Dienst zum Gerät und zurück übertragen. Die Verbindungen sind verschlüsselt, aber SandRun verarbeitet die Daten zur Weiterleitung im Arbeitsspeicher. SandRun speichert oder protokolliert diese Daten nicht. Verwenden Sie keine Secrets in Namen oder Labels.

## Daten bei anderen Diensten

- **GitHub Actions:** Der Runner sendet die Protokolle, Caches und Artefakte eines Jobs direkt an GitHub.
- **OwnSand:** Exportierte Snapshots werden im Speicher von Delino aufbewahrt. Alle anderen Sandbox-Daten verbleiben auf den Geräten.

## Zugangsdaten

| Zugangsdaten                       | Wer sie lesen kann                                                         |
| ---------------------------------- | -------------------------------------------------------------------------- |
| GitHub-Registrierung eines Runners | Der Code im Job. Die Registrierung gilt für einen Runner und einen Job.    |
| Persönlicher API-Schlüssel         | Nur die Person, die ihn erstellt hat, und nur zum Zeitpunkt der Erstellung |

Eine Entwicklungssitzung erhält keine Zugangsdaten von SandRun. Sie enthält nur das, was Sie hineinkopieren oder an sie übergeben.

SandRun verwendet die OwnSand-Geräte derselben Organisation. Sie müssen daher keinen OwnSand-API-Schlüssel mit SandRun teilen.

## Wer was sehen kann

- SandRun-Mitglieder können Anfragen, Repository- und Jobnamen, Labels von Entwicklungssitzungen und Audit-Ereignisse sehen. Sitzungen, die ein anderes Produkt in Ihrem Auftrag startet, erscheinen weder in der Sitzungsliste noch in der Warteschlange von SandRun.
- Nur der Inhaber einer Entwicklungssitzung kann darin Befehle ausführen und Dateien lesen. Diese Regel gilt auch für Administratoren.
- Weder Mitglieder noch API-Schlüssel der Organisation können über OwnSand Befehle in Runner-Sandboxen ausführen. Personen mit Administratorzugriff auf ein Gerät können die darauf befindlichen Sandboxen lesen. Gewähren Sie diesen Zugriff nur Personen, denen Sie sämtliche Arbeiten anvertrauen.

## Empfehlungen

1. Speichern Sie keine Zugangsdaten in Vorlagen. Bei jeder Ausführung, die diese Vorlage verwendet, können die Zugangsdaten gelesen werden.
2. Wählen Sie für persönliche API-Schlüssel kurze Gültigkeitszeiträume und verwenden Sie für jedes Programm einen eigenen Schlüssel.
3. Führen Sie keine Jobs für öffentliche Repositorys aus, es sei denn, Sie akzeptieren, dass über einen Fork Code auf Ihren Geräten ausgeführt werden kann. Siehe [GitHub Actions](/de/guide/sandrun/github-actions).
4. Überprüfen Sie regelmäßig die [Audit-Ereignisse](/de/guide/sandrun/organization).

## Zugangsdaten ersetzen

| Zugangsdaten               | Schritte                                                                                                                                                                             |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Persönlicher API-Schlüssel | Erstellen Sie einen neuen Schlüssel, stellen Sie Ihre Programme darauf um und widerrufen Sie anschließend den alten Schlüssel. Siehe [Organisation](/de/guide/sandrun/organization). |
| GitHub App                 | Sie müssen nichts unternehmen. SandRun erstellt für jeden Runner eine neue Registrierung.                                                                                            |

Wenn ein persönlicher API-Schlüssel offengelegt wurde, widerrufen Sie ihn zuerst. Programme, die diesen Schlüssel verwenden, funktionieren erst wieder, wenn Sie ihnen einen neuen Schlüssel zuweisen.

## Netzwerkzugriff

| Von                            | Zu                                                                                           |
| ------------------------------ | -------------------------------------------------------------------------------------------- |
| Ihrem Computer (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                              |
| Browser                        | `https://console.delino.io`, `https://sandrun.api.delino.io` und der Anmeldeseite von Delino |
| Runner für GitHub Actions      | GitHub und den Servern, die Ihre Jobs verwenden                                              |

SandRun stellt niemals eine direkte Verbindung zu Ihrem Netzwerk her. Es nutzt die Verbindung, die der OwnSand-Agent auf dem Gerät öffnet.

## Ein Sicherheitsproblem melden

Melden Sie ein Sicherheitsproblem nicht öffentlich. [Senden Sie einen privaten Bericht auf GitHub](https://github.com/delinoio/mono/security/advisories/new).
