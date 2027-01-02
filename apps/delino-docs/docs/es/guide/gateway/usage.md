# Uso y costes

La puerta de enlace registra los tokens y el coste de cada solicitud real. Utiliza estos registros para los presupuestos, los informes y la comparación con las facturas de sus proveedores. Las solicitudes simuladas no se registran.

Los importes se expresan en micro-USD: 1 USD equivale a 1000000. La puerta de enlace calcula y compara los costes. No paga al proveedor ni le factura a usted.

## Consultar el coste

En la consola, abra **Consumo**. La pestaña **Desglose** muestra el coste total, los tokens y las solicitudes de un periodo, así como la proporción de cada grupo. La pestaña **Registros de consumo** muestra una fila por solicitud. Las horas se muestran en su zona horaria local.

En **Desglose**, un grupo cuyas solicitudes tienen todas la base `unknown` muestra **Sin precio** en lugar de `$0.00`. Un grupo que combina solicitudes sin precio y solicitudes con precio, así como **Gasto total** cuando existe alguna solicitud sin precio, se marcan como parciales. En **Solicitudes**, la traza de la solicitud muestra **Sin liquidar** en lugar de un coste hasta que se liquida la solicitud.

En la CLI, `usage.get` devuelve los totales y `usage.list` devuelve los registros:

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

El periodo incluye `From` y excluye `To`. Necesita el permiso `view`.

### Agrupar y filtrar {#group}

`GroupBy` acepta `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` y `tag:<name>`. Por ejemplo, `tag:project` agrupa por la etiqueta `project` del [encabezado `X-Delino-Gateway-Tags`](/es/guide/gateway/applications#labels). Los registros sin valor se incluyen en el grupo con el nombre vacío. La consola los muestra como **Sin registrar**.

Estos filtros funcionan con ambas acciones: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` y `Tags`. `Tags` es un objeto y cada registro debe contener todos sus valores.

## Cómo se calcula el coste {#basis}

La puerta de enlace utiliza el precio vigente cuando se ejecutó la solicitud. Los cambios de precio posteriores no modifican los registros anteriores. El campo `Basis` de un registro indica el origen del importe:

| Base        | Significado                                                                                                                                                        |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `measured`  | Recuentos de tokens del proveedor multiplicados por el precio de la ruta.                                                                                          |
| `provider`  | El proveedor comunicó el coste, como hace OpenRouter, o una persona liquidó la solicitud.                                                                          |
| `estimated` | El proveedor no comunicó el recuento de tokens de una respuesta que no es una transmisión. La puerta de enlace utilizó su propia estimación previa a la solicitud. |
| `free`      | La ruta es gratuita.                                                                                                                                               |
| `unknown`   | Falta el precio o una cantidad. `Unpriced` cuenta estas solicitudes y su coste no se incluye en el total.                                                          |

Para la entrada, la estimación utiliza el valor `BytesPerToken` de la ruta (4 bytes por token de forma predeterminada). Para la salida, utiliza el menor valor entre `ExpectedOutput` de la ruta (256 tokens de forma predeterminada) y el límite de salida de la operación, que puede fijarse en la solicitud si la operación lo admite. La estimación puede ser muy inferior al coste real de una respuesta larga. Las transmisiones compatibles con OpenAI solo comunican el recuento de tokens si se pide en la solicitud. Envíe este campo en cada solicitud de chat con transmisión en continuo:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

En las versiones posteriores a la 0.6.4, la puerta de enlace no estima una transmisión completada que no comunica el recuento de tokens. A menos que la ruta sea gratuita, la solicitud queda [pendiente de liquidación](#settle) y su base es `unknown` hasta que usted la liquide. En las transmisiones en matriz JSON de `:streamGenerateContent` de Gemini, la puerta de enlace liquida el uso a partir del resumen acumulado final de `usageMetadata` cuando la matriz termina con un motivo de finalización o de bloqueo y no contiene ningún elemento de error.

Los recuentos de entrada y salida incluyen los tokens en caché y los de razonamiento. `CacheWrite` indica los tokens que el proveedor escribió en su caché. Si ni la ruta ni el [catálogo de modelos](/es/guide/gateway/providers#models) tienen `CachedUSD` o `CacheWriteUSD`, la puerta de enlace aplica a esos tokens el precio de entrada normal. Las [escrituras en caché de Anthropic](/es/guide/gateway/routing#price-tiers) son una excepción: cuestan más, según su duración. Sin `ReasoningUSD`, aplica el precio de salida.

En una suscripción, el coste es el valor del uso a precios de catálogo y no un cargo del proveedor. [Grupos de sus propias cuentas](/es/guide/gateway/account-pools#usage) explica cómo compararlo con la cuota del plan.

## Liquidar una solicitud de coste incierto {#settle}

Una solicitud queda pendiente de liquidación si la puerta de enlace desconoce su coste final. Puede deberse a una interrupción de la conexión, al agotamiento del tiempo de espera tras enviar la solicitud, a la cancelación de una transmisión, al bloqueo de una respuesta o a la detención de un proceso de la puerta de enlace. En estos casos, el estado es `uncertain`. En las versiones posteriores a la 0.6.4, también quedan pendientes de liquidación, aunque la solicitud no haya fallado, las transmisiones completadas sin recuento de tokens en una ruta que no es gratuita y los [lotes](/es/guide/gateway/inference-api#resources) cuyo uso aún no está registrado. En las versiones posteriores a la 0.7.4, una [respuesta en segundo plano](/es/guide/gateway/inference-api#resources) en una ruta que no es gratuita también queda pendiente de liquidación hasta que una consulta o una cancelación informe de su uso. Una solicitud pendiente de liquidación mantiene su reserva en todos los presupuestos.

1. En la consola, abra **Solicitudes** y seleccione el filtro **Sin liquidar**. Con la CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Busque la solicitud en los registros de uso del proveedor. No dé por hecho que una solicitud interrumpida no tiene coste.
3. En **Consumo**, seleccione **Liquidar una solicitud**. Introduzca el ID de la solicitud y el cargo verificado en USD. En la CLI, `ChargeUSD` es una cadena decimal e `Input` y `Output` son recuentos de tokens opcionales:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

El estado cambia a `reconciled`. El coste se contabiliza en el periodo presupuestario en el que se inició la solicitud. Introduzca `0` solo si el proveedor confirma que no cobró nada.

## Comparar con una factura del proveedor {#statements}

Un extracto indica el importe que un proveedor cobró a una cuenta en un periodo. La puerta de enlace muestra la diferencia entre este importe y el de sus propios registros.

1. Para encontrar el nombre de la cuenta, abra la pestaña **Registros de consumo** o utilice `usage.list`. El valor tiene el formato `<provider>/<account>`. Si la clave del proveedor no tiene `Account`, la segunda parte es el nombre de la clave.
2. En la pestaña **Conciliación de facturación**, seleccione **Introducir factura**. Con la CLI:

   ```bash
   printf '%s\n' '{
     "Account": "openai/service",
     "Provider": "openai",
     "From": "2027-01-01T00:00:00Z",
     "To": "2027-02-01T00:00:00Z",
     "Currency": "USD",
     "MicroUSD": 125000000
   }' | delino-gateway rpc billing.set --input - --json |
     jq '{MicroUSD, DeltaMicroUSD, Unpriced}'
   ```

3. Para volver a ver la comparación, seleccione **Comparar factura** o utilice `billing.get` con la misma cuenta, proveedor, periodo y moneda.

`DeltaMicroUSD` es el importe del extracto menos el importe registrado por la puerta de enlace. Si es positivo, busque solicitudes que no pasaron por la puerta de enlace, solicitudes sin precio y precios incorrectos. La única moneda admitida es `USD`.

### Importar los costes de OpenAI a diario {#openai-billing}

La puerta de enlace puede consultar los costes diarios de un proyecto de OpenAI y registrarlos como extractos. El operador configura `OPENAI_BILLING` en cada proceso de la puerta de enlace:

```json
[
  {
    "Workspace": "<workspace-id>",
    "Provider": "openai",
    "Account": "service",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

| Campo             | Valor                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `Provider`        | Un proveedor del espacio de trabajo con la URL base `https://api.openai.com`.                                            |
| `Account`         | El valor de `Account` de la clave del proveedor o el nombre de la clave.                                                 |
| `Project`         | El ID del proyecto de OpenAI. Utilice un proyecto que solo use esta cuenta.                                              |
| `TokenEnv`        | Nombre de la variable de entorno que contiene una clave de administrador de OpenAI. El nombre debe empezar por `STORE_`. |
| `Days`            | Número de días UTC completos que se consultarán, de 1 a 31. `USAGE_TTL` debe ser al menos un día mayor.                  |
| `IntervalMinutes` | Tiempo mínimo entre dos consultas del mismo día, de 15 a 1440 minutos.                                                   |

Todas las personas con el permiso `view` en el espacio de trabajo pueden ver el coste de todo el proyecto.

Para un solo día UTC, `billing.get` también devuelve `Sync`. `Sync.Failed` es `true` mientras no se haya completado ninguna consulta correctamente desde el último intento. En ese caso, se conserva el último extracto correcto. Una consulta posterior puede sustituir un extracto que usted haya introducido para el mismo día.

## Retención

La puerta de enlace conserva los registros de uso durante 365 días y los detalles de las solicitudes durante 30 días. Las solicitudes pendientes de liquidación se conservan hasta que usted las liquide. Las opciones [`USAGE_TTL` y `REQUEST_TTL`](/es/guide/gateway/settings) permiten cambiar estos plazos.

## Siguientes pasos

- [Políticas y presupuestos](/es/guide/gateway/policies) explica cómo detener las solicitudes al alcanzar un presupuesto.
- [Solicitudes y supervisión](/es/guide/gateway/monitoring) explica cómo enviar una notificación antes de que se agote un presupuesto.
