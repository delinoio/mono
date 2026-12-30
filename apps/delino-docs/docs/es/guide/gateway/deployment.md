# Despliegue

Esta página describe cómo configurar un servidor para un equipo: TLS, la red, el gestor de servicios, las réplicas y la monitorización del proceso. Primero, siga los pasos de [Instalación](/es/guide/gateway/installation).

## Requisitos

- Una base de datos PostgreSQL de uso exclusivo de la puerta de enlace. Si la base de datos está en otro host, use TLS con verificación de certificados: añada `sslmode=verify-full` a `DATABASE_URL`.
- Un proxy inverso o un equilibrador de carga que se encargue de la terminación TLS. La puerta de enlace solo sirve HTTP.
- Un gestor de secretos para `MASTER_KEY`, la contraseña de la base de datos y los tokens de las integraciones.

## Configurar TLS delante de la puerta de enlace {#tls}

La puerta de enlace escucha en `127.0.0.1:8080` de forma predeterminada, por lo que un proxy en el mismo host puede acceder a ella. Si el proxy está en otro host, configure `ADDR`, por ejemplo con el valor `:8080`, y permita el acceso solo al proxy en el cortafuegos.

Publique solo estas rutas:

| Ruta                                    | Usuarios                                                                                    |
| --------------------------------------- | ------------------------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Aplicaciones                                                                                |
| `/`, `/console/`                        | Personas que usan la consola                                                                |
| `/delino.gateway.v1.ManagementService/` | La consola, la CLI y las cuentas de servicio                                                |
| `/status`                               | Cualquier persona, si usted [publica el estado](/es/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | Agentes de IA. Un texto público fijo sin datos sobre su instalación                         |

Mantenga `/metrics`, `/livez` y `/readyz` en la red privada. No requieren autenticación.

Este ejemplo es para Caddy. Obtiene un certificado y no publica las rutas privadas:

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Configure el proxy con estas reglas:

- No almacene las respuestas en búfer. Los flujos de datos deben llegar al cliente de inmediato. Permita las conexiones WebSocket si usa Realtime.
- Configure los tiempos de espera del proxy por encima del [límite de tiempo de la puerta de enlace](/es/guide/gateway/inference-api#limits).
- Permita cuerpos de solicitud de hasta 64 MiB si sus aplicaciones envían archivos o imágenes.
- No guarde en el registro los cuerpos, las cadenas de consulta ni los encabezados `Authorization`, `X-Api-Key` y `X-Goog-Api-Key`.
- Si necesita restringir las redes de los clientes, hágalo en el proxy. Las reglas de IP para la inferencia usan la [dirección del proxy](/es/guide/gateway/policies#access).

En las versiones posteriores a la 0.7.4, la puerta de enlace registra los intentos de iniciar sesión con contraseña, aceptar invitaciones y recuperar contraseñas tanto por correo electrónico o ticket como por IP del cliente. De forma predeterminada, omite el recuento por IP para las conexiones de bucle local. Si el proxy se conecta a la puerta de enlace mediante una conexión que no es de bucle local, como un proxy que se ejecuta en el host de una instalación de Docker Compose, configure `TRUSTED_PROXY=true`. De lo contrario, todos los usuarios del proxy comparten el límite de su IP. Permita que solo el proxy de confianza acceda a la dirección de escucha de la puerta de enlace. Configure el proxy para que el último elemento de `X-Forwarded-For` sea la IP verificada del cliente.

La API de administración y la API de inferencia pueden tener nombres de host distintos o estar en redes diferentes. Por ejemplo, publique las rutas de inferencia para sus aplicaciones y las demás rutas solo en la red de su oficina.

La puerta de enlace necesita conexiones HTTPS salientes a los proveedores y a los almacenes de secretos, los webhooks y el proveedor de identidad que usted configure. También lee el [catálogo de modelos](/es/guide/gateway/providers#models) público de `https://models.dev`, salvo que usted defina `MODELS_DEV_URL`.

## Ejecutar como servicio

Este ejemplo es una unidad de systemd. Cree un usuario del sistema llamado `delino-gateway` y escriba la configuración en `/etc/delino-gateway/env` con permisos `0600`, en líneas con el formato `NAME=value`. Encierre los valores JSON entre comillas simples.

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

Si usa contenedores, proporcione la configuración mediante la función de gestión de secretos de su plataforma. El contenedor no necesita ningún volumen.

## Detener la puerta de enlace {#stop}

Al recibir SIGTERM o SIGINT, la puerta de enlace rechaza las conexiones nuevas y da a las solicitudes activas 15 segundos para finalizar. Las solicitudes que aún no hayan llegado a un proveedor reciben el código de estado 503.

Transcurridos los 15 segundos, la puerta de enlace cancela las solicitudes restantes, las registra como `uncertain` y termina con el código de salida 1. [Liquide estas solicitudes](/es/guide/gateway/usage#settle). Si todas las solicitudes finalizaron a tiempo, el código de salida es 0.

Dele al proceso al menos 35 segundos antes de que el gestor de servicios fuerce su finalización:

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. El valor predeterminado de 10 segundos es insuficiente.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## Ejecutar más de un proceso {#replicas}

Puede ejecutar varios procesos de la puerta de enlace con la misma base de datos. Todos los procesos comparten los presupuestos, los límites de frecuencia de inferencia, las sesiones y la cola. En las versiones posteriores a la 0.7.4, cada proceso lleva su propio recuento de intentos relacionados con contraseñas y lo pone a cero al reiniciarse. Para cada correo electrónico o ticket y cada IP de cliente, el proceso permite hasta diez intentos en total, entre los fallidos en los últimos 15 minutos y los que siguen en curso. Cuando la puerta de enlace rechaza un intento, responde con HTTP 429 y la cabecera `Retry-After`.

- Use la misma versión, `DATABASE_URL`, `MASTER_KEY` y configuración en todos los procesos. Los almacenes de secretos y los webhooks se configuran en cada proceso, por lo que las diferencias provocan errores solo en algunas solicitudes.
- El equilibrador de carga no necesita afinidad de sesión.
- Recopile las métricas de `/metrics` en cada proceso.

Ejecutar más procesos mejora la disponibilidad. No aumenta el número de operaciones de escritura por segundo, porque todos los procesos escriben en la misma fila de la base de datos. Cada solicitud de inferencia genera varias operaciones de escritura y el tiempo que tarda cada una aumenta con la cantidad de solicitudes, registros de uso y entradas de auditoría que se conservan. Si la puerta de enlace se vuelve lenta, reduzca los valores de [`REQUEST_TTL`, `USAGE_TTL` y `AUDIT_TTL`](/es/guide/gateway/settings) y haga pruebas con una carga realista.

## Comprobar el estado del proceso {#health}

| Endpoint      | Éxito | Uso                                                                                                                                                                          |
| ------------- | ----- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204   | El proceso está en ejecución. Úselo para decidir si debe reiniciarlo.                                                                                                        |
| `GET /readyz` | 204   | La puerta de enlace puede leer su base de datos y, con Hybrid, tiene una política válida. Úselo para el equilibrador de carga. En caso de error, el código de estado es 503. |

El estado de los proveedores no afecta a estos resultados. En [Solicitudes y supervisión](/es/guide/gateway/monitoring) se describen las métricas, las trazas y las alertas.

## Lista de comprobación para producción

1. `MASTER_KEY` se guarda en un gestor de secretos, por separado de las copias de seguridad de la base de datos.
2. Se hacen copias de seguridad diarias de la base de datos y usted ha probado una [restauración](/es/guide/gateway/backup-upgrade#disaster).
3. TLS está activo y `/metrics` no es público.
4. El espacio de trabajo tiene un [presupuesto](/es/guide/gateway/policies#budgets) y cada clave virtual tiene límites.
5. Las [comprobaciones de estado](/es/guide/gateway/routing#health) están activadas para los proveedores con una lista de modelos. En la versión 0.7.1 y anteriores, también ha configurado `Failures` para los demás proveedores.
6. Su equipo recibe las [alertas](/es/guide/gateway/monitoring#alerts) de presupuestos e incidentes.
7. Las aplicaciones no [reintentan](/es/guide/gateway/applications#retries) automáticamente las solicitudes de resultado incierto.

## Eliminar la puerta de enlace {#removal}

1. Configure sus aplicaciones para que usen otro endpoint y revoque las claves virtuales.
2. Revoque las claves de proveedor en cada proveedor.
3. Detenga la puerta de enlace y elimine el ejecutable o la imagen del contenedor.
4. Elimine la base de datos y sus copias de seguridad si ya no necesita los registros de uso y auditoría. Después, elimine la clave de instalación.

## Próximos pasos

- [Copias de seguridad y actualización](/es/guide/gateway/backup-upgrade)
- [Referencia de ajustes](/es/guide/gateway/settings)
