# Sesiones de desarrollo

Una sesión de desarrollo es un sandbox para un solo usuario. Usted puede copiar en él sus archivos de trabajo, ejecutar compilaciones y pruebas en otro sistema y descargar los resultados. Por ejemplo, puede probar una compilación para macOS desde un equipo con Linux.

Las sesiones de desarrollo se usan con la [CLI](/es/guide/sandrun/cli), el [servidor MCP](/es/guide/sandrun/mcp) para agentes de programación o el [SDK de Go](/es/guide/sandrun/go-sdk). En la consola puede ver la lista de sesiones, pausarlas, reanudarlas y eliminarlas, pero no puede ver los comandos, la salida ni los archivos.

Las sesiones de desarrollo de SandRun siguen siendo compatibles. Para nuevos flujos de trabajo de desarrollo, utilice directamente [sandboxes de OwnSand](/es/guide/ownsand/sandboxes), [sesiones de SandCrew](/es/guide/sandcrew) o [flujos de trabajo de SandFlow](/es/guide/sandflow).

## Antes de empezar

- Un administrador debe crear un perfil de ejecutor con el tipo de carga de trabajo **Sesión de desarrollo**. Su imagen debe contener las herramientas de su proyecto. Consulte [Perfiles de ejecutor](/es/guide/sandrun/profiles) e [Imágenes de ejecutor](/es/guide/sandrun/images).
- Necesita la CLI de Delino y una clave de API personal. La [Guía de inicio rápido](/es/guide/sandrun/quickstart) explica cómo obtener ambas.
- `sync` requiere que usted tenga `git` en su equipo y un directorio en un repositorio de Git.

Los ejemplos usan el perfil `macos-dev` con la ruta del espacio de trabajo `/Users/Shared/work`.

## Crear una sesión

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

`session profiles` muestra los perfiles con su sistema, recursos, ruta del espacio de trabajo y límites de tiempo. `session create` muestra la sesión con su `dev_session_id` y su estado.

- Sin `--wait`, el comando termina de inmediato y la sesión suele seguir en la cola.
- Con `--wait`, el comando termina cuando la sesión está en ejecución o finaliza, o cuando transcurre el tiempo indicado. Devuelve el código de salida `1` si la sesión no está en ejecución en ese momento. Una sesión que siga en espera permanece en la cola. Para volver a esperar, ejecute `delino sandrun session wait --timeout 10m <session-id>`.
- La etiqueta solo se usa para mostrarla y puede tener un máximo de 100 caracteres.
- Para reintentar sin crear una segunda sesión, por ejemplo, después de perder la conexión, pase el mismo UUID v7 en `--client-request-id` en el primer intento y en cada reintento. Un reintento con el mismo ID, perfil y etiqueta devuelve la primera sesión. SandRun rechaza el ID con un perfil o una etiqueta distintos.

Una sesión puede tener los siguientes estados:

| Estado          | Significado                                                                                                                                 |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `queued`        | La sesión está esperando a que haya capacidad disponible en un dispositivo.                                                                 |
| `starting`      | SandRun está preparando el sandbox.                                                                                                         |
| `running`       | Usted puede ejecutar comandos y copiar archivos.                                                                                            |
| `pausing`       | SandRun está pausando la sesión.                                                                                                            |
| `paused`        | La sesión está en pausa. Conserva sus archivos y procesos, pero no puede ejecutar comandos ni copiar archivos.                              |
| `resume-queued` | Usted ha reanudado la sesión y esta espera a que el dispositivo que la contiene pueda continuarla.                                          |
| `resuming`      | La sesión se está reanudando.                                                                                                               |
| `ended`         | Usted eliminó la sesión o esta alcanzó un límite de tiempo.                                                                                 |
| `canceled`      | Se eliminó la sesión antes del inicio o se eliminó su perfil.                                                                               |
| `expired`       | La sesión superó el tiempo máximo de espera en cola.                                                                                        |
| `failed`        | El sandbox no pudo iniciarse, ningún dispositivo puede ejecutar el perfil, no se pudo restaurar una sesión en pausa o se perdió el sandbox. |

`delino sandrun session get <session-id>` muestra el estado en el formato `REQUEST_STATE_RUNNING`. Si la sesión ha finalizado, `end_reason` indica la causa. En [Cola y ejecutores](/es/guide/sandrun/queue) se explican todas las causas.

## Copiar sus archivos en la sesión

Abra el repositorio y ejecute:

```sh
delino sandrun session sync <session-id>
```

Para copiar otro directorio, añada su ruta después del ID de la sesión. El contenido del directorio se copia en la ruta del espacio de trabajo del perfil. Use un solo directorio local por sesión. Si copia un segundo directorio, `sync` elimina los archivos del primero.

SandRun copia los archivos que Git rastrea y los archivos sin seguimiento que Git no ignora. La siguiente ejecución de `sync` solo envía los cambios.

| Elemento                                                 | Qué hace sync                                                                                   |
| -------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| Archivos modificados y nuevos                            | Los copia. Usted no tiene que confirmarlos antes en Git.                                        |
| Archivos que usted eliminó localmente                    | Los elimina del espacio de trabajo.                                                             |
| Archivos ignorados, como `.env` o `node_modules`         | No los copia.                                                                                   |
| El directorio `.git`                                     | No lo copia, así que los comandos de Git en el espacio de trabajo no encuentran el repositorio. |
| Submódulos y repositorios anidados                       | Los omite y muestra una advertencia. Un script en la sesión debe descargarlos.                  |
| Archivos creados por un comando en el espacio de trabajo | Los conserva, por ejemplo, los resultados de la compilación.                                    |
| Archivos copiados que modificó un comando                | No los restaura hasta que usted modifique el archivo local.                                     |
| Enlaces simbólicos                                       | Crea enlaces.                                                                                   |
| Permiso de ejecución                                     | Lo conserva.                                                                                    |

Una ejecución de `sync` puede copiar como máximo 100 MiB por archivo modificado y 2 GiB entre todos los archivos modificados. Si un archivo es demasiado grande, `sync` no copia nada e indica de qué archivo se trata.

Un sistema invitado macOS no distingue los nombres que solo difieren en el uso de mayúsculas y minúsculas. Si dos rutas tendrían el mismo nombre en ese sistema, `sync` se detiene antes de copiar los archivos.

Solo puede haber una ejecución de `sync` a la vez en una sesión. Si interrumpe una ejecución de `sync` y la siguiente indica que hay un bloqueo, ejecute `delino sandrun session sync --force <session-id>`. Hágalo solo cuando no haya otra ejecución de `sync` en curso.

## Ejecutar comandos

Escriba el comando después de `--`:

```sh
delino sandrun session exec <session-id> -- make test
```

El comando se inicia en el espacio de trabajo. Su salida se muestra en su terminal y la CLI termina con el código de salida del comando.

| Opción              | Efecto                                                                                                                        |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `--cwd <directory>` | Inicia el comando en otro directorio: una ruta absoluta o una ruta dentro del espacio de trabajo.                             |
| `--env KEY=VALUE`   | Establece una variable de entorno. Puede usar la opción más de una vez.                                                       |
| `--timeout 10m`     | Detiene el comando cuando transcurre este tiempo. La CLI termina con el código `124`. De forma predeterminada, no hay límite. |

SandRun inicia el programa directamente, sin un intérprete de comandos. Para usar tuberías, variables o más de un comando, inicie un intérprete de comandos:

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

Notas:

- Los comandos se ejecutan como `root` en los sistemas invitados Linux y macOS.
- Los comandos no reciben datos por la entrada estándar. Los programas que piden datos no funcionan, así que use sus opciones no interactivas, por ejemplo `--yes`.
- **Advertencia:** Otros usuarios de su equipo pueden ver los valores de `--env` en la lista de procesos. El [servidor MCP](/es/guide/sandrun/mcp) puede pasar variables sin este riesgo.
- El comando, sus variables y el directorio tienen un límite conjunto de 256 KiB.

### Comandos de larga duración

La ejecución de un comando no depende de la terminal. Si pulsa Ctrl-C o se interrumpe la conexión, el comando sigue ejecutándose en el sandbox. Después de pulsar Ctrl-C, la CLI muestra el comando para volver a conectarse a la salida:

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

`attach` muestra la salida a partir de las posiciones indicadas y termina con el código de salida del comando. El sandbox conserva los últimos 8 MiB de la salida estándar y los últimos 8 MiB de la salida de error estándar hasta 10 minutos después de que termine el comando. Si alguna parte ya no está disponible, la CLI muestra una advertencia y termina con el código `255`.

Para detener un comando, use `--timeout`, detenga el proceso con otro `exec` o elimine la sesión.

## Descargar los resultados

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

La primera ruta corresponde al sistema invitado: una ruta absoluta o una ruta dentro del espacio de trabajo. La segunda ruta corresponde a su equipo. Puede descargar un archivo o un directorio. El contenido de un directorio del sistema invitado pasa a ser el contenido del directorio local.

**Advertencia:** Si la ruta local existe, la descarga la reemplaza. Un directorio local se reemplaza por completo; no se combina con el descargado.

Cuando descarga un directorio, SandRun conserva los archivos de trabajo y el historial de Git y elimina la configuración y los hooks de Git del sistema invitado. El comando muestra una advertencia cuando modifica un directorio de Git. Se eliminan las URL de los repositorios remotos y la configuración de seguimiento de ramas del sistema invitado. No puede descargar directamente una ruta de configuración o de hooks de Git.

Los límites son de 500 MiB por archivo y 2 GiB en total. Para descargar más, comprima o divida los archivos en la sesión.

## Pausar y reanudar la sesión

```sh
delino sandrun session pause <session-id>
```

La pausa conserva los archivos y los comandos en ejecución de la sesión. Los comandos continúan cuando reanuda la sesión:

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

En la consola, seleccione **Pausar** o **Reanudar** en la página **Sesiones de desarrollo**. Solo el propietario de una sesión puede pausarla y reanudarla.

- Ambos comandos terminan de inmediato. Puede reanudar la sesión cuando su estado es `paused`.
- Una sesión reanudada espera en la cola con la prioridad y el tiempo máximo de espera en cola de su perfil. Solo puede continuar en el dispositivo que contiene su sandbox.
- Si antes se agota el tiempo máximo de espera en cola, la sesión vuelve a `paused` y puede ejecutar `resume` de nuevo. `wait` no termina mientras la sesión está en `paused`, así que indique `--timeout`.
- El **TTL de inactividad** no corre mientras la sesión está en pausa, pero el **TTL máximo** sí.
- Una sesión en pausa sigue contando para el límite de sesiones por usuario. Con la configuración predeterminada del agente del dispositivo, también conserva sus vCPU y su memoria en el dispositivo y se pierde si se reinicia el dispositivo o el agente. Consulte [Pausar y reanudar en OwnSand](/es/guide/ownsand/sandboxes#pause).

## Eliminar la sesión

```sh
delino sandrun session delete <session-id>
```

Esto elimina todos los archivos de la sesión y detiene todos los comandos en ejecución. También puede seleccionar **Eliminar** en la página **Sesiones de desarrollo** de la consola.

Si no elimina la sesión, OwnSand la elimina cuando se alcanza uno de los límites del perfil:

- el **TTL de inactividad**, si no se ejecuta ningún comando ni nadie copia archivos durante ese tiempo
- el **TTL máximo** desde la creación del sandbox, incluso si hay un comando en ejecución o la sesión está en pausa. Un perfil puede no tener TTL máximo.

La sesión no finaliza cuando usted cierra la terminal. Para ver sus sesiones, ejecute `delino sandrun session list`. No es posible ampliar los límites de tiempo de una sesión.

## Quién puede usar una sesión

| Acción                                                 | Propietario de la sesión | Propietario y administrador de la organización | Otros miembros |
| ------------------------------------------------------ | ------------------------ | ---------------------------------------------- | -------------- |
| Ejecutar comandos, copiar y descargar archivos         | Sí                       | No                                             | No             |
| Pausar y reanudar la sesión                            | Sí                       | No                                             | No             |
| Ver la sesión, su etiqueta, su estado y su propietario | Sí                       | Sí                                             | Sí             |
| Eliminar la sesión                                     | Sí                       | Sí                                             | No             |

`delino sandrun session list --all` muestra las sesiones de todos los miembros. Un administrador puede limitar el número de sesiones por usuario en **Configuración**. Cuando usted alcanza ese límite, `session create` falla con el mensaje `the per-user dev session limit of the organization is reached`.

## Ejemplo: probar una compilación para Linux desde un Mac

Este script de Bash crea una sesión, ejecuta las pruebas, descarga el informe y siempre elimina la sesión. Requiere `jq`.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## Próximos pasos

- El [servidor MCP](/es/guide/sandrun/mcp) ofrece las mismas funciones a un agente de programación.
- La [referencia de la CLI](/es/guide/sandrun/cli) enumera todos los códigos de salida y muestra la salida JSON.
