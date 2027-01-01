# Referencia de la CLI

El comando `delino sandrun` permite usar sesiones de desarrollo desde una terminal o un script. La CLI de Delino también incluye el [servidor MCP](/es/guide/sandrun/mcp) para agentes de programación.

## Instalación y actualización

Descargue el archivo para su sistema desde la página de [versiones de la CLI de Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). También incluye los comandos de [OwnSand](/es/guide/ownsand/cli), [SandCrew](/es/guide/sandcrew) y [SandFlow](/es/guide/sandflow).

| Sistema | Archivos                                               |
| ------- | ------------------------------------------------------ |
| Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
| macOS   | `delino-darwin-amd64`, `delino-darwin-arm64`           |
| Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

Cada versión también incluye `SHA256SUMS`. En Linux, verifique la descarga desde el mismo directorio:

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

En macOS, use `shasum -a 256 --ignore-missing -c SHA256SUMS`.

A continuación, instale el archivo. En Linux y macOS:

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

La CLI no se actualiza automáticamente. Para actualizarla, instale el archivo de una versión más reciente. Para desinstalarla, elimine el archivo y el directorio de configuración.

## Autenticación

La CLI necesita una [clave de API personal](/es/guide/sandrun/organization) en la variable de entorno `SANDRUN_API_KEY`. No hay ninguna opción para indicar la clave porque otros usuarios del equipo pueden leer las líneas de comandos.

Una clave de API personal solo funciona con `delino sandrun session` y `delino mcp`. Todos los demás comandos que leen o modifican datos requieren iniciar sesión con `delino login`. Para iniciar sesión se necesita un ID de aplicación que Delino no publica en esta versión, por lo que `delino login` se detiene con este error:

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

Use la [consola](https://console.delino.io/products/sandrun) para estas tareas:

| Comandos                      | Página de la consola                                             |
| ----------------------------- | ---------------------------------------------------------------- |
| `org list`                    | El selector de organizaciones y **Configuración** → **Miembros** |
| `org-settings`                | **SandRun** → **Configuración**                                  |
| `github`                      | **Integraciones**                                                |
| `profile`                     | **Perfiles de ejecutor**                                         |
| `request`, `runner`, `status` | **Solicitudes**, **Ejecutores**, **Vista general**               |
| `api-key`                     | **Claves de API**                                                |

## Seleccionar la organización

Copie el ID de la organización en **OwnSand** → **Configuración**. SandRun usa el mismo ID. El nombre de la URL no es el ID.

La CLI usa el primero de estos valores que esté disponible:

1. la opción `--org <organization-id>`
2. la variable de entorno `SANDRUN_ORG`
3. el ID que guardó `delino sandrun org use <organization-id>`

Si usa una clave de API, seleccione la organización en la que usted creó la clave. Si selecciona otra organización, la CLI muestra `not_found: organization not found`.

## Opciones globales

| Opción                | Efecto                                                                           |
| --------------------- | -------------------------------------------------------------------------------- |
| `--org <id>`          | Selecciona la organización.                                                      |
| `--output text\|json` | Selecciona el formato de salida. El predeterminado es `text`.                    |
| `--no-color`          | Desactiva los colores.                                                           |
| `--verbose`           | Escribe los registros de depuración en la salida de error estándar.              |
| `--api-url <url>`     | Usa otra dirección de API. La predeterminada es `https://sandrun.api.delino.io`. |

Puede escribir las opciones globales antes o después del comando. En los comandos con un separador `--`, escríbalas antes del separador.

## Comandos de sesión

| Comando                                                                     | Función                                                                                        |
| --------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| `delino sandrun session profiles`                                           | Enumera los perfiles de ejecutor para las sesiones de desarrollo.                              |
| `delino sandrun session create [flags] <profile-name>`                      | Crea una sesión y muestra sus datos.                                                           |
| `delino sandrun session wait [flags] <session-id>`                          | Espera hasta que la sesión esté en ejecución o finalice.                                       |
| `delino sandrun session list [flags]`                                       | Enumera sus sesiones que no han finalizado.                                                    |
| `delino sandrun session get <session-id>`                                   | Muestra los datos de una sesión.                                                               |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | Copia un árbol de trabajo de Git al espacio de trabajo. Por defecto, usa el directorio actual. |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | Ejecuta un comando.                                                                            |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | Muestra la salida y el resultado de un comando iniciado con `exec`.                            |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | Copia un archivo o directorio a su equipo.                                                     |
| `delino sandrun session pause <session-id>`                                 | Pausa una sesión.                                                                              |
| `delino sandrun session resume <session-id>`                                | Pone en cola una sesión en pausa para continuarla.                                             |
| `delino sandrun session delete <session-id>`                                | Elimina una sesión o la cancela si está en espera.                                             |

| Comando  | Opción                       | Valor predeterminado | Efecto                                                        |
| -------- | ---------------------------- | -------------------- | ------------------------------------------------------------- |
| `create` | `--label <text>`             | —                    | Un nombre para mostrar, de hasta 100 caracteres               |
| `create` | `--client-request-id <uuid>` | —                    | Un UUID v7 para que un reintento devuelva la misma sesión     |
| `create` | `--wait <duration>`          | sin espera           | Espera hasta que la sesión esté en ejecución o finalice       |
| `wait`   | `--timeout <duration>`       | sin límite           | Deja de esperar una vez transcurrido este tiempo              |
| `list`   | `--all`                      | desactivada          | Incluye las sesiones de otros miembros                        |
| `list`   | `--include-ended`            | desactivada          | Incluye las sesiones que han finalizado                       |
| `sync`   | `--force`                    | desactivada          | Elimina el bloqueo de una operación `sync` que se detuvo      |
| `exec`   | `--cwd <directory>`          | espacio de trabajo   | El directorio del comando                                     |
| `exec`   | `--env KEY=VALUE`            | —                    | Una variable de entorno. Puede repetir la opción.             |
| `exec`   | `--timeout <duration>`       | sin límite           | Detiene el comando una vez transcurrido este tiempo           |
| `attach` | `--stdout-offset <bytes>`    | `0`                  | El primer byte de la salida estándar que se mostrará          |
| `attach` | `--stderr-offset <bytes>`    | `0`                  | El primer byte de la salida de error estándar que se mostrará |

Una duración es un número con una unidad, como `30s`, `10m`, `2h` o `1h30m`. Para indicar días, use un número entero, como `2d`.

En [Sesiones de desarrollo](/es/guide/sandrun/dev-sessions) se explica cómo usar los comandos.

## Otros comandos

| Comando                                             | Función                                                                                                                           |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `delino mcp [--service <name>] [--pass-env <name>]` | Inicia el [servidor MCP](/es/guide/sandrun/mcp).                                                                                  |
| `delino mcp install claude-code\|codex\|opencode`   | Registra el servidor MCP de Delino en el cliente seleccionado.                                                                    |
| `delino sandrun org use <organization-id>`          | Guarda la organización predeterminada. Si usa una clave de API, la CLI guarda el ID sin comprobarlo.                              |
| `delino sandrun version`                            | Muestra la versión.                                                                                                               |
| `delino sandrun help`                               | Enumera todos los comandos. Para ver las opciones de un comando, use `--help`, por ejemplo, `delino sandrun session exec --help`. |

## Variables de entorno

| Variable            | Uso                                                        |
| ------------------- | ---------------------------------------------------------- |
| `SANDRUN_API_KEY`   | La clave de API personal                                   |
| `SANDRUN_ORG`       | El ID de la organización                                   |
| `SANDRUN_API_URL`   | La dirección de la API, igual que `--api-url`              |
| `DELINO_CONFIG_DIR` | Cambia el directorio de configuración compartido de Delino |
| `NO_COLOR`          | Desactiva los colores                                      |

De forma predeterminada, la CLI guarda la organización seleccionada en `~/.config/delino/sandrun/config.json` en Linux, `~/Library/Application Support/delino/sandrun/config.json` en macOS y `%AppData%\delino\sandrun\config.json` en Windows. Si configura `DELINO_CONFIG_DIR`, la CLI guarda la organización en `$DELINO_CONFIG_DIR/sandrun/config.json`. La CLI no guarda la clave de API.

## Códigos de salida

| Código | Significado                                                                  |
| ------ | ---------------------------------------------------------------------------- |
| `0`    | Operación correcta                                                           |
| `1`    | La operación falló o la sesión no estaba en ejecución al finalizar la espera |
| `2`    | La línea de comandos es incorrecta                                           |
| `130`  | Usted interrumpió `exec` o `attach`                                          |

En formato de texto, `session exec` y `session attach` devuelven el código de salida del comando o uno de estos códigos:

| Código    | Significado                                                              |
| --------- | ------------------------------------------------------------------------ |
| `124`     | El tiempo de espera de `--timeout` se agotó y el comando se detuvo.      |
| `125`     | La sesión finalizó antes que el comando.                                 |
| `127`     | El comando no pudo iniciarse, por ejemplo, porque el programa no existe. |
| `128` + n | La señal n finalizó el comando.                                          |
| `255`     | La conexión falló o se perdió parte de la salida.                        |

Un comando también puede devolver estos mismos códigos. Para conocer el resultado exacto en un script, use el formato JSON.

## Salida JSON

Con `--output json`, cada comando escribe JSON en la salida estándar. Los errores se envían como texto a la salida de error estándar.

Las listas tienen un campo que contiene un array:

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` y `session attach` muestran un objeto por línea. En este formato, el código de salida es `255` después de un `stream_error` o si se perdió parte de la salida. En los demás casos, es `0` después de un resultado final. Lea `exit_code` para conocer el resultado.

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| Evento             | Significado                                                                                                |
| ------------------ | ---------------------------------------------------------------------------------------------------------- |
| `started`          | El comando se inició.                                                                                      |
| `stdout`, `stderr` | Una parte de la salida en `data`, con su posición en `offset`                                              |
| `output_truncated` | Una parte de la salida ya no está disponible.                                                              |
| `exited`           | El comando finalizó, con `exit_code` o `signal`, y `timed_out`.                                            |
| `failed`           | El comando no pudo iniciarse. `reason` y `message` indican la causa.                                       |
| `sandbox_ended`    | La sesión finalizó antes que el comando.                                                                   |
| `stream_error`     | La conexión falló, pero es posible que el comando siga en ejecución. Use `attach` con los desplazamientos. |
