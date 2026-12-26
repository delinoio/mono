# Solución de problemas

Busca el texto o el código de error que aparece y consulta la causa y la solución.

## Comprobaciones iniciales

1. Ejecuta `byoa status` en una terminal. Muestra si `byoa` encuentra cada agente, su versión y su estado de inicio de sesión.
2. Inicia el agente directamente, por ejemplo `claude` o `codex`, y envíale una instrucción breve. Si falla, el problema está en el agente.
3. Si usas una aplicación, consulta el [registro del plugin](/es/guide/byoa/tauri#logs).

Si el agente funciona en la terminal, pero no en tu aplicación, es probable que la aplicación use otro `PATH`. Consulta [El agente aparece con el estado "Not installed"](#not-found-in-application).

## Mensajes en la aplicación

### BYOA is not installed (BYOA no está instalado)

El plugin no encontró el ejecutable `byoa`. El registro contiene el evento `byoa_command_not_found`.

- Si has configurado `command_path`, comprueba que la ruta sea absoluta, que el archivo exista y que sea ejecutable. El plugin no busca en otras ubicaciones.
- Comprueba que `externalBin` en `tauri.conf.json` contenga el nombre de tu sidecar y que el código de Rust use el mismo nombre, con `.exe` en Windows.
- Si no has configurado `command_path`, instala `byoa` en un [directorio en el que busque el plugin](/es/guide/byoa/tauri#search).

### BYOA needs an update (BYOA necesita una actualización)

`byoa` y `@delino/byoa-react` usan versiones principales distintas del protocolo. Actualiza `byoa`, el plugin y los paquetes de npm a la versión actual. Si distribuyes `byoa` con tu aplicación, comprueba que `command_path` apunte a ese archivo y no a una instalación anterior.

### BYOA stopped (BYOA se ha detenido)

`byoa` no se inició o dejó de ejecutarse. Selecciona **Check again** para iniciarlo de nuevo. Si el mensaje vuelve a aparecer, comprueba si se debe a alguna de estas causas:

- **Un directorio permitido no existe.** En ese caso, `byoa serve` finaliza de inmediato con el mensaje `permitted directory: the directory does not exist`. Crea el directorio o permite solo los directorios que existan.
- **La ruta de un directorio permitido no es absoluta.** El mensaje es `permitted directory: the path is not absolute`.
- **Falta el permiso.** Añade `byoa:default` a la capacidad de la ventana. Comprueba la etiqueta de la ventana en la capacidad.
- **El plugin no está registrado.** Añade `tauri_plugin_byoa::init` al constructor.
- **El ejecutable es para otra plataforma.** Comprueba el [archivo para tu plataforma de destino](/es/guide/byoa/distribution#files).

El registro contiene el mensaje de `byoa`. También puedes ejecutar el mismo comando en una terminal: `byoa serve --stdio --allow-dir <directory>`.

### El agente aparece con el estado "Not installed" {#not-found-in-application}

El programa no está en ninguna de las [ubicaciones en las que busca `byoa`](/es/guide/byoa/agents#search). En macOS, las aplicaciones de escritorio no heredan el `PATH` del intérprete de comandos.

- Ejecuta `command -v codex` en una terminal con el nombre del programa de tu agente. Si el directorio no aparece en la lista, instala el agente con su instalador oficial o configura la ruta con `agent_path`.
- Las rutas que configures con `agent_path` o `--agent-path` deben ser absolutas. Si la ruta es incorrecta, `byoa` indica "not installed" y no busca en otras ubicaciones.

### Version ... is too old (la versión es demasiado antigua)

Ejecuta el [comando de actualización del agente](/es/guide/byoa/agents#install) y selecciona **Check again**. Si tienes dos instalaciones, `byoa` usa la primera que encuentra en `PATH`. Actualiza esa instalación o selecciona la otra con `agent_path`.

### Aparece "Not logged in" aunque ya has iniciado sesión

- Selecciona **Check again**. La lista no se actualiza automáticamente.
- Comprueba que hayas iniciado sesión en la misma instalación y con la misma cuenta de usuario del sistema operativo.
- Las variables de entorno del intérprete de comandos, como una clave de API o un directorio de configuración alternativo, no están disponibles para las aplicaciones que inicias desde el escritorio.

### The login state is unknown (se desconoce el estado de inicio de sesión)

El agente no respondió a tiempo a la consulta sobre su estado de inicio de sesión o dio una respuesta que `byoa` no puede interpretar. Inicia el agente directamente y completa su configuración inicial. Después, selecciona **Check again**.

### Open login page no hace nada

En una ventana de Tauri, `window.open` no tiene efecto. Pasa `openUrl` a `ByoaProvider`, por ejemplo, la función de `@tauri-apps/plugin-opener`, y añade el permiso `opener:default`. BYOA solo abre páginas `https`.

### Los componentes no tienen estilos

Importa `@delino/byoa-react/styles.css`. Los componentes sin estilos de `Agent`, `Login`, `Setup` y `Run` no incluyen estilos.

## Códigos de error {#error-codes}

En TypeScript, los códigos son valores de la enumeración `ErrorCode`. En el protocolo, llevan el prefijo `ERROR_CODE_`.

| Código                     | Causa                                                                                                                                                                                                                                                        | Solución                                                                                                                                                                 |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `INTERNAL`                 | Un fallo en BYOA.                                                                                                                                                                                                                                            | [Informa del problema](https://github.com/delinoio/mono/issues/new) y adjunta el registro.                                                                               |
| `INVALID_REQUEST`          | Un campo tiene un valor no válido: una instrucción vacía, un directorio que no existe, una ruta relativa, un modelo desconocido o una sesión que ya tiene una ejecución activa. En el protocolo, también puede tratarse de una línea con formato incorrecto. | Comprueba la instrucción, el directorio y el modelo. Espera a que termine la ejecución activa.                                                                           |
| `UNSUPPORTED_REQUEST`      | Esta versión de `byoa` no reconoce la solicitud.                                                                                                                                                                                                             | Actualiza `byoa`.                                                                                                                                                        |
| `UNSUPPORTED_PROTOCOL`     | Esta versión de `byoa` no admite la versión principal del protocolo.                                                                                                                                                                                         | Usa versiones compatibles de `byoa` y del cliente.                                                                                                                       |
| `UNSUPPORTED_FEATURE`      | El agente no admite este método de inicio de sesión o el cierre de sesión, o esta versión de `byoa` no reconoce al agente.                                                                                                                                   | Usa uno de los métodos de `loginMethods`. Para iniciar sesión en Claude Code y OpenCode, usa sus propios comandos.                                                       |
| `NOT_FOUND`                | La sesión, la ejecución, la solicitud de permiso o la opción no existe.                                                                                                                                                                                      | Si se trata de una sesión, usa el agente y el directorio de la primera ejecución o inicia una nueva sesión. Ignora el error si la solicitud de permiso ya se ha cerrado. |
| `LOGIN_IN_PROGRESS`        | Ya hay un inicio o cierre de sesión del mismo agente en curso en esta conexión.                                                                                                                                                                              | Complétalo o cancélalo.                                                                                                                                                  |
| `CANCELLED`                | El usuario o la aplicación canceló la solicitud.                                                                                                                                                                                                             | Ninguna.                                                                                                                                                                 |
| `AGENT_NOT_INSTALLED`      | `byoa` no encontró el programa.                                                                                                                                                                                                                              | [Instala el agente](/es/guide/byoa/agents#install).                                                                                                                      |
| `AGENT_INCOMPATIBLE`       | El programa es anterior a la versión mínima o es una versión de OpenCode en la que `byoa` no puede hacer que el agente solicite permiso.                                                                                                                     | Actualiza el agente. Si se trata de una nueva versión principal de OpenCode, actualiza `byoa`.                                                                           |
| `LOGIN_REQUIRED`           | El agente no tiene una sesión iniciada o la sesión ha caducado.                                                                                                                                                                                              | Vuelve a iniciar sesión.                                                                                                                                                 |
| `LOGIN_FAILED`             | El proveedor rechazó el inicio de sesión o el usuario no lo completó a tiempo.                                                                                                                                                                               | Vuelve a intentarlo. Si vuelve a fallar, inicia sesión directamente con el agente para ver su mensaje.                                                                   |
| `USAGE_LIMIT_REACHED`      | Se ha agotado la cuota de uso del plan o de la cuenta de API.                                                                                                                                                                                                | Espera hasta la hora indicada en `retryTime`, si se ha establecido, o usa otro agente.                                                                                   |
| `DIRECTORY_NOT_ALLOWED`    | La política no permite el directorio de trabajo. Un enlace simbólico puede apuntar a otro directorio.                                                                                                                                                        | Permite el directorio con `allow_directory` y abre una nueva conexión.                                                                                                   |
| `AUTO_APPROVE_NOT_ALLOWED` | La política no permite la aprobación automática.                                                                                                                                                                                                             | Inicia la ejecución sin aprobación automática o llama a `allow_auto_approve()`.                                                                                          |
| `AGENT_FAILED`             | El proceso del agente falló, finalizó o envió datos que `byoa` no puede interpretar.                                                                                                                                                                         | Consulta [El agente ha fallado](#agent-failed).                                                                                                                          |

Un `ByoaError` sin código significa que la conexión con `byoa` se cerró antes de recibir la respuesta.

## El agente ha fallado {#agent-failed}

`byoa` descarta la salida de error del agente porque puede contener instrucciones y rutas. El mensaje de `byoa` solo indica el paso que falló:

| Mensaje                                                     | Causa                                                                                                                             |
| ----------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                   | El sistema operativo no pudo iniciar el programa. Comprueba sus permisos y, si lo instalaste con npm, que `node` esté disponible. |
| `the agent did not answer <step> in time`                   | El programa se inició, pero no respondió, por ejemplo, porque está esperando a que se complete su configuración inicial.          |
| `the agent rejected <step> with error <number>`             | El agente devolvió un error. Grok, Antigravity y OpenCode también indican de esta forma que se ha alcanzado un límite de uso.     |
| `the agent process ended during <step>`                     | El programa se detuvo, por ejemplo, tras un fallo o una actualización.                                                            |
| `claude ended without a result`                             | Claude Code se detuvo antes de que terminara el turno. Una posible causa es un archivo de configuración incorrecto.               |
| `codex failed the turn`, `claude failed the turn`           | La solicitud al modelo falló, por ejemplo, por un problema de red.                                                                |
| `the agent ended the turn before it was complete`           | El agente terminó el turno sin obtener un resultado.                                                                              |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration` | Corrige o elimina esta variable de entorno.                                                                                       |

Para encontrar la causa, ejecuta el agente directamente en el mismo directorio y con la misma instrucción.

BYOA no repite la ejecución. Revisa tus archivos antes de volver a iniciarla, ya que el agente podría haber modificado algunos.

## Mensajes de la línea de comandos

| Mensaje                                                                                   | Solución                                                                                                                                                        |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | Ejecuta el comando que aparece en el mensaje. OpenCode muestra un mensaje similar.                                                                              |
| `unknown agent "<name>"`                                                                  | Usa `codex`, `claude-code`, `grok`, `antigravity` u `opencode`.                                                                                                 |
| `must be <agent>=<path> with a known agent`                                               | Corrige el valor de `--agent-path`, por ejemplo, `claude-code=/usr/local/bin/claude`.                                                                           |
| `agy does not support this login method`                                                  | Ejecuta `byoa login antigravity` sin `--device-code`.                                                                                                           |
| `log out with the claude command`                                                         | Ejecuta `claude auth logout`. Para OpenCode, ejecuta `opencode auth logout`.                                                                                    |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | Ejecuta `byoa` en una terminal con la instrucción como argumento o lee la advertencia sobre la [aprobación automática](/es/guide/byoa/runs#automatic-approval). |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | Ejecuta `byoa` en una terminal para poder responder.                                                                                                            |
| `serve needs --stdio and takes no argument`                                               | Ejecuta `byoa serve --stdio`.                                                                                                                                   |

## La compilación falla

- **Cargo no puede seleccionar una versión de `tauri`.** El plugin requiere exactamente la versión `3.0.0-alpha.6` de `tauri`. Especifica esta versión en `Cargo.toml`. Tauri 2 no funciona.
- **npm informa de un conflicto con `@tauri-apps/api`.** Instala `@tauri-apps/api@3.0.0-alpha.3`. La versión `latest` es para Tauri 2.
- **La compilación indica que una ruta de recursos en `binaries/` no existe.** Obtén el archivo `byoa` para la plataforma de destino de la compilación. Su nombre debe terminar con el identificador de la plataforma de destino.
- **Rust indica que la edición o la versión no es compatible.** Actualiza Rust a la versión 1.95 o posterior.
- **TypeScript no encuentra `@delino/byoa-react`.** Establece `moduleResolution` en `bundler` o `nodenext`.

## Obtener ayuda

[Abre una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Incluye la salida de `byoa version`, el agente y su versión, el sistema operativo, el código de error y el registro. Elimina los nombres de cuenta y los datos privados.
