# Uso y costes

La puerta de enlace registra los tokens y el coste de cada solicitud real. Utiliza estos registros para los presupuestos, los informes y la comparación con las facturas de tus proveedores. Las solicitudes simuladas no se registran.

Los importes se expresan en micro-USD: 1 USD equivale a 1000000 micro-USD. La puerta de enlace calcula y compara los costes. No paga al proveedor ni te factura.

## Consultar el coste

En la consola, abre **Uso**. La pestaña **Desglose** muestra el coste total, los tokens y las solicitudes de un periodo, así como la proporción que corresponde a cada grupo. La pestaña **Registros de uso** muestra una línea por solicitud. Las horas se muestran en tu zona horaria local.

En la CLI, `usage.get` devuelve los totales y `usage.list` devuelve los registros:

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

`From` es inclusivo y `To` es exclusivo. Necesitas el permiso `view`.

### Agrupar y filtrar {#group}

`GroupBy` admite `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` y `tag:<name>`. Por ejemplo, `tag:project` agrupa por la etiqueta `project` del [encabezado `X-Delino-Gateway-Tags`](/es/guide/gateway/applications#labels). Los registros sin valor se incluyen en el grupo con el nombre vacío. La consola los muestra como `unknown`.

Estos filtros funcionan con ambas acciones: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` y `Tags`. `Tags` es un objeto y los registros deben contener todos sus valores.

## Cómo se calcula el coste {#basis}

La puerta de enlace utiliza el precio vigente en el momento en que se ejecutó la solicitud. Los cambios de precio posteriores no modifican los registros anteriores. El campo `Basis` de un registro indica el origen del importe:

| Base        | Significado                                                                                                             |
| ----------- | ----------------------------------------------------------------------------------------------------------------------- |
| `measured`  | Recuentos de tokens del proveedor multiplicados por el precio de la ruta.                                               |
| `provider`  | El proveedor comunicó el coste, como hace OpenRouter, o una persona liquidó la solicitud.                               |
| `estimated` | El proveedor no comunicó el recuento de tokens. La puerta de enlace utilizó su propia estimación previa a la solicitud. |
| `free`      | La ruta es gratuita.                                                                                                    |
| `unknown`   | Falta el precio o una cantidad. `Unpriced` cuenta estas solicitudes y su coste no se incluye en el total.               |

La estimación utiliza 4 bytes por token de entrada y un máximo de 256 tokens de salida, por lo que puede quedarse muy por debajo del coste real de una respuesta larga. Las transmisiones en streaming compatibles con OpenAI solo comunican el recuento de tokens si se solicita expresamente. Envía este campo en cada solicitud de chat en streaming:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

Los recuentos de entrada y salida incluyen los tokens en caché y los de razonamiento. Si una ruta no tiene `CachedUSD` o `ReasoningUSD`, la puerta de enlace les aplica el precio normal.

## Liquidar una solicitud de coste incierto {#settle}

Una solicitud queda pendiente de liquidación si la puerta de enlace desconoce su coste final. Las causas pueden ser una interrupción de la conexión, el vencimiento del tiempo de espera tras enviar la solicitud, la cancelación de una transmisión en streaming, el bloqueo de una respuesta o la detención de un proceso de la puerta de enlace. El estado es `uncertain` y la solicitud mantiene su reserva en todos los presupuestos.

1. En la consola, abre **Solicitudes** y selecciona el filtro **Pendientes de liquidación**. Con la CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Busca la solicitud en los registros de uso del proveedor. No des por hecho que una solicitud interrumpida no tiene coste.
3. En **Uso**, selecciona **Liquidar una solicitud**. Introduce el ID de la solicitud y el importe verificado del cargo en USD. En la CLI, `ChargeUSD` es una cadena que representa un número decimal, e `Input` y `Output` son recuentos de tokens opcionales:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

El estado cambia a `reconciled`. El coste se contabiliza en el periodo presupuestario en el que se inició la solicitud. Introduce `0` solo si el proveedor confirma que no cobró nada.

## Comparar con una factura del proveedor {#statements}

Un extracto es el importe que un proveedor cobró a una cuenta en un periodo. La puerta de enlace muestra la diferencia entre este importe y el de sus propios registros.

1. Busca el nombre de la cuenta: abre la pestaña **Registros de uso** o utiliza `usage.list`. El valor tiene el formato `<provider>/<account>`. Si la clave del proveedor no tiene `Account`, la segunda parte es el nombre de la clave.
2. En la pestaña **Conciliación de facturación**, selecciona **Introducir extracto**. Con la CLI:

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

3. Para volver a consultar la comparación, selecciona **Comparar extracto** o utiliza `billing.get` con la misma cuenta, proveedor, periodo y moneda.

`DeltaMicroUSD` es el importe del extracto menos el importe registrado por la puerta de enlace. Si es positivo, busca solicitudes que no hayan pasado por la puerta de enlace, solicitudes sin precio y precios incorrectos. La única moneda admitida es `USD`.

### Importar los costes de OpenAI a diario {#openai-billing}

La puerta de enlace puede leer los costes diarios de un proyecto de OpenAI y registrarlos como extractos. El operador configura `OPENAI_BILLING` en cada proceso de la puerta de enlace:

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
| `Project`         | El ID del proyecto de OpenAI. Utiliza un proyecto que solo use esta cuenta.                                              |
| `TokenEnv`        | Nombre de la variable de entorno que contiene una clave de administrador de OpenAI. El nombre debe empezar por `STORE_`. |
| `Days`            | Número de días UTC completos que se deben leer, de 1 a 31. `USAGE_TTL` debe ser al menos un día mayor.                   |
| `IntervalMinutes` | Tiempo mínimo entre dos lecturas del mismo día, de 15 a 1440 minutos.                                                    |

Todas las personas con el permiso `view` en el espacio de trabajo pueden ver el coste del proyecto completo.

Para un único día UTC, `billing.get` también devuelve `Sync`. `Sync.Failed` tiene el valor `true` mientras no se haya realizado ninguna lectura correcta desde el último intento. En ese caso, se conserva el último extracto correcto. Una lectura posterior puede sustituir un extracto que hayas introducido para el mismo día.

## Retención

La puerta de enlace conserva los registros de uso durante 365 días y los detalles de las solicitudes durante 30 días. Las solicitudes pendientes de liquidación se conservan hasta que las liquides. Los ajustes [`USAGE_TTL` y `REQUEST_TTL`](/es/guide/gateway/settings) permiten modificar estos plazos.

## Próximos pasos

- [Políticas y presupuestos](/es/guide/gateway/policies) permite detener las solicitudes al alcanzar el límite de un presupuesto.
- [Solicitudes y supervisión](/es/guide/gateway/monitoring) permite enviar una notificación antes de que se agote un presupuesto.
