# Mit einem KI-Agenten betreiben

Ein KI-Agent wie Claude Code, Codex oder OpenCode kann das Gateway für Sie betreiben. Er findet heraus, warum Anfragen fehlschlagen, zeigt Ihre Konten und Kosten, ändert Aliasse und hilft Ihnen beim Verbinden eines Kontos. Einen Anbieterschlüssel erhält er nie.

Auf dieser Seite geht es um einen Agenten, der das Gateway verwaltet. Um die Modellanfragen eines Agenten über das Gateway zu senden, [verbinden Sie den Coding-Agenten](/de/guide/gateway/applications#coding-agents). Um eine einzelne Ausführung eines Agenten zu begrenzen, verwenden Sie [Agentenläufe](/de/guide/gateway/agent-runs).

Installieren Sie die [Delino CLI](/de/guide/getting-started/downloads), um MCP mit Ihrer eigenen Installation oder mit [Gateway Cloud](/de/guide/gateway/cloud) zu verwenden.

## MCP-Server verbinden {#mcp}

`delino mcp` ist ein lokaler Server für das Model Context Protocol (MCP). Er verwendet Ihre [gespeicherte Anmeldung](/de/guide/gateway/cli#saved-login) und ruft dieselben Verwaltungsaktionen auf wie die CLI.

Ersetzen Sie die alten Servereinträge durch einen einzigen Eintrag für `delino`. Mit `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` oder `--service sandrun` beschränken Sie den Zugriff. Standardmäßig ist das Gateway schreibgeschützt, und jeder Sand-Dienst wird aktiv, sobald Sie eine Organisation auswählen.

Der Client zeigt zwei Tools an. Übergeben Sie eine JavaScript-Funktion als `code` an `search`, um Vorgänge zu finden, oder an `execute`, um sie aufzurufen. Jedes Skript läuft in einer neuen Sandbox. Senden Sie Änderungen, die eine Genehmigung erfordern, einzeln.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. Speichern Sie eine Anmeldung. Verwenden Sie für den Agenten nach Möglichkeit [ein eigenes Dienstkonto](#access).
2. Sehen Sie sich die Änderung an und registrieren Sie dann den Server:

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   Verwenden Sie `codex` oder `opencode` für die anderen Clients. Fügen Sie für Gateway Cloud `--cloud` hinzu.

3. Starten Sie den Client neu. Fragen Sie dann zum Beispiel: „Warum schlagen meine Anfragen über das Gateway fehl?“

| Client      | Geänderte Datei                     |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` funktioniert unter Linux und macOS. Der Befehl ändert nur seinen eigenen Eintrag, behält eine Sicherung und schreibt kein Token in die Datei. Um den Eintrag zu entfernen, verwenden Sie `--undo`.
- Registrieren Sie für einen anderen Client den Befehl `delino` mit dem Argument `mcp`. Der Server verwendet die Standardeingabe und die Standardausgabe.
- `--url` und `--workspace` wählen ein anderes Gateway oder einen anderen Arbeitsbereich. Der Eintrag speichert diese Optionen.

## Festlegen, was der Agent tun darf {#levels}

`--allow` legt die Stufe des Servers fest. Um sie zu ändern, führen Sie `mcp install` erneut aus.

| Stufe             | Der Agent kann                                                                                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `read` (Standard) | Den Zustand ansehen: Probleme und ihre Ursachen, Konten, Pools, Aliasse, Modelle, Preisänderungen, Nutzung und Konfiguration.                                                 |
| `configure`       | Zusätzlich Einstellungen ändern, die Sie zurücksetzen können: Pools, Aliasse, Preise, Warnregeln, Richtlinien und die Konfiguration. Die Anbieter kann er nicht ändern.       |
| `manage`          | Zusätzlich Konten verbinden, neu verbinden und entfernen, einen Coding-Agenten mit einem neuen virtuellen Schlüssel einrichten und die übrigen Verwaltungsaktionen ausführen. |

Beginnen Sie mit `read`. Wählen Sie eine höhere Stufe nur, wenn die Aufgabe sie erfordert.

Die Stufe begrenzt nur den MCP-Server. Die [Berechtigungen](/de/guide/gateway/access#roles) der Anmeldung begrenzen jeden Aufruf. Ein Agent, der Befehle unter Ihrem Benutzer ausführen kann, kann Ihre gespeicherte Anmeldung auch direkt verwenden.

## Dem Agenten eine eigene Anmeldung geben {#access}

Eine persönliche Sitzung endet nach 12 Stunden und hat alle Ihre Berechtigungen. Erstellen Sie für einen Agenten ein [Dienstkonto](/de/guide/gateway/access#service-accounts) mit einem Ablaufdatum und nur den Berechtigungen, die er braucht:

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

Verwenden Sie unter macOS `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ` für die erste Zeile. Speichern Sie das Token danach auf dem Computer und unter dem Benutzerkonto des Agenten und löschen Sie die Datei:

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| Stufe       | Nötige Berechtigungen                  |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- Das gespeicherte Token ersetzt Ihre eigene gespeicherte Anmeldung für dasselbe Gateway. Wenn Sie beide benötigen, führen Sie den Agenten unter einem separaten Benutzerkonto des Computers aus.
- Ein Dienstkonto handelt für die Person, die es erstellt hat. Es kann Ihre [eigenen Konten](/de/guide/gateway/account-pools) nutzen und verbinden.
- Um den Zugriff zu beenden, verwenden Sie `service.revoke`. Die virtuellen Schlüssel, die das Dienstkonto für sich selbst ausgestellt hat, werden gleichzeitig ungültig.
- Folgen Sie für Gateway Cloud der Anleitung [Einem Programm eigenen Zugriff gewähren](/de/guide/gateway/cloud#service-tokens).

## Genehmigungen {#approvals}

Der Agent benötigt Ihre Genehmigung, bevor er Folgendes tut:

- Etwas entfernen, zum Beispiel ein Konto.
- Einen virtuellen Schlüssel ausstellen oder Zugriff gewähren.
- Eine Richtlinie, die Warnregeln oder die gesamte Konfiguration ersetzen.
- Eine Verwaltungsaktion ausführen, die zur Stufe `manage` gehört.

Kann der Client einen Dialog anzeigen, zeigt er Ihnen die Änderung und fragt Sie. Andernfalls erhält der Agent eine Vorschau und einen Bestätigungswert. Der Wert gilt einmalig, 10 Minuten lang und nur für genau diese Änderung. Der Agent muss Ihnen zuerst die Vorschau zeigen.

Um eine Richtlinie zu ändern, verwendet der Agent das Werkzeug `set_policy`. Es zeigt Ihnen die neue und die zu ersetzende Richtlinie. Das allgemeine Werkzeug `run_action` lehnt `policy.set` ab.

**Warnung:** Ohne Dialog kann das Gateway nicht prüfen, ob der Agent Sie gefragt hat. Nutzen Sie für Werkzeuge, die etwas ändern, die Berechtigungsabfragen Ihres Clients.

Diese Aufgaben bleiben immer bei Ihnen:

- Erklären, dass ein Konto Ihnen gehört und dass die Bedingungen des Anbieters die Nutzung über ein Gateway erlauben.
- Sich anmelden, einen Tarif kaufen und Bedingungen akzeptieren.
- Über höhere Limits und über kostenpflichtige Anfragen entscheiden.

## Schlüssel aus der Unterhaltung heraushalten {#keys}

Wenn ein Agent ein Konto verbindet, gelangt der Schlüssel von Ihrem Browser zum Gateway. Der Agent sieht ihn nie:

1. Der Agent wählt den Dienst, den Namen und den Pool. Auf Ihrem Computer öffnet sich eine Seite mit einer zufälligen Adresse auf `127.0.0.1`.
2. Sie erstellen beim Anbieter einen Schlüssel, fügen ihn auf der Seite ein und bestätigen die Erklärung zum Konto.
3. Das Gateway speichert den Schlüssel verschlüsselt. Der Agent erhält nur das Ergebnis der Prüfung und die nächsten Schritte.

Die Seite nimmt eine einzige Übermittlung an und schließt sich nach 10 Minuten. Sie ist nur auf dem Computer erreichbar, auf dem der MCP-Server läuft.

- Bei OpenRouter kann der Agent eine Anmeldung starten. Sie genehmigen dann einen neuen Schlüssel und kopieren keinen.
- Richtet der Agent einen Coding-Agenten ein, wird der virtuelle Schlüssel in einer privaten Datei gespeichert. Der Agent erhält nur dessen ID.
- Der Server lehnt Eingaben ab, die ein Secret enthalten, und maskiert Secrets in Ergebnissen.

Senden Sie keinen Schlüssel in der Unterhaltung. Falls doch, löschen Sie den Schlüssel beim Anbieter und erstellen Sie einen neuen.

## Agenten-Skill installieren {#skill}

Der Skill vermittelt einem Agenten die üblichen Abläufe, die Regeln für Secrets und die Aufgaben, die nur Sie erledigen können. Er hilft auch einem Agenten, der nur die CLI verwendet. Der erste Befehl installiert ihn, der zweite gibt ihn aus:

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

Verwenden Sie `--undo`, um den Skill zu entfernen, und `--dry-run`, um die Datei vorher anzusehen. Der Befehl ersetzt keinen anderen Skill mit demselben Namen.

Hat sich das Skill-Verzeichnis des Clients nach der Installation geändert, bricht eine neue Installation ab und nennt die alte Datei. Führen Sie zuerst `skill install` mit `--undo` aus, um die alte Datei zu entfernen. Installieren Sie den Skill danach erneut.

## Anderes Programm verwenden {#api}

- `delino-gateway actions --json` liefert jede Verwaltungsaktion mit ihrer Berechtigung, ihrem Eingabeschema und einem Beispiel. Ein anderes Programm kann [`action.describe`](/de/guide/gateway/cli#actions) aufrufen. `Destructive` kennzeichnet eine Aktion, die die Genehmigung einer Person erfordert. Der Befehl verwendet Ihre [gespeicherte Anmeldung](/de/guide/gateway/cli#saved-login) oder `DELINO_GATEWAY_TOKEN`.
- `GET /llms.txt` auf dem Gateway ist ein kurzer öffentlicher Text für Agenten. Er enthält keine Daten über Ihre Installation.

## Nächste Schritte

- [Pools aus eigenen Konten](/de/guide/gateway/account-pools) beschreibt die Konten, die ein Agent verbinden kann.
- [Benutzer und Zugriff](/de/guide/gateway/access) beschreibt Dienstkonten und das Audit-Protokoll.
- [Befehlsreferenz](/de/guide/gateway/cli) führt alle Befehle auf.
