# Solicitudes y supervisión

La puerta de enlace registra cómo gestionó cada solicitud, el estado de cada modelo y todas las operaciones de administración. Puede enviar alertas a sus propios sistemas. Nunca almacena el texto de las solicitudes en estos registros.

## Examinar una solicitud

En la consola, abra **Solicitudes**. La lista tiene los filtros **Todo**, **Con error**, **Sin liquidar** y **En caché**. Seleccione una solicitud para ver sus intentos. Para abrir una solicitud desde el registro de una aplicación, seleccione **Buscar por ID** e introduzca su `X-Request-ID`.

Con la CLI:

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| Campo                        | Significado                                                                                                       |
| ---------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `Alias`, `Provider`, `Model` | El nombre solicitado y la ruta seleccionada.                                                                      |
| `Status`                     | Consulte la tabla siguiente.                                                                                      |
| `Attempts`                   | Cada intento con su clave de proveedor, estado, código, duración y el siguiente proveedor.                        |
| `Attempts[].Reason`          | Por qué se seleccionó la ruta: `eligible`, `session` o el nombre de una regla de enrutamiento.                    |
| `Events`                     | Reglas de contenido y herramientas que enmascararon o bloquearon algo.                                            |
| `Estimated`, `MicroUSD`      | El coste estimado y el coste liquidado, en micro-USD.                                                             |
| `FirstMS`, `DurationMS`      | Tiempo hasta la primera salida y tiempo total.                                                                    |
| `Hit`, `Shadow`, `Mock`      | Indica si la respuesta procede de la caché, si la solicitud es una copia en sombra o si el proveedor es simulado. |

| Estado                 | Significado                                                                        |
| ---------------------- | ---------------------------------------------------------------------------------- |
| `queued`, `running`    | La solicitud está a la espera de capacidad o está activa.                          |
| `completed`            | El proveedor respondió.                                                            |
| `failed`               | Todos los intentos permitidos fallaron.                                            |
| `denied`               | La puerta de enlace rechazó la solicitud. Ningún proveedor la recibió.             |
| `cancelled`, `expired` | La solicitud salió de la cola sin que se hiciera ningún intento.                   |
| `uncertain`            | Se desconoce el resultado. [Liquide la solicitud](/es/guide/gateway/usage#settle). |
| `reconciled`           | Alguien liquidó una solicitud de resultado incierto.                               |

Una solicitud rechazada no muestra el motivo de cada ruta. [Simule](/es/guide/gateway/routing#simulate) la misma solicitud para verlo. Las solicitudes con una clave virtual desconocida o un formato no válido no aparecen en la lista.

## Supervisar el estado de los modelos

Abra **Estado**. La pestaña **Estado del servicio** muestra una fila por cada combinación de proveedor y modelo con tráfico real en los últimos 30 días, con la disponibilidad de cada día y las incidencias. Con la CLI, use `status.get`.

| Estado     | Significado                                            |
| ---------- | ------------------------------------------------------ |
| `healthy`  | La última solicitud se completó correctamente.         |
| `degraded` | La última solicitud falló. Hay una incidencia abierta. |
| `stale`    | No hubo solicitudes en la última hora.                 |

Aquí solo se consideran fallos los errores del servidor, las interrupciones de conexión y los tiempos de espera agotados. No se consideran fallos las solicitudes rechazadas ni los problemas con la clave del proveedor.

La página **Estado** muestra los resultados de las solicitudes reales. La puerta de enlace sigue otras reglas para decidir si deja de usar una ruta. Consulte [Estado y recuperación](/es/guide/gateway/routing#health). **Proveedores** muestra ese estado.

## Enviar alertas a un webhook {#alerts}

1. El operador registra el destino en la [opción de configuración `WEBHOOKS`](/es/guide/gateway/settings#webhooks).
2. En **Estado**, seleccione **+ Configurar monitorización** e introduzca las reglas en formato JSON. Con la CLI:

   ```bash
   printf '%s\n' '{
     "Rules": [
       {"Name": "budget 80", "Kind": "budget", "Threshold": 80, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "provider down", "Kind": "incident", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "retirement", "Kind": "retirement", "Threshold": 30, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "cost spike", "Kind": "anomaly", "Dimension": "key", "Metric": "cost", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5}
     ],
     "Publish": []
   }' | delino-gateway rpc monitor.configure --input -
   ```

Esta operación sustituye todas las reglas y todas las entradas de estado públicas. Consúltelas primero con `monitor.get`. Necesita el permiso `manage`.

| Tipo         | `Threshold`                                                                                                                                                 |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `budget`     | Porcentaje de un presupuesto, hasta 100. Se aplica a cada presupuesto y a cada ventana presupuestaria.                                                      |
| `incident`   | Número de fallos consecutivos de un modelo. La regla envía un evento por cada incidencia.                                                                   |
| `retirement` | Días que faltan para la fecha de retirada de un modelo que usa un alias.                                                                                    |
| `anomaly`    | Factor superior a 1. Compara la hora actual con la misma hora de las cuatro semanas anteriores.                                                             |
| `pool`       | Porcentaje de las cuentas de un grupo que no pueden responder. Con `"Metric": "depletion"`: horas que faltan para que se agote el uso disponible del grupo. |
| `credential` | Días que faltan para que caduque una clave de proveedor. La regla también envía un evento cuando una cuenta necesita una clave nueva.                       |
| `renewal`    | Días que faltan para el final del ciclo de facturación. La regla envía un evento por cada ciclo.                                                            |

Para `anomaly`, configure también `Dimension` (`workspace`, `key`, `provider` o `model`) y `Metric` (`requests`, `tokens`, `cost` o `error_rate`). Sin datos de las semanas anteriores, la regla no envía nada.

Los tipos `pool`, `credential` y `renewal` vigilan [sus propias cuentas](/es/guide/gateway/account-pools#alerts). Requieren una versión posterior a la 0.4.0.

### Recibir un webhook {#receive}

La puerta de enlace envía una solicitud HTTPS `POST` con un cuerpo en formato JSON:

```json
{
  "ID": "01a2ab43-7825-7079-844b-a0188f3db9b6",
  "Workspace": "<workspace-id>",
  "Scope": "openai/<upstream-model>",
  "Rule": {
    "Name": "provider down",
    "Kind": "incident",
    "Dimension": "",
    "Metric": "",
    "Threshold": 3,
    "Destination": "ops",
    "MaxAttempts": 5
  },
  "Start": "2027-01-15T03:04:05Z",
  "Baseline": 0,
  "Observed": 3
}
```

- `X-Delino-Gateway-Signature` contiene `sha256=` seguido del HMAC-SHA256 en hexadecimal del cuerpo sin procesar, calculado con el secreto del webhook. Verifique esta firma sobre el cuerpo sin procesar antes de analizarlo o usarlo.
- Después de verificar la firma, deduplique las entregas por el campo `ID` del cuerpo firmado. El encabezado `X-Delino-Gateway-Event-ID` lleva el mismo valor para el enrutamiento y los registros, pero la firma no cubre este encabezado. No lo use como clave de deduplicación.
- Responda con un código de estado entre 200 y 299 en un plazo de 10 segundos. No se siguen las redirecciones.

Si una entrega falla, la puerta de enlace vuelve a intentarlo al cabo de 1 segundo, luego de 2, después de 4, y así sucesivamente. Tras agotar `MaxAttempts`, retiene el evento. Para volver a enviarlo con el mismo ID, abra **Reglas de alerta y webhooks** en **Estado** y seleccione **Reintentar por ID de evento**, o use `monitor.replay` con el `ID`.

En las versiones posteriores a la 0.6.4, la puerta de enlace conserva un evento retenido durante 30 días. Después lo descarta y ya no puede volver a enviarlo. El campo `Discarded` de `monitor.get` cuenta estos eventos.

### Registrar alertas sin un webhook {#recorded-alerts}

Omita `Destination` y `MaxAttempts` para conservar las alertas de una regla en la puerta de enlace. En ese caso, la puerta de enlace no realiza ninguna llamada saliente para esa regla. Se requiere la versión 0.3.0 o posterior.

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

Consulte las alertas en el campo `Alerts` de `monitor.get`. La puerta de enlace conserva las alertas durante 30 días, con un máximo de las 1.000 más recientes de cada espacio de trabajo. La consola no las muestra.

## Publicar un estado {#public-status}

`GET /status` muestra únicamente las entradas que usted publique, sin autenticación. De forma predeterminada, la lista está vacía. En la configuración de supervisión, añada una entrada por cada modelo:

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

La respuesta contiene la etiqueta y los campos seleccionados. No use nombres internos en las etiquetas.

En las versiones posteriores a la 0.7.4, el porcentaje `availability` de cada día se redondea hacia abajo a dos decimales.

En las versiones posteriores a la 0.6.4, `monitor.configure` rechaza un `Label` nuevo que otro espacio de trabajo ya publica.

## Recopilar métricas y trazas {#metrics}

- `GET /metrics` devuelve contadores en formato Prometheus. Empiezan a contar cuando se inicia cada proceso de la puerta de enlace, así que recopile las métricas de cada proceso.

  | Métrica                                         | Significado                                |
  | ----------------------------------------------- | ------------------------------------------ |
  | `delino_gateway_requests_total`                 | Solicitudes finalizadas.                   |
  | `delino_gateway_errors_total`                   | Solicitudes finalizadas con errores.       |
  | `delino_gateway_request_duration_seconds_total` | Suma de las duraciones de las solicitudes. |

  La etiqueta `traffic` tiene el valor `live` o `mock`. No hay etiquetas para espacios de trabajo, claves ni modelos.

- Para exportar un span de traza por cada solicitud, configure un [endpoint OTLP](/es/guide/gateway/settings#telemetry). El span contiene el ID de la solicitud y el nombre del servicio es `delino-gateway`.
- El servidor escribe su registro en la salida de error estándar, con una línea por cada solicitud y cada operación de administración. Las líneas contienen ID de solicitudes y códigos, pero ni contenido ni credenciales.

`/metrics` no requiere autenticación. No lo exponga en una red pública.

## Próximos pasos

- [Uso y costes](/es/guide/gateway/usage) explica los importes.
- [Solución de problemas](/es/guide/gateway/troubleshooting) explica los códigos de error.
