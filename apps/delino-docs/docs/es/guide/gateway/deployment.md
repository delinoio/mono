# Despliegue

Esta página describe cómo configurar un servidor para un equipo: TLS, la red, el gestor de servicios, las réplicas y la monitorización del proceso. Primero, sigue los pasos de [Instalación](/es/guide/gateway/installation).

## Requisitos

- Una base de datos PostgreSQL de uso exclusivo de la puerta de enlace. Si la base de datos está en otro host, usa TLS con verificación de certificados: añade `sslmode=verify-full` a `DATABASE_URL`.
- Un proxy inverso o un equilibrador de carga que se encargue de la terminación TLS. La puerta de enlace solo sirve HTTP.
- Un gestor de secretos para `MASTER_KEY`, la contraseña de la base de datos y los tokens de las integraciones.

## Configura TLS delante de la puerta de enlace {#tls}

La puerta de enlace escucha en `127.0.0.1:8080` de forma predeterminada, por lo que un proxy en el mismo host puede acceder a ella. Si el proxy está en otro host, configura `ADDR`, por ejemplo con el valor `:8080`, y permite el acceso solo al proxy en el cortafuegos.

Publica solo estas rutas:

| Ruta                                    | Usuarios                                                                               |
| --------------------------------------- | -------------------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Aplicaciones                                                                           |
| `/`, `/console/`                        | Personas que usan la consola                                                           |
| `/delino.gateway.v1.ManagementService/` | La consola, la CLI y las cuentas de servicio                                           |
| `/status`                               | Cualquier persona, si [publicas el estado](/es/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | Agentes de IA. Un texto público fijo sin datos sobre tu instalación                    |

Mantén `/metrics`, `/livez` y `/readyz` en la red privada. No requieren autenticación.

Este ejemplo es para Caddy. Obtiene un certificado y no publica las rutas privadas:

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Configura el proxy con estas reglas:

- No almacenes las respuestas en búfer. Los flujos de datos deben llegar al cliente de inmediato. Permite las conexiones WebSocket si usas Realtime.
- Configura los tiempos de espera del proxy por encima del [límite de tiempo de la puerta de enlace](/es/guide/gateway/inference-api#limits).
- Permite cuerpos de solicitud de hasta 64 MiB si tus aplicaciones envían archivos o imágenes.
- No guardes en el registro los cuerpos, las cadenas de consulta ni las cabeceras `Authorization`, `X-Api-Key` y `X-Goog-Api-Key`.
- Si necesitas restringir las redes de los clientes, hazlo en el proxy. La puerta de enlace solo ve la [dirección del proxy](/es/guide/gateway/policies#access).

La API de gestión y la API de inferencia pueden tener nombres de host distintos o estar en redes diferentes. Por ejemplo, publica las rutas de inferencia para tus aplicaciones y las demás rutas solo en la red de tu oficina.

La puerta de enlace necesita conexiones HTTPS salientes a los proveedores y a los almacenes de secretos, los webhooks y el proveedor de identidad que configures. También lee el [catálogo de modelos](/es/guide/gateway/providers#models) público de `https://models.dev`, salvo que definas `MODELS_DEV_URL`.

## Ejecución como servicio

Este ejemplo es una unidad de systemd. Crea un usuario del sistema llamado `delino-gateway` y escribe la configuración en `/etc/delino-gateway/env` con permisos `0600`, en líneas con el formato `NAME=value`. Encierra los valores JSON entre comillas simples.

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

Si usas contenedores, proporciona la configuración mediante la función de gestión de secretos de tu plataforma. El contenedor no necesita ningún volumen.

## Detener la puerta de enlace {#stop}

Al recibir SIGTERM o SIGINT, la puerta de enlace rechaza las conexiones nuevas y da a las solicitudes activas 15 segundos para finalizar. Las solicitudes que aún no hayan llegado a un proveedor reciben el código de estado 503.

Transcurridos los 15 segundos, la puerta de enlace cancela las solicitudes restantes, las registra como `uncertain` y termina con el código de salida 1. [Resuelve estas solicitudes](/es/guide/gateway/usage#settle). Si todas las solicitudes finalizaron a tiempo, el código de salida es 0.

Dale al proceso al menos 35 segundos antes de que el gestor de servicios fuerce su finalización:

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. El valor predeterminado de 10 segundos es insuficiente.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## Ejecutar más de un proceso {#replicas}

Puedes ejecutar varios procesos de la puerta de enlace con la misma base de datos. Todos los procesos comparten los presupuestos, los límites de frecuencia, las sesiones y la cola.

- Usa la misma versión, `DATABASE_URL`, `MASTER_KEY` y configuración en todos los procesos. Los almacenes de secretos y los webhooks se configuran en cada proceso, por lo que las diferencias provocan errores solo en algunas solicitudes.
- El equilibrador de carga no necesita afinidad de sesión.
- Recopila las métricas de `/metrics` en cada proceso.

Ejecutar más procesos mejora la disponibilidad. No aumenta el número de operaciones de escritura por segundo, porque todos los procesos escriben en la misma fila de la base de datos. Cada solicitud de inferencia genera varias operaciones de escritura y el tiempo que tarda cada una aumenta con la cantidad de solicitudes, registros de uso y entradas de auditoría que se conservan. Si la puerta de enlace se vuelve lenta, reduce los valores de [`REQUEST_TTL`, `USAGE_TTL` y `AUDIT_TTL`](/es/guide/gateway/settings) y haz pruebas con una carga realista.

## Comprobar el estado del proceso {#health}

| Endpoint      | Éxito | Uso                                                                                                                                                                          |
| ------------- | ----- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204   | El proceso está en ejecución. Úsalo para decidir si debes reiniciarlo.                                                                                                       |
| `GET /readyz` | 204   | La puerta de enlace puede leer su base de datos y, con Hybrid, tiene una política válida. Úsalo para el equilibrador de carga. En caso de error, el código de estado es 503. |

El estado de los proveedores no afecta a estos resultados. En [Solicitudes y monitorización](/es/guide/gateway/monitoring) se describen las métricas, las trazas y las alertas.

## Lista de comprobación para producción

1. `MASTER_KEY` se guarda en un gestor de secretos, por separado de las copias de seguridad de la base de datos.
2. Se hacen copias de seguridad diarias de la base de datos y has probado una [restauración](/es/guide/gateway/backup-upgrade#disaster).
3. TLS está activo y `/metrics` no es público.
4. El espacio de trabajo tiene un [presupuesto](/es/guide/gateway/policies#budgets) y cada clave virtual tiene límites.
5. Las [sondas de estado](/es/guide/gateway/routing#health) están activadas o has configurado `Failures` para los proveedores que no tienen una lista de modelos.
6. Tu equipo recibe las [alertas](/es/guide/gateway/monitoring#alerts) de presupuestos e incidentes.
7. Las aplicaciones no realizan [reintentos](/es/guide/gateway/applications#retries) automáticos de las solicitudes con resultado incierto.

## Eliminar la puerta de enlace {#removal}

1. Configura tus aplicaciones para que usen otro endpoint y revoca las claves virtuales.
2. Revoca las claves de cada proveedor en el servicio correspondiente.
3. Detén la puerta de enlace y elimina el ejecutable o la imagen del contenedor.
4. Elimina la base de datos y sus copias de seguridad si ya no necesitas los registros de uso y auditoría. Después, elimina la clave de instalación.

## Próximos pasos

- [Copias de seguridad y actualización](/es/guide/gateway/backup-upgrade)
- [Referencia de configuración](/es/guide/gateway/settings)
