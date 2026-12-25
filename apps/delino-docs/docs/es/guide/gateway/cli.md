# Referencia de comandos

`delino-gateway` reúne el servidor y la herramienta de administración en un solo ejecutable. `init` y la opción `ExpiresAt` de `service.create` requieren una versión posterior a la 0.2.1. Los demás comandos están disponibles en la versión 0.2.1.

## Comandos

| Comando                                                               | Función                                                                                                |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `delino-gateway serve`                                                | Inicia el servidor. Lee la [configuración](/es/guide/gateway/settings).                                |
| `delino-gateway bootstrap <email>`                                    | Crea el propietario de una instalación nueva una sola vez. Se conecta directamente a la base de datos. |
| `delino-gateway init [<directory>]`                                   | Genera una [instalación con Docker Compose](/es/guide/gateway/docker-compose).                         |
| `delino-gateway login <email>`                                        | Inicia sesión e imprime los datos de una sesión personal.                                              |
| `delino-gateway rpc <action> [--input <file>]`                        | Ejecuta una [acción de administración](#actions).                                                      |
| `delino-gateway cloud login`                                          | Inicia sesión en [Gateway Cloud](/es/guide/gateway/cloud) e imprime un token de acceso.                |
| `delino-gateway cloud rpc <action> [--input <file>]`                  | Ejecuta una acción de administración en Gateway Cloud.                                                 |
| `delino-gateway cloud register <name>`                                | Registra una instalación para Hybrid.                                                                  |
| `delino-gateway cloud list`                                           | Muestra tus instalaciones.                                                                             |
| `delino-gateway cloud get <id> [<before-unix>]`                       | Muestra la política, el estado y el uso de una instalación.                                            |
| `delino-gateway cloud publish <id> <expected-version> --input <file>` | Publica una política.                                                                                  |
| `delino-gateway cloud rotate <id>`                                    | Sustituye las credenciales de una instalación.                                                         |
| `delino-gateway cloud revoke <id>`                                    | Cancela un registro de forma permanente.                                                               |
| `delino-gateway version`                                              | Imprime la versión.                                                                                    |
| `delino-gateway help`                                                 | Imprime la lista de comandos.                                                                          |

Si se especifican después de un comando, `-h`, `--help` y `--version` solo imprimen la ayuda o la versión. El comando no se ejecuta.

## Opciones

| Opción             | Valor predeterminado                           | Significado                                                                                                                    |
| ------------------ | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `--input <file>`   | `{}`                                           | Archivo con un único objeto JSON de hasta 32 MiB. `-` lee la entrada estándar. Solo para `rpc`, `cloud rpc` y `cloud publish`. |
| `--json`           | Desactivada                                    | Imprime el resultado y los errores en formato JSON.                                                                            |
| `--url <url>`      | `DELINO_GATEWAY_URL` o `http://127.0.0.1:8080` | Dirección de la puerta de enlace. Para los comandos `cloud`, el valor predeterminado es `https://gateway.api.delino.io`.       |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`                     | Espacio de trabajo de la acción. Para `cloud rpc`, solo funciona la opción.                                                    |

La dirección debe usar HTTPS. HTTP solo funciona con una dirección IP de bucle local, como `127.0.0.1`. No se admite el nombre `localhost`.

## Variables de entorno

| Variable                        | Significado                                                                                      |
| ------------------------------- | ------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_URL`            | Dirección de la puerta de enlace para `login` y `rpc`.                                           |
| `DELINO_GATEWAY_TOKEN`          | Token de una sesión personal o de una cuenta de servicio para `rpc`.                             |
| `DELINO_GATEWAY_WORKSPACE`      | ID del espacio de trabajo para `rpc`.                                                            |
| `DELINO_GATEWAY_PASSWORD`       | Contraseña para `bootstrap` y `login`. Si no se define, pasa la contraseña mediante una tubería. |
| `DELINO_GATEWAY_CLOUD_TOKEN`    | Token de acceso para los comandos `cloud`.                                                       |
| `DELINO_GATEWAY_LOGTO_ENDPOINT` | Punto de conexión de inicio de sesión para `cloud login`.                                        |
| `DELINO_GATEWAY_LOGTO_APP_ID`   | ID de aplicación para `cloud login`.                                                             |
| `NO_COLOR`                      | Cualquier valor desactiva el color de los errores.                                               |

El comando nunca solicita una contraseña en la terminal ni guarda una sesión en un archivo.

## Mantener una sesión en la terminal {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

La sesión caduca al cabo de 12 horas. `login` selecciona tu primer espacio de trabajo. Para ver todos tus espacios de trabajo, usa `delino-gateway rpc identity.list`. Para los programas, usa el token de una [cuenta de servicio](/es/guide/gateway/access#service-accounts).

## Salida y código de salida

- Los resultados se envían a la salida estándar y los errores a la salida de error estándar.
- Sin `--json`, la salida comienza con el `Request ID` de la operación y muestra un campo por línea. Si la lista está vacía, se imprime `No results.`
- El código de salida es 0 si la operación se completa correctamente y 1 para cualquier error.
- Cada llamada tiene un límite de tiempo de dos minutos. El comando nunca repite una llamada.

Si se interrumpe la conexión durante un cambio, consulta el estado actual o el [registro de auditoría](/es/guide/gateway/access#audit) antes de volver a enviar el cambio.

## Acciones de administración {#actions}

Envía los campos en un único objeto JSON. Los nombres de los campos empiezan por mayúscula. Las acciones de listado devuelven todas las entradas del espacio de trabajo. No hay paginación.

La columna **Permiso** indica el [permiso](/es/guide/gateway/access#roles) necesario en el espacio de trabajo.

### Proveedores y modelos

| Acción              | Permiso       | Entrada                                                                                      |
| ------------------- | ------------- | -------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                      |
| `provider.list`     | `view`        | Ninguna                                                                                      |
| `provider.set`      | `manage_keys` | [Campos del proveedor](/es/guide/gateway/providers#fields), `CreateOnly`                     |
| `provider.delete`   | `manage_keys` | `Name`                                                                                       |
| `credential.list`   | `view`        | Ninguna                                                                                      |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` o `Ref` y [restricciones](/es/guide/gateway/providers#restrict) |
| `credential.revoke` | `manage_keys` | `Name`                                                                                       |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                            |
| `model.list`        | `view`        | `Provider`                                                                                   |
| `model.status`      | `view`        | `Provider`                                                                                   |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `Context`, `Features`, `RetiresAt`, `Replacement` |
| `model.compare`     | `view`        | `Models`: lista de 2 a 32 objetos con `Provider` e `ID`                                      |
| `model.retirements` | `view`        | `Days` de 0 a 3650, `Provider`                                                               |

### Alias, políticas y configuración

| Acción                 | Permiso                  | Entrada                                                                                                                |
| ---------------------- | ------------------------ | ---------------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                   | Ninguna                                                                                                                |
| `alias.set`            | `manage`                 | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                                     |
| `alias.delete`         | `manage`                 | `Name`                                                                                                                 |
| `simulate`, `estimate` | `use`                    | `Key`, `Model`, `Text` o `Body`, además de `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                   | `Key`, `Customer`                                                                                                      |
| `policy.set`           | `manage`                 | `Key` o `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                                       |
| `config.get`           | `view`                   | Ninguna                                                                                                                |
| `config.preview`       | `manage`                 | `YAML`                                                                                                                 |
| `config.apply`         | `manage` y `manage_keys` | `YAML`, `Confirmation`                                                                                                 |
| `config.history`       | `view`                   | Ninguna                                                                                                                |
| `config.rollback`      | `manage` y `manage_keys` | `Version`, `Confirmation`                                                                                              |
| `config.import`        | `manage`                 | `YAML`                                                                                                                 |
| `cache.invalidate`     | `manage`                 | Ninguna                                                                                                                |
| `backup.create`        | `manage_keys`            | `Password`                                                                                                             |
| `backup.restore`       | `manage` y `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                              |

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

| Acción                                       | Permiso  | Entrada                                                                                      |
| -------------------------------------------- | -------- | -------------------------------------------------------------------------------------------- |
| `request.list`                               | `view`   | Ninguna                                                                                      |
| `request.get`                                | `view`   | `ID`                                                                                         |
| `playground`                                 | `use`    | `Token`, `Models`, `Text`, `Confirm`                                                         |
| `shadow.compare`                             | `view`   | `From`, `To`                                                                                 |
| `video.cancel`                               | `manage` | `ID`, `Key`, `RunID`                                                                         |
| `usage.get`, `usage.list`                    | `view`   | `From`, `To`, `GroupBy` y [filtros](/es/guide/gateway/usage#group)                           |
| `usage.reconcile`                            | `manage` | `ID`, `ChargeUSD`, `Input`, `Output`                                                         |
| `billing.get`                                | `view`   | `Account`, `Provider`, `From`, `To`, `Currency`                                              |
| `billing.set`                                | `manage` | Los campos de `billing.get` y `MicroUSD`                                                     |
| `budget.alerts`, `status.get`, `monitor.get` | `view`   | Ninguna                                                                                      |
| `monitor.configure`                          | `manage` | `Rules`, `Publish`                                                                           |
| `monitor.replay`                             | `manage` | `ID`                                                                                         |
| `audit.list`                                 | `manage` | Ninguna. Sin espacio de trabajo, solo está disponible para el propietario de la instalación. |

### Cuentas y acceso

Estas acciones no requieren un espacio de trabajo. La puerta de enlace comprueba tu rol en la organización o el equipo que se especifica en la entrada.

| Acción                          | Quién puede usarla                      | Entrada                                             |
| ------------------------------- | --------------------------------------- | --------------------------------------------------- |
| `login`                         | Cualquier persona                       | `Email`, `Password`                                 |
| `accept`, `reset`               | Una persona con el token de un solo uso | `Token`, `Password`                                 |
| `oidc.login`                    | Una persona con una cuenta vinculada    | `Token`                                             |
| `oidc.link`                     | Tu cuenta                               | `Token`                                             |
| `identity.list`, `session.list` | Tu cuenta                               | Ninguna                                             |
| `session.revoke`                | Tu cuenta                               | `ID`                                                |
| `organization.create`           | Propietario de la instalación           | `Name`                                              |
| `team.create`                   | `manage` en la organización             | `Name`, `Organization`                              |
| `workspace.create`              | `manage` en el equipo                   | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` en el ámbito             | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` en el ámbito             | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` en el ámbito             | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` en ambos equipos         | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` en el ámbito             | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | El creador o quien tenga `manage_roles` | `ID`                                                |
| `recover`                       | Propietario de la instalación           | `User`                                              |
| `hybrid.status`                 | Propietario de la instalación           | Ninguna                                             |
| `hybrid.replay`                 | Propietario de la instalación           | `ID`                                                |

Una cuenta de servicio puede usar `identity.list`, pero no las demás acciones de esta tabla.

## Llamar directamente a la API de administración {#api}

La consola y la CLI usan la misma API. Un programa puede llamarla mediante HTTP y JSON:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` es el objeto de entrada como cadena JSON. Un mensaje puede tener hasta 16 MiB.
- Una respuesta correcta contiene `requestId` y `resultJson`. Decodifica `resultJson` como JSON.
- Un error contiene un código de [Connect](https://connectrpc.com/docs/protocol/#error-codes) en `code` y el código de la puerta de enlace en `message`. El encabezado `X-Request-ID` contiene el ID de la solicitud.

| `code`                | `message`                 | Significado                                                                     |
| --------------------- | ------------------------- | ------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Acción o campo desconocido, o valor no permitido.                               |
| `unauthenticated`     | `authentication_required` | El token falta, es incorrecto o ha caducado.                                    |
| `permission_denied`   | `permission_denied`       | El rol no permite la acción o el objeto pertenece a otro ámbito.                |
| `already_exists`      | `conflict`                | El objeto ya existe o su estado no permite el cambio.                           |
| `failed_precondition` | `preview_required`        | La confirmación no coincide con el estado actual.                               |
| `not_found`           | `resource_unavailable`    | El objeto no existe.                                                            |
| `unavailable`         | `provider_unavailable`    | No se pudo leer la lista de modelos del proveedor.                              |
| `unavailable`         | `state_unavailable`       | La base de datos no está disponible. Es posible que el cambio se haya guardado. |
