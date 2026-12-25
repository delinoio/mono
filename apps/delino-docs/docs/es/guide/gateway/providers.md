# Proveedores y claves

Un proveedor es un punto de conexión de una API externa. Una clave de proveedor es la credencial de tu cuenta en ese proveedor. Las aplicaciones nunca reciben una clave de proveedor.

Para modificar proveedores y claves de proveedor, necesitas el permiso `manage_keys` en el espacio de trabajo. Los [roles de propietario y administrador](/es/guide/gateway/access#roles) tienen este permiso.

**Advertencia:** Una llamada a un proveedor real puede generar cargos por parte de ese proveedor. Configura [límites](/es/guide/gateway/policies) antes de dirigir las solicitudes de las aplicaciones a ese proveedor.

## Añadir un proveedor en la consola

1. Abre **Proveedores** y selecciona la pestaña **Catálogo de preajustes**.
2. Busca el proveedor. Si tiene valores de configuración predeterminados, se muestran su URL base y la opción **Usar preajuste**. Para las demás entradas, selecciona **Configurar manualmente**.
3. Revisa los valores y cámbialos si es necesario:

   | Campo                                            | Significado                                                                                                                                   |
   | ------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------- |
   | **Nombre**                                       | El nombre que usan las rutas. No puede contener `/`.                                                                                          |
   | **URL base**                                     | El origen de la API, sin la ruta de la operación. Por ejemplo, `https://api.openai.com`.                                                      |
   | **Proveedor autoalojado**                        | Marca el proveedor como local. Solo los [alias exclusivamente locales](/es/guide/gateway/routing#local-only) y las políticas usan esta marca. |
   | **Exigir una clave de proveedor**                | Rechaza las rutas que no tienen una clave de proveedor.                                                                                       |
   | **Rutas de API permitidas, separadas por comas** | Las operaciones que la puerta de enlace puede enviar a este proveedor.                                                                        |

4. Selecciona **Añadir proveedor**.

Un preajuste es solo un conjunto de valores sugeridos. No garantiza que tu cuenta pueda usar la API. El [catálogo de modelos](#models) proporciona los precios.

Un preajuste de tipo `subscription` corresponde a un plan con una cuota fija. Para un plan de este tipo, lee antes las reglas del proveedor y sigue [Grupos de tus propias cuentas](/es/guide/gateway/account-pools). Estos preajustes requieren una versión posterior a la 0.3.0.

La consola solo añade proveedores con un nombre nuevo. Si el nombre ya existe, muestra `That provider already exists. Choose a new name.` Para modificar un proveedor, usa la CLI.

## Añadir un proveedor con la CLI

1. Busca los valores de configuración predeterminados:

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   Si `Auth`, `SessionHeader` o `ForwardUserAgent` tienen un valor, cópialos también. `KeyURL` es la página donde se crea la clave.

2. Registra el proveedor:

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` reemplaza toda la configuración del proveedor. Con `"CreateOnly": true`, rechaza los nombres que ya existen. Cuando modifiques un proveedor, omite `CreateOnly` y vuelve a enviar todos los campos. No puedes cambiar `BaseURL` mientras el proveedor tenga una clave de proveedor. Revoca primero sus claves o añade un proveedor con un nombre nuevo.

### Campos del proveedor {#fields}

| Campo              | Valor predeterminado        | Significado                                                                                                                                  |
| ------------------ | --------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `Name`             | Obligatorio                 | Nombre de hasta 512 bytes, sin `/`.                                                                                                          |
| `BaseURL`          | Obligatorio                 | Origen HTTPS con un prefijo de ruta opcional. No puede contener un nombre de usuario, una cadena de consulta ni un fragmento.                |
| `RequiresKey`      | `false`                     | Rechaza las rutas sin clave de proveedor.                                                                                                    |
| `Operations`       | Solo completaciones de chat | [Rutas de operaciones](/es/guide/gateway/inference-api#operations) permitidas. Sin este campo, solo funciona `/v1/chat/completions`.         |
| `Local`            | `false`                     | Las solicitudes permanecen en tus propios sistemas. Activa esta opción solo después de comprobar dónde procesa las solicitudes el proveedor. |
| `Limits`           | Ninguno                     | [Límites](/es/guide/gateway/policies#limits) para todas las solicitudes del espacio de trabajo a este proveedor.                             |
| `Auth`             | Cabecera de la API nativa   | `bearer` envía la clave como token Bearer en todas las operaciones.                                                                          |
| `SessionHeader`    | Ninguno                     | `x-opencode-session` envía un seudónimo de la [sesión](/es/guide/gateway/routing#sessions). OpenCode Go lo necesita.                         |
| `ForwardUserAgent` | `false`                     | Envía al proveedor el `User-Agent` del cliente.                                                                                              |
| `Mock`             | `false`                     | Crea un [proveedor simulado](#mock). No tiene `BaseURL` ni clave.                                                                            |
| `Steps`            | Ninguno                     | Respuestas programadas de un proveedor simulado.                                                                                             |

El protocolo HTTP sin cifrar solo funciona con `localhost` y direcciones IP de bucle invertido, por ejemplo, para Ollama, LM Studio o vLLM en el host de la puerta de enlace. En un contenedor, una dirección de bucle invertido apunta al propio contenedor.

Escribe las operaciones de Gemini con el texto literal `{model}`, por ejemplo, `/v1beta/models/{model}:generateContent`.

La puerta de enlace envía la clave de proveedor en la cabecera de la API nativa: `X-Api-Key` para `/v1/messages`, `X-Goog-Api-Key` para las rutas de Gemini y `Authorization: Bearer` para todas las demás rutas. Con `"Auth": "bearer"`, usa `Authorization: Bearer` para todas las rutas. No admite otros mecanismos de autenticación, como las solicitudes firmadas.

## Añadir una clave de proveedor {#keys}

En la consola, abre **Claves de proveedor** y selecciona **+ Guardar clave de proveedor**. Introduce el nombre del proveedor, un nombre para la clave y el secreto, y selecciona **Guardar clave de proveedor**.

Con la CLI, envía el secreto a través de la entrada estándar:

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

La puerta de enlace cifra el secreto con la clave de instalación. Ningún comando ni ninguna página vuelve a mostrarlo.

### Restringir una clave de proveedor {#restrict}

| Campo        | Significado                                                                                                                                                                               |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | Un nombre para la cuenta en el proveedor. Las claves con el mismo valor de `Account` cuentan como una sola cuenta en las estadísticas de uso. No puedes cambiarlo después.                |
| `QuotaGroup` | Un nombre para las claves que comparten una misma cuota en el proveedor.                                                                                                                  |
| `Users`      | ID de los usuarios y las cuentas de servicio cuyas claves virtuales pueden usar esta clave.                                                                                               |
| `Keys`       | ID de las claves virtuales que pueden usar esta clave.                                                                                                                                    |
| `Models`     | Modelos del proveedor a los que puede llamar esta clave.                                                                                                                                  |
| `Limits`     | [Límites](/es/guide/gateway/policies#limits) para esta clave.                                                                                                                             |
| `OwnAccount` | `true` declara que la cuenta es tuya. Entonces solo tus propias claves virtuales pueden usar esta clave. Consulta [Grupos de tus propias cuentas](/es/guide/gateway/account-pools#rules). |
| `Endpoints`  | Otros proveedores del mismo host que aceptan esta clave, por ejemplo, para otro formato de API. Comparten una misma cuota.                                                                |

Si omites una lista, no se añade ninguna restricción. Una lista vacía no permite nada.

### Usar un almacén de secretos {#secret-reference}

La puerta de enlace puede leer una clave de proveedor desde Vault, Infisical, AWS Secrets Manager, Google Secret Manager o Azure Key Vault. El operador registra el secreto en el [ajuste `SECRET_STORES`](/es/guide/gateway/settings#secret-stores). A continuación, envía el nombre de referencia en lugar del secreto:

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

La puerta de enlace consulta el almacén en cada solicitud. Si el almacén no responde, la puerta de enlace no usa un valor anterior. Omite las rutas de esta clave durante 30 segundos e intenta usar otra ruta si el alias dispone de una.

### Rotar una clave de proveedor {#rotate}

1. Crea una clave nueva en el proveedor.
2. Guárdala con el mismo nombre y el mismo proveedor. En la consola, selecciona **Rotar** en la fila de la clave. Las restricciones se conservan y las solicitudes nuevas usan el nuevo secreto de inmediato.
3. Revoca la clave anterior en el proveedor.

### Revocar una clave de proveedor {#revoke}

En la consola, selecciona **Revocar**. Con la CLI:

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Advertencia:** Este comando también elimina todas las rutas que usan la clave. Si un alias no tiene ninguna otra ruta, se elimina. Si más adelante guardas una clave con el mismo nombre, tendrás que volver a vincular las rutas.

## Catálogo de modelos y precios {#models}

El catálogo de un espacio de trabajo contiene el tamaño del contexto, los precios, las características y la fecha de retirada de los modelos. La puerta de enlace usa estos valores cuando una ruta no los especifica.

Para cada valor, la puerta de enlace usa la primera de estas fuentes que lo contenga:

1. **Tu valor:** El que defines en la consola o con `model.set`.
2. **El proveedor:** La puerta de enlace lee la lista de modelos del proveedor una vez al día y también poco después de que guardes una clave de proveedor nueva. Las `Operations` del proveedor deben contener `/v1/models`.
3. **models.dev:** El catálogo público de [models.dev](https://models.dev) contiene precios, tamaños de contexto y características. La puerta de enlace lo usa para un proveedor cuya URL base coincide con la de un preajuste.

La puerta de enlace descarga el catálogo de models.dev como máximo una vez al día. La solicitud no contiene datos sobre tu instalación. Sin acceso a Internet, la puerta de enlace usa la copia incluida en su versión. Con el [ajuste `MODELS_DEV_URL`](/es/guide/gateway/settings), puedes seleccionar una réplica o detener la descarga. Las actualizaciones diarias requieren una versión posterior a la 0.3.0.

Para consultar de inmediato la lista de modelos de un proveedor, abre **Modelos** y selecciona **Sincronizar modelos**, o usa la CLI:

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- La sincronización consulta `<BaseURL>/v1/models` con un token de portador y espera una lista en el formato de OpenAI. No funciona con las listas de modelos nativas de Anthropic y Gemini.
- La mayoría de los proveedores solo devuelven los ID de los modelos. OpenRouter también devuelve precios, tamaños de contexto y características. Si el proveedor figura en models.dev, la puerta de enlace añade estos valores. Para los demás proveedores, añádelos al modelo o a la ruta.
- Si falla una sincronización que has iniciado tú, la puerta de enlace marca todos los modelos de ese proveedor como desactualizados y rechaza las rutas hacia ellos con el motivo `stale_model`. Corrige el problema y vuelve a sincronizar. Los modelos que no están en el catálogo no se ven afectados. Si falla la sincronización diaria, se sigue usando la última lista.
- La sincronización diaria nunca usa una clave de proveedor compartida que tenga una restricción `Users` o `Keys`. Si un proveedor solo tiene claves de este tipo, inicia tú la sincronización.

Para añadir o corregir valores, selecciona **+ Actualizar modelo** o usa la CLI. Los precios se expresan en USD por token, como cadenas decimales. Por ejemplo, 2,50 USD por millón de tokens se expresa como `0.0000025`.

```bash
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "InputUSD": "<usd-per-input-token>",
  "OutputUSD": "<usd-per-output-token>",
  "Context": 128000,
  "Features": ["streaming", "tools", "structured_outputs"]
}' | delino-gateway rpc model.set --input -
```

También puedes configurar `CachedUSD`, `CacheWriteUSD` y [`Tiers`](/es/guide/gateway/routing#price-tiers). Si defines `InputUSD`, define también los precios de caché, porque entonces dejan de aplicarse los de las demás fuentes. Los valores que establezcas se conservan aunque una sincronización posterior devuelva otros valores. Para volver al valor de la fuente siguiente, indica el nombre del campo en `Clear`:

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` muestra el origen de cada valor en `Fields` y los valores que no están en uso en `Hidden`. Este comportamiento requiere una versión posterior a la 0.3.0.

### Revisar cambios de precio importantes {#price-review}

Una sincronización aplica de inmediato el primer precio de un modelo y los cambios de precio pequeños. Un cambio espera tu decisión si deja un precio en cero, si lo multiplica por más de 4 o si lo reduce a menos de una cuarta parte. Hasta entonces, se mantiene el precio actual.

En la consola, abre **Modelos**. Si hay un cambio pendiente, la tabla **Price changes to review** muestra el precio actual y el nuevo por cada millón de tokens. Compara el precio nuevo con la página de precios del proveedor y selecciona **Accept** o **Keep current**.

Con la CLI:

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- Con la decisión `keep`, la puerta de enlace solo vuelve a preguntar cuando cambia el precio nuevo.
- Si el precio nuevo cambió después de que lo leyeras, el comando falla con el código `already_exists`. Vuelve a leer la lista.
- Un precio que defines tú se aplica de inmediato y pone fin a la revisión.

### Precios de cero {#zero-prices}

La puerta de enlace nunca marca una ruta como gratuita porque el precio del catálogo sea cero.

- En un preajuste de tipo `subscription`, un precio de cero de models.dev es un precio conocido. Las solicitudes funcionan y cuentan para los límites de tokens y de solicitudes, pero no para un presupuesto.
- En un preajuste de tipo `metered`, un primer precio de cero de models.dev también puede significar que falta el precio. En ese caso, el precio sigue siendo desconocido y la puerta de enlace rechaza la ruta. Si el modelo es gratuito, define `Free` en la ruta.

### Retirada de modelos {#retirement}

Un modelo puede tener una fecha de retirada y un sustituto. A partir de esa fecha, la puerta de enlace rechaza el modelo con el motivo `retired_model`.

Abre la pestaña **Próximas retiradas** o usa `model.retirements` con `{"Days":90}`. El resultado muestra los alias que usan cada modelo, las claves que pueden llamarlo y las solicitudes de los últimos 30 días. Una [regla de alerta](/es/guide/gateway/monitoring#alerts) puede enviar un webhook antes de la fecha de retirada.

## Usar un proveedor simulado {#mock}

Un proveedor simulado devuelve respuestas programadas. Úsalo para pruebas, demostraciones y para examinar el comportamiento de las rutas alternativas.

Si no se especifican pasos, devuelve una completación de chat con el contenido `Mock` o el mismo contenido en forma de flujo. Para los formatos de Anthropic y Gemini, proporciona un cuerpo en el formato correspondiente.

Este proveedor falla una vez y después responde correctamente:

```bash
printf '%s\n' '{
  "Name": "flaky",
  "Mock": true,
  "Steps": [
    {"Status": 503},
    {"Status": 200, "Body": "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"Hello!\"}}]}"}
  ]
}' | delino-gateway rpc provider.set --input -
```

Cada solicitud usa el paso siguiente. Después del último paso, el proveedor lo repite. Cuando vuelves a guardar el proveedor, este comienza de nuevo desde el primer paso.

| Campo del paso | Significado                                                                                                                             |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `Status`       | Código de estado HTTP de 200 a 599. El valor predeterminado es 200.                                                                     |
| `Body`         | Cuerpo de la respuesta.                                                                                                                 |
| `ContentType`  | El valor predeterminado es `application/json`.                                                                                          |
| `Chunks`       | Lista de eventos sin procesar enviados por el servidor para una transmisión en flujo. Cada fragmento debe terminar con una línea vacía. |
| `Delay`        | Tiempo antes de la respuesta, en nanosegundos.                                                                                          |
| `Ambiguous`    | Simula una conexión que se interrumpe después de la solicitud. El resultado es `uncertain`.                                             |

Un mismo alias no puede tener rutas simuladas y rutas reales al mismo tiempo.

## Eliminar un proveedor

No se puede eliminar un proveedor que tenga una ruta o una clave de proveedor. Elimina sus alias o rutas, revoca sus claves y, a continuación, elimínalo en **Proveedores** o con `provider.delete` y `{"Name":"<provider>"}`.

## Pasos siguientes

- [Alias y enrutamiento](/es/guide/gateway/routing) explica cómo poner el proveedor a disposición de las aplicaciones.
- [Grupos de tus propias cuentas](/es/guide/gateway/account-pools) explica cómo conectar varias suscripciones con un solo comando.
