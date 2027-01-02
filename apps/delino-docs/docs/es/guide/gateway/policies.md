# Políticas y presupuestos

Una política restringe las solicitudes. Puede aplicarse al espacio de trabajo, a una clave virtual o a un cliente. Todas las políticas aplicables deben permitir la solicitud.

Para cambiar una política, necesita el permiso `manage` en el espacio de trabajo.

## Qué políticas se aplican

Para cada solicitud, la puerta de enlace comprueba los siguientes ámbitos:

1. La política del espacio de trabajo.
2. La política del cliente, si la solicitud especifica un cliente.
3. La política y los límites de la clave virtual.
4. Los límites de la clave efímera y de la ejecución del agente, si la solicitud las utiliza.
5. Los límites del proveedor y de la clave de proveedor que utiliza la ruta.

Se aplica la intersección de las listas de acceso, así que un proveedor debe figurar en todas las listas existentes. Cada ámbito tiene sus propios contadores y cada límite se aplica por separado. Ninguna política puede conceder más acceso del que permite otra.

## Consultar la política efectiva

En la consola, abra **Políticas**. Seleccione **Predeterminada del espacio de trabajo** o **Efectiva de clave virtual**, o use **Buscar por ID** para introducir un ID de clave virtual o un ID de cliente opcionales (si deja ambos vacíos, se consulta la política del espacio de trabajo). La página muestra los límites, las reglas de acceso, las reglas de contenido y herramientas y las capas heredadas.

Con la CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>"}' |
  delino-gateway rpc policy.get --input - --json
```

`Inherited` enumera las capas externas, `Direct` es la política de la clave y `Effective` es la intersección de las reglas de acceso.

## Reemplazar una política

**Advertencia:** `policy.set` reemplaza toda la política. Los campos que omita quedarán sin restricciones. Consulte primero la política actual.

En la consola, seleccione **Reemplazar política**. Puede seleccionar la política del espacio de trabajo dejando ambos campos de ID vacíos, o introducir un ID de clave virtual o un ID de cliente opcional (no ambos). El formulario comienza con los valores actuales de la política seleccionada y guarda solo sus cambios, por lo que los demás ajustes se conservan. Si vacía un campo, elimina ese límite o restricción.

- El formulario **Guiado** incluye el presupuesto, la tasa de solicitudes, la concurrencia, los topes de solicitudes y de tokens, y los modelos y proveedores permitidos. Para las ventanas de presupuesto, los límites de tokens por minuto, las reglas de red y otros ajustes, use **JSON avanzado**.
- El campo **Reglas de contenido y herramientas (JSON)** siempre está vacío. Déjelo vacío para conservar las reglas almacenadas o introduzca `{}` para eliminarlas.

Para guardar, marque **Reemplazar la política seleccionada** y, a continuación, seleccione **Reemplazar política**. En la versión 0.6.4 y anteriores, el formulario no lee la política actual y restablece los ajustes que no muestra.

Con la CLI, especifique el ámbito mediante `Key` o `Customer`. Si no especifica ninguno de los dos, reemplazará la política del espacio de trabajo.

```bash
printf '%s\n' '{
  "Key": "<virtual-key-id>",
  "Limits": {
    "RPM": 60,
    "Concurrency": 5,
    "Windows": [
      {
        "Period": "daily",
        "Amount": 10000000,
        "Reset": "00:00",
        "TimeZone": "UTC",
        "Action": "block",
        "Thresholds": [80, 100]
      }
    ]
  }
}' | delino-gateway rpc policy.set --input -
```

## Límites {#limits}

Un valor de cero o un campo omitido indica que no hay límite.

| Campo         | Límite                                                                              | Código de las solicitudes rechazadas            |
| ------------- | ----------------------------------------------------------------------------------- | ----------------------------------------------- |
| `RPM`         | Solicitudes en los últimos 60 segundos.                                             | 429 `rate_limit`                                |
| `TPM`         | Tokens en los últimos 60 segundos, con una estimación para las solicitudes activas. | 429 `rate_limit`                                |
| `Concurrency` | Solicitudes activas. Una transmisión cuenta hasta que finaliza.                     | 429 `capacity`, o la solicitud [espera](#queue) |
| `Requests`    | Solicitudes durante toda la vida del ámbito.                                        | 402 `budget_exhausted`                          |
| `Tokens`      | Tokens durante toda la vida del ámbito.                                             | 402 `budget_exhausted`                          |
| `Budget`      | Coste en micro-USD durante toda la vida del ámbito.                                 | 402 `budget_exhausted`                          |
| `Windows`     | [Presupuestos](#budgets) para un período natural.                                   | 402 `budget_exhausted` si la acción es `block`  |

Los importes se expresan en micro-USD: 1 USD equivale a 1000000. Los contadores acumulados durante la vida del ámbito nunca se reinician. Para permitir un uso mayor, aumente el valor.

## Presupuestos por períodos naturales {#budgets}

Una ventana es un presupuesto que se reinicia en cada período. Un ámbito puede tener una ventana por cada valor de `Period`.

| Campo        | Valor                                                                                             |
| ------------ | ------------------------------------------------------------------------------------------------- |
| `Period`     | `daily`, `weekly` o `monthly`. La semana comienza el lunes y el mes, el día 1.                    |
| `Amount`     | Presupuesto en micro-USD. Aquí, cero indica un presupuesto de cero, no un presupuesto ilimitado.  |
| `Reset`      | Hora de inicio del período, como `HH:MM` en formato de 24 horas.                                  |
| `TimeZone`   | Zona horaria de la IANA, como `UTC` o `Asia/Seoul`.                                               |
| `Action`     | `block` rechaza las solicitudes. `warn` las permite y solo registra alertas.                      |
| `Thresholds` | Porcentajes del 1 al 100. Se registra una alerta cuando el coste liquidado alcanza el porcentaje. |

### Cómo se comprueba un presupuesto

Antes de enviar una solicitud, la puerta de enlace estima el coste y reserva ese importe. Rechaza la solicitud si la suma del coste consumido, el reservado y el estimado supera el presupuesto. Tras recibir la respuesta, sustituye la reserva por el coste real.

- La estimación calcula la entrada a razón de 4 bytes por token y cuenta hasta 256 tokens de salida. Una respuesta real puede costar más, por lo que el total puede superar el presupuesto en un importe equivalente al coste de las solicitudes activas. A partir de ahí, se rechazan las solicitudes nuevas.
- Una solicitud con un resultado incierto mantiene su reserva hasta que usted [la liquide](/es/guide/gateway/usage#settle).
- Las solicitudes simuladas no tienen coste, pero cuentan como solicitudes.

Para ver las alertas, abra **Estado** y luego **Alertas de presupuesto**, o utilice `budget.alerts`. Los tipos de alerta son `threshold`, `overage` y `unknown_price`. Para recibir una notificación, añada una [regla de alerta](/es/guide/gateway/monitoring#alerts).

## Reglas de acceso {#access}

`Access` restringe las rutas que puede utilizar una solicitud. Si no queda ninguna ruta, la solicitud recibe el estado 422 con el código `no_eligible_route`.

| Campo              | Significado                                                                                    |
| ------------------ | ---------------------------------------------------------------------------------------------- |
| `Providers`        | Nombres de proveedores permitidos.                                                             |
| `Models`           | ID de modelos permitidos en el proveedor, no nombres de alias.                                 |
| `Regions`          | Valores permitidos de `Region` para una ruta.                                                  |
| `MaxRetentionDays` | Valor máximo permitido de `RetentionDays` para una ruta. Se rechazan las rutas sin este valor. |
| `LocalOnly`        | Solo permite proveedores marcados como locales y proveedores simulados.                        |
| `CIDRs`            | Redes de clientes permitidas, por ejemplo `["10.0.0.0/8"]`.                                    |

Una lista omitida no añade ninguna restricción. Una lista vacía no permite nada.

`CIDRs` compara la dirección de la conexión directa. La puerta de enlace no lee `X-Forwarded-For`. Detrás de un proxy inverso, todas las solicitudes tienen la dirección del proxy, por lo que usted debe filtrar las redes de clientes en el proxy.

```bash
printf '%s\n' '{
  "Access": {"Providers": ["openai"], "MaxRetentionDays": 30},
  "Limits": {"RPM": 600}
}' | delino-gateway rpc policy.set --input -
```

## Reglas de contenido y herramientas {#guard}

`Guard` examina las solicitudes y las respuestas.

```json
{
  "Guard": {
    "Rules": [
      { "ID": "email", "Pattern": "[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", "Action": "mask" },
      { "ID": "project-name", "Pattern": "(?i)project aurora", "Action": "block" }
    ],
    "DenyNames": ["delete_file"]
  }
}
```

- `Pattern` es una expresión regular con la sintaxis de Go, de hasta 4096 bytes. No debe coincidir con un texto vacío. Una política puede tener 128 reglas.
- `mask` sustituye cada coincidencia por `[REDACTED]`. `block` rechaza la solicitud con el estado 403.
- `AllowNames` y `DenyNames` comparan el nombre de una herramienta. `AllowTypes` y `DenyTypes` comparan su tipo, como `function`. La comparación distingue entre mayúsculas y minúsculas. Una lista de permitidos vacía deniega todas las herramientas.
- En las versiones posteriores a la 0.7.4, las versiones y grafías de una herramienta integrada de un proveedor cuentan como una sola herramienta. Por ejemplo, `web_search` en una lista también coincide con `web_search_20250305` de Anthropic y `web_search_preview` de OpenAI.
- Las reglas examinan el texto de cada campo JSON. Una coincidencia en un campo como `model`, `name` o un ID bloquea la solicitud incluso si se trata de una regla `mask`.

Las siguientes limitaciones se aplican a las políticas con reglas de contenido o herramientas:

- La puerta de enlace rechaza las cargas multiparte, la generación de voz, las descargas de archivos y vídeos y las conexiones de Realtime porque no puede examinarlas.
- La puerta de enlace retiene partes de una transmisión hasta que puede comprobarlas, por lo que el primer texto puede llegar más tarde.
- Si una regla bloquea una respuesta, el proveedor ya ha realizado el trabajo. La solicitud pasa al estado `uncertain` y usted debe [liquidar su coste](/es/guide/gateway/usage#settle).
- Si hay reglas de contenido, en las versiones posteriores a la 0.6.4, una solicitud de salida de audio recibe el estado 403 y la puerta de enlace bloquea las respuestas que contienen audio, porque no puede inspeccionarlo. Una política que solo tiene reglas de herramientas mantiene la salida de audio.
- En las versiones posteriores a la 0.6.4, si una regla `mask` coincide con argumentos de herramienta en JSON que tienen claves duplicadas o más de 128 niveles de anidamiento, la puerta de enlace bloquea la llamada en lugar de enmascararla.

La puerta de enlace nunca ejecuta herramientas. El programa que ejecuta la herramienta debe realizar su propia comprobación de autorización. El registro de solicitudes guarda el ID de la regla y el resultado, pero no el texto coincidente.

## Esperar a que haya capacidad {#queue}

De forma predeterminada, una solicitud que supera el límite de `Concurrency` recibe inmediatamente el estado 429. Con una cola, espera hasta que quede una plaza libre. La cola solo se aplica a la concurrencia, no a los límites de frecuencia ni a los presupuestos.

Configure la cola en la [configuración del espacio de trabajo](/es/guide/gateway/configuration):

```yaml
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
  Priorities:
    interactive: 10
    batch: 0
```

- `Depth` es el número máximo de solicitudes en espera en el espacio de trabajo. La siguiente solicitud recibe 429 `queue_full`.
- Una vez transcurrido el tiempo indicado en `MaxWaitSeconds`, una solicitud en espera recibe 429 `queue_expired`.
- Una solicitud selecciona una clase de prioridad mediante el encabezado `X-Delino-Gateway-Priority`. La política de su clave virtual debe permitir la clase en `Priorities`, por ejemplo `{"Key":"<virtual-key-id>","Priorities":["interactive"]}`. De lo contrario, la solicitud recibe el estado 403.
- Las solicitudes con números más altos se ejecutan primero. Sin el encabezado, la prioridad es 0.

## Límites para sus clientes {#customers}

Si una aplicación presta servicio a varios clientes, puede especificar el cliente en el encabezado `X-Delino-Gateway-Customer`. En ese caso, el registro de uso incluye el ID del cliente y se aplica la política del cliente.

1. Permita que la clave virtual de la aplicación especifique clientes. Este campo pertenece a la política de la clave:

   ```bash
   printf '%s\n' '{"Key":"<virtual-key-id>","TrustedCustomer":true}' |
     delino-gateway rpc policy.set --input -
   ```

2. Establezca los límites de un cliente:

   ```bash
   printf '%s\n' '{"Customer":"acme","Limits":{"Budget":5000000}}' |
     delino-gateway rpc policy.set --input -
   ```

Una clave sin `TrustedCustomer` recibe el estado 403 si envía el encabezado. La puerta de enlace no comprueba que el cliente exista. Un cliente sin política no tiene límites propios.

## Próximos pasos

- [Solicitudes y supervisión](/es/guide/gateway/monitoring) explica cómo enviar alertas de presupuesto.
- [Solución de problemas](/es/guide/gateway/troubleshooting) explica los motivos de rechazo de las solicitudes.
