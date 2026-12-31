# Go-SDK

Mit dem Go-Paket `github.com/delinoio/mono/go/sandrun` nutzen Sie [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions) aus einem Go-Programm heraus. Es bietet dieselben Funktionen wie die CLI: eine Sitzung erstellen, warten, Dateien kopieren, Befehle ausführen und Ergebnisse herunterladen.

In dieser Version gibt es kein npm-Paket für SandRun.

## Installation

Sie benötigen Go 1.26.1 oder höher.

```sh
go get github.com/delinoio/mono/go/sandrun
```

Das Paket hat keine Versions-Tags. `go get` wählt den neuesten Commit aus und trägt dessen genaue Version in Ihre `go.mod` ein, zum Beispiel `v0.0.0-20261225032732-2846e2f89c48`. Ihr Build bleibt unverändert, bis Sie `go get` erneut ausführen. Ein neuerer Commit kann inkompatible Änderungen enthalten. Testen Sie Ihr Programm daher nach einem Update.

`Sync` benötigt außerdem `git` auf dem Computer, auf dem das Programm ausgeführt wird.

## Zugangsdaten

Setzen Sie `APIKey` auf einen [persönlichen API-Schlüssel](/de/guide/sandrun/organization). Der Schlüssel gilt für Entwicklungssitzungen in einer einzigen Organisation. Die anderen Dienste des Clients, etwa der Dienst für Runner-Profile, lehnen ihn mit `permission_denied` ab.

## Beispiel

Dieses Programm erstellt eine Sitzung mit dem Profil `linux-dev`, kopiert das aktuelle Verzeichnis, führt die Tests aus und lädt das Verzeichnis `dist` herunter. Es liest den Schlüssel und die Organisations-ID aus den Umgebungsvariablen.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	org := os.Getenv("SANDRUN_ORG")
	client, err := sandrun.New(sandrun.Options{APIKey: os.Getenv("SANDRUN_API_KEY")})
	if err != nil {
		return err
	}

	profileID := ""
	for p, err := range client.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}) {
		if err != nil {
			return err
		}
		if p.GetName() == "linux-dev" {
			profileID = p.GetRunnerProfileId()
		}
	}
	if profileID == "" {
		return fmt.Errorf("no dev session profile has the name linux-dev")
	}

	created, err := client.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId:  org,
		RunnerProfileId: profileID,
		Label:           "go-sdk",
	}))
	if err != nil {
		return err
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	defer client.DevSessions().DeleteDevSession(context.WithoutCancel(ctx), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: org,
		DevSessionId:   id,
	}))

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	session, err := client.WaitDevSession(waitCtx, sandrun.WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if err != nil {
		return err
	}
	if session.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return fmt.Errorf("the session ended: %s", session.GetEndReason())
	}

	if _, err := client.Sync(ctx, sandrun.SyncParams{OrganizationID: org, DevSessionID: id, LocalDir: "."}); err != nil {
		return err
	}

	result, err := client.Exec(ctx, sandrun.ExecParams{
		OrganizationID: org,
		DevSessionID:   id,
		Command:        []string{"make", "test"},
		OnEvent: func(event sandrun.ExecEvent) error {
			switch event.Kind {
			case sandrun.ExecEventStdout:
				_, err := os.Stdout.Write(event.Data)
				return err
			case sandrun.ExecEventStderr:
				_, err := os.Stderr.Write(event.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the tests did not pass: %s", result.Kind)
	}

	_, err = client.Download(ctx, sandrun.DownloadParams{OrganizationID: org, DevSessionID: id, GuestPath: "dist", LocalPath: "dist-linux"})
	return err
}
```

Führen Sie `go mod tidy` aus, nachdem Sie die Importe hinzugefügt haben.

## Funktionen

| Funktion                                                | Verwendung                                                                                                                                                  |
| ------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | Erstellt einen Client. Setzen Sie `APIKey`. `Logger` akzeptiert einen `slog`-Logger für Debugmeldungen.                                                     |
| `client.DevSessions()`                                  | Gibt den generierten Client mit allen Aufrufen für Entwicklungssitzungen zurück, zum Beispiel `CreateDevSession` und `DeleteDevSession`                     |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | Durchlaufen alle Seiten einer Liste                                                                                                                         |
| `client.WaitDevSession`                                 | Wartet, bis die Sitzung läuft oder endet. Fragt den Status alle 2 Sekunden ab, sofern Sie `Interval` nicht festlegen. Legen Sie im Kontext eine Frist fest. |
| `client.Sync`                                           | Kopiert einen Git-Arbeitsbaum in den Arbeitsbereich                                                                                                         |
| `client.Exec`                                           | Führt einen Befehl aus, sendet die Ausgabe an `OnEvent` und gibt das Ergebnis zurück                                                                        |
| `client.AttachExec`                                     | Setzt das Lesen der Befehlsausgabe ab den angegebenen Positionen fort                                                                                       |
| `client.Download`                                       | Kopiert eine Datei oder ein Verzeichnis an einen lokalen Pfad und ersetzt dabei den lokalen Pfad                                                            |

Die [Paketdokumentation](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun) führt alle Typen und Felder auf.

## Ergebnisse und Fehler

- `Exec` gibt nur dann einen Fehler zurück, wenn die Funktion das Ergebnis nicht abrufen kann. Ein fehlgeschlagener Befehl löst keinen Fehler aus. Prüfen Sie daher `Kind` und `ExitCode` im Ergebnis.
- `ExecResult.Incomplete` ist wahr, wenn ein Teil der Ausgabe verloren gegangen ist.
- Wenn die Verbindung abbricht, stellt `Exec` sie wieder her und fährt an der richtigen Position fort. Ist das nicht möglich, gibt die Funktion einen Fehler vom Typ `*sandrun.ExecStreamError` mit der `ExecID` und den Positionen für `AttachExec` zurück. Der Befehl kann in der Sitzung weiterhin laufen.
- Fehler vom Server haben einen Code. Lesen Sie ihn mit `connect.CodeOf(err)` aus, zum Beispiel `connect.CodeFailedPrecondition` für eine Sitzung, die nicht läuft.
- `sandrun.ErrSyncLocked` und `sandrun.ErrNotGitWorkTree` kennzeichnen häufige Fehler bei `Sync`. `*sandrun.LimitError` listet Dateien auf, die zu groß sind.
- Um `CreateDevSession` nach einem unklaren Ergebnis zu wiederholen, setzen Sie `ClientRequestId` schon beim ersten Aufruf auf eine UUID v7 und verwenden Sie sie mit demselben Profil und derselben Bezeichnung erneut. Die Wiederholung gibt die erste Sitzung zurück, statt eine weitere zu erstellen.

Wenn der Kontext endet, hört `Exec` auf, die Ausgabe zu lesen, aber der Befehl läuft in der Sitzung weiter. Setzen Sie `Timeout`, um den Befehl zu stoppen, oder löschen Sie die Sitzung.

## Nächste Schritte

- Unter [Entwicklungssitzungen](/de/guide/sandrun/dev-sessions) finden Sie die Regeln und Beschränkungen für Dateien und Befehle.
