# Befehlsreferenz

Diese Seite listet die Befehle, Optionen, Exitcodes und Umgebungsvariablen von `byoa` auf. Informationen zu den gängigen Aufgaben finden Sie unter [Befehlszeile](/de/guide/byoa/command-line).

`byoa <command> --help` zeigt die Optionen eines Befehls an. Optionen können vor oder nach den Argumenten stehen. `--flag value` und `--flag=value` sind gleichwertig. Nach `--` wird alles als Argument behandelt.

Die Agentennamen sind `codex`, `claude-code`, `grok`, `antigravity` und `opencode`.

## Optionen für alle Befehle

Diese Optionen funktionieren mit `status`, `login`, `logout`, `run` und `serve`:

| Option                        | Standardwert                          | Zweck                                                                                                                          |
| ----------------------------- | ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `--agent-path <agent>=<path>` | [Suche](/de/guide/byoa/agents#search) | Verwendet diese ausführbare Datei für den Agenten. Der Pfad muss absolut sein. Wiederholen Sie die Option für weitere Agenten. |
| `--log-level <level>`         | `warn`, bei `serve` hingegen `info`   | Die Protokollstufe für die Ausgabe auf stderr: `debug`, `info`, `warn` oder `error`.                                           |

## byoa status

```sh
byoa status [--json]
```

Gibt für jeden Agenten eine Zeile mit Name, Version und Status aus.

| Option   | Standardwert | Zweck                                                                                        |
| -------- | ------------ | -------------------------------------------------------------------------------------------- |
| `--json` | Aus          | Gibt ein JSON-Objekt mit dem [Status der Agenten](/de/guide/byoa/protocol#agent-status) aus. |

Der Exitcode ist auch dann 0, wenn kein Agent bereit ist.

## byoa login

```sh
byoa login [--device-code] <agent>
```

Startet die Anmeldung des Agenten, gibt die Anmeldeseite oder den Code auf stderr aus und wartet, bis die Anmeldung abgeschlossen ist.

| Option          | Standardwert                          | Zweck                                                                            |
| --------------- | ------------------------------------- | -------------------------------------------------------------------------------- |
| `--device-code` | Aus. Grok verwendet immer einen Code. | Meldet den Agenten mit einem Einmalcode an. Funktioniert mit `codex` und `grok`. |

Bei `claude-code` und `opencode` schlägt der Befehl fehl und gibt den Anmeldebefehl des Agenten aus.

## byoa logout

```sh
byoa logout <agent>
```

Meldet den Agenten für alle Programme ab, die dieselbe Installation verwenden. Funktioniert mit `codex`, `grok` und `antigravity`. Der Befehl fragt nicht nach einer Bestätigung.

## byoa run

```sh
byoa run [flags] <prompt>
```

Führt eine Gesprächsrunde aus. Die Antwort wird auf stdout ausgegeben, alles andere auf stderr. Mehrere Argumente werden durch Leerzeichen getrennt zu einem Prompt zusammengefügt. Beim Prompt `-` wird stdin bis zum Ende gelesen.

| Option                           | Standardwert                 | Zweck                                                 |
| -------------------------------- | ---------------------------- | ----------------------------------------------------- |
| `--agent`                        | `codex`                      | Der Agent.                                            |
| `--dir`                          | Das aktuelle Verzeichnis     | Das Arbeitsverzeichnis. Der Pfad kann relativ sein.   |
| `--model`                        | Der Standardwert des Agenten | Der Modellname des Agenten.                           |
| `--session`                      | Eine neue Sitzung            | Setzt die Sitzung mit dieser ID fort.                 |
| `--auto-approve`                 | Aus                          | Lässt den Agenten ohne Rückfrage handeln.             |
| `--allow-codex-persistent-rules` | Deaktiviert                  | Bietet dauerhafte Genehmigungen für Codex-Befehle an. |
| `--no-color`                     | Aus                          | Deaktiviert die Farbausgabe.                          |

`byoa` fragt nur dann nach einer Berechtigung, wenn stdin und stderr Terminals sind und stdin nicht den Prompt enthält. Andernfalls lehnt es die Anfrage ab. Wenn der Agent keine Möglichkeit bietet, die Anfrage abzulehnen, bricht `byoa` die Ausführung mit einem Fehler ab.

Mit `--allow-codex-persistent-rules` können Sie das vollständige Befehlspräfix genehmigen, das in der Option angezeigt wird. Codex speichert die Genehmigung dauerhaft für alle seine Sitzungen und Projekte, auch für passende Befehle mit zusätzlichen Argumenten.

`byoa` entfernt vor der Ausgabe Steuerzeichen aus dem Text eines Agenten. Wenn eine Beschreibung mehrere Zeilen umfasst, beginnt jede weitere Zeile mit `|`.

## byoa serve

```sh
byoa serve --stdio [flags]
```

Stellt einer Anwendung das [Protokoll](/de/guide/byoa/protocol) über stdin und stdout bereit, bis stdin geschlossen wird.

| Option                           | Standardwert                              | Zweck                                                                                                                                                        |
| -------------------------------- | ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--stdio`                        | Erforderlich                              | Verwendet stdin und stdout.                                                                                                                                  |
| `--allow-dir <directory>`        | Keiner. Es kann keine Ausführung starten. | Erlaubt Ausführungen in diesem Verzeichnis und seinen Unterverzeichnissen. Der Pfad muss absolut sein. Wiederholen Sie die Option für weitere Verzeichnisse. |
| `--allow-auto-approve`           | Aus                                       | Erlaubt Ausführungen, bei denen der Agent ohne Rückfrage handelt.                                                                                            |
| `--allow-codex-persistent-rules` | Deaktiviert                               | Erlaubt es Benutzern, Codex-Befehlspräfixe dauerhaft zu genehmigen.                                                                                          |
| `--deny-codex-persistent-rules`  | Deaktiviert                               | Lässt dauerhafte Codex-Genehmigungen deaktiviert und setzt eine ausführbare Datei voraus, die diese Option unterstützt.                                      |

Eine ältere ausführbare Datei weist beide Optionen jeweils vor der Verarbeitung von Anfragen zurück. Wählen Sie eine der beiden Optionen, wenn Sie die Richtlinie der Hostanwendung festlegen. Wenn Sie beide angeben, meldet der Befehl einen Bedienungsfehler.

## byoa version

```sh
byoa version
```

Gibt nur die Version aus, zum Beispiel `0.2.6`. `byoa --version` bewirkt dasselbe.

## Exitcodes {#exit-codes}

| Code | Bedeutung                                                                                                                                                                                         |
| ---- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0    | Der Befehl war erfolgreich.                                                                                                                                                                       |
| 1    | Der Befehl ist fehlgeschlagen. Bei `run` umfasst dies auch eine verweigerte Anfrage, das Erreichen eines agenteneigenen Limits und eine Gesprächsrunde, die nach einer abgelehnten Aktion endete. |
| 2    | Die Argumente sind ungültig, zum Beispiel ein unbekannter Agentenname.                                                                                                                            |
| 130  | Sie haben den Befehl abgebrochen, zum Beispiel mit Strg+C.                                                                                                                                        |

Beim ersten Drücken von Strg+C wird zuerst der Agent und dann `byoa` beendet. Beim zweiten Drücken wird `byoa` sofort beendet.

## Umgebungsvariablen

| Variable   | Wirkung                                                                     |
| ---------- | --------------------------------------------------------------------------- |
| `NO_COLOR` | Wenn die Variable nicht leer ist, gibt `byoa run` keinen farbigen Text aus. |
| `PATH`     | Hier sucht `byoa` zuerst nach den Agenten.                                  |

`byoa` hat keine Konfigurationsdatei und keine eigenen Variablen. Es gibt seine gesamte Umgebung an den Agenten weiter, sodass eine Variable des Agenten wie `ANTHROPIC_API_KEY` auch bei einer Ausführung funktioniert. Es ergänzt `PATH` um das Verzeichnis des Agenten und die [üblichen Installationsverzeichnisse](/de/guide/byoa/agents#search).

BYOA setzt für [OpenCode](/de/guide/byoa/agents#opencode) die Variable `OPENCODE_PERMISSION` oder `OPENCODE_CONFIG_CONTENT`.
