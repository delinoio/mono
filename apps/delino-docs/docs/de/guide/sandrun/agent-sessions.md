# Agentensitzungen

SandRun führt Cloud-Sitzungen von Programmieragenten auf Ihren Geräten aus. Der Agentendienst des Anbieters steuert weiterhin die Sitzung und ruft das Modell auf. Die Befehle werden in einer Sandbox auf Ihrem Gerät ausgeführt. Auch die Dateiänderungen und das Repository befinden sich dort.

SandRun unterstützt Cursor und Devin auf Linux- und macOS-Gastsystemen. OpenAI Codex ist nicht verfügbar: Die Konsole führt es zwar auf, Sie können dafür aber kein Runner-Profil speichern.

SandRun führt keine Claude Code-Sitzungen mehr aus. Wenn Sie eine Claude Code-Integration haben, löschen Sie zuerst deren Runner-Profile und dann die Integration. Widerrufen Sie anschließend den Umgebungsschlüssel bei Claude.

Wenn Sie einem Agenten auf Ihrem eigenen Computer die Nutzung eines anderen Systems ermöglichen möchten, benötigen Sie diese Seite nicht. Verwenden Sie den [MCP-Server](/de/guide/sandrun/mcp).

## Anforderungen der einzelnen Anbieter

| Punkt                    | Cursor                                                                         | Devin                                                                    |
| ------------------------ | ------------------------------------------------------------------------------ | ------------------------------------------------------------------------ |
| Funktion des Anbieters   | [Selbst gehostete Pools](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)                |
| Tarif des Anbieters      | Enterprise                                                                     | Pro, Max oder Teams                                                      |
| Rolle beim Anbieter      | Teamadministrator                                                              | Kontoadministrator oder eine Rolle mit der Berechtigung „Outposts write“ |
| Zugangsdaten für SandRun | API-Schlüssel eines Dienstkontos                                               | API-Token und Outpost-Token                                              |
| Einstellung in SandRun   | Name des Pools                                                                 | Name des Outposts                                                        |
| Programm im Runner       | `agent`                                                                        | `devin`                                                                  |

Die Tarife und Preise der Anbieter können sich ändern. Prüfen Sie die Dokumentation des jeweiligen Anbieters.

## Ablauf einer Sitzung

1. Ein Benutzer startet beim Anbieter eine Sitzung und wählt Ihre Umgebung, Ihren Pool oder Ihren Outpost aus.
2. Der Anbieter meldet SandRun, dass eine Sitzung wartet. SandRun erstellt eine Anfrage für das Runner-Profil der Integration.
3. SandRun erstellt eine Sandbox, installiert das Agentenprogramm, falls es fehlt, und startet es für diese eine Sitzung.
4. Der Agent arbeitet, bis die Sitzung endet oder längere Zeit inaktiv bleibt. Dann wird das Programm beendet, die Anfrage wechselt in den Status **Beendet** mit dem Ergebnis **Abgeschlossen**, und SandRun löscht die Sandbox.

**Warnung:** Beim Ende der Sitzung geht der gesamte Inhalt der Sandbox verloren. Weisen Sie den Agenten an, seine Änderungen vor Sitzungsende in das Remote-Repository zu pushen. Wenn ein Benutzer eine alte Sitzung fortsetzt, erhält sie eine neue Sandbox.

## Integration einrichten

Die Schritte sind für alle Anbieter gleich. Treffen Sie zunächst die Vorbereitungen beim jeweiligen Anbieter, wie in den folgenden Abschnitten beschrieben.

1. Öffnen Sie in der [SandRun-Konsole](https://sandrun.delino.io) den Bereich **Integrationen** und wählen Sie **Agentenintegration erstellen**.
2. Wählen Sie den **Anbieter** aus, geben Sie einen **Namen** ein und tragen Sie die Zugangsdaten und Einstellungen ein. Wählen Sie **Integration erstellen**.
3. Öffnen Sie **Runner-Profile** und wählen Sie **Runner-Profil erstellen**. Setzen Sie **Workload-Typ** auf **Agentensitzung** und wählen Sie unter **Agentenintegration** die Integration aus. Verwenden Sie ein Image mit den [Tools für diesen Anbieter](/de/guide/sandrun/images).
4. Starten Sie beim Anbieter eine Sitzung. Auf der Seite **Anfragen** wird eine Anfrage vom Typ **Agentensitzung** angezeigt.

SandRun nimmt Sitzungen nur an, solange die Integration ein Runner-Profil hat und die OwnSand-Verbindung **Aktiv** ist. Wenn eine Integration mehrere Profile hat, gehen alle Sitzungen an das älteste Profil. Um unterschiedliche Größen oder Systeme zu verwenden, erstellen Sie für jede Variante eine eigene Umgebung, einen eigenen Pool oder einen eigenen Outpost mit jeweils einer eigenen Integration.

## Cursor

In der Dokumentation von Cursor wird für dieses Produkt auch der Name Grok Build verwendet.

Cursor vorbereiten:

1. Ein Teamadministrator öffnet im Cloud Agents-Dashboard die Einstellungen für selbst gehostete Maschinen und aktiviert **Selbst gehostete Maschinen aktivieren**.
2. Erstellen Sie ein [Dienstkonto](https://cursor.com/docs/account/enterprise/service-accounts) und einen API-Schlüssel dafür. Der Schlüssel benötigt die Berechtigung zum Ausführen von Cloud-Agenten. Benutzerschlüssel und persönliche Schlüssel funktionieren nicht.
3. Wählen Sie einen Namen für den Pool, zum Beispiel `sandrun-linux`. Verwenden Sie einen Pool ohne festgelegtes Repository. Cursor bezeichnet ihn als Any-Repo-Pool. Wenn der Pool noch nicht existiert, erstellt ihn der erste Worker. Um ihn vorab zu registrieren, verwenden Sie die Cloud Agents-API.

Erstellen Sie in SandRun eine Integration mit dem Anbieter Cursor, dem **API-Schlüssel des Dienstkontos** und dem **Namen des selbst gehosteten Cursor-Pools**.

Um eine Sitzung zu starten, wählen Sie den Pool in der Cloud Agents-Web-App aus. Fügen Sie in Slack der Nachricht an den Agenten `pool=<pool-name>` hinzu. Wenn ein Administrator den Zugriff auf den Pool auf eine Liste von Benutzern beschränkt hat, fügen Sie das Dienstkonto von SandRun dieser Liste hinzu.

**Repositorys.** Der Agent startet im Home-Verzeichnis ohne Repository. SandRun aktiviert das automatische Klonen von Cursor nicht. Der Agent muss das Repository selbst klonen. Für private Repositorys muss das Image daher Git-Zugangsdaten bereitstellen. Sie können im Image unter `~/.cursor/rules` eine Cursor-Regel mit Anweisungen zum Klonen hinterlegen.

**Einschränkungen.**

- Nach Sitzungsende wartet der Worker 10 Minuten auf die nächste Nachricht und beendet sich dann.
- Ein Cursor-Dienstkonto kann höchstens 4 Pools überwachen. Verwenden Sie für weitere Integrationen ein anderes Dienstkonto.
- Wenn SandRun eine wartende Anfrage beendet, etwa weil die maximale Wartezeit in der Warteschlange erreicht ist, sieht der Benutzer in der Cursor-Sitzung eine Fehlermeldung.

## Devin

Devin vorbereiten:

1. Öffnen Sie in der [Devin-App](https://app.devin.ai) nacheinander **Einstellungen**, **Umgebung** und **Outposts** und wählen Sie **Outpost erstellen**. Geben Sie einen Namen ein und wählen Sie die Plattform Ihres Runner-Profils aus: Linux oder macOS.
2. Kopieren Sie das Outpost-Token. Devin zeigt es nur einmal an.
3. Erstellen Sie einen Dienstbenutzer mit der Berechtigung **Outposts write** und ein API-Token für ihn. SandRun verwendet dieses Token, um die Sitzungen entgegenzunehmen.

Erstellen Sie in SandRun eine Integration mit dem Anbieter Devin, dem **API-Token**, dem **Outpost-Token** und dem **Namen des Devin-Outposts**.

Um eine Sitzung zu starten, öffnen Sie in einer neuen Sitzung **Konfiguration** und dann **Virtuelle Umgebung** und wählen Sie den Outpost aus. Verwenden Sie in Slack `!outpost <name>`. Der Outpost muss ein gemeinsam genutzter Outpost sein.

**Repositorys.** Devin verwendet das Verzeichnis `repos` im Home-Verzeichnis und klont fehlende Repositorys. Um den Start zu beschleunigen, klonen Sie große Repositorys in einem Linux-Image nach `/root/repos` oder in einem macOS-Image nach `/var/root/repos`. Für private Repositorys muss das Image die Git-Zugangsdaten bereitstellen.

**Einschränkungen.**

- Die Plattform des Outposts muss mit dem Gastsystem des Profils übereinstimmen.
- SandRun stellt eine Verbindung zu `api.devin.ai` her. Eine dedizierte Devin-Bereitstellung mit einer anderen Adresse wird nicht unterstützt.
- Für Browserfunktionen muss das Image Chrome oder Chromium enthalten, für Bildschirmaufzeichnungen `ffmpeg`.

## Integration ändern oder löschen

Um Zugangsdaten zu ersetzen, öffnen Sie **Integrationen** und wählen Sie **Bearbeiten**. Wenn Sie ein Feld leer lassen, bleibt der gespeicherte Wert erhalten. Nach dem Ersetzen stellt SandRun mit dem neuen Wert erneut eine Verbindung zum Anbieter her. Bereits gestartete Runner behalten die alten Zugangsdaten, bis sie beendet werden.

Sie können eine Integration nur löschen, wenn kein Runner-Profil sie verwendet. Löschen Sie zuerst das Profil. Wenn SandRun noch eine Sitzung des Anbieters verwaltet, schlägt das Löschen fehl. Versuchen Sie es nach dem Ende der Sitzungen erneut. Widerrufen Sie nach dem Löschen die Zugangsdaten beim Anbieter.

## Sicherheit

Der Agent und der gesamte von ihm ausgeführte Code befinden sich in der Sandbox. Beide können die Zugangsdaten lesen, die SandRun dem Runner übergibt:

| Anbieter | Zugangsdaten in der Sandbox    | Zugangsdaten, die in SandRun verbleiben |
| -------- | ------------------------------ | --------------------------------------- |
| Cursor   | API-Schlüssel des Dienstkontos | —                                       |
| Devin    | Outpost-Token                  | API-Token                               |

**Warnung:** Bei Cursor und Devin kann Code in einer Sitzung Zugangsdaten lesen, mit denen Worker eine Verbindung zu Ihrem Pool oder Outpost herstellen können. Verwenden Sie für SandRun ein separates Dienstkonto und einen separaten Outpost mit möglichst wenigen Berechtigungen.

Eine Sitzung hat außerdem Zugriff auf das Internet und auf den gesamten Inhalt des Images.

## Nächste Schritte

- [Runner-Images](/de/guide/sandrun/images)
- [Runner-Profile](/de/guide/sandrun/profiles)
- [Sicherheit und Daten](/de/guide/sandrun/security)
