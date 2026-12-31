# Grupos de sus propias cuentas

Un grupo reúne bajo un solo alias varias cuentas de proveedor que le pertenecen, por ejemplo, dos suscripciones. Si una cuenta alcanza un límite, la puerta de enlace continúa con otra cuenta del grupo.

Los comandos `account` y la página **Cuentas** requieren la versión 0.6.0 o posterior. Las acciones para cuentas y grupos requieren la versión 0.5.0 o posterior. Todas estas funciones funcionan en su propia instalación y en [Gateway Cloud](/es/guide/gateway/cloud). Para Gateway Cloud, añada `--cloud` a los comandos `account` y use `cloud rpc` en lugar de `rpc`.

## Reglas para una cuenta {#rules}

Las cuentas de un grupo deben ser suyas. Al conectar una cuenta, usted declara que se cumplen estas dos condiciones:

- La cuenta le pertenece.
- Las condiciones del proveedor le permiten usar la cuenta a través de una puerta de enlace.

La puerta de enlace registra quién hizo esta declaración y cuándo. No puede comprobar si es cierta, así que lea antes las condiciones. El proveedor puede cambiar sus reglas o suspender una cuenta que no las cumpla.

- Solo pueden usar la cuenta sus claves virtuales y las de las cuentas de servicio que usted ha creado. Nadie más puede usarla, ni siquiera un administrador o el propietario de la instalación. Estos solo pueden ver su estado y eliminarla.
- La puerta de enlace usa únicamente API documentadas del proveedor, con una clave de API que usted crea para este fin. Nunca usa el inicio de sesión guardado de otra herramienta.

### Suscripciones con un preajuste {#subscriptions}

| Servicio                    | Formatos de API           | Reglas del proveedor                                                                                                                                               |
| --------------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `opencode-go`               | Chat, Responses, Messages | Para las solicitudes habituales de los agentes de programación. La puerta de enlace envía el ID de sesión y el `User-Agent` de su cliente, como exige OpenCode Go. |
| `minimax-m-plan`            | Chat, Responses, Messages | Para uso individual e interactivo en herramientas compatibles con el formato de OpenAI o de Anthropic. No comparta la clave.                                       |
| `kimi-code`, `kimi-code-cn` | Chat, Responses, Messages | Solo para uso interactivo. No cambie el `User-Agent` de su cliente ni dé acceso a otras personas.                                                                  |
| `synthetic`                 | Chat, Messages            | No comparta la cuenta.                                                                                                                                             |
| `stepfun-step-plan`         | Chat, Messages            | Para herramientas y agentes de programación.                                                                                                                       |
| `ollama-cloud`              | Chat, Responses, Messages | No cree varias cuentas para eludir un límite.                                                                                                                      |

No hay preajustes para GLM Coding Plan de Z.AI ni para Coding Plan y Token Plan de Alibaba Cloud. Estos proveedores solo permiten los planes en las herramientas que indican, o no permiten aplicaciones personalizadas.

Un grupo también puede contener una cuenta con pago por token, por ejemplo, `openai` u `openrouter`. De forma predeterminada, la puerta de enlace solo usa una cuenta de este tipo cuando ninguna suscripción puede responder.

## Conectar una cuenta {#connect}

`account connect` por sí solo únicamente necesita el permiso `manage_keys`. La búsqueda del paso 1, la comprobación gratuita, el estado y los demás comandos `account` también necesitan `view`. El alias necesita `manage`, y la clave virtual necesita `manage` y `use`. Antes, [guarde un inicio de sesión](/es/guide/gateway/cli#saved-login).

1. Busque el servicio y lea la política del proveedor en la dirección que aparece en `Policy`:

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. Conecte la cuenta. El comando le pide la declaración, abre la página donde se crea la clave y lee la clave sin mostrarla:

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   El comando añade los proveedores que faltan, guarda la clave una sola vez para todos los formatos de API del servicio y añade la cuenta al grupo. Si falla algún paso, no cambia nada. Después, espera hasta 30 segundos a que termine una comprobación gratuita de la clave.

3. Repita el paso 2 con un `--name` distinto para cada cuenta.
4. Vincule un alias al grupo. Si más adelante conecta otra cuenta, el alias la usa sin que usted tenga que cambiar nada.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. [Conecte un agente de programación](/es/guide/gateway/applications#coding-agents) al alias o [emita una clave virtual](/es/guide/gateway/virtual-keys). Emita la clave usted mismo: una clave que otra persona haya emitido para usted no puede usar las cuentas que le pertenecen.

En la consola, abra **Cuentas** y seleccione **+ Conectar cuenta**. El formulario solo ofrece las suscripciones. Para otros servicios, use la CLI. Para vincular un alias al grupo, seleccione **Grupo de cuentas** en **Enrutar a** del [formulario de alias](/es/guide/gateway/routing#bind).

### Resultado de la comprobación {#result}

| Resultado    | Significado                                                                                                                                                                                                   |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | El proveedor aceptó la clave.                                                                                                                                                                                 |
| `unverified` | La clave está guardada, pero aún no se ha confirmado que el proveedor la acepte. Consulte `account status` más tarde. Sin el permiso `view`, el comando no puede comprobar la clave y muestra este resultado. |
| `rejected`   | La clave está guardada, pero el proveedor la rechazó. [Sustituya la clave](#manage).                                                                                                                          |
| `failed`     | La puerta de enlace no guardó nada. La salida muestra el motivo.                                                                                                                                              |

`--test` envía una solicitud real breve con la cuenta. Puede tener coste y necesita los permisos `view`, `manage` y `use`. Seleccione el modelo con `--test-model`. Si el proveedor rechaza la clave, el resultado es `rejected` y el paso siguiente es `reconnect`.

La salida también muestra los pasos siguientes. `add_models` significa que la puerta de enlace no conoce ningún modelo de la cuenta. Si el proveedor permite `/v1/models`, este paso ofrece `model.sync`. Con otro proveedor, añada cada modelo y su precio con [`model.set`](/es/guide/gateway/providers#models).

### Formas de proporcionar la clave {#key-input}

El comando nunca acepta la clave como argumento, nunca la muestra y nunca la escribe en un archivo. Si usted no indica ninguna opción, el comando usa la primera forma disponible de esta tabla:

| Forma                         | Comportamiento                                                                                                                                                                                                                                                                               |
| ----------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_PROVIDER_KEY` | Lee la clave de la variable de entorno.                                                                                                                                                                                                                                                      |
| Terminal, o `--open`          | Muestra la dirección de la página donde se crea la clave y lee la clave sin mostrarla. `--open` también abre la página.                                                                                                                                                                      |
| `--stdin`                     | Lee una clave desde una tubería, por ejemplo, de un gestor de secretos.                                                                                                                                                                                                                      |
| `--oauth`                     | Solo para `openrouter`: usted aprueba una clave nueva en OpenRouter en lugar de copiar una.                                                                                                                                                                                                  |
| `--local-form`                | Abre en `127.0.0.1` una página donde usted pega la clave. Tiene una dirección aleatoria, acepta un solo envío y se cierra a los 10 minutos. Un agente de IA no puede ver la clave en ella. En Linux, en las versiones posteriores a la 0.7.4, solo su usuario y root pueden abrir la página. |

En la terminal o en la página, usted mismo confirma la declaración sobre la cuenta. Con las demás formas, añada `--own-account`. `--no-browser` muestra una dirección sin abrirla.

En OpenRouter, puede proponer un límite de gasto y una fecha de caducidad para la clave nueva:

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit` y `--key-expiration` solo definen valores para el inicio de sesión de OpenRouter. En las versiones posteriores a la 0.7.3, el comando los rechaza si la clave procede de otro método y no guarda nada.

En un equipo remoto, añada `--no-callback` e introduzca el código que muestra OpenRouter.

### Conectar varias cuentas {#batch}

`--batch` lee de la entrada estándar hasta 64 cuentas de un mismo servicio. Primero comprueba todas las líneas y después conecta cada cuenta por separado.

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

Cada línea es `<name>=<key>` o un objeto JSON:

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

Cree el archivo en un lugar protegido y elimínelo después.

En las versiones posteriores a la 0.7.3, si interrumpe el comando, este no hace más llamadas y muestra cada cuenta restante como `failed` con el código `not_attempted`.

## Cambiar un grupo {#pool}

En la consola, abra **Cuentas** y seleccione **Editar grupo**. Con la CLI, `pool.set` sustituye todo el grupo:

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **Nivel:** La puerta de enlace usa una cuenta de un nivel superior solo cuando ninguna cuenta de un nivel inferior puede responder. Una sesión regresa cuando un nivel inferior vuelve a estar disponible. El valor predeterminado es 0 para una suscripción y 1 para una cuenta con pago por token.
- **Modelos:** Los proveedores pueden usar nombres distintos para un mismo modelo. `Models` asocia el nombre que usan sus rutas con los nombres de los proveedores. Una cuenta usa el primer nombre que ofrece su proveedor.
- **Límites:** Un grupo puede tener 64 cuentas y 256 nombres en `Models`. Un nivel es un número de 0 a 100.

`Strategy` selecciona la cuenta de un nivel para una sesión nueva:

| Estrategia                       | Etiqueta en la consola                      | Cuenta que se usa primero                                                                                                                                   |
| -------------------------------- | ------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `reset_soonest` (predeterminada) | **Primero el restablecimiento más próximo** | La cuenta cuya [ventana de uso](#usage) se restablece antes y todavía tiene uso disponible. Una cuenta con una ventana agotada queda la última de su nivel. |
| `balanced`                       | **Equilibrada**                             | La cuenta que lleva más tiempo sin usarse.                                                                                                                  |
| `ordered`                        | **Orden de la lista**                       | La primera cuenta de la lista.                                                                                                                              |

Para cambiar el orden de la lista en la consola, seleccione **Orden de la lista** en **Editar grupo** y use **Subir** y **Bajar**. Esto requiere la versión 0.10.1 o posterior. Con la CLI, el orden de `Members` es el orden de la lista.

Una [sesión](/es/guide/gateway/routing#sessions) existente permanece en su cuenta mientras esta pueda responder. Las [rutas de respaldo](/es/guide/gateway/routing#fallback) y las [claves bloqueadas](/es/guide/gateway/routing#blocked-keys) funcionan como en las demás rutas. Todos los formatos de API de una cuenta comparten su cuota y su bloqueo.

Una cuenta puede tener varios proveedores, uno por cada URL base del servicio. La puerta de enlace usa el primer proveedor en buen estado que ofrece el modelo y que permiten la clave virtual y los límites. Si este proveedor falla, el siguiente proveedor de la misma cuenta puede responder a la solicitud.

Una ruta con `Pool` también puede tener `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features` y precios. No puede tener `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version` ni `RetentionDays`. Un alias con `LocalOnly` no puede usar un grupo.

Un alias puede contener grupos de varias personas. Cada persona accede solo a su propio grupo. Solo el propietario puede crear o cambiar un grupo. Un administrador puede eliminarlo. Cuando usted [restaura una copia de seguridad](/es/guide/gateway/backup-upgrade#restore), los grupos de otras personas se quedan como están ahora.

## Ver el plan y el uso {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

En la consola, **Cuentas** muestra los mismos datos: las cuentas disponibles, el próximo restablecimiento, el uso de cada ventana y la comparación con la cuota del plan.

| Estado              | Significado                                                                                                                          |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `active`            | La cuenta puede responder a las solicitudes.                                                                                         |
| `waiting_for_reset` | Un límite del proveedor termina a la hora indicada en `Until`.                                                                       |
| `exhausted`         | No queda uso disponible y el proveedor no indicó cuándo se restablece. La puerta de enlace vuelve a intentarlo a la hora de `Until`. |
| `reconnect_needed`  | El proveedor rechazó la clave, la clave caducó o usted debe volver a confirmar la cuenta. [Sustituya la clave](#manage).             |
| `unknown`           | La cuenta aún no se ha usado y no hay ningún informe del proveedor.                                                                  |

### Ventanas oficiales y estimadas {#windows}

Una ventana de uso es un límite del plan para 5 horas, un día, una semana o un mes.

- **Oficial:** En OpenCode Go y MiniMax M Plan, la puerta de enlace usa su clave para leer la API de uso documentada del proveedor. La consulta cada 5 minutos mientras usted usa la cuenta y cada 30 minutos el resto del tiempo. Si el informe indica que no queda uso disponible, la puerta de enlace no usa la cuenta hasta el restablecimiento.
- **Estimada:** En los demás planes, la puerta de enlace suma su uso a precios de catálogo desde el inicio de la ventana y compara el total con `LimitUSD`. No puede ver el uso que usted hace en otras herramientas. Una estimación nunca bloquea una cuenta. Solo cambia el orden en el grupo y puede generar una alerta. Sin `LimitUSD`, se desconoce la parte utilizada.

### Describir el plan {#plan}

La puerta de enlace necesita el plan y una fecha de renovación para comparar la cuota con su uso. Añada `--plan Go --renews 2027-01-15` a `account connect` o cambie el plan más tarde. Esta llamada no necesita ninguna clave:

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search` muestra en `Plans` los planes conocidos de un servicio, con su cuota y sus ventanas. Para otro plan, use `--fee` y, si el ciclo de facturación dura más de un mes, `--cycle-months`.
- Con `credential.set`, también puede introducir `Windows`. Cada ventana tiene un `Kind` (`five_hour`, `daily`, `weekly` o `monthly`), un `Anchor` (`first_use`, `rolling`, `calendar` o `cycle`) y un `LimitUSD` opcional.
- `--key-expires` guarda la fecha de caducidad de la clave de proveedor para una alerta.

El valor a precios de catálogo no es un cargo del proveedor. Un plan sin precio de catálogo, por ejemplo Kimi Code, no muestra ningún valor hasta que usted define los precios con `model.set`.

### Leer los datos con un programa {#data}

`account.usage` devuelve los mismos datos en JSON. Para la cuenta de otra persona, `Details` es `null`. Para el grupo de otra persona, `DepletedAt` es `null` y, en las versiones posteriores a la 0.7.4, `NextReset` también es `null`.

```bash
delino-gateway rpc account.usage --json
```

| Campo                    | Significado                                                                                                                                                                                                                                                                 |
| ------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD`   | Valor de su uso a precios de catálogo desde `Details.Since`. No incluye los cargos que comunica el proveedor. Es `null` si ninguna de las solicitudes tenía un precio de catálogo.                                                                                          |
| `Details.Ratio`          | `ListValueUSD` dividido entre la cuota del plan.                                                                                                                                                                                                                            |
| `Details.ModelListAt`    | Última vez que un proveedor devolvió su lista de modelos para la clave actual. Es `null` si todavía no hubo ninguna lista para esta clave.                                                                                                                                  |
| `DepletedAt` de un grupo | Momento en que ninguna cuenta tendrá uso disponible si usted continúa al mismo ritmo. Es `null` si antes se restablece una ventana de uso o se recupera una cuenta bloqueada, o si faltan datos. Una hora pasada significa que el uso disponible probablemente ya se agotó. |

## Recibir una alerta {#alerts}

Estas reglas registran una alerta cuando la mitad de un grupo no puede responder, cuando el uso disponible se agotará en menos de 24 horas, 7 días antes de que caduque una clave y 3 días antes de una renovación:

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure` sustituye todas las reglas y todas las entradas de estado públicas. Consúltelas primero con `monitor.get` e incluya en la entrada los elementos de `Rules` y `Publish` que ya tiene. Lea las alertas con `monitor.get` o añada un [webhook](/es/guide/gateway/monitoring#alerts). La regla de tipo `credential` también registra una alerta cuando una cuenta necesita una clave nueva.

## Sustituir una clave o eliminar una cuenta {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect` sustituye la clave, pone fin al bloqueo y conserva el grupo y el plan. Admite las mismas [formas de proporcionar la clave](#key-input), excepto `--batch`. En la consola, seleccione **Volver a conectar**.
- `remove` elimina la clave de la puerta de enlace y la cuenta de sus grupos. La clave sigue siendo válida en el proveedor, así que elimínela también allí.
- Después de recuperar la contraseña, la puerta de enlace le pide que vuelva a confirmar cada cuenta. Use `reconnect` con `--own-account`.

## Pasos siguientes

- [Conectar un agente de programación](/es/guide/gateway/applications#coding-agents) explica cómo usar el alias en Claude Code, Codex u OpenCode.
- [Operar con un agente de IA](/es/guide/gateway/ai-agents) explica cómo dejar que un agente conecte cuentas sin ver las claves.
- [Solución de problemas](/es/guide/gateway/troubleshooting#denied) explica por qué una cuenta o un grupo no respondió a una solicitud.
