# Agentensitzungen

SandRun führt Cloud-Sitzungen von Programmieragenten auf Ihren Geräten aus. Der Agentendienst des Anbieters steuert weiterhin die Sitzung und ruft das Modell auf. Die Befehle, die Dateiänderungen und das Repository befinden sich in einer Sandbox auf Ihrem Gerät.

SandRun unterstützt Claude Code, Cursor und Devin auf Linux- und macOS-Gastsystemen. OpenAI Codex ist nicht verfügbar: Die Konsole listet es auf, aber Sie können dafür kein Runner-Profil speichern.

Wenn Sie einem Agenten auf Ihrem eigenen Computer die Nutzung eines anderen Systems ermöglichen möchten, benötigen Sie diese Seite nicht. Verwenden Sie den [MCP-Server](/de/guide/sandrun/mcp).

## Anforderungen der einzelnen Anbieter

| Punkt                    | Claude Code                                                                                               | Cursor                                                                         | Devin                                                              |
| ------------------------ | --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------ | ------------------------------------------------------------------ |
| Funktion des Anbieters   | [Selbst gehostete Umgebungen](https://code.claude.com/docs/en/self-hosted-environments), öffentliche Beta | [Selbst gehostete Pools](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)          |
| Tarif beim Anbieter      | Team oder Enterprise                                                                                      | Enterprise                                                                     | Pro, Max oder Teams                                                |
| Rolle beim Anbieter      | Inhaber                                                                                                   | Teamadministrator                                                              | Kontoadministrator oder eine Rolle mit Schreibzugriff auf Outposts |
| Zugangsdaten für SandRun | Umgebungsschlüssel                                                                                        | API-Schlüssel eines Dienstkontos                                               | API-Token und Outpost-Token                                        |
| Einstellung in SandRun   | —                                                                                                         | Name des Pools                                                                 | Name des Outposts                                                  |
| Programm im Runner       | `claude`                                                                                                  | `agent`                                                                        | `devin`                                                            |

Die Tarife und Preise der Anbieter können sich ändern. Prüfen Sie die Dokumentation des jeweiligen Anbieters.

## Ablauf einer Sitzung

1. Ein Benutzer startet beim Anbieter eine Sitzung und wählt Ihre Umgebung, Ihren Pool oder Ihren Outpost aus.
2. Der Anbieter meldet SandRun, dass eine Sitzung wartet. SandRun erstellt eine Anfrage für das Runner-Profil der Integration.
3. SandRun erstellt eine Sandbox, installiert bei Bedarf das Agentenprogramm und startet es für diese eine Sitzung.
4. Der Agent arbeitet, bis die Sitzung endet oder längere Zeit inaktiv bleibt. Dann wird das Programm beendet, die Anfrage wechselt in den Status **Beendet** mit dem Ergebnis **Abgeschlossen** und SandRun löscht die Sandbox.

**Warnung:** Beim Ende der Sitzung gehen alle Inhalte der Sandbox verloren. Weisen Sie den Agenten an, seine Änderungen vor dem Ende der Sitzung zu pushen. Wenn ein Benutzer eine alte Sitzung fortsetzt, erhält sie eine neue Sandbox.

## Integration einrichten

Die Schritte sind für alle Anbieter gleich. Treffen Sie zunächst die in den folgenden Abschnitten beschriebenen Vorbereitungen beim jeweiligen Anbieter.

1. Öffnen Sie in der [SandRun-Konsole](https://sandrun.delino.io) den Bereich **Integrationen** und wählen Sie **Agentenintegration erstellen** aus.
2. Wählen Sie den **Anbieter** aus, geben Sie einen **Namen** ein und tragen Sie die Zugangsdaten und Einstellungen ein. Wählen Sie **Integration erstellen** aus.
3. Öffnen Sie **Runner-Profile** und wählen Sie **Runner-Profil erstellen** aus. Legen Sie als **Workload-Typ** die Option **Agentensitzung** fest und wählen Sie unter **Agentenintegration** die Integration aus. Verwenden Sie ein Image mit den [Tools für diesen Anbieter](/de/guide/sandrun/images).
4. Starten Sie beim Anbieter eine Sitzung. Auf der Seite **Anfragen** wird eine Anfrage vom Typ **Agentensitzung** angezeigt.

SandRun nimmt Sitzungen nur an, solange die Integration über ein Runner-Profil verfügt und die OwnSand-Verbindung **Aktiv** ist. Wenn eine Integration mehrere Profile hat, werden alle Sitzungen dem ältesten Profil zugewiesen. Um unterschiedliche Größen oder Systeme zu verwenden, erstellen Sie für jede Variante eine eigene Umgebung, einen eigenen Pool oder einen eigenen Outpost mit jeweils einer eigenen Integration.

## Claude Code

So bereiten Sie Claude Code vor:

1. Ein Inhaber der Claude-Organisation öffnet die [Seite für Cloud-Umgebungen](https://claude.ai/admin-settings/cloud-environments) und aktiviert **Selbst gehostete Umgebungen zulassen**.
2. Wählen Sie unter **Selbst gehostete Umgebungen** die Option **Neu** aus und geben Sie einen Namen ein.
3. Wählen Sie **Umgebungsschlüssel kopieren** aus. Claude zeigt den Schlüssel nur einmal an. Der Schlüssel läuft 365 Tage nach seiner Erstellung ab.

Erstellen Sie in SandRun eine Integration mit Claude Code als Anbieter und dem **Umgebungsschlüssel**.

Um eine Sitzung zu starten, öffnen Sie [claude.ai/code](https://claude.ai/code) und wählen Sie Ihre Umgebung aus. Sitzungen über die Mobil- und Desktop-Apps, über geplante Aufgaben und über `claude --cloud` sind ebenfalls möglich.

**Repositorys.** Der Runner klont das Repository über HTTPS. SandRun stellt dem Runner keine Git-Zugangsdaten bereit. Öffentliche Repositorys funktionieren ohne weitere Einrichtung. Für private Repositorys oder zum Pushen muss das Image Git-Zugangsdaten bereitstellen, die ohne Benutzereingabe funktionieren, beispielsweise über einen Credential Helper. Im Image muss außerdem eine Git-Identität eingerichtet sein:

```sh
git config --system user.name "Claude"
git config --system user.email "noreply@anthropic.com"
```

**Einschränkungen.**

- Claude Code unterstützt keine Windows-Gastsysteme.
- Eine Sitzungsanfrage ist 15 Minuten lang gültig. Wenn in dieser Zeit kein Runner bereitsteht, endet die Anfrage mit dem Ergebnis **Abgelaufen** und Claude Code sendet eine neue Anfrage. Legen Sie eine **Anzahl vorgewärmter Runner** oder eine hohe Priorität fest, wenn dies häufig vorkommt.
- Nach 30 Minuten ohne Aktivität wird der Runner beendet. Die nächste Nachricht des Benutzers startet einen neuen Runner.
- Der Runner wird 5 Minuten vor Ablauf der **maximalen TTL** des Profils beendet, damit die Sitzung in einem neuen Runner fortgesetzt werden kann.

## Cursor

In der Dokumentation von Cursor wird für dieses Produkt auch der Name Grok Build verwendet.

So bereiten Sie Cursor vor:

1. Ein Teamadministrator öffnet im Cloud Agents-Dashboard die Einstellungen für selbst gehostete Maschinen und aktiviert **Selbst gehostete Maschinen aktivieren**.
2. Erstellen Sie ein [Dienstkonto](https://cursor.com/docs/account/enterprise/service-accounts) und einen API-Schlüssel dafür. Der Schlüssel benötigt die Berechtigung zum Ausführen von Cloud-Agenten. Benutzerschlüssel und persönliche Schlüssel funktionieren nicht.
3. Wählen Sie einen Namen für den Pool, beispielsweise `sandrun-linux`. Verwenden Sie einen Pool ohne fest zugeordnetes Repository, den Cursor als Any-Repo-Pool bezeichnet. Wenn der Pool noch nicht existiert, erstellt ihn der erste Worker. Um ihn vorab zu registrieren, verwenden Sie die Cloud Agents API.

Erstellen Sie in SandRun eine Integration mit Cursor als Anbieter, dem **API-Schlüssel des Dienstkontos** und dem **Namen des selbst gehosteten Cursor-Pools**.

SandRun behält den API-Schlüssel. Jeder Worker erhält ein Sitzungstoken, das nur für die Sitzung dieses Workers gilt. Wenn Sie die Cursor CLI selbst im Image installieren, verwenden Sie eine Version, die die Option `--auth-token-file` unterstützt.

Um eine Sitzung zu starten, wählen Sie den Pool in der Cloud Agents-Web-App aus. Fügen Sie in Slack der Nachricht an den Agenten `pool=<pool-name>` hinzu. Wenn ein Administrator den Zugriff auf den Pool auf eine Liste von Benutzern beschränkt hat, fügen Sie das Dienstkonto von SandRun dieser Liste hinzu.

**Repositorys.** Der Agent startet im Home-Verzeichnis ohne Repository. SandRun aktiviert das automatische Klonen von Cursor nicht. Der Agent muss das Repository selbst klonen. Daher muss das Image für private Repositorys Git-Zugangsdaten bereitstellen. Sie können im Image unter `~/.cursor/rules` eine Cursor-Regel mit Anweisungen zum Klonen hinterlegen.

**Einschränkungen.**

- Nach dem Ende einer Sitzung wartet der Worker 10 Minuten auf die nächste Nachricht und wird dann beendet.
- Ein Cursor-Dienstkonto kann höchstens 4 Pools überwachen. Verwenden Sie für weitere Integrationen ein anderes Dienstkonto.
- Wenn SandRun eine wartende Anfrage beendet, beispielsweise beim Erreichen der maximalen Wartezeit in der Warteschlange, sieht der Benutzer in der Cursor-Sitzung eine Fehlermeldung.

## Devin

So bereiten Sie Devin vor:

1. Öffnen Sie in der [Devin-App](https://app.devin.ai) nacheinander **Einstellungen**, **Umgebung** und **Outposts** und wählen Sie **Outpost erstellen** aus. Geben Sie einen Namen ein und wählen Sie die Plattform Ihres Runner-Profils aus: Linux oder macOS.
2. Kopieren Sie das Outpost-Token. Devin zeigt es nur einmal an.
3. Erstellen Sie einen Dienstbenutzer mit der Berechtigung **Schreibzugriff auf Outposts** und ein API-Token für diesen Benutzer. SandRun verwendet dieses Token, um die Sitzungen zu empfangen.

Erstellen Sie in SandRun eine Integration mit Devin als Anbieter, dem **API-Token**, dem **Outpost-Token** und dem **Namen des Devin-Outposts**.

Um eine Sitzung zu starten, öffnen Sie in einer neuen Sitzung **Konfiguration** und dann **Virtuelle Umgebung** und wählen Sie den Outpost aus. Verwenden Sie in Slack `!outpost <name>`. Der Outpost muss ein gemeinsam genutzter Outpost sein.

**Repositorys.** Devin verwendet das Verzeichnis `repos` im Home-Verzeichnis und klont fehlende Repositorys. Klonen Sie große Repositorys in einem Linux-Image nach `/root/repos` oder in einem macOS-Image nach `/var/root/repos`, um den Start zu beschleunigen. Für private Repositorys muss das Image Git-Zugangsdaten bereitstellen.

**Einschränkungen.**

- Die Plattform des Outposts muss mit dem Gastsystem des Profils übereinstimmen.
- SandRun stellt eine Verbindung zu `api.devin.ai` her. Eine dedizierte Devin-Bereitstellung mit einer anderen Adresse wird nicht unterstützt.
- Für Browserfunktionen muss Chrome oder Chromium im Image vorhanden sein, für Bildschirmaufzeichnungen wird `ffmpeg` benötigt.

## Integration ändern oder löschen

Um Zugangsdaten zu ersetzen, öffnen Sie **Integrationen** und wählen Sie **Bearbeiten** aus. Bei einem leeren Feld bleibt der gespeicherte Wert erhalten. Nach dem Ersetzen stellt SandRun mit dem neuen Wert erneut eine Verbindung zum Anbieter her. Bereits gestartete Runner behalten die alten Zugangsdaten, bis sie beendet werden.

Sie können eine Integration nur löschen, wenn kein Runner-Profil sie verwendet. Löschen Sie zuerst das Profil. Wenn SandRun noch eine Sitzung des Anbieters verwaltet, schlägt das Löschen fehl. Versuchen Sie es nach dem Ende der Sitzungen erneut. Widerrufen Sie nach dem Löschen die Zugangsdaten beim Anbieter.

## Sicherheit

Der Agent und sämtlicher Code, den er ausführt, befinden sich in der Sandbox. Beide können die Zugangsdaten lesen, die SandRun dem Runner bereitstellt:

| Anbieter    | Zugangsdaten in der Sandbox        | Zugangsdaten, die in SandRun bleiben |
| ----------- | ---------------------------------- | ------------------------------------ |
| Claude Code | Zugangsdaten nur für diese Sitzung | Umgebungsschlüssel                   |
| Cursor      | Zugangsdaten nur für diese Sitzung | API-Schlüssel des Dienstkontos       |
| Devin       | Outpost-Token                      | API-Token                            |

**Warnung:** Bei Devin kann der in einer Sitzung ausgeführte Code Zugangsdaten lesen, mit denen Worker eine Verbindung zu Ihrem Outpost herstellen können. Verwenden Sie für SandRun einen separaten Outpost mit möglichst wenigen Berechtigungen.

Eine Sitzung hat außerdem Zugriff auf das Internet und auf alle Inhalte des Images.

## Nächste Schritte

- [Runner-Images](/de/guide/sandrun/images)
- [Runner-Profile](/de/guide/sandrun/profiles)
- [Sicherheit und Daten](/de/guide/sandrun/security)
