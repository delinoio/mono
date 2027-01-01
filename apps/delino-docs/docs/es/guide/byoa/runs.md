# Ejecuciones y permisos

Una ejecución es un turno de un agente: una instrucción, los eventos del agente y un resultado. Esta página describe cómo funcionan las ejecuciones en una aplicación, en la terminal y en el protocolo.

## Iniciar una ejecución

Una ejecución necesita un agente, una instrucción y un directorio de trabajo. En React, use [`useRun`](/es/guide/byoa/react-hooks#use-run). En una terminal, use [`byoa run`](/es/guide/byoa/command-line#run-a-prompt).

- El agente debe estar instalado, tener una versión lo suficientemente reciente y tener la sesión iniciada.
- En una aplicación, el directorio de trabajo debe ser una ruta absoluta dentro de un directorio que permita la [política](/es/guide/byoa/tauri#set-the-policy). `byoa` resuelve los enlaces simbólicos antes de comparar las rutas. Un enlace en un directorio permitido no otorga permiso para acceder a su destino. En Windows, `byoa` 0.3.0 y versiones posteriores también resuelven las uniones (junctions).
- La instrucción no puede estar vacía.
- El modelo es opcional. Si no se especifica, el agente usa su modelo predeterminado. Los nombres de los modelos los proporciona el agente. Si el nombre es desconocido, la ejecución falla con `INVALID_REQUEST`.

Un agente puede trabajar en varias ejecuciones al mismo tiempo, por ejemplo, en dos ventanas o en dos sesiones.

## Solicitudes de permiso

Una ejecución tiene uno de estos dos modos:

- **Preguntar** es el predeterminado. El agente pregunta antes de realizar una acción que requiere permiso y espera la respuesta.
- **Aprobación automática** permite al agente actuar sin preguntar.

Una solicitud de permiso consta de estas partes:

| Parte                 | Significado                                                                                                                       |
| --------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Llamada a herramienta | El tipo de acción, su título, el comando, las rutas y los cambios. En un comando, también puede incluir el directorio de trabajo. |
| Motivo                | El motivo que indica el agente. Puede estar vacío.                                                                                |
| Opciones              | Las respuestas posibles. Cada opción tiene un ID, una etiqueta y un tipo.                                                         |

El agente decide qué opciones ofrece cada solicitud. Los tipos son:

| Tipo            | Efecto                                                                                                                                                                                                            |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ALLOW_ONCE`    | Permite solo esta acción.                                                                                                                                                                                         |
| `ALLOW_ALWAYS`  | Permite esta acción y otras similares en el futuro. La etiqueta describe el alcance. El agente decide el período de validez y puede guardar la regla. En Claude Code, solo es válida durante la ejecución actual. |
| `REJECT_ONCE`   | Rechaza esta acción. El agente puede continuar de otra manera o finalizar su turno.                                                                                                                               |
| `REJECT_ALWAYS` | Rechaza esta acción y otras similares en el futuro.                                                                                                                                                               |

Si crea su propia interfaz:

- Muestre el comando o el título, todas las rutas, los cambios y el motivo. El usuario toma su decisión a partir de esta información.
- En las llamadas de ejecución, muestre el directorio de trabajo indicado y avise si está fuera del directorio de ejecución. Elimine los caracteres de control y los que cambian la dirección del texto antes de mostrar la ruta.
- Cuando `truncated` sea true, indique al usuario que la acción es más larga que la parte que se muestra.
- Muestre el texto como texto y nunca como HTML.
- No seleccione ninguna opción por el usuario ni mueva el foco a **Permitir** cuando aparezca una solicitud.
- Elimine la solicitud cuando se cierre. El agente puede retirarla y la cancelación de la ejecución la cierra. `RunView` y `useRun` se encargan de esto por usted.

No hay límite de tiempo para responder. Una solicitud sin respuesta queda pendiente hasta que finaliza la ejecución.

Las solicitudes de permiso no ofrecen una protección completa. [Cada agente realiza algunas acciones sin solicitar permiso](/es/guide/byoa/agents#permissions).

BYOA ofrece opciones para aprobar permanentemente prefijos de comandos de Codex solo si la aplicación anfitriona las habilita. Una regla permanente se aplica a todas las sesiones y proyectos de Codex, incluso a comandos con argumentos adicionales. Codex guarda la regla cuando el usuario selecciona la opción. La etiqueta muestra el prefijo completo del comando. BYOA omite la opción si la etiqueta supera los 1024 bytes. Las aprobaciones limitadas a la sesión aún pueden aparecer y las reglas de Codex existentes siguen aplicándose.

## Aprobación automática {#automatic-approval}

En una aplicación, ambas partes deben permitirla:

1. El código Rust llama a `allow_auto_approve()` en la política.
2. El contenido web establece `autoApprove: true` para la ejecución.

```tsx
import { type AgentId, useRun } from "@delino/byoa-react";

export function AutomaticRun({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const start = () =>
    run.start({
      agent,
      prompt: "Update the dependencies and run the tests",
      workingDirectory: directory,
      autoApprove: true,
    });
  return (
    <button type="button" onClick={start}>
      Run without questions
    </button>
  );
}
```

Sin la primera parte, la ejecución falla con `AUTO_APPROVE_NOT_ALLOWED`. En una terminal, use `byoa run --auto-approve`.

El modo es válido para una sola ejecución. En una ejecución posterior de la misma sesión, el agente vuelve a preguntar, a menos que usted vuelva a configurar el modo.

**Advertencia:** Un agente con aprobación automática puede ejecutar cualquier comando, modificar cualquier archivo y usar la red con los permisos del usuario. En este modo, Codex también funciona sin su sandbox. Ofrezca este modo solo cuando el usuario comprenda lo que implica.

## Cancelar una ejecución

Llame a `cancel()` de `useRun`, seleccione **Stop** en `RunView` o pulse Ctrl+C en la terminal.

- `byoa` indica al agente que detenga su turno. Si el agente no se detiene en 10 segundos, `byoa` finaliza el proceso del agente. Las demás ejecuciones activas del mismo agente en esta conexión fallan entonces con `AGENT_FAILED`, porque comparten el proceso. Claude Code tiene un proceso por ejecución, por lo que sus demás ejecuciones continúan.
- Se cierran todas las solicitudes de permiso abiertas de la ejecución.
- Los cambios que el agente ya haya realizado se conservan en los archivos.
- Puede continuar la sesión con una nueva ejecución.

Una ejecución también se cancela cuando se desmonta el componente que usa `useRun`, cuando se cierra la ventana o se carga otra página en ella y cuando se cierra la aplicación.

## Continuar una sesión

Cada ejecución proporciona un ID de sesión cuando se inicia el agente. Para continuar la conversación, inicie una nueva ejecución con ese ID.

- Use el mismo agente. Una sesión pertenece a un solo agente.
- Use el mismo directorio de trabajo. Claude Code solo encuentra una sesión en el directorio en el que se inició.
- Vuelva a especificar el modelo si no quiere usar el predeterminado. Una ejecución no usa el modelo ni el modo de permisos de la ejecución anterior.
- Una sesión solo puede tener una ejecución activa. Una segunda ejecución falla con `INVALID_REQUEST`.

El agente almacena la sesión. BYOA no almacena nada, por lo que su aplicación debe conservar los ID de sesión. También puede continuar una sesión después de reiniciar la aplicación. Si el agente no encuentra la sesión, la ejecución falla con `NOT_FOUND`. En ese caso, inicie una nueva sesión.

## Resultados

| Resultado        | Significado                                                                                            | Código de salida de `byoa run` |
| ---------------- | ------------------------------------------------------------------------------------------------------ | ------------------------------ |
| Completada       | El agente terminó su turno. No significa que la tarea se haya realizado correctamente.                 | 0                              |
| Rehusada         | El modelo se negó a atender la solicitud.                                                              | 1                              |
| Límite alcanzado | El agente se detuvo al alcanzar su propio límite de tokens o pasos. Envíe otro mensaje para continuar. | 1                              |
| Rechazada        | El agente terminó su turno porque el usuario rechazó una acción.                                       | 1                              |
| Cancelada        | El usuario detuvo la ejecución.                                                                        | 130                            |
| Fallida          | La ejecución tiene un [código de error](/es/guide/byoa/troubleshooting#error-codes).                   | 1                              |

El límite de uso de un plan no corresponde a «Límite alcanzado». Es el error `USAGE_LIMIT_REACHED`, y solo Codex y Claude Code lo notifican.

BYOA nunca repite una ejecución fallida, porque el agente podría haber modificado archivos. Deje que el usuario decida.

## Límites de tamaño

- `byoa` recorta la salida y los cambios de una llamada a herramienta cuando la llamada supera los 3 MiB. En ese caso, el campo `truncated` es true.
- Una instrucción y su solicitud deben caber en un solo mensaje de 4 MiB.
- El ID de sesión tiene un máximo de 1024 caracteres y el nombre del modelo, de 256. Solo pueden contener letras, dígitos y `. _ : / @ + [ ] -`, y deben empezar por una letra o un dígito.

## Próximos pasos

- [Seguridad y datos](/es/guide/byoa/security) describe a qué puede acceder un agente.
- [Protocolo y transportes](/es/guide/byoa/protocol) describe los mensajes de una ejecución.
