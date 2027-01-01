# MCP-Server

Die Delino-CLI enthält einen Server für das Model Context Protocol (MCP). Damit kann ein Coding-Agent auf Ihrem Computer eine [Entwicklungssitzung](/de/guide/sandrun/dev-sessions) erstellen, Ihre Dateien kopieren und Ihr Projekt auf einem anderen System bauen und testen. Beispielsweise kann ein Agent unter Linux die macOS-Tests ausführen.

`delino mcp` läuft als lokaler Prozess des Agenten und verwendet die Standardein- und -ausgabe. Er öffnet keinen Netzwerkport.

SandRun-Entwicklungssitzungen werden aus Kompatibilitätsgründen weiterhin unterstützt. Verwenden Sie für neue Entwicklungsworkflows direkt [OwnSand-Sandboxes](/de/guide/ownsand/sandboxes), [SandCrew-Sitzungen](/de/guide/sandcrew) oder [SandFlow-Workflows](/de/guide/sandflow).

Ersetzen Sie die alten Servereinträge durch einen einzigen Eintrag für `delino`. Mit `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` oder `--service sandrun` beschränken Sie den Zugriff. Standardmäßig ist das Gateway schreibgeschützt, und jeder Sand-Dienst wird aktiv, sobald Sie eine Organisation auswählen.

Der Client zeigt zwei Tools an. Übergeben Sie eine JavaScript-Funktion als `code` an `search`, um Vorgänge zu finden, oder an `execute`, um sie aufzurufen. Jedes Skript läuft in einer neuen Sandbox. Senden Sie Änderungen, die eine Genehmigung erfordern, einzeln.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## Bevor Sie beginnen

1. Installieren Sie die CLI und erstellen Sie einen persönlichen API-Schlüssel, wie im [Schnellstart](/de/guide/sandrun/quickstart) beschrieben.
2. Stellen Sie sicher, dass `delino sandrun session profiles` ein Profil mit den Tools für Ihr Projekt auflistet.
3. Setzen Sie `SANDRUN_API_KEY` in dem Terminal, aus dem Sie den Agenten starten. In Bash:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   Der [Schnellstart](/de/guide/sandrun/quickstart) zeigt die Befehle für zsh und PowerShell.

Schreiben Sie den Schlüssel nicht in eine Konfigurationsdatei, die Sie einchecken.

## Claude Code konfigurieren

Erstellen Sie die Datei `.mcp.json` im Stammverzeichnis des Projekts. Claude Code ersetzt `${SANDRUN_API_KEY}` durch den Wert aus seiner Umgebung, sodass Sie die Datei einchecken können.

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Starten Sie Claude Code und genehmigen Sie den Server. `/mcp` zeigt seinen Status an.

## Codex konfigurieren

Fügen Sie diese Tabelle zu `~/.codex/config.toml` oder zu `.codex/config.toml` im Projekt hinzu. Mit `env_vars` gibt Codex die Variable an den Server weiter.

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Codex bricht einen Tool-Aufruf standardmäßig nach 60 Sekunden ab. Die SandRun-Tools antworten spätestens nach 50 Sekunden, sodass Sie `tool_timeout_sec` nicht ändern müssen. `/mcp` in Codex zeigt den Status des Servers an.

## Cursor konfigurieren

Erstellen Sie `.cursor/mcp.json` im Projekt oder `~/.cursor/mcp.json` für alle Projekte:

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

Starten Sie Cursor aus einem Terminal, in dem die Variable gesetzt ist, oder setzen Sie die Variable für Ihr Benutzerkonto.

## Einen anderen Agenten konfigurieren

Jeder MCP-Client, der lokale Server startet, kann SandRun verwenden. Der Befehl lautet `delino mcp`. Wenn Sie die Organisation mit `delino sandrun org use` gespeichert haben, können Sie `--org` weglassen.

Verwenden Sie unter Windows den vollständigen Pfad zu `delino.exe`, wenn der Agent den Befehl nicht findet.

## Optionen

| Option              | Wirkung                                                                                                                                                                                                                                      |
| ------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | Organisations-ID für die ausgewählten Sand-Dienste. Ohne diese Option verwendet jeder Dienst seine eigene Organisationsvariable (`OWNSAND_ORG`, `SANDCREW_ORG`, `SANDFLOW_ORG` oder `SANDRUN_ORG`) und dann seine gespeicherte Organisation. |
| `--service <name>`  | Beschränkt den Server auf bestimmte Dienste (`gateway`, `ownsand`, `sandcrew`, `sandflow` oder `sandrun`). Sie können die Option mehrfach verwenden.                                                                                         |
| `--pass-env <name>` | Gibt eine Umgebungsvariable des Servers an jeden Befehl in einer SandRun-Sitzung weiter. Sie können die Option mehrfach verwenden.                                                                                                           |
| `--verbose`         | Schreibt zusätzliche Protokollmeldungen in die Standardfehlerausgabe.                                                                                                                                                                        |

Um den Server automatisch in einem unterstützten Client zu registrieren, führen Sie `delino mcp install claude-code`, `delino mcp install codex` oder `delino mcp install opencode` aus.

Verwenden Sie `--pass-env` für Secrets, die ein Build benötigt, zum Beispiel `--pass-env NPM_TOKEN`. Die Variable muss auch in der Umgebung des Servers vorhanden sein. Fügen Sie sie daher in der Konfiguration zu `env` oder `env_vars` hinzu. Der Agent kann keine anderen Variablen auswählen, und die Tool-Ergebnisse enthalten den Wert nicht. Wenn jedoch ein Befehl den Wert ausgibt, sieht der Agent ihn.

## Tools

Alle Tools verwenden die Organisation des Servers. Ein Aufruf wartet höchstens 50 Sekunden. Dauert der Vorgang länger, läuft er weiter, und der Agent fragt den Status erneut ab.

| Tool              | Argumente                                                                                                 | Ergebnis                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                         | Die Profile für Entwicklungssitzungen: Name, Gastsystem, Ressourcen, Arbeitsbereichspfad und Zeitlimits |
| `create_session`  | `profile`, `label`, `client_request_id` (die letzten beiden sind optional)                                | Die Sitzungs-ID und der Status. Das Tool wartet nicht.                                                  |
| `wait_session`    | `session_id`, `wait_seconds` (optional)                                                                   | Der Status, sobald die Sitzung läuft oder endet oder die Wartezeit abgelaufen ist                       |
| `list_sessions`   | `include_ended` (optional)                                                                                | Ihre eigenen Sitzungen                                                                                  |
| `get_session`     | `session_id`                                                                                              | Eine einzelne Sitzung                                                                                   |
| `delete_session`  | `session_id`                                                                                              | Der endgültige Status                                                                                   |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds` (die letzten drei sind optional)                      | Die Anzahl der kopierten, gelöschten und übersprungenen Dateien oder eine `transfer_id`                 |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds` (die letzten vier sind optional) | Der Exit-Code und die Ausgabe oder `running: true` mit einer `exec_id`                                  |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds` (optional)                      | Die Ausgabe ab den angegebenen Positionen und der Exit-Code, sobald der Befehl beendet ist              |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds` (optional)                                       | Der lokale Pfad und die Anzahl der Dateien und Bytes oder eine `transfer_id`                            |
| `transfer_status` | `transfer_id`, `wait_seconds` (optional)                                                                  | Der Fortschritt oder das Ergebnis eines `sync`- oder `download`-Vorgangs                                |

- `wait_seconds` ist eine ganze Zahl zwischen 0 und 50. Der Standardwert ist 50.
- `command` ist eine Liste mit dem Programm und seinen Argumenten, zum Beispiel `["npm", "test"]`. Für Pipes oder Variablen startet der Agent eine Shell: `["sh", "-c", "npm test | tail"]`.
- `client_request_id` ist eine UUID v7. Wiederholt der Agent `create_session` mit derselben ID, demselben Profil und derselben Bezeichnung, erhält er die erste Sitzung statt einer zweiten.
- `timeout_seconds` beendet den Befehl nach der angegebenen Zeit. Standardmäßig gibt es kein Zeitlimit.
- `local_path` ist relativ zu dem Verzeichnis, in dem der Server läuft, in der Regel also zum Stammverzeichnis des Projekts. `sync` verwendet dieses Verzeichnis, wenn Sie das Argument weglassen.
- `exec` gibt die ersten 8 KiB und die letzten 24 KiB der neuen Ausgabe zurück. Das Feld `omitted` gibt die Positionen des übrigen Teils an, den `exec_output` lesen kann.
- Pro Sitzung läuft immer nur ein `sync`. Solange es aktiv ist, schlägt ein weiterer `sync`-Aufruf für dieselbe Sitzung mit `failed_precondition` fehl, auch mit `force`. Die Fehlermeldung nennt die `transfer_id` des aktiven `sync`, die der Agent an `transfer_status` übergeben kann.

Für Dateien und Befehle gelten dieselben Regeln und Beschränkungen wie für [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions).

## Beispiel: Einen macOS-Test unter Linux korrigieren

Sie bitten den Agenten auf Ihrem Linux-Computer um Folgendes:

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

Der Agent führt diese Schritte aus:

1. Er ruft `create_session` mit dem Profil `macos-dev` und anschließend `wait_session` auf, bis der Status `running` ist.
2. Mit `sync` kopiert er Ihre Arbeitsdateien. Sie müssen sie nicht vorher committen.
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

4. Er ändert den Code auf Ihrem Computer, ruft erneut `sync` auf und wiederholt den Test. `sync` überträgt nur die geänderten Dateien.
5. Mit `download` kopiert er bei Bedarf ein Ergebnis.
6. Er ruft `delete_session` auf, sobald der Test bestanden ist.

Wenn Sie diesen Ablauf häufig verwenden, beschreiben Sie ihn in der Anweisungsdatei des Projekts, etwa `CLAUDE.md` oder `AGENTS.md`. Geben Sie das Profil und die Befehle an und weisen Sie den Agenten an, die Sitzung zu löschen.

## Wenn der Agent beendet wird

Entwicklungssitzungen sind unabhängig vom MCP-Server. Wenn der Agent oder sein Server beendet wird, läuft die Sitzung weiter, bis jemand sie löscht oder ein Zeitlimit sie beendet. In einer neuen Unterhaltung kann der Agent sie mit `list_sessions` finden. Der MCP-Server hat keine Tools zum Pausieren oder Fortsetzen einer Sitzung. Verwenden Sie dafür die [CLI](/de/guide/sandrun/cli) oder die Konsole.

Ein noch laufender `sync`- oder `download`-Vorgang wird zusammen mit dem Server beendet. Der nächste Aufruf von `sync` überträgt die fehlenden Dateien.

## Sicherheit

- Der Agent handelt in der Organisation in Ihrem Namen, aber nur bei Entwicklungssitzungen. Er kann keine Profile, Mitglieder oder Integrationen ändern.
- Der Agent kann alle Dateien hochladen, die `sync` auswählt, und Downloads unter jedem lokalen Pfad speichern, für den Ihr Benutzerkonto Schreibrechte hat.
- Erstellen Sie für jeden Computer oder Agenten einen eigenen API-Schlüssel mit Ablaufdatum. So können Sie einen Schlüssel widerrufen, ohne die anderen zu beeinträchtigen.

## Nächste Schritte

- [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions)
- [Fehlerbehebung](/de/guide/sandrun/troubleshooting)
