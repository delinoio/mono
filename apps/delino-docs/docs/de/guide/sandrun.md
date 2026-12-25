# SandRun

SandRun führt GitHub-Actions-Jobs, Sitzungen von Coding-Agenten und Entwicklungssitzungen auf den Geräten einer OwnSand-Organisation aus. Jeder Job und jede Sitzung erhält eine neue Sandbox. SandRun löscht die Sandbox, wenn die Arbeit endet.

## Arten von Arbeit

| Arbeit                | Start                                                                                                         |
| --------------------- | ------------------------------------------------------------------------------------------------------------- |
| GitHub-Actions-Jobs   | Ein Workflow-Job verwendet das Label eines Runner-Profils.                                                    |
| Agentensitzungen      | Claude Code, Cursor oder Devin fordert einen Runner für eine Sitzung an.                                      |
| Entwicklungssitzungen | Ein Mitglied oder ein Coding-Agent erstellt eine Sandbox, um auf einem anderen System zu bauen und zu testen. |

Alle Arbeiten warten in einer einzigen Warteschlange. Wenn ein Gerät freie Kapazität hat, startet SandRun zuerst die Anfrage mit der höchsten Priorität.

SandRun hat in dieser Version folgende Einschränkungen:

- Runner verwenden Linux oder macOS. Windows-Runner sind nicht verfügbar.
- GitHub-Actions-Jobs benötigen eine GitHub-Organisation auf github.com. Repositorys persönlicher Konten werden nicht unterstützt.
- Agentensitzungen benötigen einen Anbietertarif, der selbst gehostete Runner umfasst. OpenAI-Codex-Sitzungen sind nicht verfügbar.

## Sandbox-Image vorbereiten

Das Linux-Basis-Image, das Sie für OwnSand erstellen, ist für die Arbeit mit SandRun zu klein. Ihre Runner benötigen ein Image mit mehr Software:

- **GitHub-Actions-Jobs und Agentensitzungen:** Verwenden Sie eine Linux-Distribution mit einem Paketmanager, `curl` oder `wget`, `tar` und `sha256sum`. SandRun installiert das Runner-Programm beim Start eines Runners.
- **Entwicklungssitzungen:** Installieren Sie die Werkzeuge, die Ihr Projekt zum Bauen und Testen benötigt.

[Stellen Sie zuerst ein größeres Linux-Image bereit](/de/guide/ownsand). Erstellen Sie dann eine Sandbox, installieren Sie darin die Werkzeuge, speichern Sie einen Snapshot und erstellen Sie daraus eine Vorlage. Wählen Sie beim Erstellen eines Runner-Profils **OwnSand-Vorlage** als Quelle und geben Sie die Vorlagen-ID ein.

## SandRun einrichten

1. [Fügen Sie OwnSand ein Gerät hinzu](/de/guide/ownsand). Erstellen Sie in der OwnSand-Konsole unter **API-Schlüssel** einen Schlüssel.
2. Melden Sie sich an der [SandRun-Konsole](https://sandrun.delino.io) an und erstellen Sie eine Organisation.
3. Öffnen Sie **Integrationen** und wählen Sie **OwnSand verknüpfen**. Geben Sie die OwnSand-Organisations-ID und den API-Schlüssel ein.
4. Wählen Sie auf derselben Seite **GitHub verbinden** für GitHub-Actions-Jobs oder **Agentenintegration erstellen** für Agentensitzungen. Entwicklungssitzungen benötigen beides nicht.
5. Öffnen Sie **Runner-Profile** und erstellen Sie ein Profil. Es legt die Art der Arbeit, das Betriebssystem, die Ressourcen und die Priorität fest.

## GitHub-Actions-Job ausführen

Das Label eines Profils besteht aus `sandrun-` und dem Profilnamen. Verwenden Sie für ein Profil mit dem Namen `linux-build` dieses Label im Workflow:

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Verwenden Sie pro Job nur ein SandRun-Label. Sie können `self-hosted` hinzufügen, aber SandRun ignoriert Jobs mit anderen Labels.

## Entwicklungssitzung verwenden

1. Erstellen Sie ein Runner-Profil für Entwicklungssitzungen.
2. Erstellen Sie in der SandRun-Konsole unter **API-Schlüssel** einen persönlichen Schlüssel. Der Schlüssel funktioniert nur für Entwicklungssitzungen.
3. Installieren Sie die [SandRun-CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) und übergeben Sie ihr den Schlüssel:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. Erstellen Sie eine Sitzung, kopieren Sie das aktuelle Verzeichnis hinein und führen Sie einen Befehl aus:

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. Laden Sie die benötigten Ergebnisse herunter und löschen Sie die Sitzung:

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## Coding-Agenten verbinden

Die SandRun-CLI enthält einen MCP-Server. Damit kann ein Coding-Agent auf Ihrem Computer Entwicklungssitzungen erstellen, Dateien kopieren und Befehle auf einem anderen Betriebssystem ausführen. Starten Sie den Agenten aus einer Shell, in der `SANDRUN_API_KEY` gesetzt ist, und fügen Sie diesen Server zur MCP-Konfiguration des Agenten hinzu:

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

Der Name und das Format der Konfigurationsdatei hängen vom Agenten ab.

## Kosten

SandRun berechnet Ihnen in dieser Version nichts. OwnSand berechnet für die Sandboxes, die SandRun erstellt, die üblichen [Nutzungspreise](/de/guide/accounts-billing).
