# Operar con un agente de IA

Un agente de IA como Claude Code, Codex u OpenCode puede operar la puerta de enlace por usted. Averigua por qué fallan las solicitudes, muestra sus cuentas y costes, cambia los alias y le ayuda a conectar una cuenta. Nunca recibe una clave de proveedor.

Esta página trata de un agente que administra la puerta de enlace. Para enviar las solicitudes de modelos de un agente a través de la puerta de enlace, [conecte el agente de programación](/es/guide/gateway/applications#coding-agents). Para limitar una ejecución de un agente, use las [ejecuciones de agentes](/es/guide/gateway/agent-runs).

Instale la [Delino CLI](/es/guide/getting-started/downloads) para usar MCP con su propia instalación o con [Gateway Cloud](/es/guide/gateway/cloud).

## Conectar el servidor MCP {#mcp}

`delino mcp` es un servidor local para Model Context Protocol (MCP). Usa su [inicio de sesión guardado](/es/guide/gateway/cli#saved-login) y llama a las mismas acciones de administración que la CLI.

Sustituya las entradas anteriores de los servidores por una sola entrada `delino`. Limite el acceso con `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` o `--service sandrun`. De forma predeterminada, la puerta de enlace es de solo lectura y cada servicio Sand se activa al seleccionar una organización.

El cliente muestra dos herramientas. Pase una función de JavaScript como `code` a `search` para buscar operaciones o a `execute` para invocarlas. Cada script se ejecuta en un sandbox nuevo. Envíe por separado los cambios que requieran aprobación.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. Guarde un inicio de sesión. Si es posible, use para el agente [su propia cuenta de servicio](#access).
2. Revise el cambio y, después, registre el servidor:

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   Use `codex` u `opencode` para los demás clientes. Para Gateway Cloud, añada `--cloud`.

3. Reinicie el cliente. Después pregunte, por ejemplo: «¿Por qué fallan mis solicitudes a través de la puerta de enlace?»

| Cliente     | Archivo que cambia                  |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` funciona en Linux y macOS. Solo cambia su propia entrada, conserva una copia de seguridad y no escribe ningún token en el archivo. Para eliminar la entrada, use `--undo`.
- Para otro cliente, registre el comando `delino` con el argumento `mcp`. El servidor usa la entrada y la salida estándar.
- `--url` y `--workspace` seleccionan otra puerta de enlace u otro espacio de trabajo. La entrada conserva estas opciones.

## Elegir qué puede hacer el agente {#levels}

`--allow` establece el nivel del servidor. Para cambiarlo, vuelva a ejecutar `mcp install`.

| Nivel                   | El agente puede                                                                                                                                                   |
| ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `read` (predeterminado) | Ver el estado: los problemas y sus causas, las cuentas, los grupos, los alias, los modelos, los cambios de precio, el uso y la configuración.                     |
| `configure`             | Cambiar además los ajustes que usted puede revertir: grupos, alias, precios, reglas de alerta, políticas y la configuración. No puede cambiar los proveedores.    |
| `manage`                | Conectar, reconectar y eliminar además cuentas, configurar un agente de programación con una clave virtual nueva y ejecutar las demás acciones de administración. |

Empiece con `read`. Seleccione un nivel superior solo cuando la tarea lo requiera.

El nivel solo limita el servidor MCP. Los [permisos](/es/guide/gateway/access#roles) del inicio de sesión limitan cada llamada. Un agente que puede ejecutar comandos con su usuario también puede usar directamente el inicio de sesión que usted ha guardado.

## Dar al agente su propio inicio de sesión {#access}

Una sesión personal termina a las 12 horas y tiene todos los permisos que usted tiene. Para un agente, cree una [cuenta de servicio](/es/guide/gateway/access#service-accounts) con fecha de caducidad y solo con los permisos que necesite:

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

En macOS, use `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ` en la primera línea. Después, guarde el token en el equipo del agente, con su cuenta de usuario, y elimine el archivo:

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| Nivel       | Permisos necesarios                    |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- El token guardado sustituye el inicio de sesión que usted ha guardado para la misma puerta de enlace. Si necesita ambos, ejecute el agente con otra cuenta de usuario del equipo.
- Una cuenta de servicio actúa en nombre de la persona que la creó. Puede usar y conectar las [cuentas propias](/es/guide/gateway/account-pools) de esa persona.
- Para retirar el acceso, use `service.revoke`. Las claves virtuales que la cuenta de servicio emitió para sí misma dejan de funcionar al mismo tiempo.
- Para Gateway Cloud, siga [Dar acceso propio a un programa](/es/guide/gateway/cloud#service-tokens).

## Aprobaciones {#approvals}

El agente necesita su aprobación antes de hacer cualquiera de estas cosas:

- Eliminar algo, por ejemplo, una cuenta.
- Emitir una clave virtual o conceder acceso.
- Sustituir una política, las reglas de alerta o la configuración completa.
- Ejecutar una acción de administración que pertenece al nivel `manage`.

Si el cliente puede mostrar un cuadro de diálogo, le muestra a usted el cambio y le pide aprobación. Si no puede, el agente recibe una vista previa y un valor de confirmación. El valor es válido una sola vez, durante 10 minutos y únicamente para ese cambio exacto. El agente debe mostrarle antes la vista previa.

Para cambiar una política, el agente usa la herramienta `set_policy`, que le muestra a usted la política nueva y la que sustituye. La herramienta general `run_action` rechaza `policy.set`.

**Advertencia:** Sin un cuadro de diálogo, la puerta de enlace no puede comprobar que el agente le haya preguntado a usted. Use las solicitudes de permiso de su cliente en las herramientas que cambian algo.

Estas tareas siempre le corresponden a usted:

- Declarar que una cuenta es de usted y que las condiciones del proveedor permiten usarla a través de una puerta de enlace.
- Iniciar sesión, contratar un plan y aceptar condiciones.
- Decidir sobre límites más altos y sobre solicitudes que tienen coste.

## Cómo se mantiene la clave fuera de la conversación {#keys}

Cuando un agente conecta una cuenta, la clave pasa de su navegador a la puerta de enlace. El agente nunca la ve:

1. El agente selecciona el servicio, el nombre y el grupo. En su equipo se abre una página con una dirección aleatoria en `127.0.0.1`.
2. Usted crea una clave en el proveedor, la pega en la página y confirma la declaración sobre la cuenta.
3. La puerta de enlace guarda la clave cifrada. El agente solo recibe el resultado de la comprobación y los pasos siguientes.

La página acepta un solo envío y se cierra a los 10 minutos. Solo está disponible en el equipo donde se ejecuta el servidor MCP.

- En OpenRouter, el agente puede iniciar el proceso de inicio de sesión. En ese caso, usted aprueba una clave nueva en lugar de copiar una.
- Cuando el agente configura un agente de programación, la clave virtual se guarda en un archivo privado. El agente solo recibe su ID.
- El servidor rechaza las entradas que contienen un secreto y oculta los secretos en los resultados.

No envíe ninguna clave en la conversación. Si lo ha hecho, elimine la clave en el proveedor y cree una nueva.

## Instalar la habilidad para agentes {#skill}

La habilidad indica a un agente los procedimientos habituales, las reglas para los secretos y las tareas que requieren su intervención. También ayuda a un agente que solo usa la CLI. El primer comando la instala y el segundo muestra su contenido:

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

Use `--undo` para eliminar la habilidad y `--dry-run` para ver antes el archivo. El comando no sustituye otra habilidad con el mismo nombre.

Si el directorio de habilidades del cliente cambió después de la instalación, una instalación nueva se detiene y muestra el archivo anterior. Ejecute primero `skill install` con `--undo`, que elimina el archivo anterior. Después, vuelva a instalar la habilidad.

## Usar otro programa {#api}

- `delino-gateway actions --json` devuelve todas las acciones de administración con su permiso, su esquema de entrada y un ejemplo. Otro programa puede llamar a [`action.describe`](/es/guide/gateway/cli#actions). `Destructive` marca una acción que necesita la aprobación de una persona. El comando usa su [inicio de sesión guardado](/es/guide/gateway/cli#saved-login) o `DELINO_GATEWAY_TOKEN`.
- `GET /llms.txt` en la puerta de enlace es un texto público breve para agentes. No contiene datos sobre su instalación.

## Pasos siguientes

- [Grupos de sus propias cuentas](/es/guide/gateway/account-pools) describe las cuentas que un agente puede conectar.
- [Usuarios y acceso](/es/guide/gateway/access) describe las cuentas de servicio y el registro de auditoría.
- [Referencia de comandos](/es/guide/gateway/cli) enumera todos los comandos.
