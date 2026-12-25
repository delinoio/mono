# MCP-Server

Die SandRun-CLI enthält einen Server für das Model Context Protocol (MCP). Damit kann ein Coding-Agent auf deinem Computer eine [Entwicklungssitzung](/de/guide/sandrun/dev-sessions) erstellen, deine Dateien kopieren und dein Projekt auf einem anderen System bauen und testen. Beispielsweise kann ein Agent unter Linux die macOS-Tests ausführen.

`sandrun mcp` läuft als lokaler Prozess des Agenten und verwendet die Standardein- und -ausgabe. Er öffnet keinen Netzwerkport.

## Bevor du beginnst

1. Installiere die CLI und erstelle einen persönlichen API-Schlüssel, wie im [Schnellstart](/de/guide/sandrun/quickstart) beschrieben.
2. Stelle sicher, dass `sandrun session profiles` ein Profil mit den Werkzeugen für dein Projekt auflistet.
3. Setze `SANDRUN_API_KEY` in dem Terminal, aus dem du den Agenten startest. In Bash:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   Der [Schnellstart](/de/guide/sandrun/quickstart) zeigt die Befehle für zsh und PowerShell.

Schreibe den Schlüssel nicht in eine Konfigurationsdatei, die du eincheckst.

## Claude Code konfigurieren

Erstelle die Datei `.mcp.json` im Stammverzeichnis des Projekts. Claude Code ersetzt `${SANDRUN_API_KEY}` durch den Wert aus seiner Umgebung, sodass du die Datei einchecken kannst.

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Starte Claude Code und genehmige den Server. `/mcp` zeigt seinen Status an.

## Codex konfigurieren

Füge diese Tabelle zu `~/.codex/config.toml` oder zu `.codex/config.toml` im Projekt hinzu. Mit `env_vars` erlaubst du Codex, die Variable an den Server weiterzugeben.

```toml
[mcp_servers.sandrun]
command = "sandrun"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Codex bricht einen Werkzeugaufruf standardmäßig nach 60 Sekunden ab. Die SandRun-Werkzeuge geben spätestens nach 50 Sekunden eine Antwort zurück, sodass du `tool_timeout_sec` nicht ändern musst. `/mcp` in Codex zeigt den Status des Servers an.

## Cursor konfigurieren

Erstelle `.cursor/mcp.json` im Projekt oder `~/.cursor/mcp.json` für alle Projekte:

```json
{
  "mcpServers": {
    "sandrun": {
      "type": "stdio",
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

Starte Cursor aus einem Terminal, in dem die Variable gesetzt ist, oder setze die Variable für dein Benutzerkonto.

## Einen anderen Agenten konfigurieren

Jeder MCP-Client, der lokale Server startet, kann SandRun verwenden. Der Befehl lautet `sandrun mcp`. Wenn du die Organisation mit `sandrun org use` gespeichert hast, kannst du `--org` weglassen.

Verwende unter Windows den vollständigen Pfad zu `sandrun.exe`, wenn der Agent den Befehl nicht findet.

## Optionen

| Option              | Wirkung                                                                                                                 |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | Die SandRun-Organisation. Standardmäßig wird zuerst `SANDRUN_ORG` und dann die gespeicherte Organisation verwendet.     |
| `--pass-env <name>` | Gibt eine Umgebungsvariable des Servers an jeden Befehl in der Sitzung weiter. Du kannst die Option mehrfach verwenden. |
| `--verbose`         | Schreibt zusätzliche Protokollmeldungen in die Standardfehlerausgabe.                                                   |

Verwende `--pass-env` für Geheimnisse, die ein Build benötigt, zum Beispiel `--pass-env NPM_TOKEN`. Die Variable muss auch in der Umgebung des Servers vorhanden sein. Füge sie daher in der Konfiguration zu `env` oder `env_vars` hinzu. Der Agent kann keine anderen Variablen auswählen, und die Werkzeugergebnisse enthalten den Wert nicht. Ein Befehl kann den Wert jedoch ausgeben, sodass der Agent ihn sieht.

## Werkzeuge

Alle Werkzeuge verwenden die Organisation des Servers. Ein Aufruf wartet höchstens 50 Sekunden. Dauert der Vorgang länger, läuft er weiter und der Agent fragt den Status erneut ab.

| Werkzeug          | Argumente                                                                                                 | Ergebnis                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                         | Die Profile für Entwicklungssitzungen: Name, Gastsystem, Ressourcen, Arbeitsbereichspfad und Zeitlimits |
| `create_session`  | `profile`, `label` (optional)                                                                             | Die Sitzungs-ID und der Status. Das Werkzeug wartet nicht.                                              |
| `wait_session`    | `session_id`, `wait_seconds` (optional)                                                                   | Der Status, sobald die Sitzung läuft oder endet oder die Wartezeit abgelaufen ist                       |
| `list_sessions`   | `include_ended` (optional)                                                                                | Deine eigenen Sitzungen                                                                                 |
| `get_session`     | `session_id`                                                                                              | Eine einzelne Sitzung                                                                                   |
| `delete_session`  | `session_id`                                                                                              | Der endgültige Status                                                                                   |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds` (die letzten drei sind optional)                      | Die Anzahl der kopierten, gelöschten und übersprungenen Dateien oder eine `transfer_id`                 |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds` (die letzten vier sind optional) | Der Exit-Code und die Ausgabe oder `running: true` mit einer `exec_id`                                  |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds` (optional)                      | Die Ausgabe ab den angegebenen Positionen und der Exit-Code, sobald der Befehl beendet ist              |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds` (optional)                                       | Der lokale Pfad und die Anzahl der Dateien und Bytes oder eine `transfer_id`                            |
| `transfer_status` | `transfer_id`, `wait_seconds` (optional)                                                                  | Der Fortschritt oder das Ergebnis eines `sync`- oder `download`-Vorgangs                                |

- `wait_seconds` ist eine ganze Zahl zwischen 0 und 50. Der Standardwert ist 50.
- `command` ist eine Liste mit dem Programm und seinen Argumenten, zum Beispiel `["npm", "test"]`. Für Pipes oder Variablen startet der Agent eine Shell: `["sh", "-c", "npm test | tail"]`.
- `timeout_seconds` beendet den Befehl nach der angegebenen Zeit. Standardmäßig gibt es kein Zeitlimit.
- `local_path` ist relativ zu dem Verzeichnis, in dem der Server läuft. In der Regel ist das das Stammverzeichnis des Projekts. `sync` verwendet dieses Verzeichnis, wenn das Argument fehlt.
- `exec` gibt die ersten 8 KiB und die letzten 24 KiB der neuen Ausgabe zurück. Das Feld `omitted` gibt die Positionen des übrigen Teils an, den `exec_output` lesen kann.

Für Dateien und Befehle gelten dieselben Regeln und Beschränkungen wie für [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions).

## Beispiel: Einen macOS-Test unter Linux korrigieren

Du bittest den Agenten auf deinem Linux-Computer um Folgendes:

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

Der Agent führt diese Schritte aus:

1. Er ruft `create_session` mit dem Profil `macos-dev` und anschließend `wait_session` auf, bis der Status `running` ist.
2. Mit `sync` kopiert er deine Arbeitsdateien. Du musst sie nicht einchecken.
3. Er ruft `exec` mit `["make", "test-keychain"]` auf. Das Ergebnis zeigt den Fehler:

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. Er ändert den Code auf deinem Computer, ruft erneut `sync` auf und wiederholt den Test. `sync` überträgt nur die geänderten Dateien.
5. Mit `download` kopiert er bei Bedarf ein Ergebnis.
6. Er ruft `delete_session` auf, sobald der Test bestanden ist.

Wenn du diesen Ablauf häufig verwendest, beschreibe ihn in der Anweisungsdatei des Projekts, etwa `CLAUDE.md` oder `AGENTS.md`. Gib das Profil und die Befehle an und weise den Agenten an, die Sitzung zu löschen.

## Wenn der Agent beendet wird

Entwicklungssitzungen sind unabhängig vom MCP-Server. Wenn der Agent oder sein Server beendet wird, läuft die Sitzung weiter, bis jemand sie löscht oder ein Zeitlimit sie beendet. In einer neuen Unterhaltung kann der Agent sie mit `list_sessions` finden.

Ein noch laufender `sync`- oder `download`-Vorgang wird zusammen mit dem Server beendet. Der nächste Aufruf von `sync` überträgt die fehlenden Dateien.

## Sicherheit

- Der Agent handelt in der Organisation in deinem Namen, aber nur im Rahmen von Entwicklungssitzungen. Er kann keine Profile, Mitglieder oder Integrationen ändern.
- Der Agent kann alle Dateien hochladen, die `sync` auswählt, und Downloads unter jedem lokalen Pfad speichern, für den dein Benutzerkonto Schreibrechte hat.
- Erstelle für jeden Computer oder Agenten einen eigenen API-Schlüssel mit Ablaufdatum. So kannst du einen Schlüssel widerrufen, ohne dass sich das auf die anderen auswirkt.

## Nächste Schritte

- [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions)
- [Fehlerbehebung](/de/guide/sandrun/troubleshooting)
