# Gateway Cloud

Gateway Cloud es una versión preliminar alojada de Delino Gateway. Tiene dos modos:

- **Inferencia alojada:** Delino ejecuta la puerta de enlace. Sus aplicaciones envían solicitudes a `https://gateway.api.delino.io` y usted proporciona sus propias claves de proveedor.
- **Hybrid:** Su propia instalación procesa las solicitudes. Usted publica la política de la instalación en Gateway Cloud, que recibe el estado y el uso total de esta.

Usted paga directamente a los proveedores de modelos. En la inferencia alojada, Gateway Cloud también cobra 0,1 créditos por cada solicitud a un modelo que se procese correctamente, así que [vincule una cuenta de facturación](/es/guide/accounts-billing#set-up-billing) antes de enviar solicitudes a un proveedor. Las solicitudes simuladas e Hybrid no se cobran.

Necesita una [cuenta de Delino](/es/guide/accounts-billing/account).

## Usar la consola web {#console}

1. Inicie sesión en [Delino Console](https://console.delino.io). Su organización personal se crea automáticamente. Abra [Gateway Cloud](https://console.delino.io/products/gateway), que muestra **Resumen** en su organización personal. Para trabajar en equipo, seleccione primero la organización del equipo en Delino Console y abra allí Gateway Cloud. Abrir Gateway Cloud no crea ningún espacio de trabajo, así que primero un administrador de Gateway crea un equipo en **Acceso**, lo que también crea su espacio de trabajo `Default`.
2. Añada un proveedor, una clave de proveedor y un alias. Las páginas son las mismas que en la consola de su propia instalación, salvo por las funciones que [Gateway Cloud no ofrece](#differences).
3. Emita una clave virtual. **Resumen** muestra la URL base para los SDK.
4. Para usar varias de sus propias suscripciones, abra **Cuentas**. **Modelos** muestra los cambios de precio importantes que esperan su decisión.

La página **Instalaciones** permite registrar y administrar las instalaciones de [Hybrid](#hybrid).

La consola todavía no tiene las páginas **Estado** ni **Configuración** y no puede crear tokens de servicio. Para las alertas, el registro de auditoría, la [configuración del espacio de trabajo](/es/guide/gateway/configuration) y los [tokens de servicio](#service-tokens), use la herramienta de línea de comandos.

En las siguientes secciones se describe cómo realizar las mismas tareas desde la línea de comandos.

## Preparar la línea de comandos {#before-you-start}

- [Instale el archivo comprimido o la imagen](/es/guide/gateway/installation) de `delino-gateway` versión 0.7.0 o posterior.
- Solicite al administrador que le dio acceso el endpoint de inicio de sesión y el ID de aplicación de la versión preliminar. El comando no tiene valores predeterminados para estos parámetros.
- Instale `jq`. Los ejemplos son para Bash.

## Iniciar sesión desde la línea de comandos {#sign-in}

1. Configure los valores de inicio de sesión y el ID de la organización para Gateway Cloud.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Inicie el proceso de inicio de sesión. El comando muestra una dirección web y un código. Abra la dirección, inicie sesión e introduzca el código.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

El comando [guarda los datos de inicio de sesión](/es/guide/gateway/cli#saved-login) y su primer espacio de trabajo para los siguientes comandos `cloud`. Renueva el token de acceso automáticamente. Para revocar el acceso y eliminar los datos de inicio de sesión, ejecute `delino-gateway cloud logout`.

Las versiones posteriores a la 0.7.4 no pueden renovar un inicio de sesión que una versión anterior guardó en el llavero del sistema operativo. Después de actualizar, vuelva a ejecutar `delino-gateway cloud login --save`.

Si prefiere conservar el token solo en la terminal actual, use este comando:

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

Este token tiene una validez breve. Cuando un comando devuelva `unauthenticated`, vuelva a iniciar sesión. Cuando termine, ejecute `unset DELINO_GATEWAY_CLOUD_TOKEN`.

## Usar la inferencia alojada {#hosted}

1. Obtenga el ID del espacio de trabajo creado en Gateway Cloud.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Añada un proveedor simulado y un alias:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. Emita una clave virtual y envíe una solicitud:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Para usar un proveedor real, siga las instrucciones de [Proveedores y claves](/es/guide/gateway/providers) con `cloud rpc` y `--workspace`. Establezca [límites](/es/guide/gateway/policies) antes de emitir claves. En las aplicaciones, use la URL base `https://gateway.api.delino.io/v1` para los SDK de OpenAI y `https://gateway.api.delino.io` para los SDK de Anthropic y Google.

Estos comandos también funcionan con Gateway Cloud:

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` conecta [sus propias suscripciones](/es/guide/gateway/account-pools).
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` configura [Claude Code, Codex u OpenCode](/es/guide/gateway/applications#coding-agents).
- `delino mcp install <client> --cloud` permite que un [agente de IA](/es/guide/gateway/ai-agents) opere su espacio de trabajo.

La CLI no usa `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` ni `DELINO_GATEWAY_URL` para los comandos `cloud`. Especifique el espacio de trabajo con `--workspace` o use el espacio de trabajo del inicio de sesión guardado.

### Diferencias respecto a su propia instalación {#differences}

- Un proveedor real debe requerir una clave y su URL base debe tener un origen HTTPS aprobado por Delino. Si se usa otro origen, `provider.set` devuelve el error `permission_denied`. De forma predeterminada, están aprobados los orígenes de todos los preajustes con una URL base pública. No se puede usar un proveedor que esté en su propia red.
- Proporcione la clave de proveedor en `Secret`. No se admiten referencias a almacenes de secretos.
- Puede crear equipos, espacios de trabajo y [tokens de servicio](#service-tokens). El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.
- Las siguientes funciones no están disponibles: copias de seguridad y restauración, ejecuciones de agentes, rotación programada de claves, webhooks, estado público, extractos de proveedores e inicio de sesión con OIDC.
- Puede cambiar toda la [configuración del espacio de trabajo](/es/guide/gateway/configuration) con `config.preview`, `config.apply`, `config.history` y `config.rollback`. Cada proveedor de la configuración debe ser un proveedor simulado o usar un origen aprobado y requerir una clave. `config.import` elimina los demás endpoints y muestra una advertencia.
- `Health.ProbeInterval` debe ser 0 o de al menos un minuto. Sin comprobaciones, un [modelo en mal estado](/es/guide/gateway/routing#health) solo se recupera mediante una solicitud posterior.
- Una [regla de acceso](/es/guide/gateway/policies#access) `CIDRs` compara la dirección IP de su cliente.
- Una regla de monitorización no puede tener un `Destination`. Consulte las [alertas registradas](/es/guide/gateway/monitoring#recorded-alerts) con `monitor.get` y el estado de los proveedores con `status.get`.

Los detalles de las solicitudes se conservan durante 30 días. Los registros de uso y las entradas de auditoría se conservan durante 365 días.

### Dar acceso propio a un programa {#service-tokens}

El token de `cloud login` tiene una validez breve. Para un agente de IA u otro programa, cree un token de servicio para un solo espacio de trabajo. Incluya solo los permisos que necesite el programa. Este ejemplo tiene una validez de 30 días:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

En macOS, use `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` en la primera línea.

El archivo `service.json` contiene el token. Traslade el valor de `Token` al gestor de secretos del programa como `DELINO_GATEWAY_CLOUD_TOKEN` y elimine el archivo.

- Si el programa tiene su propia cuenta de usuario en un equipo, también puede [guardar el token](/es/guide/gateway/cli#saved-login) con `delino-gateway cloud login --token --save`.
- `Scope` es el ID de un equipo o espacio de trabajo. `ExpiresAt` es opcional y permite establecer una fecha de caducidad de hasta 365 días a partir de ahora.
- `Permissions` puede contener `view`, `use`, `manage` y `manage_keys`. Un programa que conecta cuentas o cambia grupos necesita `manage_keys`. Para comprobar una cuenta nueva y mostrar su estado, también necesita `view`. Para emitir una clave virtual, necesita `manage` y `use`.
- El token funciona con `cloud rpc` y con los comandos `account`, `setup` y `delino mcp` con la opción `--cloud`. No permite ejecutar inferencias, modificar instalaciones de Hybrid ni crear equipos, espacios de trabajo u otros tokens de servicio.
- `identity.list` muestra las cuentas de servicio activas en `Services`. Para revocar una, use `service.revoke` con su `ID`. Las claves virtuales que la cuenta haya emitido para sí misma dejan de funcionar al mismo tiempo.

## Administrar su instalación con Hybrid {#hybrid}

Con Hybrid, su instalación sigue procesando todas las solicitudes y conserva las claves de proveedor. La propia instalación abre la conexión con Gateway Cloud, por lo que usted no necesita permitir el acceso entrante.

### Conectar una instalación

1. Configure los proveedores, las claves de proveedor y las rutas en su instalación. Mantenga la [sesión de administración local](/es/guide/gateway/cli#session) en `DELINO_GATEWAY_TOKEN` y `DELINO_GATEWAY_WORKSPACE`, y el token de la nube en `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Registre la instalación. El nombre sirve para que las personas la identifiquen y puede tener hasta 128 bytes. Cada una de sus instalaciones necesita un nombre propio hasta que la revoque. Gateway Cloud también limita el número de instalaciones de cada cuenta, incluidas las revocadas.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Publique la configuración actual como primera versión. El documento es un objeto JSON con una entrada por cada espacio de trabajo. La primera vez que usted publica, la versión esperada es 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Si la instalación tiene más de un espacio de trabajo configurado, inclúyalos todos en el mismo objeto. Antes de publicar, asegúrese de que los nombres, las URL y las respuestas simuladas no contengan secretos ni datos de clientes.

4. Traslade dos valores de `registration` al gestor de secretos de la instalación: `.credentials.token` como `HYBRID_TOKEN` y `.credentials.signingKey` como `HYBRID_SIGNING_KEY`. Gateway Cloud no volverá a mostrarlos. Después, ejecute `unset registration`.
5. Defina `HYBRID` en todos los procesos de la instalación y reiníciela. `Validity` se expresa en nanosegundos: este valor equivale a cinco minutos.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Compruebe la conexión. `Serving` debe ser `true`.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   La consola muestra los mismos datos en **Acceso**, en la pestaña **Hybrid**. Solo el propietario de la instalación puede verlos.

### Cambiar la política

1. Consulte la versión y la política actuales:

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Edite la política completa y publíquela con el número de versión actual:

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

La instalación comprueba la nueva versión en unos segundos y la aplica. Si otra persona ha publicado una versión mientras tanto, el comando devuelve el error `failed_precondition`. Vuelva a consultar la política.

Mientras Hybrid esté activo, la instalación rechazará los cambios locales de proveedores, alias, políticas y configuración, así como las restauraciones. Las claves de proveedor, las claves virtuales y los roles permanecen en la instalación local y usted puede modificarlos.

Gateway Cloud no puede añadir ni modificar proveedores. Los proveedores de la política publicada deben ser los mismos que los de la instalación. Para modificar un proveedor:

1. Elimine los tres ajustes de `HYBRID` de la instalación y reiníciela.
2. Modifique el proveedor localmente.
3. Publique la nueva configuración.
4. Restablezca los ajustes y vuelva a reiniciar la instalación.

### Pérdida de la conexión

Cada sincronización correcta prolonga la validez de la política cinco minutos o el tiempo indicado en `Validity` si es menor. Si se interrumpe la conexión, la instalación sigue usando la última política hasta que termine ese plazo. A continuación, rechaza todas las solicitudes con el código de estado 403 y `GET /readyz` devuelve 503. Vuelve a aceptar solicitudes cuando la sincronización se completa correctamente.

### Consultar el estado y el uso

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

El resultado contiene el último estado comunicado, su marca de tiempo en `reportedUnix` y el uso por hora durante un máximo de 168 horas. El estado puede estar desactualizado, así que compruebe su marca de tiempo. Para consultar datos de uso anteriores, añada después del ID de instalación la hora más antigua devuelta, expresada en segundos Unix.

Si la entrega de un informe falla varias veces, la instalación lo retiene. Corrija el problema y use **Reintentar entrega por ID** en la pestaña **Hybrid** o `hybrid.replay` con el `ID` de `HeldIDs`.

### Qué recibe Gateway Cloud {#hybrid-data}

- La configuración publicada.
- El estado: versión de la política, última sincronización, caducidad, estado de servicio, error de sincronización y número de informes retenidos.
- El uso de toda la instalación por hora: solicitudes, tokens de entrada, tokens de salida y coste. En las versiones posteriores a la 0.7.4, la instalación envía el uso de una hora al menos cinco minutos después de que termine.

No recibe prompts, respuestas, claves de proveedor, claves virtuales ni datos de uso de claves o clientes individuales.

### Rotar las credenciales de conexión o revocar la conexión

- `delino-gateway cloud rotate "$installation" --json` sustituye el token y la clave de firma. Los valores anteriores dejan de funcionar de inmediato, así que configure los nuevos valores en todos los procesos antes de que caduque la política actual.
- `delino-gateway cloud revoke "$installation"` pone fin al registro de forma permanente. La instalación puede seguir usando la última política durante un máximo de cinco minutos. Para usar la instalación sin Gateway Cloud, elimine los ajustes de `HYBRID` y reiníciela. La instalación conserva la última política como configuración local.

## Próximos pasos

- [Seguridad y datos](/es/guide/gateway/security) compara lo que se almacena en cada modo.
- [Referencia de comandos](/es/guide/gateway/cli) enumera los comandos de la nube.
