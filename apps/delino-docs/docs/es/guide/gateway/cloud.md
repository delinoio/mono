# Gateway Cloud

Gateway Cloud es una versión preliminar alojada de Delino Gateway. Tiene dos modos:

- **Inferencia alojada:** Delino opera la puerta de enlace. Tus aplicaciones envían solicitudes a `https://gateway.api.delino.io` y tú proporcionas tus propias claves de proveedor.
- **Hybrid:** Tu propia instalación procesa las solicitudes. Publicas su política en Gateway Cloud y Gateway Cloud recibe su estado y su uso total.

Pagas directamente a los proveedores de modelos. Gateway Cloud no cobra tarifas adicionales durante la versión preliminar ni requiere una cuenta de facturación.

## Antes de empezar

- [Instala el archivo o la imagen](/es/guide/gateway/installation) de `delino-gateway` versión 0.2.0 o posterior. Gateway Cloud no tiene consola web. Se utiliza mediante los comandos `delino-gateway cloud`.
- Necesitas una cuenta de Delino. Puedes gestionarla en [Delino Accounts](https://accounts.delino.io).
- Solicita al administrador que te dio acceso el endpoint de inicio de sesión y el ID de la aplicación de la versión preliminar. El comando no tiene valores predeterminados para estos parámetros.
- Instala `jq`. Los ejemplos están escritos para Bash.

## Iniciar sesión {#sign-in}

1. Define los dos valores:

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Inicia el proceso de inicio de sesión. El comando muestra una dirección web y un código. Abre la dirección, inicia sesión e introduce el código.

   ```bash
   export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
   ```

El comando escribe el token únicamente en la salida estándar, por lo que el ejemplo no lo muestra. El token es válido durante un breve periodo. Cuando un comando devuelva `unauthenticated`, vuelve a iniciar sesión. Cuando termines, ejecuta `unset DELINO_GATEWAY_CLOUD_TOKEN`.

## Usar la inferencia alojada {#hosted}

1. Obtén el ID de tu espacio de trabajo. La primera llamada crea una organización, un equipo y un espacio de trabajo privados para tu cuenta.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Añade un proveedor simulado y un alias:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. Emite una clave virtual y envía una solicitud:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Para usar un proveedor real, sigue las instrucciones de [Proveedores y claves](/es/guide/gateway/providers) con `cloud rpc` y `--workspace`. Establece [límites](/es/guide/gateway/policies) antes de emitir claves. En las aplicaciones, usa la URL base `https://gateway.api.delino.io/v1` para los SDK de OpenAI y `https://gateway.api.delino.io` para los SDK de Anthropic y Google.

La CLI no usa `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` ni `DELINO_GATEWAY_URL` para los comandos `cloud`. Especifica siempre el espacio de trabajo con `--workspace`.

### Diferencias con tu propia instalación {#differences}

- Un proveedor real debe exigir una clave y su URL base debe ser un origen HTTPS aprobado por Delino. Si usas otro origen, `provider.set` falla con `permission_denied`. De forma predeterminada, el origen aprobado es `https://api.openai.com`.
- Proporciona la clave del proveedor en `Secret`. No se admiten referencias a almacenes de secretos.
- Puedes crear equipos, espacios de trabajo y [tokens de servicio](#service-tokens), pero no puedes invitar a personas ni asignar roles.
- Las siguientes funciones no están disponibles: copia de seguridad y restauración, ejecuciones de agentes, rotación programada de claves, webhooks, estado público, extractos de proveedores e inicio de sesión con OIDC.
- Puedes cambiar toda la [configuración del espacio de trabajo](/es/guide/gateway/configuration) con `config.preview`, `config.apply`, `config.history` y `config.rollback`. Cada proveedor de la configuración debe ser un proveedor simulado o usar un origen aprobado y exigir una clave. `config.import` elimina los demás endpoints y muestra una advertencia.
- `Health.ProbeInterval` debe ser 0 o de al menos un minuto. Sin comprobaciones, un [modelo en mal estado](/es/guide/gateway/routing#health) no se recupera.
- Una regla de monitorización no puede tener un `Destination`. Consulta las [alertas registradas](/es/guide/gateway/monitoring#recorded-alerts) con `monitor.get` y el estado de los proveedores con `status.get`.

Los detalles de las solicitudes se conservan durante 30 días. Los registros de uso y las entradas de auditoría se conservan durante 365 días.

### Dar acceso propio a un programa {#service-tokens}

El token de `cloud login` es válido durante un breve periodo. Para un agente de IA u otro programa, crea un token de servicio para un solo espacio de trabajo. Selecciona únicamente los permisos que necesite el programa. Este ejemplo tiene una validez de 30 días:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

En macOS, usa `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` en la primera línea.

El archivo `service.json` contiene el token. Traslada el valor de `Token` al gestor de secretos del programa con el nombre `DELINO_GATEWAY_CLOUD_TOKEN` y elimina el archivo.

- `Scope` es el ID de un equipo o espacio de trabajo. `ExpiresAt` es opcional y no puede ser una fecha posterior a 365 días a partir de hoy.
- `Permissions` puede contener `view`, `use`, `manage` y `manage_keys`.
- El token solo funciona con `cloud rpc`. No permite ejecutar inferencias, modificar instalaciones de Hybrid ni crear equipos, espacios de trabajo u otros tokens de servicio.
- `identity.list` muestra las cuentas de servicio activas en `Services`. Para revocar una, usa `service.revoke` con su `ID`. Las claves virtuales que la cuenta haya emitido para sí misma dejan de funcionar al mismo tiempo.

## Gestionar tu instalación con Hybrid {#hybrid}

Con Hybrid, tu instalación sigue procesando todas las solicitudes y conserva las claves de los proveedores. La instalación inicia la conexión con Gateway Cloud, por lo que no necesitas permitir conexiones entrantes.

### Conectar una instalación

1. Configura los proveedores, sus claves y las rutas en tu instalación. Mantén la [sesión de gestión local](/es/guide/gateway/cli#session) en `DELINO_GATEWAY_TOKEN` y `DELINO_GATEWAY_WORKSPACE`, y el token de la nube en `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Registra la instalación. El nombre sirve para que las personas puedan identificarla.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Publica la configuración actual como primera versión. El documento es un objeto JSON con una entrada por cada espacio de trabajo. La versión esperada para la primera publicación es 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Si la instalación tiene más de un espacio de trabajo configurado, inclúyelos todos en el mismo objeto. Antes de publicar, asegúrate de que los nombres, las URL y las respuestas simuladas no contengan secretos ni datos de clientes.

4. Traslada dos valores de `registration` al gestor de secretos de la instalación: `.credentials.token` como `HYBRID_TOKEN` y `.credentials.signingKey` como `HYBRID_SIGNING_KEY`. Gateway Cloud no volverá a mostrarlos. A continuación, ejecuta `unset registration`.
5. Configura `HYBRID` en todos los procesos de la instalación y reiníciala. `Validity` se expresa en nanosegundos: este valor equivale a cinco minutos.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Comprueba la conexión. `Serving` debe ser `true`.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   La consola muestra los mismos datos en **Acceso**, en la pestaña **Hybrid**. Solo el propietario de la instalación puede verlos.

### Cambiar la política

1. Consulta la versión y la política actuales:

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Edita la política completa y publícala con el número de versión actual:

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

La instalación comprueba la nueva versión en unos segundos y la aplica. Si otra persona ha publicado una versión mientras tanto, el comando falla con `failed_precondition`: vuelve a consultar la política.

Mientras Hybrid está activo, la instalación rechaza los cambios locales de proveedores, alias, políticas y configuración, así como las restauraciones. Las claves de los proveedores, las claves virtuales y los roles permanecen en la instalación local y puedes modificarlos.

Gateway Cloud no puede añadir ni modificar proveedores. Los proveedores de la política publicada deben ser los mismos que los de la instalación. Para modificar un proveedor:

1. Elimina los tres ajustes de `HYBRID` de la instalación y reiníciala.
2. Modifica el proveedor localmente.
3. Publica la nueva configuración.
4. Restablece los ajustes y vuelve a reiniciar la instalación.

### Pérdida de conexión

Cada sincronización correcta amplía la vigencia de la política en cinco minutos o en el periodo indicado en `Validity` si es más corto. Si se interrumpe la conexión, la instalación sigue usando la última política hasta que finaliza ese periodo. A partir de entonces, rechaza todas las solicitudes con el código de estado 403 y `GET /readyz` devuelve 503. La instalación vuelve a funcionar cuando la sincronización se completa correctamente.

### Consultar el estado y el uso

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

El resultado incluye el último estado comunicado, su marca de tiempo en `reportedUnix` y el uso por hora hasta un máximo de 168 horas. El estado puede estar desactualizado, así que comprueba su marca de tiempo. Para consultar datos de uso anteriores, añade después del ID de la instalación la hora más antigua del resultado, expresada en segundos Unix.

Si la entrega de un informe falla varias veces, la instalación lo retiene. Corrige el problema y usa **Reintentar entrega por ID** en la pestaña **Hybrid**, o bien `hybrid.replay` con el `ID` de `HeldIDs`.

### Qué recibe Gateway Cloud {#hybrid-data}

- La configuración publicada.
- El estado: versión de la política, última sincronización, vencimiento, estado de servicio, fallo de sincronización y número de informes retenidos.
- El uso por hora de toda la instalación: solicitudes, tokens de entrada, tokens de salida y coste.

No recibe prompts, respuestas, claves de proveedores, claves virtuales ni datos de uso de claves o clientes individuales.

### Rotar o revocar la conexión

- `delino-gateway cloud rotate "$installation" --json` sustituye el token y la clave de firma. Los valores anteriores dejan de funcionar de inmediato, así que configura los nuevos valores en todos los procesos antes de que venza la política actual.
- `delino-gateway cloud revoke "$installation"` cancela el registro de forma permanente. La instalación puede seguir usando la última política durante un máximo de cinco minutos. Para usar la instalación sin Gateway Cloud, elimina los ajustes de `HYBRID` y reiníciala. La instalación conserva la última política como configuración local.

## Próximos pasos

- [Seguridad y datos](/es/guide/gateway/security) compara el almacenamiento de todos los modos.
- [Referencia de comandos](/es/guide/gateway/cli) enumera los comandos de la nube.
