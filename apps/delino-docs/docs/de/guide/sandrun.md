# SandRun

SandRun führt GitHub Actions-Jobs, Sitzungen mit Coding-Agenten und Entwicklungssitzungen auf den Geräten einer OwnSand-Organisation aus. Jeder Job und jede Sitzung erhält eine neue Sandbox, die SandRun nach Abschluss der Arbeit löscht.

SandRun richtet sich an Teams, die bereits einige Rechner besitzen und alle für sämtliche Aufgaben nutzen möchten. CI-Jobs, Agentensitzungen und Builds warten in einer gemeinsamen Warteschlange. So bleibt kein Gerät für eine bestimmte Art von Arbeit ungenutzt, während andere Aufgaben warten.

## Arten von Aufgaben

| Aufgabe               | So wird sie gestartet                                                                                               |
| --------------------- | ------------------------------------------------------------------------------------------------------------------- |
| GitHub Actions-Jobs   | Ein Workflow-Job verwendet das Label eines Runner-Profils.                                                          |
| Agentensitzungen      | Claude Code, Cursor oder Devin fordert einen Runner für eine Sitzung an.                                            |
| Entwicklungssitzungen | Ein Mitglied oder ein Coding-Agent erstellt eine Sandbox, um auf einem anderen System Builds und Tests auszuführen. |

## Konzepte

- Eine **Organisation** umfasst die Mitglieder, die Einstellungen und die Warteschlange. Sie ist mit einer OwnSand-Organisation verknüpft, der die Geräte gehören.
- Eine **Integration** bringt Aufgaben zu SandRun. Dabei handelt es sich um eine GitHub-Installation oder ein Konto bei einem Anbieter von Coding-Agenten. Entwicklungssitzungen benötigen keine Integration.
- Ein **Runner-Profil** beschreibt eine Art von Runner: die Art der Aufgabe, das Gastbetriebssystem, das Image, die Ressourcen, die Zeitlimits und die Priorität.
- Eine **Anfrage** steht für eine einzelne Aufgabe: einen Job, eine Agentensitzung oder eine Entwicklungssitzung. Sie bleibt in der Warteschlange, bis ein Gerät über freie Kapazitäten verfügt.
- Ein **Runner** ist eine einzelne OwnSand-Sandbox, die SandRun anhand eines Runner-Profils erstellt. Er bearbeitet höchstens eine Anfrage und wird nie wiederverwendet.

Alle Aufgaben durchlaufen die folgenden Schritte:

1. Ein Ereignis erzeugt eine Anfrage für ein Runner-Profil, und die Anfrage wird in die Warteschlange aufgenommen.
2. SandRun fordert bei OwnSand eine Sandbox an. OwnSand wählt ein Gerät mit ausreichend freien Ressourcen aus.
3. SandRun bereitet die Sandbox vor und startet die Aufgabe.
4. Die Aufgabe endet, und SandRun löscht die Sandbox samt allen Dateien.

## Unterstützte Plattformen

| Komponente                | Unterstützt                                                                                |
| ------------------------- | ------------------------------------------------------------------------------------------ |
| Gastsysteme der Runner    | Linux und macOS                                                                            |
| Geräte                    | Alle [OwnSand-Geräte](/de/guide/ownsand). macOS-Runner benötigen einen Mac mit Apple-Chip. |
| SandRun-CLI               | Linux, macOS und Windows auf `amd64` und `arm64`                                           |
| Architektur eines Runners | Dieselbe Architektur wie die des jeweiligen Geräts                                         |

## Aktuelle Einschränkungen

- Runner können Windows nicht verwenden. Die Konsole zeigt Windows als Gastsystem an, Sie können ein solches Profil jedoch nicht speichern.
- GitHub Actions-Jobs erfordern eine GitHub-Organisation auf github.com. SandRun unterstützt weder Repositorys persönlicher Konten noch GitHub Enterprise Server.
- Agentensitzungen erfordern einen Tarif des Anbieters, der selbst gehostete Runner umfasst. OpenAI Codex-Sitzungen sind nicht verfügbar. Die Konsole führt OpenAI Codex als Anbieter auf, Sie können dafür jedoch kein Runner-Profil speichern.
- Die CLI verwendet einen persönlichen API-Schlüssel, der nur für Entwicklungssitzungen funktioniert. Verwenden Sie für alle anderen Aufgaben die Konsole. Siehe [CLI-Referenz](/de/guide/sandrun/cli).
- Entwicklungssitzungen bieten weder ein interaktives Terminal noch eine Standardeingabe. Sie können die Sitzungen nicht pausieren und keine Ports weiterleiten.
- SandRun unterbricht keine laufenden Aufgaben, um Platz für Aufgaben mit höherer Priorität zu schaffen.
- SandRun sendet keine Benachrichtigungen und bietet keinen öffentlichen Webhook.

## Kosten

SandRun ist in dieser Version kostenlos. OwnSand berechnet für die von SandRun erstellten Sandboxes die üblichen [Nutzungspreise](/de/guide/accounts-billing/prices). SandRun greift über das Delino-Relay auf die Sandboxes zu. Daher zählen Befehlsausgaben und Dateiübertragungen von Entwicklungssitzungen als Relay-Datenverkehr.

## Die passende Seite finden

| Aufgabe                                                                      | Seite                                                   |
| ---------------------------------------------------------------------------- | ------------------------------------------------------- |
| SandRun einrichten und einen ersten Befehl ausführen                         | [Schnellstart](/de/guide/sandrun/quickstart)            |
| OwnSand-Organisation verknüpfen oder wechseln                                | [OwnSand-Verknüpfung](/de/guide/sandrun/ownsand-link)   |
| Ein Image mit den für Ihre Aufgaben benötigten Tools erstellen               | [Runner-Images](/de/guide/sandrun/images)               |
| Ressourcen, Zeitlimits und Prioritäten festlegen                             | [Runner-Profile](/de/guide/sandrun/profiles)            |
| CI-Jobs ausführen                                                            | [GitHub Actions](/de/guide/sandrun/github-actions)      |
| Claude Code, Cursor oder Devin ausführen                                     | [Agentensitzungen](/de/guide/sandrun/agent-sessions)    |
| Vom eigenen Computer aus Builds und Tests auf einem anderen System ausführen | [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions) |
| Einem Coding-Agenten die Nutzung von Entwicklungssitzungen ermöglichen       | [MCP-Server](/de/guide/sandrun/mcp)                     |
| Verstehen, warum eine Aufgabe wartet oder beendet wurde                      | [Warteschlange und Runner](/de/guide/sandrun/queue)     |
| Mitglieder, Schlüssel und Einstellungen verwalten                            | [Organisation](/de/guide/sandrun/organization)          |
| Befehle und Optionen nachschlagen                                            | [CLI-Referenz](/de/guide/sandrun/cli)                   |
| Entwicklungssitzungen aus einem Go-Programm heraus nutzen                    | [Go-SDK](/de/guide/sandrun/go-sdk)                      |
| Prüfen, welche Daten SandRun speichert und wer sie lesen kann                | [Sicherheit und Daten](/de/guide/sandrun/security)      |
| Ein Problem beheben                                                          | [Fehlerbehebung](/de/guide/sandrun/troubleshooting)     |
