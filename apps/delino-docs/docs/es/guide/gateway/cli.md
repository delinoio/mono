# Referencia de comandos

`delino-gateway` reúne el servidor y la herramienta de administración en un solo ejecutable. `init` y el campo `ExpiresAt` de `service.create` se añadieron en la versión 0.3.0. Estas funciones requieren la versión 0.4.0 o posterior: `setup`, `whoami`, `logout`, las opciones `--save` y `--token`, las acciones para revisiones de precios y los campos `CachedUSD`, `CacheWriteUSD`, `Tiers` y `Clear`. `actions` y las acciones para cuentas y grupos requieren la versión 0.5.0 o posterior. `account` y `skill` requieren la versión 0.6.0 o posterior. `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` requiere la versión 0.7.0 o posterior.

## Comandos

| Comando                                                                | Función                                                                                                                   |
| ---------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | Inicia el servidor. Lee la [configuración](/es/guide/gateway/settings).                                                   |
| `delino-gateway bootstrap <email>`                                     | Crea el propietario de una instalación nueva. Solo se puede ejecutar una vez. Se conecta directamente a la base de datos. |
| `delino-gateway init [<directory>]`                                    | Escribe los archivos de una [instalación con Docker Compose](/es/guide/gateway/docker-compose).                           |
| `delino-gateway login <email>`                                         | Inicia sesión y muestra una sesión personal.                                                                              |
| `delino-gateway whoami`                                                | Comprueba el [inicio de sesión guardado](#saved-login) y muestra su cuenta y espacio de trabajo.                          |
| `delino-gateway logout`                                                | Cierra la sesión y elimina el inicio de sesión guardado.                                                                  |
| `delino-gateway rpc <action> [--input <file>]`                         | Ejecuta una [acción de administración](#actions).                                                                         |
| `delino-gateway actions [<action>]`                                    | Enumera las acciones de administración o muestra el esquema de entrada y un ejemplo de una acción.                        |
| `delino-gateway setup <client> --model <alias>`                        | Configura [Claude Code, Codex u OpenCode](/es/guide/gateway/applications#coding-agents) para un alias.                    |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | Conecta una de [sus propias cuentas](/es/guide/gateway/account-pools#connect).                                            |
| `delino-gateway account list`                                          | Enumera las cuentas con su estado y el paso siguiente.                                                                    |
| `delino-gateway account status [<name>]`                               | Muestra el plan, las ventanas de uso y todos los pasos siguientes.                                                        |
| `delino-gateway account reconnect <name>`                              | Sustituye la clave de una cuenta.                                                                                         |
| `delino-gateway account remove <name>`                                 | Elimina una cuenta de la puerta de enlace.                                                                                |
| `delino-gateway account help`                                          | Muestra todas las opciones de los comandos `account`.                                                                     |
| `delino mcp [--allow <level>]`                                         | Ejecuta el [servidor MCP](/es/guide/gateway/ai-agents) para un agente de IA.                                              |
| `delino mcp install <client>`                                          | Registra el servidor MCP en Claude Code, Codex u OpenCode.                                                                |
| `delino-gateway skill`                                                 | Muestra la [habilidad para agentes](/es/guide/gateway/ai-agents#skill).                                                   |
| `delino-gateway skill install <client>`                                | Instala la habilidad para agentes en un cliente.                                                                          |
| `delino-gateway cloud login`                                           | Inicia sesión en [Gateway Cloud](/es/guide/gateway/cloud) y muestra un token de acceso.                                   |
| `delino-gateway cloud whoami`                                          | Comprueba el inicio de sesión guardado de Gateway Cloud.                                                                  |
| `delino-gateway cloud logout`                                          | Revoca y elimina el inicio de sesión guardado de Gateway Cloud.                                                           |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Ejecuta una acción de administración en Gateway Cloud.                                                                    |
| `delino-gateway cloud register <name>`                                 | Registra una instalación para Hybrid.                                                                                     |
| `delino-gateway cloud list`                                            | Muestra la lista de sus instalaciones.                                                                                    |
| `delino-gateway cloud get <id> [<before-unix>]`                        | Muestra la política, el estado y el uso de una instalación.                                                               |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | Publica una política.                                                                                                     |
| `delino-gateway cloud rotate <id>`                                     | Sustituye las credenciales de una instalación.                                                                            |
| `delino-gateway cloud revoke <id>`                                     | Pone fin a un registro de forma permanente.                                                                               |
| `delino-gateway version`                                               | Muestra la versión.                                                                                                       |
| `delino-gateway help`                                                  | Muestra la lista de comandos.                                                                                             |

Después de un comando `delino-gateway`, `-h`, `--help` y `--version` solo muestran la ayuda o la versión, y el comando no se ejecuta. `delino mcp` admite `-h` y `--help`, pero no `--version`.

`<client>` es `claude-code`, `codex` u `opencode`. Para Gateway Cloud, añada `--cloud` a `setup`, `account`, `delino mcp` y `delino mcp install`.

## Opciones

| Opción             | Valor predeterminado                                                                      | Significado                                                                                                                                                                                               |
| ------------------ | ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                                      | Archivo con un único objeto JSON de hasta 64 MiB. `-` lee la entrada estándar. Solo para `rpc`, `cloud rpc` y `cloud publish`. La puerta de enlace también limita la [solicitud](#api) que lo transporta. |
| `--save`           | Desactivada                                                                               | Guarda el inicio de sesión. Solo para `login` y `cloud login`.                                                                                                                                            |
| `--token`          | Desactivada                                                                               | Lee el token de una cuenta de servicio desde la entrada estándar. Solo para `login` y `cloud login`, con `--save`.                                                                                        |
| `--cloud`          | Desactivada                                                                               | Usa Gateway Cloud y su inicio de sesión. Solo para `setup`, `account`, `delino mcp` y `delino mcp install`.                                                                                               |
| `--dry-run`        | Desactivada                                                                               | Muestra los cambios sin escribir nada. Solo para `init`, `setup`, `delino mcp install` y `skill install`.                                                                                                 |
| `--undo`           | Desactivada                                                                               | Restaura el estado anterior. Solo para `setup`, `delino mcp install` y `skill install`.                                                                                                                   |
| `--json`           | Desactivada                                                                               | Muestra el resultado y los errores en formato JSON. Solo para comandos `delino-gateway`; `delino mcp install` usa `--output json`, y `delino mcp` no admite salida JSON.                                  |
| `--url <url>`      | `DELINO_GATEWAY_URL`, el servidor del inicio de sesión guardado o `http://127.0.0.1:8080` | Dirección de la puerta de enlace. Para los comandos `cloud` y con `--cloud`, el valor predeterminado es `https://gateway.api.delino.io`.                                                                  |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE` o el espacio de trabajo del inicio de sesión guardado          | Espacio de trabajo de la acción. Los comandos `cloud` no usan la variable.                                                                                                                                |

La dirección debe usar HTTPS. HTTP solo funciona con una dirección IP de bucle local, como `127.0.0.1`. No se acepta el nombre `localhost`.

## Variables de entorno

| Variable                               | Significado                                                                                                                                                                        |
| -------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`                   | Dirección de su instalación para `login`, `rpc` y los demás comandos de administración.                                                                                            |
| `DELINO_GATEWAY_TOKEN`                 | Token de una sesión personal o de una cuenta de servicio para comandos como `rpc`, `actions`, `account` y `delino mcp`. Sin él, usan el [inicio de sesión guardado](#saved-login). |
| `DELINO_GATEWAY_WORKSPACE`             | ID del espacio de trabajo para estos comandos.                                                                                                                                     |
| `DELINO_GATEWAY_PASSWORD`              | Contraseña para `bootstrap` y `login`. Si no está definida, pase la contraseña mediante una tubería.                                                                               |
| `DELINO_GATEWAY_KEY`                   | Clave virtual para `setup`.                                                                                                                                                        |
| `DELINO_GATEWAY_PROVIDER_KEY`          | Clave de proveedor para `account connect` y `account reconnect`.                                                                                                                   |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | Token de acceso o token de servicio para los comandos `cloud` y para `--cloud`.                                                                                                    |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | ID de su organización en Gateway Cloud. La CLI lo envía con las solicitudes a Gateway Cloud.                                                                                       |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | Endpoint de inicio de sesión para `cloud login`.                                                                                                                                   |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | ID de la aplicación para `cloud login`.                                                                                                                                            |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain` (predeterminado) o `file`. Ubicación del [inicio de sesión guardado](#saved-login).                                                                                     |
| `NO_COLOR`                             | Cualquier valor desactiva el color de los errores.                                                                                                                                 |

El comando nunca solicita una contraseña en la terminal. Solo guarda el inicio de sesión con `--save`.

## Guardar un inicio de sesión {#saved-login}

Con `--save`, los comandos posteriores usan el inicio de sesión, su servidor y su espacio de trabajo sin necesidad de variables de entorno:

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

Una sesión personal termina al cabo de 12 horas. Para un agente de IA u otro programa, guarde el token de una [cuenta de servicio](/es/guide/gateway/access#service-accounts). El comando lee el token desde la entrada estándar:

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- La CLI guarda el inicio de sesión en el llavero del sistema operativo. Si no hay un llavero disponible, escribe el token sin cifrar en `delino-gateway/logins.json` dentro de su directorio de configuración, por ejemplo `~/.config`, y le avisa. Solo su usuario puede leer el archivo.
- En un equipo donde el llavero esté bloqueado, por ejemplo al ejecutar una tarea programada, establezca `DELINO_GATEWAY_LOGIN_STORE=file` al iniciar sesión.
- La CLI envía el token solo a la URL para la que usted lo guardó. `DELINO_GATEWAY_TOKEN` tiene prioridad sobre un inicio de sesión guardado.
- `whoami` comprueba el inicio de sesión y muestra el servidor, la cuenta, el espacio de trabajo y la fecha de caducidad. Nunca muestra un token.
- `logout` cierra la sesión en el servidor y elimina el inicio de sesión guardado. No revoca el token de una cuenta de servicio.
- `cloud login`, `cloud whoami` y `cloud logout` hacen lo mismo para [Gateway Cloud](/es/guide/gateway/cloud#sign-in).

## Mantener una sesión en la terminal {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

La sesión caduca al cabo de 12 horas. `login` selecciona su primer espacio de trabajo. Para ver todos sus espacios de trabajo, use `delino-gateway rpc identity.list`. Para los programas, use el token de una [cuenta de servicio](/es/guide/gateway/access#service-accounts).

## Salida y estado de salida

- Los resultados se envían a la salida estándar y los errores a la salida de error estándar.
- Sin `--json`, la salida comienza con el `Request ID` de la operación y muestra un campo por línea. Si la lista está vacía, se muestra `No results.`
- Si una entrada es incorrecta, el error contiene un `message`, el `field` y, a menudo, un `hint`. `field` es una ruta dentro de la entrada, como `/Routes/0/Provider`.
- El estado de salida es 0 si la operación se completa correctamente y 1 para cualquier error.
- Cada llamada tiene un límite de tiempo de dos minutos. El comando nunca repite una llamada.

Si se interrumpe la conexión durante un cambio, consulte el estado actual o el [registro de auditoría](/es/guide/gateway/access#audit) antes de volver a enviar el cambio.

## Acciones de administración {#actions}

Envíe los campos en un único objeto JSON. Los nombres de los campos empiezan con mayúscula. Las acciones de listado devuelven todas las entradas del espacio de trabajo, sin paginación.

La columna **Permiso** indica el [permiso](/es/guide/gateway/access#roles) necesario en el espacio de trabajo.

La puerta de enlace puede describir sus propias acciones. Ambos comandos usan su [inicio de sesión guardado](#saved-login) o `DELINO_GATEWAY_TOKEN`. El primer comando enumera todas las acciones con su permiso, y el segundo muestra el esquema de entrada y un ejemplo de una acción:

```bash
delino-gateway actions
delino-gateway actions alias.set
```

Con `--json`, la descripción también indica qué campos contienen un secreto y si una acción está disponible y es destructiva.

### Proveedores y modelos

| Acción              | Permiso       | Entrada                                                                                                                                                                                                 |
| ------------------- | ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                                 |
| `provider.list`     | `view`        | Ninguna                                                                                                                                                                                                 |
| `provider.set`      | `manage_keys` | [Campos del proveedor](/es/guide/gateway/providers#fields), `CreateOnly`                                                                                                                                |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                                  |
| `credential.list`   | `view`        | Ninguna                                                                                                                                                                                                 |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` o `Ref`, y [restricciones](/es/guide/gateway/providers#restrict). Para [su propia cuenta](/es/guide/gateway/account-pools#plan), también `OwnAccount`, `Plan`, `ExpiresAt` |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                                  |
| `account.connect`   | `manage_keys` | `Service`, `Name`, `Pool`, `Secret` o `Ref`, `OwnAccount`, `Tier`, `Plan`, `ExpiresAt`                                                                                                                  |
| `account.usage`     | `view`        | Ninguna                                                                                                                                                                                                 |
| `pool.list`         | `view`        | Ninguna                                                                                                                                                                                                 |
| `pool.set`          | `manage_keys` | `Name`, `Strategy`, `Members`, `Models`                                                                                                                                                                 |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                                  |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                                                                                                                       |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                              |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                              |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated`, `Replacement`, `Clear`                                              |
| `model.review`      | `view`        | `Provider`, `All`. Enumera los [cambios de precio](/es/guide/gateway/providers#price-review) pendientes                                                                                                 |
| `model.resolve`     | `manage`      | `Provider`, `ID`, `Proposal`, `Decision`: `accept` o `keep`                                                                                                                                             |
| `model.compare`     | `view`        | `Models`: lista de 2 a 32 objetos con `Provider` e `ID`                                                                                                                                                 |
| `model.retirements` | `view`        | `Days` de 0 a 3650, `Provider`                                                                                                                                                                          |

### Alias, políticas y configuración

| Acción                 | Permiso                  | Entrada                                                                                                        |
| ---------------------- | ------------------------ | -------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                   | Ninguna                                                                                                        |
| `alias.set`            | `manage`                 | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                             |
| `alias.delete`         | `manage`                 | `Name`                                                                                                         |
| `simulate`, `estimate` | `use`                    | `Key`, `Model`, `Text` o `Body`, y `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                   | `Key`, `Customer`                                                                                              |
| `policy.set`           | `manage`                 | `Key` o `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                               |
| `config.get`           | `view`                   | Ninguna                                                                                                        |
| `config.preview`       | `manage`                 | `YAML`                                                                                                         |
| `config.apply`         | `manage` y `manage_keys` | `YAML`, `Confirmation`                                                                                         |
| `config.history`       | `view`                   | Ninguna                                                                                                        |
| `config.rollback`      | `manage` y `manage_keys` | `Version`, `Confirmation`                                                                                      |
| `config.import`        | `manage`                 | `YAML`                                                                                                         |
| `cache.invalidate`     | `manage`                 | Ninguna                                                                                                        |
| `backup.create`        | `view` y `manage_keys`   | `Password`                                                                                                     |
| `backup.restore`       | `manage` y `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                      |

### Claves virtuales y ejecuciones

| Acción                    | Permiso          | Entrada                                                                               |
| ------------------------- | ---------------- | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`           | Ninguna                                                                               |
| `key.issue`               | `manage` y `use` | `Name`, `Owner`, `Models`, `Providers`, `Requests`, `Tokens`, `MicroUSD`, `ExpiresAt` |
| `key.update`              | `manage`         | `KeyID` y los campos que se van a modificar                                           |
| `key.rotate`              | `manage` y `use` | `KeyID`, `OverlapSeconds`                                                             |
| `key.schedule`            | `manage` y `use` | `KeyID`, `At`, `Destination`, `OverlapSeconds`                                        |
| `key.cancel`              | `manage`         | `KeyID`                                                                               |
| `key.derive`              | `manage` y `use` | `KeyID`, `ExpiresAt`, `Name`, `RunID` y los límites de `key.issue`                    |
| `key.revoke`              | `manage`         | `KeyID`, `VersionID`                                                                  |
| `run.start`               | `use`            | `KeyID`, `ParentID`, `Runtime`, `Requests`, `Tokens`, `MicroUSD`                      |
| `run.list`                | `view`           | Ninguna                                                                               |
| `run.get`                 | `view`           | `RunID`                                                                               |
| `tool.record`             | `use`            | `RunID`, `RequestID`, `CallID`, `Name`, `DurationMS`, `Outcome`, `Rule`               |
| `run.stop`, `run.confirm` | `manage`         | `RunID`                                                                               |

### Solicitudes, uso y supervisión

| Acción                                       | Permiso  | Entrada                                                                      |
| -------------------------------------------- | -------- | ---------------------------------------------------------------------------- |
| `request.list`                               | `view`   | Ninguna                                                                      |
| `request.get`                                | `view`   | `ID`                                                                         |
| `playground`                                 | `use`    | `Token`, `Models`, `Text`, `Confirm`                                         |
| `shadow.compare`                             | `view`   | `From`, `To`                                                                 |
| `video.cancel`                               | `manage` | `ID`, `Key`, `RunID`                                                         |
| `usage.get`, `usage.list`                    | `view`   | `From`, `To`, `GroupBy` y [filtros](/es/guide/gateway/usage#group)           |
| `usage.reconcile`                            | `manage` | `ID`, `ChargeUSD`, `Input`, `Output`                                         |
| `billing.get`                                | `view`   | `Account`, `Provider`, `From`, `To`, `Currency`                              |
| `billing.set`                                | `manage` | Los campos de `billing.get` y `MicroUSD`                                     |
| `budget.alerts`, `status.get`, `monitor.get` | `view`   | Ninguna                                                                      |
| `monitor.configure`                          | `manage` | `Rules`, `Publish`                                                           |
| `monitor.replay`                             | `manage` | `ID`                                                                         |
| `audit.list`                                 | `manage` | Ninguna. Sin espacio de trabajo, solo para el propietario de la instalación. |

### Cuentas y acceso

Estas acciones no requieren un espacio de trabajo. La puerta de enlace comprueba su rol en la organización o el equipo que se indica en la entrada.

| Acción                          | Quién puede usarla                          | Entrada                                             |
| ------------------------------- | ------------------------------------------- | --------------------------------------------------- |
| `login`                         | Cualquier persona                           | `Email`, `Password`                                 |
| `accept`, `reset`               | Una persona con el token de un solo uso     | `Token`, `Password`                                 |
| `oidc.login`                    | Una persona con una cuenta vinculada        | `Token`                                             |
| `oidc.link`                     | Su cuenta                                   | `Token`                                             |
| `identity.list`, `session.list` | Su cuenta                                   | Ninguna                                             |
| `action.describe`               | Cualquier persona que haya iniciado sesión  | `Action`                                            |
| `session.revoke`                | Su cuenta                                   | `ID`                                                |
| `organization.create`           | El propietario de la instalación            | `Name`                                              |
| `team.create`                   | Quien tenga `manage` en la organización     | `Name`, `Organization`                              |
| `workspace.create`              | Quien tenga `manage` en el equipo           | `Name`, `Team`                                      |
| `invite`                        | Quien tenga `manage_roles` en el ámbito     | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | Quien tenga `manage_roles` en el ámbito     | `User`, `Scope`, `Role`                             |
| `role.remove`                   | Quien tenga `manage_roles` en el ámbito     | `User`, `Scope`                                     |
| `team.transfer`                 | Quien tenga `manage_roles` en ambos equipos | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | Quien tenga `manage_roles` en el ámbito     | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | El creador o quien tenga `manage_roles`     | `ID`                                                |
| `recover`                       | El propietario de la instalación            | `User`                                              |
| `hybrid.status`                 | El propietario de la instalación            | Ninguna                                             |
| `hybrid.replay`                 | El propietario de la instalación            | `ID`                                                |

Una cuenta de servicio puede usar `identity.list` y `action.describe`, pero no las demás acciones de esta tabla.

## Llamar directamente a la API de administración {#api}

La consola y la CLI usan la misma API. Un programa puede llamarla mediante HTTP y JSON:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` es el objeto de entrada como cadena JSON. Un mensaje puede tener hasta 16 MiB. Un mensaje de `backup.restore` puede tener hasta 64 MiB si no está comprimido y procede de un llamante con sesión iniciada.
- Una respuesta satisfactoria contiene `requestId` y `resultJson`. Decodifique `resultJson` como JSON.
- Los errores incluyen un código de [Connect](https://connectrpc.com/docs/protocol/#error-codes) en `code` y el código de la puerta de enlace en `message`. El encabezado `X-Request-ID` contiene el ID de la solicitud.
- Si una entrada es incorrecta, los detalles del error contienen un texto, el `field` y, a menudo, un `hint`.

| `code`                | `message`                 | Significado                                                                                               |
| --------------------- | ------------------------- | --------------------------------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Acción o campo desconocido, o valor no permitido.                                                         |
| `unauthenticated`     | `authentication_required` | El token falta, es incorrecto o ha caducado.                                                              |
| `permission_denied`   | `permission_denied`       | El rol no permite la acción o el objeto pertenece a otro ámbito.                                          |
| `already_exists`      | `conflict`                | El objeto ya existe o su estado no permite el cambio.                                                     |
| `failed_precondition` | `preview_required`        | La confirmación no coincide con el estado actual.                                                         |
| `resource_exhausted`  | `request_too_large`       | La solicitud supera su límite de tamaño. No se ha cambiado nada.                                          |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` no puede devolver un archivo que respete los límites de tamaño.                           |
| `resource_exhausted`  | `rate_limited`            | Demasiados intentos de contraseña, invitación o recuperación. Espere el tiempo indicado en `Retry-After`. |
| `not_found`           | `resource_unavailable`    | El objeto no existe.                                                                                      |
| `unavailable`         | `provider_unavailable`    | No se pudo leer la lista de modelos del proveedor.                                                        |
| `unavailable`         | `state_unavailable`       | La base de datos no está disponible. Es posible que el cambio se haya guardado.                           |
