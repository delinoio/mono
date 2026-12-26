# Ejecuciones de agentes

Una ejecución agrupa las solicitudes que hace un agente al ejecutarse una vez. Usted puede limitarla, ver sus solicitudes y llamadas a herramientas en una sola traza y detenerla junto con sus ejecuciones secundarias.

La puerta de enlace no inicia ni detiene el proceso de un agente. Solo controla las solicitudes al modelo de la ejecución.

## Iniciar una ejecución

En la consola, abra **Ejecuciones de agentes** y seleccione **+ Iniciar ejecución**. Con la CLI:

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| Campo                            | Significado                                                                                                      |
| -------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `KeyID`                          | Clave virtual de la ejecución. Usted debe ser el propietario de la clave o tener el permiso `manage`.            |
| `ParentID`                       | La ejecución que inició esta ejecución. El uso también cuenta para los límites de las ejecuciones superiores.    |
| `Runtime`                        | Nombre de un [webhook](/es/guide/gateway/settings#webhooks) registrado que recibe una notificación de detención. |
| `Requests`, `Tokens`, `MicroUSD` | Límites de la ejecución. Un valor de cero o un campo omitido indica que no hay límite.                           |

Necesita el permiso `use`.

## Enviar solicitudes en la ejecución

Envíe el ID de la ejecución en el encabezado `X-Delino-Gateway-Run` de cada solicitud:

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Una solicitud sin el encabezado no pertenece a la ejecución. Para que un agente solo pueda trabajar dentro de su ejecución, proporciónele una [clave efímera](/es/guide/gateway/virtual-keys#ephemeral) con el `RunID`:

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

Esta clave solo funciona con el encabezado de su ejecución. Sin el encabezado, la solicitud recibe el código de estado 401.

## Registrar llamadas a herramientas

La puerta de enlace ve las llamadas a herramientas que propone un modelo, pero no si llegan a ejecutarse. El programa que ejecuta las herramientas puede informar del resultado de cada llamada:

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID` es el `X-Request-ID` de una solicitud de la ejecución.
- `Outcome` puede ser `success`, `failed` o `blocked`. En el caso de `blocked`, envíe también la `Rule` que bloqueó la llamada.
- Solo puede registrar un mismo ID de llamada una vez por solicitud.
- No envíe argumentos ni resultados. La puerta de enlace no tiene campos para ellos.

## Ver la traza

Seleccione una ejecución en **Ejecuciones de agentes**. La traza muestra el árbol de ejecuciones, la cronología de las solicitudes, los intentos y las rutas de respaldo, así como las llamadas a herramientas registradas. Con la CLI, use `run.list` y `run.get` con el `RunID`. El resultado también contiene el uso de la ejecución y de sus ejecuciones secundarias.

## Detener una ejecución {#stop}

1. En la traza, seleccione **Detener ejecución**. Con la CLI, necesita el permiso `manage`:

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. La puerta de enlace detiene la ejecución y todas sus ejecuciones secundarias. Rechaza las solicitudes nuevas con el código de estado 401, elimina las solicitudes en espera, cancela las solicitudes activas y revoca las claves efímeras de las ejecuciones. Envía una notificación `run.stop` a cada entorno de ejecución registrado.
3. Asegúrese de que el proceso del agente haya finalizado. La puerta de enlace no puede comprobarlo.
4. Seleccione **Confirmar finalización** o use `run.confirm`. La ejecución mostrará entonces **Finalización confirmada**.

No puede volver a iniciar una ejecución detenida. Si `NotificationFailures` en el resultado contiene una ejecución, su webhook no está registrado y usted debe detener el entorno de ejecución manualmente. Una solicitud cancelada puede generar costes de todas formas. Consulte [Liquidar una solicitud de coste incierto](/es/guide/gateway/usage#settle).

## Próximos pasos

- [Uso y costes](/es/guide/gateway/usage) explica cómo agrupar los costes por ejecución.
- [Solicitudes y supervisión](/es/guide/gateway/monitoring) describe los webhooks.
- [Operar con un agente de IA](/es/guide/gateway/ai-agents) explica cómo dejar que un agente administre la propia puerta de enlace.
