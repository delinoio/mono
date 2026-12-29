# Referencia de comandos

En esta página se enumeran los comandos, las opciones, los códigos de salida y las variables de entorno de `byoa`. Para las tareas habituales, consulte [Línea de comandos](/es/guide/byoa/command-line).

`byoa <command> --help` muestra las opciones de un comando. Las opciones pueden ir antes o después de los argumentos. `--flag value` y `--flag=value` son equivalentes. Después de `--`, todo se interpreta como argumento.

Los nombres de los agentes son `codex`, `claude-code`, `grok`, `antigravity` y `opencode`.

## Opciones de todos los comandos

Estas opciones funcionan con `status`, `login`, `logout`, `run` y `serve`:

| Opción                        | Valor predeterminado                     | Función                                                                                                   |
| ----------------------------- | ---------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| `--agent-path <agent>=<path>` | [Búsqueda](/es/guide/byoa/agents#search) | Usa este ejecutable para el agente. La ruta debe ser absoluta. Repita la opción para indicar más agentes. |
| `--log-level <level>`         | `warn` e `info` para `serve`             | El nivel de registro en stderr: `debug`, `info`, `warn` o `error`.                                        |

## byoa status

```sh
byoa status [--json]
```

Muestra una línea por agente con su nombre, versión y estado.

| Opción   | Valor predeterminado | Función                                                                                            |
| -------- | -------------------- | -------------------------------------------------------------------------------------------------- |
| `--json` | Desactivada          | Muestra un único objeto JSON con el [estado de los agentes](/es/guide/byoa/protocol#agent-status). |

El código de salida es 0 incluso cuando ningún agente está listo.

## byoa login

```sh
byoa login [--device-code] <agent>
```

Inicia el proceso de inicio de sesión del agente, muestra la página o el código en stderr y espera a que finalice el proceso.

| Opción          | Valor predeterminado                     | Función                                                                    |
| --------------- | ---------------------------------------- | -------------------------------------------------------------------------- |
| `--device-code` | Desactivada. Grok siempre usa un código. | Inicia sesión con un código de un solo uso. Funciona con `codex` y `grok`. |

En el caso de `claude-code` y `opencode`, el comando falla y muestra el comando de inicio de sesión del agente.

## byoa logout

```sh
byoa logout <agent>
```

Cierra la sesión del agente en todos los programas que usan la misma instalación. Funciona con `codex`, `grok` y `antigravity`. No pide confirmación.

## byoa run

```sh
byoa run [flags] <prompt>
```

Ejecuta un turno. La respuesta se envía a stdout y todo lo demás a stderr. Si hay varios argumentos, se combinan en una sola instrucción, separados por espacios. Si la instrucción es `-`, se lee stdin hasta el final.

| Opción                           | Valor predeterminado         | Función                                                               |
| -------------------------------- | ---------------------------- | --------------------------------------------------------------------- |
| `--agent`                        | `codex`                      | El agente.                                                            |
| `--dir`                          | El directorio actual         | El directorio de trabajo. La ruta puede ser relativa.                 |
| `--model`                        | El predeterminado del agente | El nombre del modelo del agente.                                      |
| `--session`                      | Una sesión nueva             | Continúa la sesión con este ID.                                       |
| `--auto-approve`                 | Desactivada                  | Permite que el agente actúe sin pedir permiso.                        |
| `--allow-codex-persistent-rules` | Desactivada                  | Ofrece opciones para autorizar comandos de Codex de forma permanente. |
| `--no-color`                     | Desactivada                  | Muestra la salida sin colores.                                        |

`byoa` solo pide permiso cuando stdin y stderr son terminales y stdin no contiene la instrucción. En caso contrario, rechaza la solicitud. Si el agente no ofrece ninguna opción para rechazarla, `byoa` detiene la ejecución con un error.

Con `--allow-codex-persistent-rules`, puede autorizar el prefijo completo del comando que aparece en la opción. Codex guarda la autorización de forma permanente para todas sus sesiones y proyectos, incluidos los comandos coincidentes con argumentos adicionales.

`byoa` elimina los caracteres de control del texto de un agente antes de mostrarlo. Si una descripción ocupa varias líneas, cada línea después de la primera comienza con `|`.

## byoa serve

```sh
byoa serve --stdio [flags]
```

Ofrece el [protocolo](/es/guide/byoa/protocol) a una aplicación a través de stdin y stdout hasta que se cierra stdin.

| Opción                           | Valor predeterminado                            | Función                                                                                                                                |
| -------------------------------- | ----------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `--stdio`                        | Obligatoria                                     | Usa stdin y stdout.                                                                                                                    |
| `--allow-dir <directory>`        | Ninguno. No se puede iniciar ninguna ejecución. | Permite ejecuciones en este directorio y sus subdirectorios. La ruta debe ser absoluta. Repita la opción para indicar más directorios. |
| `--allow-auto-approve`           | Desactivada                                     | Permite ejecuciones en las que el agente actúa sin pedir permiso.                                                                      |
| `--allow-codex-persistent-rules` | Desactivada                                     | Permite a los usuarios autorizar prefijos de comandos de Codex de forma permanente.                                                    |
| `--deny-codex-persistent-rules`  | Desactivada                                     | Mantiene desactivadas las autorizaciones permanentes de Codex y exige un ejecutable compatible con la opción.                          |

Un ejecutable anterior rechaza cualquiera de las dos opciones antes de atender solicitudes. Al configurar la política de la aplicación, elija una de las dos opciones. Si pasa ambas, el comando devuelve un error de uso.

## byoa version

```sh
byoa version
```

Muestra solo la versión, por ejemplo, `0.2.6`. `byoa --version` hace lo mismo.

## Códigos de salida {#exit-codes}

| Código | Significado                                                                                                                                                   |
| ------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0      | El comando se ejecutó correctamente.                                                                                                                          |
| 1      | El comando falló. En el caso de `run`, esto incluye una solicitud denegada, un límite propio del agente y un turno que terminó tras el rechazo de una acción. |
| 2      | Los argumentos son incorrectos, por ejemplo, un nombre de agente desconocido.                                                                                 |
| 130    | Usted detuvo el comando, por ejemplo, con Ctrl+C.                                                                                                             |

La primera vez que pulsa Ctrl+C, se detiene el agente y luego `byoa`. Si lo pulsa por segunda vez, `byoa` finaliza de inmediato.

## Variables de entorno

| Variable   | Efecto                                                      |
| ---------- | ----------------------------------------------------------- |
| `NO_COLOR` | Si no está vacía, `byoa run` muestra la salida sin colores. |
| `PATH`     | El primer lugar donde `byoa` busca los agentes.             |

`byoa` no tiene archivo de configuración ni variables propias. Pasa todo su entorno al agente, por lo que una variable del agente, como `ANTHROPIC_API_KEY`, también funciona durante una ejecución. Además, añade a `PATH` el directorio del agente y los [directorios de instalación habituales](/es/guide/byoa/agents#search).

BYOA establece la variable `OPENCODE_PERMISSION` u `OPENCODE_CONFIG_CONTENT` para [OpenCode](/es/guide/byoa/agents#opencode).
