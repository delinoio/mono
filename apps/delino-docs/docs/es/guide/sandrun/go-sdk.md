# SDK de Go

El paquete de Go `github.com/delinoio/mono/go/sandrun` permite usar [sesiones de desarrollo](/es/guide/sandrun/dev-sessions) desde un programa en Go. Ofrece las mismas funciones que la CLI: crear una sesión, esperar, copiar archivos, ejecutar comandos y descargar resultados.

En esta versión no hay ningún paquete npm para SandRun.

## Instalación

Necesita Go 1.26.1 o posterior.

```sh
go get github.com/delinoio/mono/go/sandrun
```

El paquete no tiene etiquetas de versión. `go get` selecciona el commit más reciente y escribe su versión exacta en su archivo `go.mod`, por ejemplo, `v0.0.0-20261225032732-2846e2f89c48`. La compilación no cambia hasta que usted vuelva a ejecutar `go get`. Un commit más reciente puede incluir cambios incompatibles, así que pruebe su programa después de cada actualización.

`Sync` también requiere que `git` esté instalado en el equipo que ejecuta el programa.

## Credenciales

Asigne una [clave de API personal](/es/guide/sandrun/organization) a `APIKey`. La clave sirve para las sesiones de desarrollo de una sola organización. Los demás servicios del cliente, por ejemplo, el de perfiles de ejecutor, la rechazan con el código `permission_denied`.

## Ejemplo

Este programa crea una sesión con el perfil `linux-dev`, copia el directorio actual, ejecuta las pruebas y descarga el directorio `dist`. Lee la clave y el ID de la organización de las variables de entorno.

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

Ejecute `go mod tidy` después de añadir las importaciones.

## Funciones

| Función                                                 | Uso                                                                                                                                                                             |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | Crea un cliente. Configure `APIKey`. `Logger` acepta un registrador de `slog` para los mensajes de depuración.                                                                  |
| `client.DevSessions()`                                  | Devuelve el cliente generado con todas las llamadas para las sesiones de desarrollo, por ejemplo, `CreateDevSession` y `DeleteDevSession`                                       |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | Recorren todas las páginas de una lista                                                                                                                                         |
| `client.WaitDevSession`                                 | Espera hasta que la sesión esté en ejecución o finalice. Consulta el estado cada 2 segundos, a menos que usted configure `Interval`. Establezca un plazo límite en el contexto. |
| `client.Sync`                                           | Copia un árbol de trabajo de Git en el espacio de trabajo                                                                                                                       |
| `client.Exec`                                           | Ejecuta un comando, envía la salida a `OnEvent` y devuelve el resultado                                                                                                         |
| `client.AttachExec`                                     | Reanuda la lectura de la salida de un comando a partir de las posiciones indicadas                                                                                              |
| `client.Download`                                       | Copia un archivo o directorio en una ruta local y reemplaza el contenido de esa ruta                                                                                            |

La [documentación del paquete](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun) enumera todos los tipos y campos.

## Resultados y errores

- `Exec` solo devuelve un error cuando no puede obtener el resultado. Un comando que falla no produce ningún error, así que compruebe los campos `Kind` y `ExitCode` del resultado.
- `ExecResult.Incomplete` es verdadero cuando se ha perdido parte de la salida.
- Si se interrumpe la conexión, `Exec` vuelve a conectarse y continúa desde la posición correcta. Si no puede continuar, devuelve un error de tipo `*sandrun.ExecStreamError` con el `ExecID` y las posiciones para `AttachExec`. Es posible que el comando siga ejecutándose en la sesión.
- Los errores del servidor tienen un código. Consúltelo con `connect.CodeOf(err)`, por ejemplo, `connect.CodeFailedPrecondition` para una sesión que no está en ejecución.
- `sandrun.ErrSyncLocked` y `sandrun.ErrNotGitWorkTree` identifican errores habituales de `Sync`. `*sandrun.LimitError` enumera los archivos demasiado grandes.
- Para reintentar `CreateDevSession` después de un resultado incierto, asigne un UUID v7 a `ClientRequestId` en la primera llamada y reutilícelo con el mismo perfil y etiqueta. El reintento devuelve la primera sesión en lugar de crear otra.

Cuando finaliza el contexto, `Exec` deja de leer la salida, pero el comando sigue ejecutándose en la sesión. Configure `Timeout` para detener el comando o elimine la sesión.

## Próximos pasos

- En [Sesiones de desarrollo](/es/guide/sandrun/dev-sessions) se explican las reglas y los límites para los archivos y los comandos.
