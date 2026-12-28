# Unterstützte Agenten

BYOA führt fünf Coding-Agenten aus. Auf dieser Seite erfahren Sie, welche Voraussetzungen die einzelnen Agenten haben, wie sich der Benutzer anmeldet, wann die Agenten um Erlaubnis bitten und welche Bedingungen der Anbieter Sie kennen müssen.

## Überblick

| Agent           | Name in `byoa` | Programm   | Mindestversion | Von BYOA gestartete Anmeldung | Abmeldung über BYOA |
| --------------- | -------------- | ---------- | -------------- | ----------------------------- | ------------------- |
| Codex           | `codex`        | `codex`    | 0.160.0        | Browser oder Gerätecode       | Ja                  |
| Claude Code     | `claude-code`  | `claude`   | 2.1.300        | Keine                         | Nein                |
| Grok Build      | `grok`         | `grok`     | 1.0.116        | Gerätecode                    | Ja                  |
| Antigravity CLI | `antigravity`  | `agy`      | 1.6.4          | Browser                       | Ja                  |
| OpenCode        | `opencode`     | `opencode` | 1.19.0         | Keine                         | Nein                |

Alle fünf Agenten unterstützen Berechtigungsanfragen und das Fortsetzen von Sitzungen. Wenn BYOA die Version eines Programms nicht auslesen kann, blockiert es den Agenten nicht.

BYOA verwendet die bestehende Anmeldung des Agenten und erstellt kein separates Profil. Eine Anmeldung in BYOA gilt daher auch im Terminal und umgekehrt.

## Installation {#install}

BYOA installiert oder aktualisiert niemals einen Agenten. Die React-Komponenten zeigen dem Benutzer die folgenden Befehle an:

| Agent           | macOS und Linux                                                | Windows (PowerShell)                                    | Aktualisierung     |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## So findet BYOA einen Agenten {#search}

`byoa` verwendet das erste Programm, das es in der folgenden Reihenfolge findet:

1. Der Pfad, den Sie mit `--agent-path` oder in einer Tauri-Anwendung mit `agent_path` auswählen. Der ausgewählte Pfad muss absolut sein. Wenn er nicht funktioniert, gilt der Agent als nicht installiert und `byoa` sucht nicht an anderer Stelle.
2. Die Verzeichnisse in `PATH`. `byoa` ignoriert Programme im aktuellen Verzeichnis.
3. Die üblichen Installationsverzeichnisse. Unter macOS übernimmt eine Desktop-Anwendung nicht den `PATH` Ihrer Shell. Daher ist dieser Schritt dort wichtig.

Die üblichen Verzeichnisse sind:

- Im Home-Verzeichnis: `.local/bin`, `.grok/bin`, `.opencode/bin`, `.bun/bin`, `.volta/bin`, `.npm-global/bin`, `.local/share/mise/shims`, `.asdf/shims`, die Standardversion von fnm und die installierten Versionen von nvm, beginnend mit der neuesten Version.
- Unter macOS und Linux: `/opt/homebrew/bin`, `/usr/local/bin` und `/home/linuxbrew/.linuxbrew/bin`.
- Unter Windows: `%APPDATA%\npm`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` und `%LOCALAPPDATA%\agy\bin`.

## Wann ein Agent um Erlaubnis bittet {#permissions}

Der Agent entscheidet, für welche Aktionen er eine Berechtigungsanfrage stellen muss. BYOA startet jeden Agenten in einem Modus mit Rückfragen, auch wenn Sie in den Einstellungen des Agenten einen automatischen Modus ausgewählt haben. Bestimmte Aktionen führt jeder Agent weiterhin ohne Rückfrage aus, etwa das Lesen einer Datei.

| Agent           | Ausführung mit Rückfragen                                                                                                                                                                           | Ausführung mit automatischer Genehmigung                                                                       |
| --------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| Codex           | Fragt vor jedem Befehl nach, der nicht als reiner Lesezugriff bekannt ist. Befehle laufen in der Sandbox von Codex, die Schreibzugriff auf das Arbeitsverzeichnis, aber keinen Netzwerkzugriff hat. | Fragt nie nach und hat ohne Sandbox uneingeschränkten Zugriff.                                                 |
| Claude Code     | Verwendet den Berechtigungsmodus `default`. Die Regeln zum Zulassen und Ablehnen in Ihren Einstellungen bleiben aktiv.                                                                              | Bleibt im selben Modus. BYOA beantwortet jede Anfrage mit **Allow once**. Ihre Ablehnungsregeln bleiben aktiv. |
| Grok Build      | Verwendet den Berechtigungsmodus `default`. Grok führt eine feste Liste von Befehlen ohne Rückfrage aus, etwa `ls`, `git status`, `mkdir` und `touch`.                                              | Bleibt im selben Modus und BYOA beantwortet jede Anfrage.                                                      |
| Antigravity CLI | Verwendet den Sitzungsmodus `default`.                                                                                                                                                              | Bleibt im selben Modus und BYOA beantwortet jede Anfrage.                                                      |
| OpenCode        | Fragt vor jeder Aktion nach, außer bei Lesezugriffen, Suchvorgängen und einigen internen Tools. Beim Lesen einer `.env`-Datei fragt der Agent ebenfalls nach.                                       | Verwendet Ihre eigenen OpenCode-Regeln und BYOA beantwortet die verbleibenden Anfragen.                        |

[Ausführungen und Berechtigungen](/de/guide/byoa/runs) beschreibt, wie eine Anwendung die Anfragen anzeigt und beantwortet.

## Unterschiede zwischen den Agenten

### Codex

- Bei einem Konto, das einen API-Schlüssel verwendet, wird `API key` angezeigt. Ein Modellanbieter, der keine OpenAI-Anmeldung benötigt, wird als bereit angezeigt.
- Wenn das Nutzungskontingent des Tarifs aufgebraucht ist, kann die Fehlermeldung den Zeitpunkt enthalten, zu dem das Limit zurückgesetzt wird.

### Claude Code

- Eine Sitzung ist an das Verzeichnis gebunden, in dem sie gestartet wurde. Eine Ausführung in einem anderen Verzeichnis kann sie nicht fortsetzen.
- Die Antwort „Immer“ auf eine Berechtigungsanfrage gilt nur für die aktuelle Ausführung. BYOA ändert niemals Ihre Einstellungsdateien für Claude Code.
- Claude Code kann dem Benutzer keine Frage mit Antwortoptionen stellen, da BYOA das Tool `AskUserQuestion` deaktiviert.
- Wenn ein Nutzungslimit erreicht ist, kann die Fehlermeldung den Zeitpunkt enthalten, zu dem es zurückgesetzt wird.

### Grok Build

- Nach einer abgelehnten Aktion beendet Grok seine Gesprächsrunde. Die Ausführung hat dann das Ergebnis „abgelehnt“.
- BYOA kann ein erreichtes Nutzungslimit nicht von anderen Fehlern unterscheiden. Die Ausführung schlägt mit der allgemeinen Fehlermeldung des Agenten fehl.

### Antigravity CLI

- Der Agent öffnet den Browser für die Anmeldung selbst.
- BYOA kann ein erreichtes Nutzungslimit nicht von anderen Fehlern unterscheiden.

### OpenCode {#opencode}

- OpenCode wird immer als bereit angezeigt, da es Modelle bietet, die keine Anmeldung benötigen. Weitere Anbieter können Sie mit `opencode auth login` hinzufügen.
- Bei einer Ausführung mit Rückfragen legt BYOA die allgemeinen Berechtigungsregeln von OpenCode fest. Für eine Aktion, die Sie in den allgemeinen Regeln abgelehnt haben, wird eine Berechtigungsanfrage gestellt. Die Regeln für einzelne OpenCode-Agenten bleiben aktiv.
- BYOA kann OpenCode 1 und OpenCode 2 so konfigurieren, dass sie nachfragen. Bei einer anderen Hauptversion schlägt eine Ausführung mit Rückfragen wegen Inkompatibilität fehl.
- Bei OpenCode 2 fügt BYOA seine Regeln der Umgebungsvariablen `OPENCODE_CONFIG_CONTENT` hinzu. Wenn der vorhandene Wert kein gültiges JSON ist, schlägt die Ausführung fehl. Bei OpenCode 1 ersetzt `byoa` 0.2.5 und älter die Variable `OPENCODE_PERMISSION`. Neuere Versionen fügen die BYOA-Regeln Ihrem Wert hinzu, ändern darin `allow` in `ask` und lassen die Ausführung fehlschlagen, wenn der Wert ungültig ist.
- BYOA kann ein erreichtes Nutzungslimit nicht von anderen Fehlern unterscheiden.

## Bedingungen der Anbieter {#vendor-terms}

Der Benutzer hat einen Vertrag mit dem Anbieter des Agenten. Eine Anwendung, die einen Agenten ausführt, muss die Bedingungen dieses Anbieters einhalten. Lesen Sie vor der Veröffentlichung die aktuellen Bedingungen. Dieser Abschnitt ist eine Zusammenfassung und keine Rechtsberatung.

### Claude Code

Anthropic veröffentlicht seine Regeln unter [Rechtliches und Compliance](https://code.claude.com/docs/en/legal-and-compliance). Zum Zeitpunkt der Veröffentlichung von BYOA 0.1.0 umfassten sie unter anderem folgende Punkte:

- Anthropic erlaubt Drittentwicklern nicht, die Claude.ai-Anmeldung in ihren Anwendungen anzubieten, Anfragen über die mit den Abonnements ihrer Benutzer verknüpften Zugangsdaten zu leiten oder diese Zugangsdaten zu verarbeiten. Daher startet BYOA keine Claude-Anmeldung, zeigt sie nicht an und schließt sie auch nicht ab. BYOA zeigt den Befehl `claude auth login` an, den der Benutzer in einem Terminal ausführt.
- Benutzer können sich mit ihrem eigenen Abonnement beim unveränderten Claude Code-Programm anmelden.
- Wer Claude Code als Teil eines Produkts vorinstalliert oder ausführt, muss die Geschäftsbedingungen für die kommerzielle Nutzung von Anthropic akzeptieren, darf das Programm oder seine Anmeldemethoden nicht verändern und darf die Nutzung durch seine Benutzer weder bezahlen noch weiterverkaufen. Eine Ausnahme erfordert eine Vereinbarung mit Anthropic.
- Sie dürfen in reinem Text darauf hinweisen, dass Ihr Produkt Claude Code ausführt. Verwenden Sie den Namen oder das Logo nicht als Bestandteil Ihres Produkt-, Funktions- oder Firmennamens.

Erstellen Sie keine eigene Anmeldeschaltfläche für Claude Code auf Basis von BYOA.

### Antigravity CLI

Abschnitt 6 der [Antigravity-Nutzungsbedingungen](https://antigravity.google/terms) verbietet die Verwendung von Antigravity-Zugangsdaten in Drittanbietersoftware außerhalb des offiziellen Programms. Er erlaubt eine Benutzeroberfläche eines Drittanbieters, die das unveränderte Programm über dessen unterstützte Schnittstellen ausführt, etwa über das Agent Client Protocol. BYOA verwendet dieses Protokoll und das unveränderte Programm.

### Weitere Agenten

Lesen Sie die Bedingungen von OpenAI, xAI, dem OpenCode-Projekt und dem vom Benutzer konfigurierten Modellanbieter. BYOA führt immer das unveränderte Programm aus und zeigt die Namen der Agenten als reinen Text ohne Logo an.

## Nächste Schritte

- [Befehlszeile](/de/guide/byoa/command-line) zeigt, wie Sie sich bei einem Agenten anmelden und ihn ausführen.
- [Sicherheit und Daten](/de/guide/byoa/security) beschreibt, worauf ein Agent zugreifen kann.
