# Go SDK

Mit dem Go SDK kann ein Go-Programm dasselbe wie die CLI: Sandboxes erstellen, Befehle ausführen, Dateien kopieren und Informationen zu Geräten und Snapshots lesen. Das SDK steht unter der Apache License 2.0.

Im Quellcode-Repository gibt es ein TypeScript SDK, das in dieser Version jedoch nicht auf npm veröffentlicht ist.

## Installation {#install}

Sie benötigen Go 1.26.1 oder höher.

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

Das SDK hat keine Versions-Tags. `go get` wählt den neuesten Commit des Repositorys aus und trägt ihn als Version wie `v0.0.0-<date>-<commit>` in `go.mod` ein. Spätere Builds verwenden denselben Commit. Führen Sie `go get` erneut aus, um das SDK zu aktualisieren, und testen Sie Ihr Programm nach jeder Aktualisierung. Das SDK garantiert keine stabile Schnittstelle zwischen Commits.

## Client erstellen {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

Ohne Optionen liest der Client den API-Schlüssel aus `OWNSAND_API_KEY` und die Organisations-ID aus `OWNSAND_ORG`. `New` gibt ohne Zugangsdaten `ownsand.ErrNoCredential` zurück, während Aufrufe, die eine Organisation erfordern, `ownsand.ErrNoOrganization` zurückgeben.

| Option           | Standardwert                    | Bedeutung                                                                 |
| ---------------- | ------------------------------- | ------------------------------------------------------------------------- |
| `APIKey`         | `OWNSAND_API_KEY`               | API-Schlüssel der Organisation oder persönlicher                          |
| `OrganizationID` | `OWNSAND_ORG`                   | Organisation für alle Aufrufe                                             |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`, `TransportPeerToPeer` oder `TransportRelay`              |
| `Logger`         | keine Protokollierung           | `*slog.Logger`. Er erhält niemals Zugangsdaten, Befehle oder Dateiinhalte |
| `HTTPClient`     | Client des SDK                  | Ihr eigener `*http.Client`                                                |
| `BaseURL`        | `https://ownsand.api.delino.io` | Adresse der OwnSand-API                                                   |

Ein Client kann sicher parallel verwendet werden. Erstellen Sie einen Client für Ihr Programm.

Das SDK liest `OWNSAND_TRANSPORT` nicht aus. Das tut nur die CLI.

## Vollständiges Beispiel {#example}

Dieses Programm erstellt eine Sandbox, schreibt eine Datei, führt einen Befehl aus und löscht die Sandbox. Es benötigt ein Gerät mit einem Linux-Basis-Image.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	client, err := ownsand.New(ownsand.Options{})
	if err != nil {
		return err
	}

	sb, err := client.CreateSandbox(ctx, ownsand.CreateSandboxParams{
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX,
		Resources: ownsand.Resources{VCPUCount: 2, MemoryMiB: 2048, DiskGiB: 10},
		IdleTTL:   30 * time.Minute,
		MaxTTL:    8 * time.Hour,
		Labels:    map[string]string{"purpose": "example"},
	})
	if err != nil {
		return err
	}
	defer sb.Close()
	defer func() {
		if _, err := sb.Delete(context.WithoutCancel(ctx)); err != nil {
			log.Printf("delete sandbox %s: %v", sb.ID(), err)
		}
	}()

	info, err := sb.WaitStable(ctx)
	if err != nil {
		return err
	}
	if info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return fmt.Errorf("sandbox is %s (%s)", info.GetState(), info.GetEndReason())
	}

	if _, err := sb.WriteFile(ctx, "/tmp/notes.txt", strings.NewReader("hello\n"), ownsand.WriteOptions{Mode: 0o600}); err != nil {
		return err
	}
	result, err := sb.Exec(ctx, ownsand.ExecParams{
		Command: []string{"/bin/sh", "-c", "cat /tmp/notes.txt; uname -m"},
		Timeout: time.Minute,
		OnEvent: func(ev ownsand.ExecEvent) error {
			switch ev.Kind {
			case ownsand.ExecEventStdout:
				_, err := os.Stdout.Write(ev.Data)
				return err
			case ownsand.ExecEventStderr:
				_, err := os.Stderr.Write(ev.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.Kind != ownsand.ExecResultExited || result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the command did not succeed: %+v", result)
	}
	return nil
}
```

Speichern Sie das Programm als `main.go`. Setzen Sie anschließend `OWNSAND_API_KEY` und `OWNSAND_ORG` und führen Sie Folgendes aus:

```sh
go mod tidy
go run .
```

Das Programm gibt `hello` und die Architektur der Sandbox aus.

## Sandboxes {#sandboxes}

`CreateSandbox` prüft die Parameter, sendet die Anfrage und gibt ein Handle zurück. Geht die Antwort im Netzwerk verloren, wiederholt die Methode die Anfrage bis zu 60 Sekunden lang mit derselben Anfrage-ID, sodass keine zweite Sandbox erstellt wird.

- Rufen Sie `WaitStable` auf, bevor Sie die Sandbox verwenden. Die Methode kehrt zurück, sobald die Sandbox läuft, pausiert ist, fehlgeschlagen ist oder gelöscht wurde. Sie hat kein eigenes Zeitlimit. Verwenden Sie daher einen Kontext mit einer Frist.
- Ohne `MaxTTL` oder mit dem Wert 0 hat die Sandbox [keine maximale Lebensdauer](/de/guide/ownsand/sandboxes#no-maximum-ttl). `IdleTTL` ist immer erforderlich.
- Vergleichen Sie den Zustand immer mit `SANDBOX_STATE_RUNNING`. `WaitStable` gibt für eine fehlgeschlagene Sandbox keinen Fehler zurück.
- Legen Sie `Priority` und `MaxQueueWait` in `CreateSandboxParams` fest, um Anfragen in die Warteschlange zu stellen, wenn Kapazität vorübergehend nicht verfügbar ist. Rufen Sie `CreateSandboxParams.WarmPoolRequest` auf, um eine passende `CreateWarmPoolRequest` zu erstellen.
- `client.Sandbox("", sandboxID)` gibt `(*Sandbox, error)` für eine bereits vorhandene Sandbox zurück.
- `Pause`, `Resume`, `Snapshot`, `Get` und `Delete` sind Methoden des Handles.
- `Close` schließt die Verbindung zum Gerät. Die Methode löscht weder die Sandbox noch beendet sie Befehle.

Ein Handle kann mehrere Befehle und Dateioperationen gleichzeitig ausführen.

## Befehle {#commands}

`Exec` kehrt zurück, wenn der Befehl beendet ist. `OnEvent` empfängt die Ausgabe während der Ausführung des Befehls.

| `result.Kind`            | Bedeutung                                                                                    |
| ------------------------ | -------------------------------------------------------------------------------------------- |
| `ExecResultExited`       | Der Befehl wurde beendet. Lesen Sie `ExitCode` oder `Signal` sowie `TimedOut` aus            |
| `ExecResultFailed`       | Der Befehl konnte nicht gestartet werden. Lesen Sie `FailureReason` und `FailureMessage` aus |
| `ExecResultSandboxEnded` | Die Sandbox wurde zuerst beendet. Lesen Sie `EndReason` aus                                  |

- Ein Exitcode ungleich 0 ist ein Ergebnis, kein Fehler.
- Wenn `Incomplete` wahr ist, ging ein Teil der Ausgabe verloren.
- Wenn Sie den Kontext abbrechen oder `OnEvent` einen Fehler zurückgibt, endet `Exec`, aber der Befehl läuft in der Sandbox weiter. Verwenden Sie `Timeout`, um einen Befehl zu beenden.
- Ist die Sandbox pausiert, wartet `Exec`, bis sie fortgesetzt wird, Ihr Kontext endet oder die Sandbox beendet wird. Dasselbe gilt für `AttachExec` bei einem noch nicht beendeten Befehl. Setzen Sie `OnPaused`, um zu erfahren, wann das Warten beginnt.

Um einen Befehl von einem anderen Prozess aus fortzusetzen, setzen Sie `ExecID` auf eine UUID der Version 7 und speichern Sie diese. Rufen Sie dann `AttachExec` mit dieser ID und der Anzahl der bereits empfangenen Bytes auf. Das Gerät speichert das Ergebnis und die letzten 8 MiB jedes Ausgabestreams für 10 Minuten nach Ende des Befehls.

## Dateien {#files}

| Methode          | Zweck                                                                                                                         |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `WriteFile`      | Den Inhalt eines `io.Reader` in eine Datei schreiben. `WriteOptions.Mode` legt die Berechtigungen fest (Standardwert: `0644`) |
| `WriteFileBytes` | Ein `[]byte` in eine Datei schreiben                                                                                          |
| `ReadFile`       | Eine Datei in einen `io.Writer` einlesen und ihre Größe zurückgeben                                                           |
| `ReadFileBytes`  | Eine Datei in den Arbeitsspeicher einlesen                                                                                    |
| `ReadFileFrom`   | Eine Datei ab einem Offset (`FileReadParams`) streamen, mit Unterstützung für fortsetzbares Lesen                             |
| `OpenFileWrite`  | Ein blockbasiertes `*FileWrite`-Handle (`FileWriteParams`) für fortsetzbares Streaming-Schreiben öffnen                       |

Für Pfade gelten dieselben Regeln wie für [die CLI](/de/guide/ownsand/commands-and-files#copy-files).

## Weitere Ressourcen {#services}

Der Client bietet auch Zugriff auf die einzelnen Gruppen von API-Aufrufen. Die Anfragen und Antworten befinden sich im Paket `github.com/delinoio/mono/protos/delino/ownsand/v1`.

| Methode                  | Ressourcen                                          | API-Schlüssel       |
| ------------------------ | --------------------------------------------------- | ------------------- |
| `client.Sandboxes()`     | Sandboxes                                           | Ja                  |
| `client.WarmPools()`     | Warm-Pools                                          | Ja                  |
| `client.Snapshots()`     | Snapshots und Vorlagen                              | Ja                  |
| `client.Devices()`       | Geräte und Versionsrichtlinie für den Agenten       | Nur Lesezugriff     |
| `client.Billing()`       | Abrechnungsstatus                                   | Nur `GetStatus`     |
| `client.Organizations()` | Organisationen                                      | Nein (nur Benutzer) |
| `client.APIKeys()`       | API-Schlüssel der Organisation                      | Nein (nur Benutzer) |
| `client.DataPath()`      | Eigene Datenpfad-Signalisierung und Relay-Steuerung | Ja                  |

Dieses Beispiel liest alle Seiten der Geräteliste aus:

```go
var pageToken string
for {
	res, err := client.Devices().List(ctx, &ownsandv1.ListDevicesRequest{PageToken: pageToken})
	if err != nil {
		return err
	}
	for _, d := range res.GetDevices() {
		fmt.Println(d.GetDeviceId(), d.GetName(), d.GetState())
	}
	if pageToken = res.GetNextPageToken(); pageToken == "" {
		break
	}
}
```

## Fehler {#errors}

API-Fehler sind Connect-Fehler. Lesen Sie ihren Code mit `connect.CodeOf` aus dem Paket `connectrpc.com/connect` aus.

```go
var dp *ownsand.DataPathError
switch {
case ownsand.IsBillingError(err):
	// Billing blocks the call. A person must correct it.
case errors.As(err, &dp):
	// The connection to the sandbox failed. The command may have run.
case connect.CodeOf(err) == connect.CodeUnavailable:
	// Temporary: no device is free, or the device is offline. Try again later.
default:
	// The same request would fail again.
}
```

- `validate.IsValidationError(err)` aus dem Paket `github.com/delinoio/mono/go/ownsand/validate` gibt bei einem ungültigen Parameter true zurück. In diesem Fall hat das SDK keine Anfrage gesendet.
- Prüfen Sie nach einem `DataPathError` zuerst die Lage, bevor Sie einen Befehl erneut ausführen. Wenn `OutcomeUnknown` wahr ist, kann das SDK nicht feststellen, ob der Befehl beendet wurde.
- Unter [Fehlerbehebung](/de/guide/ownsand/troubleshooting) finden Sie Erklärungen zu den Meldungen.

## Nächste Schritte

- [Befehle und Dateien](/de/guide/ownsand/commands-and-files): Verhalten und Einschränkungen von Befehlen.
- [Netzwerk](/de/guide/ownsand/networking): Direktverbindungen und das Relay.
