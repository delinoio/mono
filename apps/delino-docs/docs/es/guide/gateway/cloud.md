# Gateway Cloud

Gateway Cloud es una versión preliminar alojada de Delino Gateway. Tiene dos modos:

- **Inferencia alojada:** Delino ejecuta la puerta de enlace. Tus aplicaciones envían solicitudes a `https://gateway.api.delino.io` y tú proporcionas tus propias claves de proveedor.
- **Híbrido:** Tu propia instalación procesa las solicitudes. Publicas su política en Gateway Cloud y Gateway Cloud recibe su estado y los datos de uso total.

Pagas directamente a los proveedores de modelos. Gateway Cloud no cobra tarifas adicionales durante la fase preliminar ni requiere una cuenta de facturación.

Necesitas una [cuenta de Delino](/es/guide/accounts-billing/account).

## Usar la consola web {#console}

1. Abre la [consola de Gateway Cloud](https://gateway.delino.io) e inicia sesión con tu cuenta de Delino. Tu espacio de trabajo privado estará listo en tu primera visita.
2. Añade un proveedor, una clave de proveedor y un alias. Las páginas son las mismas que en la consola de tu propia instalación, salvo por las funciones que [Gateway Cloud no ofrece](#differences).
3. Emite una clave virtual. **Overview** muestra la URL base para los SDK.
4. Para usar varias de tus propias suscripciones, abre **Accounts**. **Models** muestra los cambios de precio importantes que esperan tu decisión.

La página **Installations** permite registrar y administrar las instalaciones del [modo híbrido](#hybrid). La consola solo está disponible en inglés.

En las siguientes secciones se describe cómo realizar las mismas tareas mediante la línea de comandos.

## Preparar la línea de comandos {#before-you-start}

- [Instala el archivo comprimido o la imagen](/es/guide/gateway/installation) de `delino-gateway` versión 0.2.0 o posterior.
- Solicita al administrador que te dio acceso el punto de conexión de inicio de sesión y el ID de aplicación de la versión preliminar. El comando no tiene valores predeterminados para estos parámetros.
- Instala `jq`. Los ejemplos están escritos para Bash.

## Iniciar sesión desde la línea de comandos {#sign-in}

1. Define los dos valores:

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Inicia el proceso de inicio de sesión. El comando muestra una dirección web y un código. Abre la dirección, inicia sesión e introduce el código.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

El comando [guarda los datos de inicio de sesión](/es/guide/gateway/cli#saved-login) y tu primer espacio de trabajo para los siguientes comandos `cloud`. Renueva el token de acceso automáticamente. Para revocar el acceso y eliminar los datos de inicio de sesión, ejecuta `delino-gateway cloud logout`.

`--save` requiere una versión posterior a la 0.3.0. Para conservar el token solo en la terminal actual, usa este comando:

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

Este token tiene una validez breve. Cuando un comando devuelva `unauthenticated`, vuelve a iniciar sesión. Cuando termines, ejecuta `unset DELINO_GATEWAY_CLOUD_TOKEN`.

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

Estos comandos también funcionan con Gateway Cloud:

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` conecta [tus propias suscripciones](/es/guide/gateway/account-pools).
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` configura [Claude Code, Codex u OpenCode](/es/guide/gateway/applications#coding-agents).
- `delino-gateway mcp install <client> --cloud` permite que un [agente de IA](/es/guide/gateway/ai-agents) opere tu espacio de trabajo.

La CLI no usa `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` ni `DELINO_GATEWAY_URL` para los comandos `cloud`. Especifica el espacio de trabajo con `--workspace` o usa el espacio de trabajo del inicio de sesión guardado.

### Diferencias respecto a tu propia instalación {#differences}

- Un proveedor real debe requerir una clave y su URL base debe estar en un origen HTTPS aprobado por Delino. Si se usa otro origen, `provider.set` devuelve el error `permission_denied`. De forma predeterminada, están aprobados los orígenes de todos los preajustes con una URL base pública. No se puede usar un proveedor de tu propia red.
- Proporciona la clave de proveedor en `Secret`. No se admiten referencias a almacenes de secretos.
- Puedes crear equipos, espacios de trabajo y [tokens de servicio](#service-tokens), pero no puedes invitar a personas ni asignar roles.
- Las siguientes funciones no están disponibles: copias de seguridad y restauración, ejecuciones de agentes, rotación programada de claves, webhooks, estado público, estados de cuenta de proveedores e inicio de sesión con OIDC.
- Puedes cambiar toda la [configuración del espacio de trabajo](/es/guide/gateway/configuration) con `config.preview`, `config.apply`, `config.history` y `config.rollback`. Cada proveedor de la configuración debe ser un proveedor simulado o usar un origen aprobado y requerir una clave. `config.import` elimina los demás puntos de conexión y muestra una advertencia.
- `Health.ProbeInterval` debe ser 0 o de al menos un minuto. Sin comprobaciones, un [modelo con problemas de funcionamiento](/es/guide/gateway/routing#health) no se recupera.
- Una regla de monitorización no puede tener un `Destination`. Consulta las [alertas registradas](/es/guide/gateway/monitoring#recorded-alerts) con `monitor.get` y el estado de los proveedores con `status.get`.

Los detalles de las solicitudes se conservan durante 30 días. Los registros de uso y las entradas de auditoría se conservan durante 365 días.

### Dar acceso propio a un programa {#service-tokens}

El token de `cloud login` tiene una validez breve. Para un agente de IA u otro programa, crea un token de servicio para un solo espacio de trabajo. Selecciona únicamente los permisos que necesite el programa. Este ejemplo tiene una validez de 30 días:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

En macOS, usa `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` en la primera línea.

El archivo `service.json` contiene el token. Traslada el valor de `Token` al gestor de secretos del programa como `DELINO_GATEWAY_CLOUD_TOKEN` y elimina el archivo.

- Si el programa tiene su propia cuenta de usuario en un equipo, también puede [guardar el token](/es/guide/gateway/cli#saved-login) con `delino-gateway cloud login --token --save`.
- `Scope` es el ID de un equipo o espacio de trabajo. `ExpiresAt` es opcional y permite establecer una fecha de caducidad de hasta 365 días a partir de ahora.
- `Permissions` puede contener `view`, `use`, `manage` y `manage_keys`. Un programa que conecta cuentas o cambia grupos necesita `manage_keys`. Para comprobar una cuenta nueva y mostrar su estado, también necesita `view`. Para emitir una clave virtual, necesita `manage` y `use`.
- El token funciona con `cloud rpc` y con los comandos `account`, `setup` y `mcp` y su opción `--cloud`. No permite ejecutar inferencias, modificar instalaciones híbridas ni crear equipos, espacios de trabajo u otros tokens de servicio.
- `identity.list` muestra las cuentas de servicio activas en `Services`. Para revocar una, usa `service.revoke` con su `ID`. Las claves virtuales que la cuenta haya emitido para sí misma dejan de funcionar al mismo tiempo.

## Administrar tu instalación con el modo híbrido {#hybrid}

En el modo híbrido, tu instalación sigue procesando todas las solicitudes y conserva las claves de proveedor. La propia instalación abre la conexión con Gateway Cloud, por lo que no necesitas permitir el acceso entrante.

### Conectar una instalación

1. Configura los proveedores, las claves de proveedor y las rutas en tu instalación. Mantén la [sesión de administración local](/es/guide/gateway/cli#session) en `DELINO_GATEWAY_TOKEN` y `DELINO_GATEWAY_WORKSPACE`, y el token de la nube en `DELINO_GATEWAY_CLOUD_TOKEN`.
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

4. Traslada dos valores de `registration` al gestor de secretos de la instalación: `.credentials.token` como `HYBRID_TOKEN` y `.credentials.signingKey` como `HYBRID_SIGNING_KEY`. Gateway Cloud no volverá a mostrarlos. Después, ejecuta `unset registration`.
5. Define `HYBRID` en todos los procesos de la instalación y reiníciala. `Validity` se expresa en nanosegundos: este valor equivale a cinco minutos.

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

   La consola muestra los mismos datos en **Access**, en la pestaña **Hybrid**. Solo el propietario de la instalación puede verlos.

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

La instalación comprueba la nueva versión en unos segundos y la aplica. Si otra persona ha publicado una versión mientras tanto, el comando devuelve el error `failed_precondition`: vuelve a consultar la política.

Mientras el modo híbrido esté activo, la instalación rechazará los cambios locales de proveedores, alias, políticas y configuración, así como las restauraciones. Las claves de proveedor, las claves virtuales y los roles permanecen en la instalación local y puedes modificarlos.

Gateway Cloud no puede añadir ni modificar proveedores. Los proveedores de la política publicada deben ser los mismos que los de la instalación. Para modificar un proveedor:

1. Elimina los tres ajustes de `HYBRID` de la instalación y reiníciala.
2. Modifica el proveedor localmente.
3. Publica la nueva configuración.
4. Restablece los ajustes y vuelve a reiniciar la instalación.

### Pérdida de la conexión

Cada sincronización correcta prolonga la validez de la política cinco minutos o el tiempo indicado en `Validity` si es menor. Si se interrumpe la conexión, la instalación sigue usando la última política hasta que termine ese plazo. A continuación, rechaza todas las solicitudes con el código de estado 403 y `GET /readyz` devuelve 503. Vuelve a funcionar cuando la sincronización se completa correctamente.

### Consultar el estado y el uso

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

El resultado contiene el último estado comunicado, su marca de tiempo en `reportedUnix` y el uso por hora durante un máximo de 168 horas. El estado puede estar desactualizado, así que comprueba su marca de tiempo. Para consultar datos de uso anteriores, añade después del ID de instalación la hora más antigua devuelta, expresada en segundos Unix.

Si la entrega de un informe falla varias veces, la instalación lo retiene. Corrige el problema y usa **Retry delivery by ID** en la pestaña **Hybrid** o `hybrid.replay` con el `ID` de `HeldIDs`.

### Qué recibe Gateway Cloud {#hybrid-data}

- La configuración publicada.
- El estado: versión de la política, última sincronización, caducidad, estado de servicio, error de sincronización y número de informes retenidos.
- El uso de toda la instalación por hora: solicitudes, tokens de entrada, tokens de salida y coste.

No recibe prompts, respuestas, claves de proveedor, claves virtuales ni datos de uso de claves o clientes individuales.

### Rotar las credenciales de conexión o revocar la conexión

- `delino-gateway cloud rotate "$installation" --json` sustituye el token y la clave de firma. Los valores anteriores dejan de funcionar de inmediato, así que configura los nuevos valores en todos los procesos antes de que caduque la política actual.
- `delino-gateway cloud revoke "$installation"` cancela el registro de forma permanente. La instalación puede seguir usando la última política durante un máximo de cinco minutos. Para usar la instalación sin Gateway Cloud, elimina los ajustes de `HYBRID` y reiníciala. La instalación conserva la última política como configuración local.

## Próximos pasos

- [Seguridad y datos](/es/guide/gateway/security) compara el almacenamiento en todos los modos.
- [Referencia de comandos](/es/guide/gateway/cli) enumera los comandos de la nube.
