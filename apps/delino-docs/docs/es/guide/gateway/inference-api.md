# API de inferencia

La puerta de enlace acepta las API HTTP nativas de los proveedores en su propia dirección. En esta página se enumeran las operaciones, los encabezados, los códigos de estado y los límites.

## Autenticación

Envíe una sola clave virtual en uno de estos lugares:

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`, para clientes de Anthropic
- `X-Goog-Api-Key: <virtual-key>`, para clientes de Gemini

Una solicitud con dos credenciales distintas recibe el estado 401. En las versiones posteriores a la 0.3.0, se puede enviar la misma clave en dos encabezados. La puerta de enlace también acepta el parámetro de consulta `key` de los clientes de Gemini. No lo use, porque los proxies pueden guardar las URL en sus registros. Se elimina antes de enviar la solicitud al proveedor.

## Operaciones {#operations}

El proveedor debe permitir la operación en su configuración de `Operations`. Use las rutas de esta tabla. De forma predeterminada, un proveedor real solo permite `/v1/chat/completions`.

| Grupo                  | Método y ruta                                                                                                                 |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Texto de OpenAI        | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| Respuestas almacenadas | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| Modelos                | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic              | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini                 | `POST /v1/models/{model}:<method>` y `POST /v1beta/models/{model}:<method>`                                                   |
| Imágenes               | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| Audio                  | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime               | WebSocket en `GET /v1/realtime?model=<alias>`                                                                                 |
| Archivos               | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| Lotes                  | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| Vídeo de OpenRouter    | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| Otros                  | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

Los métodos de Gemini son `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents` y `predict`.

La puerta de enlace reenvía la solicitud en su formato nativo. Consulte la documentación del proveedor para comprobar que admite la operación. La puerta de enlace reconoce los campos de nivel superior de cada formato. Rechaza con el estado 400 los campos desconocidos, los parámetros de consulta desconocidos y los campos duplicados, por lo que es posible que una función muy reciente del proveedor no funcione. En las operaciones de Anthropic, acepta el parámetro de consulta `beta=true`. En las operaciones de Gemini, solo acepta `json`, `json;enum-encoding=int` y `sse` para los parámetros de consulta `alt` y `$alt`, y rechaza `proto`, `media` y otros valores con HTTP 400 `invalid_request`.

## Niveles de servicio {#service-tiers}

Puede omitir `service_tier` o asignarle el valor `null` en `/v1/chat/completions`, `/v1/responses` y `/v1/messages`. Chat Completions y Responses también aceptan `auto`, `default`, `flex` y `on_demand`. Messages también acepta `auto` y `standard_only`. La puerta de enlace reenvía los valores aceptados sin modificarlos.

La puerta de enlace no puede aplicar una tarifa específica para un nivel de servicio. Si envía otro valor, como `fast` o `priority`, la puerta de enlace responde con HTTP 400 `invalid_request` antes de que la solicitud llegue al proveedor. Desactive el modo rápido si su cliente envía alguno de esos valores. Si deja que el proveedor elija el nivel de servicio, compruebe que el nivel predeterminado de la cuenta del proveedor coincide con las tarifas de la ruta.

## Seleccionar el modelo {#model}

- Envíe el alias en el campo `model`. En Gemini, el alias se incluye en la URL: `/v1beta/models/<alias>:generateContent`.
- Si el espacio de trabajo tiene un `DefaultAlias`, estas rutas funcionan sin especificar un modelo: `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` y `/v1/audio/speech`. Sin un alias predeterminado, la solicitud recibe el estado 400.
- Las operaciones que no especifican ningún modelo, como `GET /v1/models`, los archivos y los lotes, usan las rutas del alias predeterminado. Defina un `DefaultAlias` en la [configuración del espacio de trabajo](/es/guide/gateway/configuration#settings) antes de usarlas.
- `GET /v1/models` devuelve la lista de modelos del proveedor asociado al alias predeterminado. No muestra los alias.

Si el cuerpo de una solicitud de Gemini vuelve a especificar el modelo, debe usar `models/<alias>`. La puerta de enlace solo permite este campo en `embedContent`, en los elementos de `batchEmbedContents` y en el campo `generateContentRequest` de `countTokens`.

## Encabezados de solicitud {#request-headers}

| Encabezado                  | Significado                                                                                                                                          |
| --------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | Ejecuta una solicitud lógica una sola vez. Consulte [Idempotencia](#idempotency).                                                                    |
| `X-Delino-Gateway-Session`  | ID de sesión. La puerta de enlace da preferencia a la clave de proveedor que atendió la [sesión](/es/guide/gateway/routing#sessions) por última vez. |
| `X-Delino-Gateway-Task`     | Nombre de la tarea para las [reglas de enrutamiento](/es/guide/gateway/routing#rules).                                                               |
| `X-Delino-Gateway-Tags`     | Objeto JSON de etiquetas de texto para los datos de uso, de hasta 4096 bytes.                                                                        |
| `X-Delino-Gateway-Customer` | ID de cliente. La política de la clave debe tener [`TrustedCustomer`](/es/guide/gateway/policies#customers).                                         |
| `X-Delino-Gateway-Priority` | Clase de prioridad para la [cola](/es/guide/gateway/policies#queue).                                                                                 |
| `X-Delino-Gateway-Run`      | [ID de ejecución](/es/guide/gateway/agent-runs).                                                                                                     |

La puerta de enlace solo envía al proveedor `Accept`, `Range`, `Content-Type`, `Anthropic-Version`, `Anthropic-Beta` y `OpenAI-Beta`, además de su propia credencial. Elimina las cookies y todos los demás encabezados. Dos [campos del proveedor](/es/guide/gateway/providers#fields) son una excepción: `SessionHeader` envía un seudónimo de la sesión y `ForwardUserAgent` envía el `User-Agent` del cliente.

## Encabezados de respuesta

| Encabezado                   | Significado                                                                                                    |
| ---------------------------- | -------------------------------------------------------------------------------------------------------------- |
| `X-Request-ID`               | ID de la solicitud en la puerta de enlace.                                                                     |
| `X-Delino-Gateway-Code`      | Código de error. Solo aparece en los errores de la puerta de enlace.                                           |
| `X-Delino-Gateway-Retryable` | `true` si la misma solicitud puede completarse correctamente más tarde sin riesgo de duplicar el trabajo.      |
| `X-Delino-Gateway-Cache`     | `hit` si la respuesta procede de la caché de resultados.                                                       |
| `Retry-After`                | Segundos hasta que la primera ruta vuelva a estar disponible, o el tiempo de espera indicado por el proveedor. |

Los demás encabezados del proveedor no se reenvían.

## Errores {#errors}

El cuerpo de un error tiene el formato de la API a la que usted llamó. En las rutas de OpenAI, `error.code` contiene el código de la puerta de enlace. En los demás formatos, consulte `X-Delino-Gateway-Code`. La puerta de enlace no reenvía el texto de error del proveedor porque puede contener partes de la solicitud.

```json
{
  "error": {
    "code": "no_eligible_route",
    "message": "Unprocessable Entity",
    "param": null,
    "type": "no_eligible_route"
  }
}
```

| Estado               | Código                        | Se puede reintentar | Causa                                                                                                                                                                                                                                                         |
| -------------------- | ----------------------------- | ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400                  | `invalid_request`             | No                  | Ruta, campo o parámetro de consulta desconocido, JSON no válido o falta de modelo y de alias predeterminado.                                                                                                                                                  |
| 401                  | `authentication`              | No                  | Clave virtual ausente, desconocida, caducada o revocada, o ejecución incorrecta o detenida. En Gateway Cloud, si falla la autenticación de la clave se devuelve 401 `invalid_api_key` (y 503 `unavailable` si falla la consulta de directorio o facturación). |
| 402                  | `budget_exhausted`            | No                  | Se ha agotado un presupuesto o se ha alcanzado un límite de solicitudes o de tokens.                                                                                                                                                                          |
| 403                  | `permission_denied`           | No                  | Una regla de contenido o de herramientas bloqueó la solicitud, el propietario de la clave perdió el acceso o el encabezado no está permitido.                                                                                                                 |
| 403                  | `policy_denied`               | No                  | Una regla de contenido o de herramientas bloqueó la respuesta.                                                                                                                                                                                                |
| 404                  | `resource_unavailable`        | No                  | El archivo, lote, vídeo o respuesta es desconocido, ha caducado o pertenece a otra clave.                                                                                                                                                                     |
| 409                  | `idempotency_conflict`        | No                  | Se usó la misma `Idempotency-Key` para una solicitud diferente.                                                                                                                                                                                               |
| 409                  | `unavailable`, `uncertain`    | No                  | Una solicitud con esta `Idempotency-Key` finalizó y su resultado no está disponible.                                                                                                                                                                          |
| 413                  | `payload_too_large`           | No                  | El cuerpo de la solicitud supera los 64 MiB.                                                                                                                                                                                                                  |
| 422                  | `no_eligible_route`           | No                  | Ninguna ruta puede atender la solicitud. [Simúlela](/es/guide/gateway/routing#simulate) para conocer el motivo.                                                                                                                                               |
| 429                  | `rate_limit`                  | Sí                  | Se ha alcanzado un límite de solicitudes o tokens por minuto de la puerta de enlace o del proveedor, o todas las rutas esperan por un límite o por un [modelo en mal estado](/es/guide/gateway/routing#health).                                               |
| 429                  | `capacity`                    | Sí                  | Todas las plazas de ejecución simultánea están ocupadas.                                                                                                                                                                                                      |
| 429                  | `queue_full`, `queue_expired` | Sí                  | La cola está llena o la solicitud ha esperado demasiado tiempo.                                                                                                                                                                                               |
| 499                  | `cancelled`                   | No                  | Alguien detuvo la ejecución o el cliente se desconectó.                                                                                                                                                                                                       |
| 502                  | `uncertain`                   | No                  | Se interrumpió la conexión con el proveedor. Es posible que el proveedor haya realizado el trabajo.                                                                                                                                                           |
| 503                  | `price_unknown`               | No                  | La ruta no tiene precio.                                                                                                                                                                                                                                      |
| 503                  | `dispatch_unavailable`        | Depende             | La configuración cambió durante la solicitud o no se pudo leer la clave del proveedor.                                                                                                                                                                        |
| 503                  | `settlement_pending`          | No                  | El proveedor respondió, pero la puerta de enlace no pudo registrar el coste.                                                                                                                                                                                  |
| 503                  | `verification_failed`         | Sí                  | La puerta de enlace no puede usar su base de datos o se está apagando.                                                                                                                                                                                        |
| 504                  | `timeout`                     | Depende             | Se agotó un límite de tiempo. Solo se puede reintentar si la solicitud no llegó al proveedor.                                                                                                                                                                 |
| Estado del proveedor | `credential_exhausted`        | Depende             | La cuenta del proveedor no tiene saldo, cuota o suscripción.                                                                                                                                                                                                  |
| Estado del proveedor | `upstream_failure`            | Depende             | El proveedor rechazó la solicitud, o la puerta de enlace no pudo conectarse a él. Se puede reintentar si el estado está entre 500 y 599.                                                                                                                      |

Una vez iniciada la transmisión, la puerta de enlace no puede cambiar el estado. Si el proveedor falla a partir de ese momento, la transmisión termina sin su evento final habitual.

## Idempotencia {#idempotency}

Envíe una `Idempotency-Key` única para cada solicitud lógica. De este modo, la puerta de enlace envía la solicitud a un proveedor una sola vez.

| Segunda solicitud con la misma clave             | Respuesta                                                                                                        |
| ------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------- |
| La primera solicitud está activa                 | 202 con `{"status":"pending","request_id":"<id>"}`                                                               |
| La primera solicitud finalizó                    | 409 `unavailable`. Con la [caché de resultados](/es/guide/gateway/configuration#cache), la respuesta almacenada. |
| La primera solicitud creó un lote o vídeo        | El ID del lote o vídeo.                                                                                          |
| El resultado de la primera solicitud es incierto | 409 `uncertain`                                                                                                  |
| La solicitud es diferente                        | 409 `idempotency_conflict`                                                                                       |

El `X-Request-ID` de la segunda respuesta es el ID de la primera solicitud, salvo en caso de conflicto. La puerta de enlace conserva la clave durante 24 horas tras la finalización de la solicitud. Si el resultado de una solicitud es incierto, la clave se conserva hasta que usted [liquide la solicitud](/es/guide/gateway/usage#settle). La clave también se aplica a las llamadas rechazadas por el proveedor, así que use una clave nueva para cada nuevo intento.

## Archivos, lotes, vídeos y respuestas almacenadas {#resources}

El proveedor almacena estos objetos. La puerta de enlace sustituye los ID del proveedor por sus propios ID y solo los acepta con la misma clave virtual.

- Use el ID que devolvió la puerta de enlace, incluso en campos como `previous_response_id` e `input_file_id`.
- Todas las solicitudes posteriores se envían a la misma cuenta del proveedor. Mantenga disponibles esta clave de proveedor y esta ruta.
- La puerta de enlace no puede recuperar un objeto que el proveedor haya eliminado. `ResourceSeconds` en la configuración del espacio de trabajo puede acortar el tiempo de acceso.
- Las listas solo muestran los objetos de la clave virtual. Incluso una página vacía puede tener `"has_more": true`. En ese caso, continúe con su `last_id`.
- Las solicitudes que indican un almacén de vectores o un contenedor del proveedor se rechazan con el estado 404. Una herramienta `code_interpreter` con el contenedor `{"type": "auto"}` funciona. El campo `conversation` no se admite y una solicitud que lo contiene recibe el estado 400.
- En las versiones posteriores a la 0.6.4, un archivo de entrada de lote debe tener el propósito `batch` y todas sus líneas deben indicar el mismo ID de modelo del proveedor en `body.model`. Los demás archivos se rechazan con el estado 400. La clave virtual debe tener permiso para usar este modelo y el modelo necesita precios por token. Vuelva a subir los archivos que subió con una versión anterior.
- En las versiones posteriores a la 0.6.4, la puerta de enlace registra el uso de un lote la primera vez que usted lo consulta o lo lista a través de la puerta de enlace después de que termine. No lo comprueba en segundo plano. Hasta entonces, la solicitud queda [pendiente de liquidación](/es/guide/gateway/usage#settle) y mantiene una reserva por todo el archivo.
- En las versiones posteriores a la 0.7.4, también se rechaza la subida de un archivo de entrada de lote si el cuerpo de una solicitud hace referencia a un objeto almacenado por el proveedor, como un archivo o una respuesta anterior. El error indica la línea de entrada.
- En las versiones posteriores a la 0.7.4, una respuesta en segundo plano (`"background": true`) en una ruta que no es gratuita mantiene su reserva hasta que usted la consulte o la cancele a través de la puerta de enlace y el proveedor informe de su uso. La puerta de enlace no la comprueba por su cuenta.
- La puerta de enlace no puede cancelar un vídeo en OpenRouter. `video.cancel` solo registra su solicitud y el proveedor puede cobrarle de todos modos.

## Límites {#limits}

| Elemento                                                | Límite                                                                                   |
| ------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| Cuerpo de la solicitud                                  | 64 MiB                                                                                   |
| Cuerpo de la respuesta sin transmisión continua         | 64 MiB                                                                                   |
| Un evento enviado por el servidor                       | 8 MiB                                                                                    |
| Un mensaje de Realtime                                  | 16 MiB                                                                                   |
| Tiempo para recibir la solicitud                        | 2 minutos                                                                                |
| Tiempo para una solicitud, incluidos todos los intentos | 120 segundos. Cámbielo con [`TimeoutSeconds`](/es/guide/gateway/configuration#settings). |
| Cuerpos de solicitud comprimidos (`Content-Encoding`)   | No se admiten                                                                            |

Las transmisiones y las sesiones de Realtime también terminan al alcanzar el límite de tiempo. Para las respuestas largas de los agentes, aumente `TimeoutSeconds` en el espacio de trabajo **y** en cada ruta del alias. Cada intento en una ruta sin un valor propio termina al cabo de 120 segundos, incluso si el espacio de trabajo permite más tiempo.

## Realtime

Abra una conexión WebSocket a `/v1/realtime?model=<alias>`. También funcionan los clientes de navegador que usan el subprotocolo `openai-insecure-api-key.<virtual-key>`. La ruta necesita la característica `streaming` y un proveedor real. La puerta de enlace no transfiere una sesión a otro proveedor.

## Próximos pasos

- [Conectar una aplicación](/es/guide/gateway/applications) muestra ejemplos de uso de los SDK.
- [Solución de problemas](/es/guide/gateway/troubleshooting) enumera las causas y las soluciones.
