# Paquetes de Go

Un programa de Go puede ejecutar los agentes directamente, sin el comando `byoa`. Los paquetes se encuentran en el módulo `github.com/delinoio/mono`.

| Paquete                                          | Contenido                                                                       |
| ------------------------------------------------ | ------------------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | La interfaz `Driver`, el tipo `Execution` para una ejecución y el tipo de error |
| `github.com/delinoio/mono/go/byoa/codex`         | El controlador de Codex                                                         |
| `github.com/delinoio/mono/go/byoa/claude`        | El controlador de Claude Code                                                   |
| `github.com/delinoio/mono/go/byoa/acp`           | Los controladores de Grok Build, Antigravity CLI y OpenCode                     |
| `github.com/delinoio/mono/go/byoa/serve`         | El servidor del protocolo y su política                                         |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | Los mensajes, con el nombre de paquete `byoav1`                                 |

## Instalación

El módulo no tiene ninguna etiqueta de versión que Go pueda usar. Use el commit de una versión publicada. Este es el commit de `byoa@0.3.0`:

```sh
go get github.com/delinoio/mono/go/byoa/claude@f47a754bd2b1e132e4176856b0690074a22e1ef8
```

Necesita Go 1.26.1 o una versión posterior. Los paquetes pueden cambiar sin previo aviso en un commit posterior, así que revise los cambios antes de actualizar.

## Ejecutar un agente

Este programa ejecuta una instrucción con Claude Code en el directorio actual, imprime la respuesta y rechaza cada solicitud de permiso:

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

- El primer argumento de `claude.New` es la ruta absoluta del ejecutable. Si está vacío, el controlador [busca el programa](/es/guide/byoa/agents#search).
- Los demás controladores son `codex.New`, `acp.NewGrok`, `acp.NewAntigravity` y `acp.NewOpenCode`. Tienen los mismos argumentos.
- La función que gestiona los eventos los recibe de uno en uno y en orden. No debe llamar a `Execution`, por lo que el ejemplo responde en otra goroutine.
- Cancele el contexto para detener la ejecución. En ese caso, `Run` devuelve `context.Canceled`.
- Llame a `Close` en el controlador cuando ya no lo necesite. Esto detiene los procesos del agente.

## RunRequest

| Campo                       | Significado                                                                                                       |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `Prompt`                    | La instrucción.                                                                                                   |
| `Directory`                 | Una ruta absoluta sin enlaces simbólicos. Use `filepath.EvalSymlinks` para una ruta proporcionada por el usuario. |
| `AutoApprove`               | El agente actúa sin hacer preguntas.                                                                              |
| `AllowCodexPersistentRules` | Ofrece opciones para aprobar permanentemente prefijos de comandos de Codex. El valor predeterminado es `false`.   |
| `SessionID`                 | Continúa una sesión. Si está vacío, inicia una nueva.                                                             |
| `Model`                     | El modelo del agente. Si está vacío, se selecciona el modelo predeterminado.                                      |

**Advertencia:** Los controladores no comprueban ninguna política. Su programa debe decidir qué directorios permite. Si un ID de sesión o un modelo proviene de una fuente externa, valide el ID de sesión con `agent.ValidSessionID` y el modelo con `agent.ValidIdentifier`, ya que se convierten en argumentos del agente.

## Estado e inicio de sesión

- `driver.Status(ctx)` devuelve el [estado del agente](/es/guide/byoa/protocol#agent-status).
- `driver.Login(ctx, method, progress)` inicia el proceso de inicio de sesión del agente y espera a que termine. La función `progress` recibe la página o el código que usted debe mostrar al usuario. Los controladores de Claude Code y OpenCode devuelven un error porque el usuario inicia sesión con el propio agente.
- `driver.Logout(ctx)` cierra la sesión del agente para todos los programas.

## Errores

Un error de un controlador es de tipo `*agent.Error` y tiene los campos `Code`, `Message` y `RetryTime`. `agent.ProtoError(err)` convierte cada error al tipo de mensaje de error del protocolo y oculta el texto de los errores desconocidos. Consulte [todos los códigos de error](/es/guide/byoa/troubleshooting#error-codes).

## Próximos pasos

- [Ejecuciones y permisos](/es/guide/byoa/runs) describe cómo se comporta una ejecución.
- [Protocolo y transportes](/es/guide/byoa/protocol) describe los eventos.
