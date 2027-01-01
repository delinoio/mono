# Servidor MCP

La CLI de Delino incluye un servidor de Model Context Protocol (MCP). Con él, un agente de programación en su equipo puede crear una [sesión de desarrollo](/es/guide/sandrun/dev-sessions), copiar sus archivos, compilar y ejecutar pruebas en otro sistema. Por ejemplo, un agente en Linux puede ejecutar las pruebas de macOS.

`delino mcp` se ejecuta como un proceso local del agente y utiliza la entrada y la salida estándar. No abre ningún puerto de red.

Las sesiones de desarrollo de SandRun siguen siendo compatibles. Para nuevos flujos de trabajo de desarrollo, utilice directamente [sandboxes de OwnSand](/es/guide/ownsand/sandboxes), [sesiones de SandCrew](/es/guide/sandcrew) o [flujos de trabajo de SandFlow](/es/guide/sandflow).

Sustituya las entradas anteriores de los servidores por una sola entrada `delino`. Limite el acceso con `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` o `--service sandrun`. De forma predeterminada, la puerta de enlace es de solo lectura y cada servicio Sand se activa al seleccionar una organización.

El cliente muestra dos herramientas. Pase una función de JavaScript como `code` a `search` para buscar operaciones o a `execute` para invocarlas. Cada script se ejecuta en un sandbox nuevo. Envíe por separado los cambios que requieran aprobación.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## Antes de empezar

1. Instale la CLI y cree una clave de API personal, tal como se explica en la [Guía de inicio rápido](/es/guide/sandrun/quickstart).
2. Compruebe que `delino sandrun session profiles` muestre un perfil con las herramientas de su proyecto.
3. Defina `SANDRUN_API_KEY` en la terminal desde la que usted inicia el agente. En Bash:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   La [Guía de inicio rápido](/es/guide/sandrun/quickstart) muestra los comandos para zsh y PowerShell.

No escriba la clave en un archivo de configuración que vaya a incluir en un commit.

## Configurar Claude Code

Cree el archivo `.mcp.json` en la raíz del proyecto. Claude Code sustituye `${SANDRUN_API_KEY}` por el valor de su entorno, por lo que usted puede incluir el archivo en un commit.

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Inicie Claude Code y autorice el servidor. `/mcp` muestra su estado.

## Configurar Codex

Añada esta tabla a `~/.codex/config.toml` o a `.codex/config.toml` en el proyecto. `env_vars` permite que Codex pase la variable al servidor.

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

De forma predeterminada, Codex interrumpe las llamadas a herramientas después de 60 segundos. Las herramientas de SandRun responden en un máximo de 50 segundos, por lo que no tiene que cambiar `tool_timeout_sec`. En Codex, `/mcp` muestra el estado del servidor.

## Configurar Cursor

Cree `.cursor/mcp.json` en el proyecto o `~/.cursor/mcp.json` para todos los proyectos:

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

Inicie Cursor desde una terminal en la que esté definida la variable o defina la variable para su cuenta de usuario.

## Configurar otro agente

Cualquier cliente MCP que inicie servidores locales puede usar SandRun. El comando es `delino mcp`. Si guardó la organización con `delino sandrun org use`, puede omitir `--org`.

En Windows, use la ruta completa a `delino.exe` si el agente no encuentra el comando.

## Opciones

| Opción              | Efecto                                                                                                                                                                                                                      |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--org <id>`        | ID de organización de los servicios Sand seleccionados. Si se omite, cada servicio usa su propia variable de organización (`OWNSAND_ORG`, `SANDCREW_ORG`, `SANDFLOW_ORG` o `SANDRUN_ORG`) y luego su organización guardada. |
| `--service <name>`  | Restringe el servidor a servicios específicos (`gateway`, `ownsand`, `sandcrew`, `sandflow` o `sandrun`). Puede repetir la opción.                                                                                          |
| `--pass-env <name>` | Pasa una variable de entorno del servidor a cada comando de una sesión de SandRun. Puede usar la opción más de una vez.                                                                                                     |
| `--verbose`         | Escribe más registros en la salida de error estándar.                                                                                                                                                                       |

Para registrar el servidor automáticamente en un cliente compatible, ejecute `delino mcp install claude-code`, `delino mcp install codex` o `delino mcp install opencode`.

Use `--pass-env` para los secretos que necesite una compilación, por ejemplo, `--pass-env NPM_TOKEN`. La variable también debe estar en el entorno del servidor, así que añádala a `env` o `env_vars` en la configuración. El agente no puede seleccionar otras variables y los resultados de las herramientas no incluyen el valor. Sin embargo, si un comando imprime el valor, el agente lo verá.

## Herramientas

Todas las herramientas usan la organización del servidor. Cada llamada espera un máximo de 50 segundos. Si el trabajo tarda más, continúa y el agente vuelve a consultar el estado.

| Herramienta       | Argumentos                                                                                                   | Resultado                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                            | Los perfiles de sesión de desarrollo: nombre, sistema invitado, recursos, ruta del espacio de trabajo y límites de tiempo |
| `create_session`  | `profile`, `label`, `client_request_id` (los dos últimos son opcionales)                                     | El ID de la sesión y su estado. No espera.                                                                                |
| `wait_session`    | `session_id`, `wait_seconds` (opcional)                                                                      | El estado cuando la sesión empieza a ejecutarse o termina, o al finalizar la espera                                       |
| `list_sessions`   | `include_ended` (opcional)                                                                                   | Sus propias sesiones                                                                                                      |
| `get_session`     | `session_id`                                                                                                 | Una sesión                                                                                                                |
| `delete_session`  | `session_id`                                                                                                 | El estado final                                                                                                           |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds` (los tres últimos son opcionales)                        | La cantidad de archivos copiados, eliminados y omitidos, o un `transfer_id`                                               |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds` (los cuatro últimos son opcionales) | El código de salida y la salida, o `running: true` con un `exec_id`                                                       |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds` (opcional)                         | La salida a partir de las posiciones indicadas y el código de salida si el comando ha terminado                           |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds` (opcional)                                          | La ruta local y la cantidad de archivos y bytes, o un `transfer_id`                                                       |
| `transfer_status` | `transfer_id`, `wait_seconds` (opcional)                                                                     | El progreso o el resultado de una operación de `sync` o `download`                                                        |

- `wait_seconds` es un número entero entre 0 y 50. El valor predeterminado es 50.
- `command` es una lista con el programa y sus argumentos, por ejemplo, `["npm", "test"]`. Para usar tuberías o variables, el agente inicia un intérprete de comandos: `["sh", "-c", "npm test | tail"]`.
- `client_request_id` es un UUID v7. Cuando el agente repite `create_session` con el mismo ID, perfil y etiqueta, obtiene la primera sesión en lugar de una segunda.
- `timeout_seconds` detiene el comando una vez transcurrido este tiempo. De forma predeterminada, no hay límite.
- `local_path` es relativa al directorio en el que se ejecuta el servidor, que normalmente es la raíz del proyecto. `sync` usa este directorio si se omite el argumento.
- `exec` devuelve los primeros 8 KiB y los últimos 24 KiB de la salida nueva. El campo `omitted` indica las posiciones del resto de la salida, que se puede leer con `exec_output`.
- Cada sesión ejecuta un solo `sync` a la vez. Mientras hay uno activo, otra llamada a `sync` para la misma sesión falla con `failed_precondition`, incluso con `force`. El mensaje de error indica el `transfer_id` del `sync` activo, que el agente puede pasar a `transfer_status`.

Las reglas y los límites para archivos y comandos son los mismos que para las [sesiones de desarrollo](/es/guide/sandrun/dev-sessions).

## Ejemplo: corregir una prueba de macOS desde Linux

Usted le pide lo siguiente al agente de su equipo con Linux:

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

El agente sigue estos pasos:

1. Llama a `create_session` con el perfil `macos-dev` y luego a `wait_session` hasta que el estado sea `running`.
2. Usa `sync` para copiar los archivos de trabajo. Usted no tiene que confirmarlos antes en Git.
3. Llama a `exec` con `["make", "test-keychain"]`. El resultado muestra el fallo:

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. Modifica el código en su equipo, vuelve a llamar a `sync` y repite la prueba. `sync` solo envía los archivos modificados.
5. Usa `download` para copiar un resultado si usted lo necesita.
6. Llama a `delete_session` cuando la prueba pasa.

Si usa este flujo de trabajo con frecuencia, descríbalo en el archivo de instrucciones del proyecto, como `CLAUDE.md` o `AGENTS.md`. Indique el perfil y los comandos, y dígale al agente que elimine la sesión.

## Cuando el agente se detiene

Las sesiones de desarrollo no dependen del servidor MCP. Si el agente o su servidor se detienen, la sesión continúa hasta que alguien la elimina o se alcanza un límite de tiempo. En una conversación nueva, el agente puede encontrarla con `list_sessions`. El servidor MCP no tiene herramientas para pausar o reanudar una sesión. Use la [CLI](/es/guide/sandrun/cli) o la consola.

Si una operación de `sync` o `download` sigue activa, se detiene junto con el servidor. La siguiente llamada a `sync` envía los archivos que faltan.

## Seguridad

- El agente actúa en su nombre en la organización, pero solo en lo que respecta a las sesiones de desarrollo. No puede modificar perfiles, miembros ni integraciones.
- El agente puede subir todos los archivos que seleccione `sync` y guardar las descargas en cualquier ruta local en la que su cuenta de usuario tenga permisos de escritura.
- Cree una clave de API independiente para cada equipo o agente, con una fecha de caducidad. Así podrá revocar una clave sin afectar a las demás.

## Próximos pasos

- [Sesiones de desarrollo](/es/guide/sandrun/dev-sessions)
- [Solución de problemas](/es/guide/sandrun/troubleshooting)
