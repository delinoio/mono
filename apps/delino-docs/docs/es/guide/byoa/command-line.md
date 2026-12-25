# Línea de comandos

El comando `byoa` muestra los agentes de programación de tu equipo, permite iniciar sesión en ellos y los ejecuta. Esta página explica cómo usarlo en una terminal. Para usar `byoa` en una aplicación, consulta [Integración con Tauri](/es/guide/byoa/tauri).

## Instalación

Descarga el ejecutable para tu plataforma desde la [versión `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). No hay ningún paquete para Homebrew, npm ni otros gestores de paquetes.

| Plataforma           | Archivo                  |
| -------------------- | ------------------------ |
| Linux, `amd64`       | `byoa-linux-amd64`       |
| Linux, `arm64`       | `byoa-linux-arm64`       |
| macOS, Intel         | `byoa-darwin-amd64`      |
| macOS, Apple silicon | `byoa-darwin-arm64`      |
| Windows, `amd64`     | `byoa-windows-amd64.exe` |
| Windows, `arm64`     | `byoa-windows-arm64.exe` |

En macOS o Linux:

1. Descarga el archivo y `SHA256SUMS`. Este ejemplo es para Linux en `amd64`:

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. Verifica la descarga. En Linux:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   En macOS:

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   El comando muestra el nombre del archivo y `OK`.

3. Instálalo en un directorio incluido en tu `PATH`:

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. Comprueba la instalación:

   ```sh
   byoa version
   ```

   El comando muestra `0.1.0`.

En Windows, cambia el nombre del archivo a `byoa.exe` y muévelo a un directorio incluido en tu `PATH`. Los archivos de macOS están firmados y notarizados. Los archivos de Windows no están firmados, por lo que Windows puede mostrar una advertencia antes de la primera ejecución.

Para actualizar `byoa`, sustituye el archivo por el de una versión más reciente. Para desinstalarlo, elimina el archivo. `byoa` no almacena ajustes ni datos.

## Consulta tus agentes

```sh
byoa status
```

La salida contiene una línea por cada agente compatible:

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| Estado                              | Significado y siguiente paso                                                                                                  |
| ----------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `ready`                             | Puedes ejecutar el agente. A continuación se muestra la cuenta, el plan o `API key` si el agente proporciona esa información. |
| `logged out`                        | Inicia sesión con `byoa login` o con el comando que aparece en la línea.                                                      |
| `not installed`                     | `byoa` no encontró el programa. [Instala el agente](/es/guide/byoa/agents#install).                                           |
| `too old, needs <version> or later` | Actualiza el agente.                                                                                                          |
| `login state unknown`               | El agente no respondió. Inicia el propio agente para averiguar el motivo.                                                     |

OpenCode siempre aparece como `ready` porque tiene modelos que no requieren iniciar sesión.

Para usarlo en un script, ejecuta `byoa status --json`. Muestra un único objeto JSON con los [campos del protocolo](/es/guide/byoa/protocol#agent-status).

## Iniciar sesión

`byoa` inicia el proceso de inicio de sesión del agente. El agente almacena la credencial y `byoa` nunca la lee.

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- En el caso de Codex, el comando muestra la dirección de una página. Ábrela y completa el inicio de sesión en este equipo. Con `--device-code`, el comando muestra la dirección de una página y un código, y puedes usar un navegador en otro equipo.
- En el caso de Grok, el inicio de sesión siempre se realiza con un código.
- En el caso de Antigravity, el agente abre tu navegador. El comando también muestra la dirección de la página.
- En el caso de Claude Code y OpenCode, `byoa` no puede iniciar el proceso de inicio de sesión. Muestra el comando del agente: `claude auth login` u `opencode auth login`.

El comando espera hasta que completes el inicio de sesión y luego muestra, por ejemplo, `Codex is logged in.` Para detenerlo, pulsa Ctrl+C.

Para cerrar sesión en Codex, Grok o Antigravity:

```sh
byoa logout codex
```

**Advertencia:** El cierre de sesión se aplica al agente instalado, no solo a `byoa`. La sesión del agente se cierra en tu terminal y en todas las demás aplicaciones.

## Ejecutar una instrucción {#run-a-prompt}

Ve al directorio de tu proyecto y pasa la instrucción como argumento:

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

Si no especificas `--agent`, `byoa` usa Codex. La respuesta se envía a stdout. Las acciones, las preguntas y el ID de sesión se envían a stderr:

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

Introduce el número de una opción y pulsa Intro. Las opciones las proporciona el agente y pueden variar.

Para detener la ejecución, pulsa Ctrl+C. Los cambios que el agente ya haya realizado se conservan en tus archivos.

### Continuar una conversación

Indica el ID de sesión de la ejecución anterior. Usa el mismo agente y el mismo directorio:

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

Cada ejecución usa el modelo predeterminado del agente, a menos que añadas `--model`. No se usa el modelo de la ejecución anterior.

### Uso en un script

Para leer la instrucción desde un archivo o una tubería, usa `-` como instrucción:

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

`byoa` no puede hacer preguntas cuando stdin o stderr no están conectados a una terminal, o cuando stdin contiene la instrucción. En esos casos, rechaza cada solicitud de permiso y muestra:

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

Una ejecución puede terminar con el código de salida 0 incluso después de que se rechace una acción, porque el agente puede continuar sin realizarla. Comprueba la respuesta.

Para permitir que el agente actúe sin hacer preguntas, añade `--auto-approve`.

**Advertencia:** Con `--auto-approve`, el agente puede ejecutar cualquier comando y modificar cualquier archivo que tu cuenta de usuario le permita. En el caso de Codex, esto también desactiva su entorno aislado. Usa esta opción solo en una máquina virtual o un contenedor que no contenga datos importantes.

Una ejecución termina con el código de salida 1 si falla, si el modelo rechaza la solicitud o si el agente se detiene al alcanzar su propio límite. Consulta [todos los códigos de salida](/es/guide/byoa/command-reference#exit-codes).

## Siguientes pasos

- [Agentes compatibles](/es/guide/byoa/agents) describe las diferencias entre los agentes.
- [Referencia de comandos](/es/guide/byoa/command-reference) enumera todas las opciones.
