# SDK de Go

Con el SDK de Go, un programa en Go puede hacer lo mismo que la CLI: crear sandboxes, ejecutar comandos, copiar archivos y consultar dispositivos e instantáneas. Se distribuye bajo la licencia Apache 2.0.

Hay un SDK de TypeScript en el repositorio de código fuente, pero en esta versión no está publicado en npm.

## Instalación {#install}

Necesita Go 1.26.1 o una versión posterior.

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

El SDK no tiene etiquetas de versión. `go get` selecciona el commit más reciente del repositorio y lo registra en `go.mod` con una versión como `v0.0.0-<date>-<commit>`. Las compilaciones posteriores usan el mismo commit. Vuelva a ejecutar `go get` para actualizarlo y pruebe su programa después de cada actualización. El SDK no garantiza que la interfaz se mantenga estable entre commits.

## Crear un cliente {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

Si no especifica opciones, el cliente lee la clave de API de `OWNSAND_API_KEY` y el ID de la organización de `OWNSAND_ORG`. `New` devuelve `ownsand.ErrNoCredential` si falta una credencial, mientras que las llamadas que requieren una organización devuelven `ownsand.ErrNoOrganization`.

| Opción           | Valor predeterminado            | Descripción                                                                  |
| ---------------- | ------------------------------- | ---------------------------------------------------------------------------- |
| `APIKey`         | `OWNSAND_API_KEY`               | Clave de API de la organización o personal                                   |
| `OrganizationID` | `OWNSAND_ORG`                   | Organización para todas las llamadas                                         |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`, `TransportPeerToPeer` o `TransportRelay`                    |
| `Logger`         | Sin registro                    | `*slog.Logger`. Nunca recibe credenciales, comandos ni contenido de archivos |
| `HTTPClient`     | Cliente del SDK                 | Su propio `*http.Client`                                                     |
| `BaseURL`        | `https://ownsand.api.delino.io` | Dirección de la API de OwnSand                                               |

El cliente admite el uso concurrente de forma segura. Cree un cliente para su programa.

El SDK no lee `OWNSAND_TRANSPORT`. Solo lo hace la CLI.

## Ejemplo completo {#example}

Este programa crea un sandbox, escribe un archivo, ejecuta un comando y elimina el sandbox. Necesita un dispositivo con una imagen base de Linux.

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

Guárdelo como `main.go`. A continuación, configure `OWNSAND_API_KEY` y `OWNSAND_ORG` y ejecute:

```sh
go mod tidy
go run .
```

El programa muestra `hello` y la arquitectura del sandbox.

## Sandboxes {#sandboxes}

`CreateSandbox` comprueba los parámetros, envía la solicitud y devuelve un objeto para gestionar el sandbox. Si la respuesta se pierde en la red, reintenta la solicitud con el mismo ID durante un máximo de 60 segundos, de modo que no se crea un segundo sandbox.

- Llame a `WaitStable` antes de usar el sandbox. La llamada finaliza cuando el sandbox está en ejecución, está en pausa, ha fallado o se ha eliminado. No tiene un límite de tiempo propio, así que use un contexto con un plazo.
- Si omite `MaxTTL` o le asigna el valor 0, el sandbox [no tiene un tiempo de vida máximo](/es/guide/ownsand/sandboxes#no-maximum-ttl). `IdleTTL` siempre es obligatorio.
- Compare siempre el estado con `SANDBOX_STATE_RUNNING`. `WaitStable` no devuelve un error si el sandbox ha fallado.
- Configure `Priority` y `MaxQueueWait` en `CreateSandboxParams` para poner en cola las solicitudes cuando la capacidad no esté disponible temporalmente. Llame a `CreateSandboxParams.WarmPoolRequest` para construir una solicitud `CreateWarmPoolRequest` coincidente.
- `client.Sandbox("", sandboxID)` devuelve `(*Sandbox, error)` para un sandbox existente.
- `Pause`, `Resume`, `Snapshot`, `Get` y `Delete` son métodos de ese objeto.
- `Close` cierra la conexión con el dispositivo. No elimina el sandbox ni detiene los comandos.

Un mismo objeto puede ejecutar varios comandos y operaciones con archivos al mismo tiempo.

## Comandos {#commands}

`Exec` devuelve el resultado cuando termina el comando. `OnEvent` recibe la salida mientras se ejecuta el comando.

| `result.Kind`            | Significado                                                               |
| ------------------------ | ------------------------------------------------------------------------- |
| `ExecResultExited`       | El comando terminó. Consulte `ExitCode` o `Signal`, además de `TimedOut`  |
| `ExecResultFailed`       | El comando no pudo iniciarse. Consulte `FailureReason` y `FailureMessage` |
| `ExecResultSandboxEnded` | El sandbox terminó antes que el comando. Consulte `EndReason`             |

- Un código de salida distinto de 0 es un resultado, no un error.
- Si `Incomplete` es verdadero, se perdió parte de la salida.
- Si usted cancela el contexto o si `OnEvent` devuelve un error, la llamada a `Exec` finaliza, pero el comando sigue ejecutándose en el sandbox. Use `Timeout` para detener un comando.
- Si el sandbox está en pausa, `Exec` espera hasta que se reanude, finalice su contexto o termine el sandbox. Lo mismo ocurre con `AttachExec` para un comando que no ha terminado. Defina `OnPaused` para saber cuándo empieza la espera.

Para continuar un comando desde otro proceso, asigne a `ExecID` un UUID de versión 7 y guárdelo. A continuación, llame a `AttachExec` con ese ID y el número de bytes que usted ya tiene. El dispositivo conserva el resultado y los últimos 8 MiB de cada flujo de salida durante 10 minutos después de que termine el comando.

## Archivos {#files}

| Método           | Función                                                                                                                         |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `WriteFile`      | Escribe el contenido de un `io.Reader` en un archivo. `WriteOptions.Mode` establece los permisos (valor predeterminado: `0644`) |
| `WriteFileBytes` | Escribe un `[]byte` en un archivo                                                                                               |
| `ReadFile`       | Lee un archivo, escribe su contenido en un `io.Writer` y devuelve su tamaño                                                     |
| `ReadFileBytes`  | Lee un archivo y carga su contenido en memoria                                                                                  |
| `ReadFileFrom`   | Transmite un archivo desde un desplazamiento (`FileReadParams`), con compatibilidad para lecturas reanudables                   |
| `OpenFileWrite`  | Abre un identificador `*FileWrite` por fragmentos (`FileWriteParams`) para escrituras continuas reanudables                     |

Las reglas para las rutas son las mismas que las de [la CLI](/es/guide/ownsand/commands-and-files#copy-files).

## Otros recursos {#services}

El cliente también permite acceder a cada grupo de llamadas a la API. Las solicitudes y respuestas se encuentran en el paquete `github.com/delinoio/mono/protos/delino/ownsand/v1`.

| Método                   | Recursos                                             | Clave de API      |
| ------------------------ | ---------------------------------------------------- | ----------------- |
| `client.Sandboxes()`     | Sandboxes                                            | Sí                |
| `client.WarmPools()`     | Grupos precalentados                                 | Sí                |
| `client.Snapshots()`     | Instantáneas y plantillas                            | Sí                |
| `client.Devices()`       | Dispositivos y política de versiones del agente      | Solo lectura      |
| `client.Billing()`       | Estado de facturación                                | Solo `GetStatus`  |
| `client.Organizations()` | Organizaciones                                       | No (solo usuario) |
| `client.APIKeys()`       | Claves de API de la organización                     | No (solo usuario) |
| `client.DataPath()`      | Señalización y retransmisión de ruta de datos propia | Sí                |

Este ejemplo lee todas las páginas de la lista de dispositivos:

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

## Errores {#errors}

Los errores de la API son errores de Connect. Consulte su código con `connect.CodeOf` del paquete `connectrpc.com/connect`.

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

- `validate.IsValidationError(err)` del paquete `github.com/delinoio/mono/go/ownsand/validate` devuelve verdadero si un parámetro es incorrecto. En ese caso, el SDK no ha enviado ninguna solicitud.
- Tras un `DataPathError`, no vuelva a ejecutar un comando sin comprobar antes qué ocurrió. Si `OutcomeUnknown` es verdadero, el SDK no puede determinar si el comando terminó.
- En [Solución de problemas](/es/guide/ownsand/troubleshooting) se explican los mensajes.

## Próximos pasos

- [Comandos y archivos](/es/guide/ownsand/commands-and-files): comportamiento y límites de los comandos.
- [Redes](/es/guide/ownsand/networking): conexiones directas y retransmisión.
