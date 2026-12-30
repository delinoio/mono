# Solución de problemas

Busque el texto o el código de error que aparece y consulte la causa y la solución.

## Comprobaciones iniciales

1. Ejecute `byoa status` en una terminal. Muestra si `byoa` encuentra cada agente, su versión y su estado de inicio de sesión.
2. Inicie el agente directamente, por ejemplo `claude` o `codex`, y envíele una instrucción breve. Si falla, el problema está en el agente.
3. Si usa una aplicación, consulte el [registro del plugin](/es/guide/byoa/tauri#logs).

Si el agente funciona en la terminal, pero no en su aplicación, es probable que la aplicación use otro `PATH`. Consulte [El agente aparece con el estado "Not installed"](#not-found-in-application).

## Mensajes en la aplicación

### BYOA is not installed (BYOA no está instalado)

El plugin no encontró el ejecutable `byoa`. El registro contiene el evento `byoa_command_not_found`.

- Si ha configurado `command_path`, compruebe que la ruta sea absoluta, que el archivo exista y que sea ejecutable. El plugin no busca en otras ubicaciones.
- Compruebe que `externalBin` en `tauri.conf.json` contenga el nombre de su sidecar y que el código de Rust use el mismo nombre, con `.exe` en Windows.
- Si no ha configurado `command_path`, instale `byoa` en un [directorio en el que busque el plugin](/es/guide/byoa/tauri#search).

### BYOA needs an update (BYOA necesita una actualización)

`byoa` y `@delino/byoa-react` usan versiones principales distintas del protocolo. Actualice `byoa`, el plugin y los paquetes de npm a la versión actual. Si distribuye `byoa` con su aplicación, compruebe que `command_path` apunte a ese archivo y no a una instalación anterior.

### BYOA stopped (BYOA se ha detenido)

`byoa` no se inició o dejó de ejecutarse. Seleccione **Check again** para iniciarlo de nuevo. Si el mensaje vuelve a aparecer, compruebe si se debe a alguna de estas causas:

- **Un directorio permitido no existe.** En ese caso, `byoa serve` finaliza de inmediato con el mensaje `permitted directory: the directory does not exist`. Cree el directorio o permita solo los directorios que existan.
- **La ruta de un directorio permitido no es absoluta.** El mensaje es `permitted directory: the path is not absolute`.
- **Windows deniega el acceso a la ruta de un directorio permitido.** Las versiones de `byoa` posteriores a la 0.2.6 comprueban la ruta final que informa Windows. En un recurso compartido de red, la cuenta de Windows puede necesitar permiso para listar y leer las carpetas superiores de la ruta UNC. El mensaje es `permitted directory: Windows denied access while resolving the final directory path`. Si no puede obtener ese permiso, comparta el propio directorio y use ese recurso compartido.
- **Falta el permiso.** Añada `byoa:default` a la capacidad de la ventana. Compruebe la etiqueta de la ventana en la capacidad.
- **El plugin no está registrado.** Añada `tauri_plugin_byoa::init` al constructor.
- **El ejecutable es para otra plataforma.** Compruebe el [archivo para su plataforma de destino](/es/guide/byoa/distribution#files).

El registro contiene el mensaje de `byoa`. También puede ejecutar el mismo comando en una terminal: `byoa serve --stdio --allow-dir <directory>`.

### El agente aparece con el estado "Not installed" {#not-found-in-application}

El programa no está en ninguna de las [ubicaciones en las que busca `byoa`](/es/guide/byoa/agents#search). En macOS, las aplicaciones de escritorio no heredan el `PATH` del intérprete de comandos.

- Ejecute `command -v codex` en una terminal con el nombre del programa de su agente. Si el directorio no aparece en la lista, instale el agente con su instalador oficial o configure la ruta con `agent_path`.
- Las rutas que usted configure con `agent_path` o `--agent-path` deben ser absolutas. Si la ruta es incorrecta, `byoa` indica "not installed" y no busca en otras ubicaciones.

### Version ... is too old (la versión es demasiado antigua)

Ejecute el [comando de actualización del agente](/es/guide/byoa/agents#install) y seleccione **Check again**. Si tiene dos instalaciones, `byoa` usa la primera que encuentra en `PATH`. Actualice esa instalación o seleccione la otra con `agent_path`.

### Aparece "Not logged in" aunque usted ya ha iniciado sesión

- Seleccione **Check again**. La lista no se actualiza automáticamente.
- Compruebe que haya iniciado sesión en la misma instalación y con la misma cuenta de usuario del sistema operativo.
- Las variables de entorno del intérprete de comandos, como una clave de API o un directorio de configuración alternativo, no están disponibles para las aplicaciones que usted inicia desde el escritorio.

### The login state is unknown (se desconoce el estado de inicio de sesión)

El agente no respondió a tiempo a la consulta sobre su estado de inicio de sesión o dio una respuesta que `byoa` no puede interpretar. Inicie el agente directamente y complete su configuración inicial. Después, seleccione **Check again**.

### Open login page no hace nada

En una ventana de Tauri, `window.open` no tiene efecto. Pase `openUrl` a `ByoaProvider`, por ejemplo, la función de `@tauri-apps/plugin-opener`, y añada el permiso `opener:default`. BYOA solo abre páginas `https`.

### Los componentes no tienen estilos

Importe `@delino/byoa-react/styles.css`. Los componentes sin estilos de `Agent`, `Login`, `Setup` y `Run` no incluyen estilos.

## Códigos de error {#error-codes}

En TypeScript, los códigos son valores de la enumeración `ErrorCode`. En el protocolo, llevan el prefijo `ERROR_CODE_`.

| Código                     | Causa                                                                                                                                                                                                                                                             | Solución                                                                                                                                                                 |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `INTERNAL`                 | Un fallo en BYOA.                                                                                                                                                                                                                                                 | [Notifique el problema](https://github.com/delinoio/mono/issues/new) y adjunte el registro.                                                                              |
| `INVALID_REQUEST`          | Un campo tiene un valor no válido: una instrucción vacía, un directorio que no existe, una ruta relativa, un modelo desconocido o una sesión que ya tiene una ejecución activa. En el protocolo, también puede tratarse de una línea con formato incorrecto.      | Compruebe la instrucción, el directorio y el modelo. Espere a que termine la ejecución activa.                                                                           |
| `UNSUPPORTED_REQUEST`      | Esta versión de `byoa` no reconoce la solicitud.                                                                                                                                                                                                                  | Actualice `byoa`.                                                                                                                                                        |
| `UNSUPPORTED_PROTOCOL`     | Esta versión de `byoa` no admite la versión principal del protocolo.                                                                                                                                                                                              | Use versiones compatibles de `byoa` y del cliente.                                                                                                                       |
| `UNSUPPORTED_FEATURE`      | El agente no admite este método de inicio de sesión o el cierre de sesión, o esta versión de `byoa` no reconoce al agente.                                                                                                                                        | Use uno de los métodos de `loginMethods`. Para iniciar sesión en Claude Code y OpenCode, use sus propios comandos.                                                       |
| `NOT_FOUND`                | La sesión, la ejecución, la solicitud de permiso o la opción no existe.                                                                                                                                                                                           | Si se trata de una sesión, use el agente y el directorio de la primera ejecución o inicie una nueva sesión. Ignore el error si la solicitud de permiso ya se ha cerrado. |
| `LOGIN_IN_PROGRESS`        | Ya hay un inicio o cierre de sesión del mismo agente en curso en esta conexión.                                                                                                                                                                                   | Complételo o cancélelo.                                                                                                                                                  |
| `CANCELLED`                | El usuario o la aplicación canceló la solicitud.                                                                                                                                                                                                                  | Ninguna.                                                                                                                                                                 |
| `AGENT_NOT_INSTALLED`      | `byoa` no encontró el programa.                                                                                                                                                                                                                                   | [Instale el agente](/es/guide/byoa/agents#install).                                                                                                                      |
| `AGENT_INCOMPATIBLE`       | El programa es anterior a la versión mínima o es una versión de OpenCode en la que `byoa` no puede hacer que el agente solicite permiso.                                                                                                                          | Actualice el agente. Si se trata de una nueva versión principal de OpenCode, actualice `byoa`.                                                                           |
| `LOGIN_REQUIRED`           | El agente no tiene una sesión iniciada o la sesión ha caducado.                                                                                                                                                                                                   | Vuelva a iniciar sesión.                                                                                                                                                 |
| `LOGIN_FAILED`             | El proveedor rechazó el inicio de sesión o el usuario no lo completó a tiempo.                                                                                                                                                                                    | Vuelva a intentarlo. Si vuelve a fallar, inicie sesión directamente con el agente para ver su mensaje.                                                                   |
| `USAGE_LIMIT_REACHED`      | Se ha agotado la cuota de uso del plan o de la cuenta de API.                                                                                                                                                                                                     | Espere hasta la hora indicada en `retryTime`, si se ha establecido, o use otro agente.                                                                                   |
| `DIRECTORY_NOT_ALLOWED`    | La política no permite el directorio de trabajo. Un enlace simbólico puede apuntar a otro directorio. En las versiones de `byoa` posteriores a la 0.2.6, un directorio inexistente o un archivo fuera de los directorios permitidos también devuelve este código. | Permita el directorio con `allow_directory` y abra una nueva conexión.                                                                                                   |
| `AUTO_APPROVE_NOT_ALLOWED` | La política no permite la aprobación automática.                                                                                                                                                                                                                  | Inicie la ejecución sin aprobación automática o llame a `allow_auto_approve()`.                                                                                          |
| `AGENT_FAILED`             | El proceso del agente falló, finalizó o envió datos que `byoa` no puede interpretar.                                                                                                                                                                              | Consulte [El agente ha fallado](#agent-failed).                                                                                                                          |

Un `ByoaError` sin código significa que la conexión con `byoa` se cerró antes de recibir la respuesta.

## El agente ha fallado {#agent-failed}

`byoa` descarta la salida de error del agente porque puede contener instrucciones y rutas. El mensaje de `byoa` solo indica el paso que falló:

| Mensaje                                                                                                              | Causa                                                                                                                                |
| -------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `<program> did not start`                                                                                            | El sistema operativo no pudo iniciar el programa. Compruebe sus permisos y, si usted lo instaló con npm, que `node` esté disponible. |
| `the agent did not answer <step> in time`                                                                            | El programa se inició, pero no respondió, por ejemplo, porque está esperando a que se complete su configuración inicial.             |
| `the agent rejected <step> with error <number>`                                                                      | El agente devolvió un error. Grok, Antigravity y OpenCode también indican de esta forma que se ha alcanzado un límite de uso.        |
| `the agent process ended during <step>`                                                                              | El programa se detuvo, por ejemplo, tras un fallo o una actualización.                                                               |
| `claude ended without a result`                                                                                      | Claude Code se detuvo antes de que terminara el turno. Una posible causa es un archivo de configuración incorrecto.                  |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | La solicitud al modelo falló, por ejemplo, por un problema de red.                                                                   |
| `the agent ended the turn before it was complete`                                                                    | El agente terminó el turno sin obtener un resultado.                                                                                 |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | Corrija o elimine esta variable de entorno.                                                                                          |

Para encontrar la causa, ejecute el agente directamente en el mismo directorio y con la misma instrucción.

BYOA no repite la ejecución. Revise sus archivos antes de volver a iniciarla, ya que el agente podría haber modificado algunos.

## Mensajes de la línea de comandos

| Mensaje                                                                                   | Solución                                                                                                                                                        |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | Ejecute el comando que aparece en el mensaje. OpenCode muestra un mensaje similar.                                                                              |
| `unknown agent "<name>"`                                                                  | Use `codex`, `claude-code`, `grok`, `antigravity` u `opencode`.                                                                                                 |
| `must be <agent>=<path> with a known agent`                                               | Corrija el valor de `--agent-path`, por ejemplo, `claude-code=/usr/local/bin/claude`.                                                                           |
| `agy does not support this login method`                                                  | Ejecute `byoa login antigravity` sin `--device-code`.                                                                                                           |
| `log out with the claude command`                                                         | Ejecute `claude auth logout`.                                                                                                                                   |
| `opencode does not support a logout`                                                      | Ejecute `opencode auth logout`.                                                                                                                                 |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | Ejecute `byoa` en una terminal con la instrucción como argumento o lea la advertencia sobre la [aprobación automática](/es/guide/byoa/runs#automatic-approval). |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | Ejecute `byoa` en una terminal para poder responder.                                                                                                            |
| `serve needs --stdio and takes no argument`                                               | Ejecute `byoa serve --stdio`.                                                                                                                                   |

## La compilación falla

- **Cargo no puede seleccionar una versión de `tauri`.** El plugin requiere exactamente la versión `3.0.0-alpha.7` de `tauri`. Especifique esta versión en `Cargo.toml`. Tauri 2 no funciona.
- **npm informa de un conflicto con `@tauri-apps/api`.** Instale `@tauri-apps/api@3.0.0-alpha.4`. La versión `latest` es para Tauri 2.
- **La compilación indica que una ruta de recursos en `binaries/` no existe.** Obtenga el archivo `byoa` para la plataforma de destino de la compilación. Su nombre debe terminar con el identificador de la plataforma de destino.
- **Rust indica que la edición o la versión no es compatible.** Actualice Rust a la versión 1.95 o posterior.
- **TypeScript no encuentra `@delino/byoa-react`.** Establezca `moduleResolution` en `bundler` o `nodenext`.

## Obtener ayuda

[Abra una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Incluya la salida de `byoa version`, el agente y su versión, el sistema operativo, el código de error y el registro. Elimine los nombres de cuenta y los datos privados.
