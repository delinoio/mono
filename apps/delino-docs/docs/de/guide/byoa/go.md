# Go-Pakete

Ein Go-Programm kann die Agenten direkt ausführen, ohne den Befehl `byoa` zu verwenden. Die Pakete befinden sich im Modul `github.com/delinoio/mono`.

| Paket                                            | Inhalt                                                                                |
| ------------------------------------------------ | ------------------------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | Die Schnittstelle `Driver`, der Typ `Execution` für eine Ausführung und der Fehlertyp |
| `github.com/delinoio/mono/go/byoa/codex`         | Der Treiber für Codex                                                                 |
| `github.com/delinoio/mono/go/byoa/claude`        | Der Treiber für Claude Code                                                           |
| `github.com/delinoio/mono/go/byoa/acp`           | Die Treiber für Grok Build, Antigravity CLI und OpenCode                              |
| `github.com/delinoio/mono/go/byoa/serve`         | Der Protokollserver und seine Richtlinie                                              |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | Die Nachrichten mit dem Paketnamen `byoav1`                                           |

## Installation

Das Modul hat kein Versions-Tag, das Go verwenden kann. Verwenden Sie den Commit eines Releases. Dies ist der Commit von `byoa@0.3.2`:

```sh
go get github.com/delinoio/mono/go/byoa/claude@46f9caaa01c29c64052b8c560be0f93e418ba8a5
```

Sie benötigen Go 1.26.1 oder höher. Die Pakete können sich in einem späteren Commit ohne Vorankündigung ändern. Lesen Sie daher vor einem Update die Änderungen durch.

## Einen Agenten ausführen

Dieses Programm führt einen einzelnen Prompt mit Claude Code im aktuellen Verzeichnis aus, gibt die Antwort aus und lehnt jede Berechtigungsanfrage ab:

```go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/claude"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, agent.ProtoError(err).GetCode(), err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	directory, err := os.Getwd()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	driver := claude.New("", log)
	defer driver.Close()

	var execution *agent.Execution
	execution = agent.NewExecution(driver, agent.RunRequest{
		Prompt:    "Explain this repository",
		Directory: directory,
	}, func(event *byoav1.RunEvent) {
		if chunk := event.GetMessageChunk(); chunk != nil {
			fmt.Print(chunk.GetText())
		}
		if request := event.GetPermissionRequest(); request != nil {
			go reject(execution, request)
		}
	})
	outcome, err := execution.Run(ctx)
	if err != nil {
		return err
	}
	fmt.Println("\n" + outcome.String())
	return nil
}

func reject(execution *agent.Execution, request *byoav1.PermissionRequest) {
	for _, option := range request.GetOptions() {
		if option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
			_ = execution.Answer(request.GetPermissionRequestId(), option.GetOptionId())
			return
		}
	}
}
```

- Das erste Argument von `claude.New` ist der absolute Pfad zur ausführbaren Datei. Ist es leer, [sucht der Treiber nach dem Programm](/de/guide/byoa/agents#search).
- Die anderen Treiber sind `codex.New`, `acp.NewGrok`, `acp.NewAntigravity` und `acp.NewOpenCode`. Sie haben dieselben Argumente.
- Die Ereignisfunktion empfängt die Ereignisse einzeln und der Reihe nach. Sie darf keine Methoden von `Execution` aufrufen. Deshalb beantwortet das Beispiel die Anfragen in einer anderen Goroutine.
- Brechen Sie den Kontext ab, um die Ausführung zu stoppen. `Run` gibt dann `context.Canceled` zurück.
- Rufen Sie `Close` für den Treiber auf, wenn Sie ihn nicht mehr benötigen. Dadurch werden die Prozesse des Agenten beendet.

## RunRequest

| Feld                        | Bedeutung                                                                                                                 |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `Prompt`                    | Der Prompt.                                                                                                               |
| `Directory`                 | Ein absoluter Pfad ohne symbolische Links. Verwenden Sie für einen vom Benutzer angegebenen Pfad `filepath.EvalSymlinks`. |
| `AutoApprove`               | Der Agent handelt ohne Rückfragen.                                                                                        |
| `AllowCodexPersistentRules` | Bietet Optionen zur dauerhaften Genehmigung von Codex-Befehlspräfixen an. Der Standardwert ist `false`.                   |
| `SessionID`                 | Setzt eine Sitzung fort. Ein leerer Wert startet eine neue Sitzung.                                                       |
| `Model`                     | Das Modell des Agenten. Ein leerer Wert wählt das Standardmodell aus.                                                     |

**Warnung:** Die Treiber prüfen keine Richtlinien. Ihr Programm muss entscheiden, welche Verzeichnisse es zulässt. Wenn eine Sitzungs-ID oder ein Modell von außen stammt, prüfen Sie die Sitzungs-ID mit `agent.ValidSessionID` und das Modell mit `agent.ValidIdentifier`, da beide als Argumente an den Agenten übergeben werden.

## Status und Anmeldung

- `driver.Status(ctx)` gibt den [Status des Agenten](/de/guide/byoa/protocol#agent-status) zurück.
- `driver.Login(ctx, method, progress)` startet die Anmeldung des Agenten und wartet, bis sie abgeschlossen ist. Die Funktion `progress` empfängt die Seite oder den Code, die bzw. den Sie dem Benutzer anzeigen. Die Treiber für Claude Code und OpenCode geben einen Fehler zurück, da sich der Benutzer über den Agenten selbst anmeldet.
- `driver.Logout(ctx)` meldet den Agenten für alle Programme ab.

## Fehler

Ein Treiberfehler ist vom Typ `*agent.Error` mit den Feldern `Code`, `Message` und `RetryTime`. `agent.ProtoError(err)` wandelt jeden Fehler in den Fehlermeldungstyp des Protokolls um und blendet den Text unbekannter Fehler aus. Siehe [alle Fehlercodes](/de/guide/byoa/troubleshooting#error-codes).

## Nächste Schritte

- [Ausführungen und Berechtigungen](/de/guide/byoa/runs) beschreibt das Verhalten einer Ausführung.
- [Protokoll und Transporte](/de/guide/byoa/protocol) beschreibt die Ereignisse.
