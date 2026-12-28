# Configuración del espacio de trabajo

Todos los proveedores, alias y políticas de un espacio de trabajo forman un único documento de configuración. Puede exportarlo como YAML, revisar un cambio antes de aplicarlo y volver a una revisión anterior. Algunos ajustes solo están disponibles en este documento.

El documento no contiene secretos. Las claves de proveedor y las claves virtuales no forman parte de él.

## Cambiar la configuración en la consola

1. Abra **Configuración**. La tarjeta **YAML declarativo del espacio de trabajo** muestra el documento actual. Seleccione **Copiar YAML** y modifique el texto en su editor.
2. Seleccione **Previsualizar YAML**, pegue el texto y vuelva a seleccionar **Previsualizar YAML**. La puerta de enlace comprueba el documento y enumera las rutas modificadas.
3. Revise todas las rutas y, a continuación, seleccione **Aplicar revisión**.

Para aplicar o revertir una revisión, necesita los permisos `manage` y `manage_keys`.

**Advertencia:** El YAML sustituye la configuración completa. Se eliminará cualquier proveedor o alias que no figure en el texto.

## Cambiar la configuración con la CLI

Necesita `jq`. JSON es YAML válido, por lo que puede editar directamente la salida de `config.get`.

1. Guarde la configuración actual y edite el archivo:

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. Obtenga una vista previa del cambio:

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. Aplique el mismo archivo con la confirmación de la vista previa:

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

Si el archivo o la configuración activa han cambiado después de la vista previa, la puerta de enlace rechaza la confirmación con el código `failed_precondition`. Genere una nueva vista previa.

## Ejemplo

Este documento contiene un proveedor simulado, un alias, un presupuesto diario de 10 USD y una cola:

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

El documento debe cumplir estas reglas:

- Debe ser una única asignación YAML de hasta 1 MiB, sin anclas, alias, etiquetas personalizadas ni nombres duplicados.
- El campo `Name` de un proveedor o alias debe coincidir con su clave en el documento.
- Se rechazan los campos desconocidos y los que tienen nombre de secreto, como `api_key`.
- No puede eliminar un proveedor que tenga una clave de proveedor ni cambiar su `BaseURL`. Primero, revoque la clave.

## Ajustes del espacio de trabajo {#settings}

| Ajuste                         | Valor predeterminado | Significado                                                                                                                                                                                       |
| ------------------------------ | -------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | Ninguno              | [Proveedores](/es/guide/gateway/providers#fields) por nombre.                                                                                                                                     |
| `Aliases`                      | Ninguno              | [Alias](/es/guide/gateway/routing#route-fields) por nombre.                                                                                                                                       |
| `Pools`                        | Ninguno              | [Grupos de cuentas propias](/es/guide/gateway/account-pools#pool) por nombre. No puede añadir ni cambiar el grupo de otra persona.                                                                |
| `DefaultAlias`                 | Ninguno              | Alias para solicitudes [sin modelo](/es/guide/gateway/inference-api#model).                                                                                                                       |
| `Policy`                       | Ninguna              | [Política](/es/guide/gateway/policies) del espacio de trabajo.                                                                                                                                    |
| `Keys`, `Customers`            | Ninguna              | Políticas por ID de clave virtual y por ID de cliente.                                                                                                                                            |
| `Queue`                        | Desactivada          | [Cola](/es/guide/gateway/policies#queue) para solicitudes que superan el límite de concurrencia.                                                                                                  |
| `Health.Failures`              | 3                    | Fallos consecutivos que hacen que un modelo se considere [en mal estado](/es/guide/gateway/routing#health).                                                                                       |
| `Health.Recoveries`            | 1                    | Éxitos consecutivos que hacen que vuelva a considerarse en buen estado.                                                                                                                           |
| `Health.ProbeInterval`         | 0 (desactivado)      | Tiempo entre comprobaciones, en nanosegundos.                                                                                                                                                     |
| `Health.KeyCooldown`           | 1 minuto             | Tiempo base de bloqueo de una [clave de proveedor bloqueada](/es/guide/gateway/routing#blocked-keys) y de espera de un [modelo en mal estado](/es/guide/gateway/routing#health), en nanosegundos. |
| `TimeoutSeconds`               | 120                  | Tiempo límite de una solicitud, incluidos todos sus intentos. Cada ruta también tiene [su propio límite](/es/guide/gateway/inference-api#limits).                                                 |
| `FirstSeconds`                 | 0 (desactivado)      | Tiempo máximo hasta la primera salida de un intento.                                                                                                                                              |
| `IdleSeconds`                  | 0 (desactivado)      | Tiempo máximo entre dos salidas de una transmisión.                                                                                                                                               |
| `StoreResults`, `CacheSeconds` | Desactivada          | [Caché de resultados](#cache).                                                                                                                                                                    |
| `ResourceSeconds`              | 0 (desactivado)      | Tiempo máximo de acceso a [archivos, lotes, vídeos y respuestas almacenadas](/es/guide/gateway/inference-api#resources).                                                                          |
| `ShadowAlias`, `ShadowPercent` | Desactivado          | [Tráfico en sombra](#shadow).                                                                                                                                                                     |
| `AllowUnknownPrice`            | `false`              | Permite rutas sin precio. Los presupuestos no pueden contabilizar estas solicitudes hasta que usted [las liquide](/es/guide/gateway/usage#settle).                                                |

La consola y la CLI no ofrecen ninguna otra forma de configurar `DefaultAlias`, `Queue`, `Health`, los límites de tiempo, la caché y el tráfico en sombra. Configúrelos en este documento.

## Historial y reversión {#rollback}

Tanto `config.apply` como una reversión añaden una revisión. Los cambios hechos con los formularios de la consola o con acciones como `alias.set` no la añaden. Si necesita un historial completo, realice todos los cambios mediante el documento.

En la consola, abra la pestaña **Revisiones y reversión**, seleccione **Previsualizar reversión** en la fila de una revisión, revise los cambios y seleccione **Revertir configuración**. Con la CLI:

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

Una reversión añade una nueva revisión con el contenido anterior. Falla si el contenido anterior ya no es válido, por ejemplo, porque se ha revocado una clave de proveedor que necesita.

## Importar desde LiteLLM {#litellm}

La puerta de enlace puede leer la lista de modelos de una configuración de LiteLLM y proponer rutas. No modifica nada.

1. Haga una copia del archivo de LiteLLM y elimine los secretos.
2. En **Configuración**, abra la pestaña **Importación y copias de seguridad** y seleccione **Inspeccionar importación de LiteLLM**. Con la CLI:

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. Revise `Routes` y `Warnings`. La importación lee `model_name`, `model`, `api_base`, `custom_llm_provider` y `fallbacks`. Informa de los demás ajustes, pero no los convierte.
4. Añada los proveedores, las claves de proveedor y los precios. A continuación, vincule los alias.

## Caché de resultados {#cache}

La caché puede responder a una solicitud idéntica sin llamar al proveedor. Está desactivada de forma predeterminada porque almacena respuestas. Los datos almacenados se cifran con la clave de instalación.

1. Establezca `StoreResults: true` y un valor positivo para `CacheSeconds` en la configuración del espacio de trabajo.
2. Establezca un valor de `Version` en cada ruta que pueda usar la caché.

Una respuesta solo se almacena si se cumplen todas estas condiciones:

- La operación es `/v1/chat/completions` o `/v1/embeddings`, sin transmisión en continuo.
- La solicitud se ha completado correctamente y no es una solicitud en sombra.

Para que se use la caché, deben ser los mismos el cuerpo, la clave virtual, el cliente, la ejecución, las etiquetas y la ruta, y la configuración no debe haber cambiado. La respuesta incluye el encabezado `X-Delino-Gateway-Cache: hit`. No tiene coste, pero cuenta como una solicitud a efectos de los límites.

Cada cambio de configuración vacía la caché. Para vaciarla manualmente, seleccione **Vaciar caché** en **Políticas** o use `cache.invalidate`.

## Tráfico en sombra {#shadow}

El tráfico en sombra envía una copia de algunas solicitudes a un segundo alias para comparar modelos con entradas reales. La aplicación solo recibe la respuesta del primer alias.

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**Advertencia:** Las solicitudes en sombra son solicitudes reales. El proveedor cobra por ellas y cuentan para los límites de la clave virtual y del espacio de trabajo. El segundo proveedor ve las entradas de sus usuarios.

La puerta de enlace solo copia los chats de texto enviados a `/v1/chat/completions` sin herramientas, imágenes, búsquedas web ni respuestas almacenadas. Ambos alias deben ser reales o ambos deben ser simulados.

Para comparar los resultados, abra **Solicitudes** y, a continuación, **Comparación en sombra**, o use `shadow.compare` con las horas opcionales `From` y `To`. El resultado incluye el número de solicitudes, la tasa de éxito, la duración media, los tokens y el coste de ambos grupos. No evalúa la calidad de las respuestas y las respuestas en sombra no se almacenan.

## Próximos pasos

- [Copias de seguridad y actualización](/es/guide/gateway/backup-upgrade) explica cómo guardar la configuración junto con los datos de uso.
