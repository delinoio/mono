# Solución de problemas

Busca el mensaje, el estado o el código que aparece. Cada entrada indica la causa y la solución.

Dos herramientas responden a la mayoría de las preguntas sobre una solicitud rechazada:

- La cabecera `X-Delino-Gateway-Code` de la respuesta identifica el error. La [API de inferencia](/es/guide/gateway/inference-api#errors) enumera todos los códigos.
- Una [simulación](/es/guide/gateway/routing#simulate) muestra por qué se rechazó cada ruta.

## La puerta de enlace no se inicia {#start}

`serve` muestra el mismo mensaje para todos los problemas: `gateway failed. Check the installation settings, database and listener`. Comprueba estas causas en el orden indicado:

1. **Base de datos:** Conéctate con `psql "$DATABASE_URL"` desde el mismo host o contenedor. El rol debe tener permisos para crear una tabla. En un contenedor, `127.0.0.1` no es el host.
2. **Clave de instalación:** Este comando debe mostrar `32`:

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   La clave también debe ser la que se usó para crear el contenido de la base de datos. Si usas otra clave, aparece el mismo mensaje.

3. **Dirección de escucha:** Es posible que otro proceso esté usando el puerto de `ADDR`.
4. **Valores de retención:** `REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL` e `IDEMPOTENCY_TTL` deben ser positivos, con las unidades `h`, `m` o `s`. `30d` no es válido.
5. **Ajustes opcionales:** Elimina `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `HYBRID`, `OPENAI_BILLING`, `STOP_ATTEMPTS` y los puntos de conexión de OTLP, y vuelve a añadirlos de uno en uno. El emisor de OIDC debe responder cuando se inicia la puerta de enlace.

| Mensaje                                                                                                  | Causa y solución                                                                                                                                |
| -------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | La base de datos pertenece a otro producto más antiguo. Usa una base de datos vacía.                                                            |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | Los ajustes son incorrectos, la contraseña tiene menos de 12 bytes, la dirección de correo electrónico no es válida o ya existe un propietario. |
| `This Gateway build includes the API and CLI only.`                                                      | El ejecutable se compiló sin la consola. Usa una versión publicada o [compílalo con la consola](/es/guide/gateway/installation#build).          |

`GET /readyz` devuelve 503 si la puerta de enlace no puede leer su base de datos. Con [Hybrid](/es/guide/gateway/cloud#hybrid), también devuelve 503 si no hay una política válida.

## Errores de la CLI

| Mensaje                                                                       | Causa y solución                                                                                                                                                                                                   |
| ----------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `gateway connection failed. Check the URL and action outcome before retrying` | La dirección es incorrecta, el servidor no está en ejecución o la llamada tardó más de dos minutos. Antes de repetir un cambio, comprueba si se guardó.                                                            |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | Usa `http://127.0.0.1:8080` en lugar de `http://localhost:8080`. Para otro host, usa HTTPS.                                                                                                                        |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | El comando no solicita una contraseña. [Pásala mediante una tubería](/es/guide/gateway/cli#session).                                                                                                               |
| `sign in again or check the service account token`                            | La sesión caducó al cabo de 12 horas, `DELINO_GATEWAY_TOKEN` está vacío o se revocó el token.                                                                                                                      |
| `access denied. Check the workspace and role grants`                          | Tu [rol](/es/guide/gateway/access#roles) no permite la acción, o `DELINO_GATEWAY_WORKSPACE` no está definido o es incorrecto. Mientras Hybrid esté activo, también se rechazan los cambios locales de la política. |
| `check the action name and input fields`                                      | La acción no existe, el nombre de un campo o un valor es incorrecto, o el JSON hace referencia a un objeto que no existe. Los nombres de los campos empiezan con mayúscula.                                        |
| `refresh the current state before submitting changes`                         | El objeto ya existe o la configuración cambió después de la vista previa. Consulta el estado actual y vuelve a intentarlo.                                                                                         |
| `input must be one JSON object`                                               | La entrada está vacía, no es JSON o es una lista.                                                                                                                                                                  |

`invalid_argument` no identifica el campo incorrecto. Estas son algunas causas frecuentes:

- `provider.set`: La URL base usa HTTP para un host que no es local o contiene una cadena de consulta. También puede ocurrir si el proveedor tiene una clave y has cambiado la URL base.
- `provider.delete`: Una ruta o una clave de proveedor sigue usando el proveedor.
- `alias.set`: El proveedor no existe, el proveedor requiere una clave y la ruta no tiene ninguna, la clave de proveedor pertenece a otro proveedor o el alias combina rutas simuladas y reales. También se rechazan dos rutas con el mismo proveedor, clave, modelo y versión.
- `policy.set`: Una ventana no tiene `TimeZone` o `Reset` no tiene el formato `HH:MM`. También puede ocurrir si `Priorities` contiene una clase que la cola no define.
- `monitor.configure`: El destino no figura en `WEBHOOKS` para este espacio de trabajo.
- `config.preview`: El documento contiene un campo con el nombre de un secreto, como `api_key`, o un campo desconocido.

## Una aplicación recibe un error

### 400 `invalid_request`

La puerta de enlace conoce los campos de cada API y rechaza los demás. Elimina los campos y parámetros de consulta que no forman parte de la API nativa. Dos causas frecuentes son una solicitud sin `model` en un espacio de trabajo sin alias predeterminado y los métodos `client.beta` del [SDK de Anthropic](/es/guide/gateway/applications).

### 401 `authentication`

- La clave virtual es incorrecta, ha caducado o se ha revocado. Los tokens emitidos empiezan por `dgv_` o `dge_`.
- La aplicación envía dos credenciales, por ejemplo, `Authorization` y `X-Api-Key`.
- Una clave efímera de una ejecución necesita la cabecera `X-Delino-Gateway-Run`. Una ejecución detenida no acepta solicitudes.
- Un token de administración (`dgs_` o `dgsa_`) no sirve para la inferencia.

### 401 o 403 `upstream_failure`

El proveedor rechazó la clave de proveedor o la solicitud, y ninguna otra ruta pudo atenderla. Comprueba la clave en el proveedor y [guarda el nuevo secreto](/es/guide/gateway/providers#rotate). `credential.list` muestra si la clave está [bloqueada](/es/guide/gateway/routing#blocked-keys).

### `credential_exhausted`

La cuenta del proveedor no tiene saldo, cuota o suscripción. No se trata de un presupuesto de la puerta de enlace. Soluciona el problema de la cuenta en el proveedor y vuelve a guardar la clave de proveedor con el mismo nombre. La puerta de enlace la usará de inmediato.

### 402 `budget_exhausted`

Se agotó un presupuesto o se alcanzó un límite de por vida. Usa `policy.get` con la clave y consulta **Alertas de presupuesto** en **Estado**. Las solicitudes con resultado incierto mantienen reservada una parte del presupuesto: [resuélvelas](/es/guide/gateway/usage#settle). Aumenta el límite o espera al siguiente período.

### 403 `permission_denied`

- El propietario de la clave virtual ya no tiene el permiso `use` en el espacio de trabajo.
- Una regla de contenido o de herramientas bloqueó la solicitud. Los `Events` de la solicitud muestran la regla.
- La política de la clave no tiene `TrustedCustomer` para la cabecera de cliente o no permite la clase de prioridad.
- Con Hybrid, la política ha caducado.

### 422 `no_eligible_route` {#denied}

El alias no existe o ninguna ruta puede atender la solicitud. Simula la solicitud y busca los motivos en `Denied`:

| Motivo                                               | Solución                                                                                                                                              |
| ---------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| No hay ninguna entrada en `Denied`                   | El nombre del alias es incorrecto, o la solicitud no tiene modelo y no hay un alias predeterminado.                                                   |
| `unsupported:/v1/...`                                | Añade la ruta de acceso a `Operations` del proveedor.                                                                                                 |
| `unsupported:streaming`, `unsupported:tools` y otros | Añade la función a `Features` de la ruta si el modelo la admite.                                                                                      |
| `context_limit`                                      | Configura `Context` de la ruta. Si ya está configurado, la entrada y la salida máxima son demasiado grandes.                                          |
| `model_denied`, `provider_denied`                    | La política o la clave virtual no permite la ruta. `Models` debe contener el ID del modelo del proveedor, no el alias.                                |
| `region_denied`, `retention_denied`, `local_only`    | Las reglas de acceso no se ajustan a `Region`, a `RetentionDays` o al proveedor.                                                                      |
| `ip_denied`                                          | La dirección del cliente no figura en `CIDRs`. Si hay un proxy, esta es la dirección del proxy.                                                       |
| `credential_grant_denied`                            | El uso de la clave de proveedor está restringido a otros usuarios, claves virtuales o modelos.                                                        |
| `credential_unavailable`                             | Falta la clave de proveedor o su almacén de secretos no ha respondido en los últimos 30 segundos.                                                     |
| `key_unavailable`                                    | La clave de proveedor está [bloqueada](/es/guide/gateway/routing#blocked-keys). `Block` en `credential.list` muestra la causa y el fin del bloqueo.   |
| `quota_exhausted`                                    | El proveedor indicó que se ha agotado su cuota. Espera hasta la hora de restablecimiento que aparece en **Claves de proveedor**.                      |
| `provider_unhealthy`                                 | El modelo ha fallado varias veces seguidas. Necesita superar una [comprobación de estado](/es/guide/gateway/routing#health).                          |
| `stale_model`                                        | La última sincronización de la lista de modelos falló o el modelo ya no figura en ella. Vuelve a [sincronizarla](/es/guide/gateway/providers#models). |
| `retired_model`                                      | La fecha de retirada ya ha pasado. Vincula otro modelo.                                                                                               |

Si la simulación encuentra una ruta, pero `Denial` contiene un texto como `budget exhausted` o `rate limit reached`, la solicitud se rechaza por haber alcanzado un límite.

### 429

`rate_limit` se debe al límite de `RPM` o `TPM` de la puerta de enlace o al del proveedor. Si procede del proveedor, el registro de solicitudes muestra un intento con estado 429. Para `capacity`, aumenta `Concurrency` o activa la [cola](/es/guide/gateway/policies#queue). Para `queue_full` y `queue_expired`, aumenta la concurrencia o los límites de la cola.

### 502 `uncertain` y 504 `timeout`

Es posible que el proveedor haya realizado el trabajo. Consulta su consumo antes de volver a enviar la solicitud y [resuelve la solicitud](/es/guide/gateway/usage#settle).

Si las respuestas largas siempre terminan al cabo de 120 segundos, aumenta `TimeoutSeconds` en el [espacio de trabajo](/es/guide/gateway/configuration#settings) y también en cada ruta del alias.

### 503 `price_unknown`

La ruta no tiene un precio de entrada o de salida, o la solicitud contiene un archivo cuyo coste no se puede estimar. Configura los precios en la ruta o en el catálogo de modelos.

### 503 `verification_failed`

La puerta de enlace no puede usar su base de datos o se está apagando. Comprueba `GET /readyz`.

## La consola

| Problema                                                   | Causa y solución                                                                                                                                                                                                                                                                                         |
| ---------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| La página de inicio de sesión vuelve a abrirse al recargar | La sesión ha caducado o el navegador bloquea las cookies o el almacenamiento de la pestaña. Cada pestaña del navegador tiene su propia sesión. Después de una invitación, un restablecimiento de contraseña o un inicio de sesión con OIDC, recargar la página siempre finaliza la sesión de la pestaña. |
| `No workspace selected.`                                   | No tienes ningún rol que incluya un espacio de trabajo. Pide a un administrador que te asigne un rol.                                                                                                                                                                                                    |
| `Stale data. Refresh to check for changes.`                | La página tiene más de un minuto de antigüedad. Selecciona **Actualizar**.                                                                                                                                                                                                                               |
| Falta un botón que otra persona sí tiene                   | Tu rol no tiene el permiso necesario.                                                                                                                                                                                                                                                                    |
| **Uso** está vacío después de una prueba                   | Las solicitudes simuladas no se registran en el uso. Consulta **Solicitudes**.                                                                                                                                                                                                                           |
| `That provider already exists. Choose a new name.`         | La consola no sustituye un proveedor. Usa [`provider.set`](/es/guide/gateway/providers) en la CLI.                                                                                                                                                                                                       |

## Las alertas no llegan

1. Abre **Estado** y luego **Reglas de alerta y webhooks**. Una entrega retenida ha agotado todos sus intentos. Corrige el problema del receptor y vuelve a intentar enviar el evento.
2. Si no hay ninguna entrega, la condición no se cumplió o la regla se activó después de que se cumpliera. Una regla de presupuesto envía un evento por cada período presupuestario.
3. Asegúrate de que `WEBHOOKS` sea igual en todos los procesos.
4. El receptor debe responder con un estado entre 200 y 299 en un plazo de 10 segundos.

## Obtener ayuda

[Abre una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Incluye la versión, los ID de las solicitudes, el resultado esperado, el resultado real y un pequeño ejemplo con datos ficticios. No incluyas tokens, prompts, claves de proveedor ni una configuración completa.
