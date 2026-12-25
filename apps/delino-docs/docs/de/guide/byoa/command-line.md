# Befehlszeile

Mit dem Befehl `byoa` kannst du die Coding-Agenten auf deinem Rechner anzeigen, dich bei ihnen anmelden und sie ausführen. Diese Seite beschreibt die Verwendung im Terminal. Wie du `byoa` in einer Anwendung verwendest, erfährst du unter [Tauri-Integration](/de/guide/byoa/tauri).

## Installation

Lade die ausführbare Datei für deine Plattform aus dem [Release `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0) herunter. Es gibt kein Paket für Homebrew, npm oder einen anderen Paketmanager.

| Plattform            | Datei                    |
| -------------------- | ------------------------ |
| Linux, `amd64`       | `byoa-linux-amd64`       |
| Linux, `arm64`       | `byoa-linux-arm64`       |
| macOS, Intel         | `byoa-darwin-amd64`      |
| macOS, Apple Silicon | `byoa-darwin-arm64`      |
| Windows, `amd64`     | `byoa-windows-amd64.exe` |
| Windows, `arm64`     | `byoa-windows-arm64.exe` |

Unter macOS oder Linux:

1. Lade die Datei und `SHA256SUMS` herunter. Dieses Beispiel gilt für Linux auf `amd64`:

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. Überprüfe die heruntergeladene Datei. Unter Linux:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   Unter macOS:

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   Der Befehl gibt den Dateinamen und `OK` aus.

3. Installiere die Datei in einem Verzeichnis, das in deinem `PATH` enthalten ist:

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. Überprüfe die Installation:

   ```sh
   byoa version
   ```

   Der Befehl gibt `0.1.0` aus.

Unter Windows benennst du die Datei in `byoa.exe` um und verschiebst sie in ein Verzeichnis, das in deinem `PATH` enthalten ist. Die macOS-Dateien sind signiert und notarisiert. Die Windows-Dateien sind nicht signiert, daher kann Windows vor dem ersten Start eine Warnung anzeigen.

Um `byoa` zu aktualisieren, ersetze die Datei durch die eines neueren Releases. Zum Deinstallieren löschst du die Datei. `byoa` speichert weder Einstellungen noch Daten.

## Deine Agenten anzeigen

```sh
byoa status
```

Die Ausgabe enthält eine Zeile für jeden unterstützten Agenten:

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| Status                              | Bedeutung und nächster Schritt                                                                                               |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `ready`                             | Du kannst den Agenten ausführen. Dahinter steht das Konto, der Tarif oder `API key`, sofern der Agent diese Angaben liefert. |
| `logged out`                        | Melde dich mit `byoa login` oder mit dem Befehl in der Zeile an.                                                             |
| `not installed`                     | `byoa` hat das Programm nicht gefunden. [Installiere den Agenten](/de/guide/byoa/agents#install).                            |
| `too old, needs <version> or later` | Aktualisiere den Agenten.                                                                                                    |
| `login state unknown`               | Der Agent hat nicht geantwortet. Starte den Agenten direkt, um den Grund zu erfahren.                                        |

OpenCode hat immer den Status `ready`, weil es Modelle anbietet, die keine Anmeldung erfordern.

Für Skripte verwendest du `byoa status --json`. Der Befehl gibt ein einzelnes JSON-Objekt mit den [Feldern des Protokolls](/de/guide/byoa/protocol#agent-status) aus.

## Anmelden

`byoa` startet den Anmeldevorgang des Agenten. Der Agent speichert die Anmeldedaten und `byoa` liest sie niemals aus.

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- Bei Codex gibt der Befehl die Adresse einer Seite aus. Öffne sie und schließe die Anmeldung auf diesem Rechner ab. Mit `--device-code` gibt der Befehl eine Seitenadresse und einen Code aus, sodass du einen Browser auf einem anderen Rechner verwenden kannst.
- Bei Grok erfolgt die Anmeldung immer mit einem Code.
- Bei Antigravity öffnet der Agent deinen Browser. Der Befehl gibt außerdem die Adresse der Seite aus.
- Bei Claude Code und OpenCode kann `byoa` die Anmeldung nicht starten. Stattdessen gibt es den Befehl des Agenten aus: `claude auth login` oder `opencode auth login`.

Der Befehl wartet, bis du die Anmeldung abgeschlossen hast, und gibt dann beispielsweise `Codex is logged in.` aus. Zum Abbrechen drückst du Strg+C.

So meldest du dich bei Codex, Grok oder Antigravity ab:

```sh
byoa logout codex
```

**Warnung:** Die Abmeldung gilt für den installierten Agenten, nicht nur für `byoa`. Der Agent ist danach in deinem Terminal und in allen anderen Anwendungen abgemeldet.

## Einen Prompt ausführen {#run-a-prompt}

Wechsle in dein Projektverzeichnis und übergib den Prompt als Argument:

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

Ohne `--agent` verwendet `byoa` Codex. Die Antwort wird auf stdout ausgegeben. Die Aktionen, Fragen und die Sitzungs-ID werden auf stderr ausgegeben:

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

Gib die Nummer einer Option ein und drücke die Eingabetaste. Die Optionen kommen vom Agenten und können unterschiedlich sein.

Um die Ausführung abzubrechen, drücke Strg+C. Änderungen, die der Agent bereits vorgenommen hat, bleiben in deinen Dateien erhalten.

### Eine Unterhaltung fortsetzen

Gib die Sitzungs-ID der vorherigen Ausführung an. Verwende denselben Agenten und dasselbe Verzeichnis:

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

Bei jeder Ausführung wird das Standardmodell des Agenten verwendet, sofern du nicht `--model` angibst. Das Modell der vorherigen Ausführung wird nicht übernommen.

### In einem Skript verwenden

Um den Prompt aus einer Datei oder einer Pipe zu lesen, gib `-` als Prompt an:

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

`byoa` kann keine Fragen stellen, wenn stdin oder stderr kein Terminal ist oder wenn stdin den Prompt enthält. In diesem Fall lehnt es jede Berechtigungsanfrage ab und gibt Folgendes aus:

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

Die Ausführung kann auch nach einer abgelehnten Aktion mit dem Exit-Code 0 enden, weil der Agent ohne diese Aktion fortfahren kann. Überprüfe die Antwort.

Damit der Agent ohne Rückfragen handeln kann, füge `--auto-approve` hinzu.

**Warnung:** Mit `--auto-approve` kann der Agent alle Befehle ausführen und alle Dateien ändern, für die dein Benutzerkonto die entsprechenden Berechtigungen hat. Bei Codex wird dadurch auch die Sandbox von Codex deaktiviert. Verwende diese Option nur in einer virtuellen Maschine oder einem Container ohne wichtige Daten.

Die Ausführung endet mit dem Exit-Code 1, wenn sie fehlschlägt, das Modell die Anfrage ablehnt oder der Agent sein eigenes Limit erreicht und deshalb stoppt. Siehe [alle Exit-Codes](/de/guide/byoa/command-reference#exit-codes).

## Nächste Schritte

- [Unterstützte Agenten](/de/guide/byoa/agents) beschreibt die Unterschiede zwischen den Agenten.
- Die [Befehlsreferenz](/de/guide/byoa/command-reference) listet alle Flags auf.
