# Referencia de ajustes

El servidor lee sus ajustes de las variables de entorno al iniciarse. Use los mismos valores en todos los procesos de una instalación y reinicie los procesos después de cada cambio. Las variables de la herramienta de línea de comandos se encuentran en la [referencia de comandos](/es/guide/gateway/cli).

Los ajustes de un espacio de trabajo, como los alias y los presupuestos, no son variables de entorno. Consulte [Configuración del espacio de trabajo](/es/guide/gateway/configuration).

## Servidor

| Variable                                       | Valor predeterminado          | Descripción                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| ---------------------------------------------- | ----------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | Obligatoria                   | URL de conexión a PostgreSQL. Para un servidor remoto, añada `sslmode=verify-full`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `MASTER_KEY`                                   | Obligatoria                   | [Clave de instalación](/es/guide/gateway/installation#master-key): 32 bytes aleatorios en Base64.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `ADDR`                                         | `127.0.0.1:8080`              | Dirección de escucha. La imagen del contenedor establece `:8080`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `TRUSTED_PROXY`                                | `false`                       | Usa la última IP de la última cabecera `X-Forwarded-For` para limitar los intentos relacionados con contraseñas. Use `true` solo detrás de un [proxy de confianza](/es/guide/gateway/deployment#tls). Requiere una versión posterior a la 0.7.4.                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `PUBLIC_ORIGIN`                                | Ninguno                       | Origen opcional que usan los clientes para acceder a la puerta de enlace, por ejemplo, `https://gateway.example.org`. Los enlaces `polling_url`, `urls` y `unsigned_urls` de las respuestas de [vídeo](/es/guide/gateway/inference-api#operations) gestionado empiezan por este origen. De forma predeterminada, la variable no está configurada y los enlaces son rutas relativas a la raíz, como `/api/v1/videos/<id>`. Use HTTPS. HTTP solo está permitido para `localhost` o una dirección de bucle invertido. El origen no debe contener información de usuario, ruta, consulta ni fragmento. Si el valor no es válido, el servidor no arranca. Requiere una versión posterior a la 0.7.2. |
| `REQUEST_TTL`                                  | `720h`                        | Tiempo de retención de los detalles de las solicitudes y las trazas de ejecución.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `USAGE_TTL`                                    | `8760h`                       | Tiempo de retención de los registros de uso, los extractos y las alertas de presupuesto.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `AUDIT_TTL`                                    | `8760h`                       | Tiempo de retención del registro de auditoría.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `IDEMPOTENCY_TTL`                              | `24h`                         | Tiempo de retención de una [`Idempotency-Key`](/es/guide/gateway/inference-api#idempotency) una vez finalizada la solicitud.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | Desactivado                   | [Inicio de sesión con OpenID Connect](/es/guide/gateway/access#oidc). Defina ambas variables. El emisor debe usar HTTPS y estar disponible al iniciar el servidor.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `SECRET_STORES`                                | Ninguno                       | Matriz JSON de [almacenes de secretos](#secret-stores).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `WEBHOOKS`                                     | Ninguno                       | Matriz JSON de [destinos de webhooks](#webhooks).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `STOP_ATTEMPTS`                                | `1`                           | Número de intentos de entrega de la notificación de detención de una [ejecución de agente](/es/guide/gateway/agent-runs#stop), de 1 a 20.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `OPENAI_BILLING`                               | Ninguno                       | Matriz JSON para la [importación de costes de OpenAI](/es/guide/gateway/usage#openai-billing).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | Origen del [catálogo de modelos](/es/guide/gateway/providers#models) diario. Indique la URL HTTPS de una réplica, u `off` para detener la descarga.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | Desactivada                   | Conexión a [Gateway Cloud](/es/guide/gateway/cloud#hybrid). Defina las tres variables.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |

Los valores de retención son duraciones de Go con las unidades `h`, `m` y `s`, como `720h`. Los días no son una unidad válida. La puerta de enlace conserva las solicitudes activas y pendientes de liquidación durante más tiempo del indicado.

`bootstrap` solo usa `DATABASE_URL` y `MASTER_KEY`.

## Telemetría {#telemetry}

| Variable                             | Descripción                                                      |
| ------------------------------------ | ---------------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | URL base de un recopilador OTLP/HTTP.                            |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | URL completa para las trazas. Tiene prioridad sobre la URL base. |

La puerta de enlace solo exporta trazas y únicamente si se ha definido una de estas variables. La URL no puede contener un nombre de usuario, una cadena de consulta ni un fragmento. Para obtener métricas, recopile los datos de [`/metrics`](/es/guide/gateway/monitoring#metrics).

## Almacenes de secretos {#secret-stores}

`SECRET_STORES` registra los secretos que la puerta de enlace puede leer o escribir. La API de administración solo acepta el nombre de una entrada, nunca una dirección ni una ruta.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| Campo       | Descripción                                                                                                                                                                                                              |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `Workspace` | ID del espacio de trabajo que puede usar la entrada.                                                                                                                                                                     |
| `Ref`       | Nombre de la entrada. Es único en el espacio de trabajo.                                                                                                                                                                 |
| `Purpose`   | `provider`: la puerta de enlace lee una [clave de proveedor](/es/guide/gateway/providers#secret-reference). `delivery`: la puerta de enlace escribe una [clave virtual rotada](/es/guide/gateway/virtual-keys#schedule). |
| `Origin`    | Obligatorio para `provider`: el origen del proveedor que puede recibir la clave, como `https://api.openai.com`. Consulte [Orígenes aprobados](#secret-origin).                                                           |
| `Backend`   | `vault`, `infisical`, `aws`, `google` o `azure`.                                                                                                                                                                         |
| `Secret`    | Nombre o ruta del secreto en el almacén.                                                                                                                                                                                 |
| `TokenEnv`  | Nombre de la variable de entorno que contiene el token del almacén. Solo es opcional para `aws`, donde corresponde al token de sesión.                                                                                   |

| Backend     | Campos adicionales                                                                                                              |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint` (origen HTTPS), `Mount` de un motor KV de versión 2 y `Field`. Una escritura reemplaza todo el contenido de la ruta. |
| `infisical` | `Endpoint` (origen HTTPS), `Project`, `Environment` y, opcionalmente, `Path`, que empieza por `/`.                              |
| `aws`       | `Region` y los nombres de las variables `AccessKeyEnv` y `SecretKeyEnv`.                                                        |
| `google`    | `Project`.                                                                                                                      |
| `azure`     | `Vault`, el nombre de Key Vault.                                                                                                |

- La puerta de enlace usa el token tal cual y no lo renueva. Si el token tiene una vigencia corta, otro proceso debe proporcionar uno nuevo y reiniciar la puerta de enlace.
- Use una identidad que solo tenga permisos de lectura para `provider` y otra que solo tenga permisos de escritura para `delivery`.
- Una sola entrada incorrecta inutiliza todas las entradas. El servidor se inicia de todos modos y cada intento de usar una referencia falla.

### Orígenes aprobados {#secret-origin}

Una entrada `provider` indica el único origen de proveedor que puede recibir su clave. Establezca `Origin` con el esquema, el host y el puerto, si lo hay, de la URL base del proveedor, sin ruta. Para la URL base `https://api.openai.com/v1`, el origen es `https://api.openai.com`. Escriba el puerto solo si la URL base lo incluye. HTTP sin cifrar solo es válido para `localhost` o una dirección de bucle invertido.

Solo puede usar la referencia con un proveedor de ese origen. La puerta de enlace comprueba el origen cuando usted guarda la clave y de nuevo antes de leer el almacén. Una entrada `delivery` no usa `Origin`.

Si actualiza desde una versión sin `Origin`, añada este campo a cada entrada `provider` y reinicie la puerta de enlace. Hasta entonces, la puerta de enlace no lee el secreto. No es necesario guardar la clave de nuevo.

## Destinos de webhooks {#webhooks}

`WEBHOOKS` registra los destinos de las [alertas](/es/guide/gateway/monitoring#alerts) y de las notificaciones de detención de las [ejecuciones de agentes](/es/guide/gateway/agent-runs).

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL` debe usar HTTPS. El valor de `Name` es único en el espacio de trabajo.
- `Secret` se usa para firmar los eventos. Debe tener al menos 32 bytes. Créelo con `openssl rand -hex 32`.
- Esta variable contiene secretos, por lo que usted debe proporcionarla desde un gestor de secretos.

Un valor incorrecto no impide que el servidor se inicie. El error aparece al guardar una regla de alerta que usa ese destino.

## Ajustes incorrectos

Si un ajuste es incorrecto, `serve` finaliza con el mensaje `gateway failed. Check the installation settings, database and listener`. El mensaje no indica qué ajuste es incorrecto. En [Solución de problemas](/es/guide/gateway/troubleshooting#start) se explica cómo identificarlo.
