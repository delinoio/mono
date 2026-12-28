# Alias y enrutamiento

Un alias es el nombre del modelo que envían las aplicaciones. Sus rutas indican a la puerta de enlace qué proveedores y modelos pueden responder, en qué orden y a qué precio.

Para modificar los alias, necesita el permiso `manage` en el espacio de trabajo.

## Vincular un alias {#bind}

En la consola:

1. Abra **Alias** y seleccione **Vincular alias**.
2. Introduzca el **Nombre del alias** y los valores de la primera ruta. Para usar un [grupo de sus propias cuentas](/es/guide/gateway/account-pools), seleccione **Grupo de cuentas** en **Enrutar a** e introduzca el nombre del grupo.
3. Para añadir otra ruta, seleccione **+ Añadir ruta de respaldo**. Use **Subir** y **Bajar** para cambiar el orden.
4. Seleccione **Vincular alias**.

Con la CLI:

```bash
printf '%s\n' '{
  "Name": "coding",
  "Routes": [
    {
      "Provider": "openai",
      "Key": "service",
      "Model": "<upstream-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    },
    {
      "Provider": "openrouter",
      "Key": "openrouter-service",
      "Model": "<fallback-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    }
  ]
}' | delino-gateway rpc alias.set --input -
```

`alias.set` sustituye todo el alias. El formulario de la consola solo muestra algunos ajustes y conserva los que no muestra. Si cambia una ruta de un proveedor a un grupo, el formulario elimina los ajustes que una ruta hacia un grupo [no puede tener](/es/guide/gateway/account-pools#pool).

En las rutas de Gemini, el nombre del alias forma parte de la URL. Use únicamente letras, dígitos, `.`, `_` y `-` en estos nombres.

### Campos de las rutas {#route-fields}

| Campo                                          | Significado                                                                                                                                                                                                           |
| ---------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`                                     | Nombre del proveedor. Obligatorio, excepto en una ruta con `Pool`.                                                                                                                                                    |
| `Model`                                        | ID del modelo en el proveedor. Obligatorio.                                                                                                                                                                           |
| `Key`                                          | Nombre de la clave del proveedor. Obligatorio si el proveedor requiere una clave.                                                                                                                                     |
| `Pool`                                         | Nombre de un [grupo de sus propias cuentas](/es/guide/gateway/account-pools#pool). Sustituye a `Provider` y `Key`.                                                                                                    |
| `Context`                                      | Tamaño del contexto en tokens. Para un proveedor real, defínalo aquí o en el catálogo de modelos. Si no hay ningún valor, la puerta de enlace rechaza la ruta con `context_limit`. Una ruta simulada usa 8192.        |
| `Features`                                     | Características que admite el modelo: `streaming`, `tools`, `structured_outputs`, `images`, `reasoning`. Si una solicitud necesita una característica que no figura en la lista, la puerta de enlace rechaza la ruta. |
| `InputUSD`, `OutputUSD`                        | Precio en USD por token.                                                                                                                                                                                              |
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | Precio de las lecturas y escrituras de caché y de los tokens de razonamiento. Por defecto: precio de entrada para la caché ([excepciones](#price-tiers)) y de salida para razonar.                                    |
| `Tiers`                                        | [Precios más altos](#price-tiers) para solicitudes con entradas de gran tamaño.                                                                                                                                       |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Precio por imagen, por segundo de audio y por segundo de vídeo.                                                                                                                                                       |
| `Free`                                         | `true` si la ruta no tiene coste. No se puede combinar con un precio.                                                                                                                                                 |
| `Priority`, `KeyPriority`                      | Orden de las rutas. El número más bajo va primero. El valor predeterminado es 0.                                                                                                                                      |
| `Weight`                                       | Proporción de las solicitudes que corresponde a cada ruta con la misma prioridad.                                                                                                                                     |
| `TimeoutSeconds`                               | Límite de tiempo de un intento en esta ruta. El valor predeterminado es de 120 segundos y también se aplica el límite de tiempo del espacio de trabajo.                                                               |
| `Region`, `RetentionDays`                      | Datos de la ruta que pueden comprobar las [reglas de acceso](/es/guide/gateway/policies#access). La puerta de enlace no los verifica.                                                                                 |
| `Version`                                      | Nombre de la versión del modelo. La [caché de resultados](/es/guide/gateway/configuration#cache) lo necesita.                                                                                                         |
| `ExpectedOutput`, `BytesPerToken`              | Valores para la estimación del coste. Los valores predeterminados son 256 tokens de salida y 4 bytes por token.                                                                                                       |

**Una ruta sin un precio conocido no funciona.** La puerta de enlace no puede comprobar un presupuesto sin un precio, por lo que responde con `price_unknown`. Para muchos proveedores, el [catálogo de modelos](/es/guide/gateway/providers#models) proporciona los precios. Para los demás, defina los precios o marque la ruta como gratuita. Un administrador puede permitir precios desconocidos mediante `AllowUnknownPrice` en la [configuración del espacio de trabajo](/es/guide/gateway/configuration#settings).

La puerta de enlace da por buenos los valores que usted indique en `Free` y en la lista de características. Contrástelos con la documentación del proveedor.

### Precios para entradas de gran tamaño {#price-tiers}

Algunos modelos cuestan más a partir de cierto tamaño de entrada. `Tiers` describe estos precios. En este ejemplo, una solicitud con más de 200 000 tokens de entrada usa los precios más altos para todos sus tokens:

```json
{
  "InputUSD": "0.000002",
  "OutputUSD": "0.000012",
  "CachedUSD": "0.0000002",
  "Tiers": [
    {
      "AboveInput": 200000,
      "InputUSD": "0.000004",
      "OutputUSD": "0.000018",
      "CachedUSD": "0.0000004"
    }
  ]
}
```

- El tamaño de entrada incluye las lecturas y escrituras de caché. La puerta de enlace usa el tramo más alto que la solicitud supera.
- Una ruta puede tener como máximo 16 tramos, con valores crecientes de `AboveInput`.
- Un tramo sin `InputUSD` u `OutputUSD` conserva el precio habitual para el concepto correspondiente. Un tramo con precio de entrada pero sin precio de caché usa su precio de entrada para la caché.
- Anthropic informa de las escrituras en caché en `cache_creation_input_tokens`, con una duración de 5 minutos o de 1 hora. Sin `CacheWriteUSD`, una escritura de 5 minutos cuesta 1,25 veces el precio de entrada. Una escritura de 1 hora cuesta 2 veces el precio de entrada, o `CacheWriteUSD` si este es más alto. Un `CacheWriteUSD` de `0` hace que todas las escrituras sean gratuitas. Estos precios se aplican a todos los proveedores que informan de las escrituras en caché de esta forma. Si su proveedor cobra otro precio, introdúzcalo en `CacheWriteUSD`.
- Las demás escrituras en caché cuestan `CacheWriteUSD` o, sin ese valor, el precio de entrada.
- `CacheWriteUSD` y `Tiers` requieren una versión posterior a la 0.3.0. Los precios según la duración de la caché requieren una versión posterior a la 0.6.4.

Los precios de una ruta tienen prioridad sobre los del catálogo de modelos. Si una ruta define `InputUSD`, la puerta de enlace no usa los precios de caché ni los tramos del catálogo para esa ruta.

## Probar la ruta antes de enviar tráfico {#simulate}

Una simulación toma la misma decisión que una solicitud real, pero no envía ni reserva nada.

En la consola, abra **Alias** y, a continuación, la pestaña **Simulador y estimador de costes**. Introduzca el ID de la clave virtual (no el token), el alias y una entrada. Seleccione **Simular enrutamiento** o **Estimar coste**.

Con la CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` enumera las rutas permitidas en el orden de uso. `Cost` es la estimación en micro-USD.
- `Denied` enumera cada ruta rechazada con sus [motivos](/es/guide/gateway/troubleshooting#denied).
- `Selected` es el índice de la ruta que permiten los límites en ese momento, o `-1`.

Para simular una solicitud completa, envíe `Path` y `Body` en lugar de `Text`. Por ejemplo, un cuerpo con `"stream": true` muestra si la ruta admite la transmisión en continuo.

## Cómo selecciona una ruta la puerta de enlace {#order}

Para cada solicitud, la puerta de enlace descarta las rutas que la solicitud no puede usar. Después, ordena las demás rutas según estas reglas, en este orden:

1. El modelo de la primera [regla de enrutamiento](#rules) que coincida.
2. La clave del proveedor que atendió por última vez la misma [sesión](#sessions).
3. `Priority` y, después, `KeyPriority`.
4. La estrategia del alias.
5. La cuota restante que comunicó el proveedor.
6. El peso.
7. El orden en la lista.

La estrategia de un alias es uno de estos valores de `Strategy`:

| Estrategia                  | Orden entre rutas con la misma prioridad                                   |
| --------------------------- | -------------------------------------------------------------------------- |
| `priority` (predeterminada) | Sin reglas adicionales.                                                    |
| `cost`                      | Primero el coste estimado más bajo.                                        |
| `latency`                   | Primero la latencia media más baja. Las rutas sin mediciones van al final. |
| `availability`              | Primero la tasa de éxito más alta.                                         |

Para enviar alrededor del 10 % de las solicitudes a un modelo nuevo, asigne a dos rutas la misma prioridad y los pesos 90 y 10.

Si se agotan los límites de la primera ruta, por ejemplo, el presupuesto de su proveedor, la puerta de enlace usa la siguiente ruta según el orden establecido.

Una ruta hacia un grupo puede usar varias cuentas. La [estrategia del grupo](/es/guide/gateway/account-pools#pool) determina su orden, y las rutas anteriores y posteriores conservan su lugar en la lista.

### Sesiones {#sessions}

Una sesión es una conversación de un cliente. La puerta de enlace mantiene la sesión en la clave del proveedor que la atendió por última vez, para que el proveedor pueda reutilizar su caché de prompts. Si esta clave no puede atender una solicitud, la puerta de enlace usa otra ruta permitida y la sesión pasa a la clave que consigue atenderla. Una sesión finaliza después de 24 horas sin ninguna solicitud correcta.

La puerta de enlace usa el primero de estos identificadores que encuentre:

| Cliente                          | Identificador                                                                                       |
| -------------------------------- | --------------------------------------------------------------------------------------------------- |
| Su aplicación                    | Encabezado `X-Delino-Gateway-Session`                                                               |
| Claude Code                      | Encabezado `X-Claude-Code-Session-Id`                                                               |
| OpenCode                         | Encabezado `X-OpenCode-Session`                                                                     |
| Codex                            | Encabezado `Session-Id` o `Session_id`                                                              |
| Claude Code                      | `session_id` en la cadena JSON de `metadata.user_id` en el cuerpo de una solicitud a `/v1/messages` |
| Codex y otros clientes de OpenAI | `prompt_cache_key` en el cuerpo de una solicitud a `/v1/responses` o `/v1/chat/completions`         |

- Las sesiones son independientes para cada espacio de trabajo, clave virtual y alias. La puerta de enlace solo almacena un hash del identificador.
- La puerta de enlace ignora los identificadores de más de 512 bytes. Un valor de texto simple en `metadata.user_id` no selecciona una sesión.
- Una sesión nunca prevalece sobre una política, un límite o el bloqueo de una clave de proveedor.
- La puerta de enlace no reenvía estos encabezados. Si un proveedor tiene un [`SessionHeader`](/es/guide/gateway/providers#fields) o está en `opencode.ai`, la puerta de enlace le envía un seudónimo de la sesión.

### Reglas de enrutamiento {#rules}

Una regla da preferencia a un modelo del alias cuando se cumplen todas sus condiciones. Las demás rutas siguen disponibles como respaldo.

```json
{
  "Name": "assistant",
  "Routes": [
    { "Provider": "demo", "Model": "small" },
    { "Provider": "demo", "Model": "large" }
  ],
  "Rules": [
    { "Name": "review", "Model": "large", "Task": "review" },
    { "Name": "sql", "Model": "large", "Keywords": ["select ", "join "] },
    { "Name": "long", "Model": "large", "MinComplexity": 2000 }
  ]
}
```

- `Task` se compara con el encabezado `X-Delino-Gateway-Task`.
- `Keywords` se cumple si la entrada contiene alguna de las palabras. No distingue entre mayúsculas y minúsculas.
- `MinComplexity` es el tamaño mínimo de entrada en tokens estimados, a razón de 4 bytes por token.

La puerta de enlace evalúa las reglas en el orden de la lista. El formulario de la consola no muestra las reglas ni las estrategias. Defínalas con la CLI o en la [configuración YAML](/es/guide/gateway/configuration).

### Alias exclusivamente locales {#local-only}

Con `"LocalOnly": true`, la puerta de enlace solo acepta rutas a proveedores marcados como locales y a proveedores simulados. No guarda un alias que incluya cualquier otra ruta.

## Rutas de respaldo {#fallback}

La puerta de enlace prueba la siguiente ruta después de estos fallos:

- El proveedor responde con el estado 401, 402, 403 o 429, o con un estado entre 500 y 599.
- La puerta de enlace no puede conectarse al proveedor.
- La puerta de enlace no puede leer la clave del proveedor de su almacén de secretos.

Después de un estado 401, 402 o 403, la puerta de enlace no vuelve a usar la misma clave del proveedor para esa solicitud. Lo mismo ocurre cuando un estado 429 indica que se ha agotado la cuota de la cuenta. Ante cualquier otro estado 429 o un error del servidor, puede usar un modelo diferente con la misma clave.

No prueba otra ruta en estos casos:

- El proveedor rechaza la solicitud con otro estado, como 400, 404 o 422. La puerta de enlace devuelve el estado con el código `upstream_failure`.
- La solicitud hace referencia a una respuesta almacenada, un archivo, un lote o un vídeo. Se mantiene en la clave del proveedor a la que pertenece ese objeto.
- La respuesta ya ha comenzado, aunque solo se haya enviado un comentario en la transmisión.
- La puerta de enlace envió la solicitud, pero se interrumpió la conexión o se agotó el tiempo de espera. Es posible que el proveedor haya realizado el trabajo, por lo que una segunda solicitud podría duplicar el coste. El código es `uncertain` o `timeout`. Consulte [Liquidar una solicitud de coste incierto](/es/guide/gateway/usage#settle).

Si fallan todas las rutas permitidas, la aplicación recibe el fallo más útil según este orden: un límite de frecuencia, una interrupción del servicio, una cuenta sin saldo o cuota, una denegación y una clave de proveedor rechazada. En caso de un límite de frecuencia o de una cuenta sin cuota, `Retry-After` indica los segundos que faltan para que la primera ruta vuelva a estar disponible. Si todas las rutas solo están a la espera de que transcurra ese tiempo, la puerta de enlace responde con el estado 429 y `Retry-After`, sin llamar a ningún proveedor.

El registro de solicitudes muestra cada intento con su estado, su duración y el siguiente proveedor.

## Estado y recuperación {#health}

La puerta de enlace registra el resultado de cada intento real para cada proveedor y modelo.

- Después de 3 fallos consecutivos (errores del servidor o tiempos de espera agotados), el modelo se considera en mal estado. La puerta de enlace rechaza entonces sus rutas durante un tiempo con el motivo `provider_unhealthy`.
- Si se rechaza una clave de proveedor o se agotan los recursos de una cuenta, la puerta de enlace [bloquea la clave](#blocked-keys) durante un tiempo. El motivo es `key_unavailable`. Estos resultados no cuentan como fallos del modelo.
- Si el proveedor comunica su cuota restante en los encabezados de la respuesta, la puerta de enlace rechaza las rutas sin cuota suficiente hasta el momento del restablecimiento. El motivo es `quota_exhausted`. Si la puerta de enlace no puede leer el momento del restablecimiento, ignora la cuota al cabo de un minuto.

**Un modelo en mal estado se vuelve a probar tras un tiempo de espera.** La espera empieza con el último fallo y dura un minuto, o el valor de `Health.KeyCooldown`. Después, una solicitud prueba el modelo. Si la prueba falla, la siguiente espera dura el doble, hasta un máximo de 1 hora. El modelo vuelve a estar en buen estado tras `Health.Recoveries` éxitos. Mientras todas las rutas que podrían atender una solicitud esperan de este modo, la puerta de enlace responde con el estado 429, el código `rate_limit` y `Retry-After`, sin llamar a ningún proveedor. En la versión 0.7.1 y anteriores, el paso del tiempo no basta para recuperar un modelo; solo lo recupera una comprobación de estado correcta.

Una comprobación de estado puede recuperar un modelo antes de que una solicitud tenga que probarlo. Las comprobaciones están desactivadas de forma predeterminada. Para activarlas:

1. Añada `/v1/models` a las `Operations` del proveedor. La comprobación lee esta ruta y busca el ID del modelo en la lista.
2. Defina un intervalo de comprobación en la [configuración del espacio de trabajo](/es/guide/gateway/configuration). Las duraciones se expresan en nanosegundos. En este ejemplo, se comprueba cada modelo cada 30 segundos:

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

Una comprobación requiere una lista de modelos en el formato de OpenAI, con autenticación de tipo bearer, y nunca usa una clave de proveedor que tenga una restricción de `Users` o `Keys`. Si la política del espacio de trabajo restringe los `CIDRs`, la lista debe incluir `127.0.0.1`, ya que la comprobación usa esta dirección. Las API nativas de Anthropic y Gemini no tienen una lista de este tipo. Para estos proveedores, no añada `/v1/models`, porque el rechazo de la comprobación bloquearía la clave.

En la versión 0.7.1 y anteriores, asigne a `Failures` un número alto, por ejemplo, `1000000`, en los proveedores que no pueda comprobar. Si un modelo ya está en mal estado y usted no puede usar las comprobaciones, registre el mismo endpoint como proveedor con un nombre nuevo, añada su clave y vincule las rutas a ese proveedor.

### Claves de proveedor bloqueadas {#blocked-keys}

La respuesta de un proveedor puede provocar el bloqueo de una clave de proveedor para todas las solicitudes. `credential.list` muestra la causa en `Block.Reason` y el fin del bloqueo en `Block.Until`:

| Motivo         | Respuesta del proveedor                                                                                             | Duración                                                                                                                               |
| -------------- | ------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                                                                 | El tiempo que indique el proveedor. Si no lo indica, un minuto, que se duplica tras cada nuevo rechazo, hasta un máximo de 1 hora.     |
| `unauthorized` | 401                                                                                                                 | Un minuto.                                                                                                                             |
| `exhausted`    | 402, o un 403 o 429 con un código de error conocido que indica falta de saldo, cuota agotada o suscripción caducada | El tiempo indicado en `Retry-After`. Si no se indica, 10 minutos, que se duplican tras cada nuevo rechazo, hasta un máximo de 6 horas. |

- Si el proveedor indica un tiempo mayor, la puerta de enlace aplica como máximo 24 horas.
- `Health.KeyCooldown` en la [configuración del espacio de trabajo](/es/guide/gateway/configuration) permite cambiar la duración de un minuto. El primer bloqueo por `exhausted` dura 10 veces ese valor.
- Cualquier otro estado 403 solo implica el rechazo de esa solicitud. No bloquea la clave.
- Una solicitud correcta pone fin al bloqueo. Después de añadir saldo o renovar una suscripción, [vuelva a guardar la clave del proveedor](/es/guide/gateway/providers#rotate) con el mismo nombre para poner fin al bloqueo de inmediato.

### Consultar el estado

Para consultar el estado de los modelos, abra **Proveedores**. Con la CLI, use `provider.list`: el valor de `Status` es `healthy`, `unhealthy`, `stale` (sin resultados en la última hora) o `unknown`.

## Próximos pasos

- [Políticas y presupuestos](/es/guide/gateway/policies) explica cómo restringir quién puede usar las rutas.
- [Claves virtuales](/es/guide/gateway/virtual-keys) explica cómo dar acceso a las aplicaciones.
