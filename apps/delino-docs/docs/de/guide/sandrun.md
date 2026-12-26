# SandRun

SandRun führt GitHub Actions-Jobs, Sitzungen mit Programmieragenten und Entwicklungssitzungen auf den Geräten einer OwnSand-Organisation aus. Jeder Job und jede Sitzung erhält eine neue Sandbox, die SandRun nach Abschluss der Arbeit löscht.

SandRun richtet sich an Teams, die bereits einige Rechner besitzen und alle für sämtliche Aufgaben nutzen möchten. CI-Jobs, Agenten und Builds warten in einer gemeinsamen Warteschlange. So bleibt kein Gerät für eine Art von Aufgabe ungenutzt, während Aufgaben anderer Art warten.

## Arten von Aufgaben

| Aufgabe               | So wird sie gestartet                                                                                                   |
| --------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| GitHub Actions-Jobs   | Ein Workflow-Job verwendet das Label eines Runner-Profils.                                                              |
| Agentensitzungen      | Cursor oder Devin fordert einen Runner für eine Sitzung an.                                                             |
| Entwicklungssitzungen | Ein Mitglied oder ein Programmieragent erstellt eine Sandbox, um auf einem anderen System zu kompilieren und zu testen. |

## Konzepte

- Eine **Organisation** umfasst die Mitglieder, die Einstellungen und die Warteschlange. Sie ist mit einer OwnSand-Organisation verknüpft, der die Geräte gehören.
- Eine **Integration** übermittelt Aufgaben an SandRun. Dabei handelt es sich um eine GitHub-Installation oder ein Konto bei einem Anbieter von Programmieragenten. Entwicklungssitzungen benötigen keine Integration.
- Ein **Runner-Profil** beschreibt eine Art von Runner: die Art der Aufgabe, das Gastbetriebssystem, das Image, die Ressourcen, die Zeitlimits und die Priorität.
- Eine **Anfrage** entspricht einer einzelnen Aufgabe: einem Job, einer Agentensitzung oder einer Entwicklungssitzung. Sie wartet in der Warteschlange, bis ein Gerät freie Kapazitäten hat.
- Ein **Runner** ist eine OwnSand-Sandbox, die SandRun anhand eines Runner-Profils erstellt. Er bearbeitet höchstens eine Anfrage und wird nie wiederverwendet.

Alle Aufgaben durchlaufen dieselben Schritte:

1. Ein Ereignis erzeugt eine Anfrage für ein Runner-Profil, die in die Warteschlange aufgenommen wird.
2. SandRun fordert bei OwnSand eine Sandbox an. OwnSand wählt ein Gerät mit ausreichend freien Ressourcen aus.
3. SandRun bereitet die Sandbox vor und startet die Aufgabe.
4. Die Aufgabe endet und SandRun löscht die Sandbox mit allen darin enthaltenen Dateien.

## Unterstützte Plattformen

| Komponente                | Unterstützt                                                                                |
| ------------------------- | ------------------------------------------------------------------------------------------ |
| Gastsysteme der Runner    | Linux und macOS                                                                            |
| Geräte                    | Alle [OwnSand-Geräte](/de/guide/ownsand). macOS-Runner benötigen einen Mac mit Apple-Chip. |
| SandRun-CLI               | Linux, macOS und Windows auf `amd64` und `arm64`                                           |
| Architektur eines Runners | Dieselbe Architektur wie die des Geräts, auf dem er läuft                                  |

## Aktuelle Einschränkungen

- Runner können Windows nicht verwenden. Die Konsole zeigt Windows als Gastsystem an, aber Sie können ein solches Profil nicht speichern.
- GitHub Actions-Jobs benötigen eine GitHub-Organisation auf github.com. SandRun unterstützt weder Repositorys persönlicher Konten noch GitHub Enterprise Server.
- Agentensitzungen erfordern einen Tarif des Anbieters, der selbst gehostete Runner umfasst. Sitzungen mit OpenAI Codex sind nicht verfügbar. Die Konsole führt OpenAI Codex als Anbieter auf, aber Sie können dafür kein Runner-Profil speichern.
- Die CLI verwendet einen persönlichen API-Schlüssel, der nur für Entwicklungssitzungen funktioniert. Verwenden Sie für alle anderen Aufgaben die Konsole. Siehe [CLI-Referenz](/de/guide/sandrun/cli).
- Entwicklungssitzungen verfügen weder über ein interaktives Terminal noch über eine Standardeingabe. Sie können die Sitzungen nicht pausieren und keine Ports weiterleiten.
- SandRun beendet keine laufenden Aufgaben, um Platz für Aufgaben mit höherer Priorität zu schaffen.
- SandRun sendet keine Benachrichtigungen und bietet keinen öffentlichen Webhook.

## Kosten

In dieser Version erhebt SandRun keine Gebühren. OwnSand berechnet für die von SandRun erstellten Sandboxes die üblichen [Nutzungspreise](/de/guide/accounts-billing/prices). SandRun greift über das Delino-Relay auf die Sandboxes zu. Daher zählen Befehlsausgaben und Dateiübertragungen von Entwicklungssitzungen als Relay-Datenverkehr.

## Seite finden

| Aufgabe                                                                    | Seite                                                   |
| -------------------------------------------------------------------------- | ------------------------------------------------------- |
| SandRun einrichten und einen ersten Befehl ausführen                       | [Schnellstart](/de/guide/sandrun/quickstart)            |
| OwnSand-Organisation verknüpfen oder wechseln                              | [OwnSand-Verknüpfung](/de/guide/sandrun/ownsand-link)   |
| Ein Image mit den für Ihre Aufgaben benötigten Tools erstellen             | [Runner-Images](/de/guide/sandrun/images)               |
| Ressourcen, Zeitlimits und Prioritäten festlegen                           | [Runner-Profile](/de/guide/sandrun/profiles)            |
| CI-Jobs ausführen                                                          | [GitHub Actions](/de/guide/sandrun/github-actions)      |
| Cursor oder Devin ausführen                                                | [Agentensitzungen](/de/guide/sandrun/agent-sessions)    |
| Von Ihrem Computer aus auf einem anderen System kompilieren und testen     | [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions) |
| Einem Programmieragenten die Nutzung von Entwicklungssitzungen ermöglichen | [MCP-Server](/de/guide/sandrun/mcp)                     |
| Verstehen, warum eine Aufgabe wartet oder beendet wurde                    | [Warteschlange und Runner](/de/guide/sandrun/queue)     |
| Mitglieder, Schlüssel und Einstellungen verwalten                          | [Organisation](/de/guide/sandrun/organization)          |
| Befehle und Flags nachschlagen                                             | [CLI-Referenz](/de/guide/sandrun/cli)                   |
| Entwicklungssitzungen aus einem Go-Programm heraus nutzen                  | [Go-SDK](/de/guide/sandrun/go-sdk)                      |
| Prüfen, welche Daten SandRun speichert und wer sie lesen kann              | [Sicherheit und Daten](/de/guide/sandrun/security)      |
| Ein Problem beheben                                                        | [Fehlerbehebung](/de/guide/sandrun/troubleshooting)     |
