# Conectar una aplicación

Una aplicación necesita tres valores: la dirección de la puerta de enlace, una clave virtual y el nombre de un alias. La mayoría de los SDK no requieren ningún otro cambio.

## Valores para cada SDK {#values}

| SDK                      | URL base                         | Clave                           | Modelo           |
| ------------------------ | -------------------------------- | ------------------------------- | ---------------- |
| OpenAI y SDK compatibles | `https://gateway.example.org/v1` | Clave virtual como clave de API | Nombre del alias |
| Anthropic                | `https://gateway.example.org`    | Clave virtual como clave de API | Nombre del alias |
| Google Gen AI            | `https://gateway.example.org`    | Clave virtual como clave de API | Nombre del alias |

La solicitud debe usar el formato nativo del proveedor al que apunta el alias. La puerta de enlace no convierte formatos. Para el SDK de Anthropic, use un alias con rutas a un proveedor que admita `/v1/messages`. Para el SDK de Google, use un alias con rutas a un proveedor que admita las operaciones de Gemini.

Guarde la clave virtual en su gestor de secretos y proporciónela como variable de entorno. No la incluya en el código de una aplicación de navegador o móvil.

## SDK de OpenAI

Python:

```python
import os

from openai import OpenAI

client = OpenAI(
    base_url="https://gateway.example.org/v1",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)
```

TypeScript:

```ts
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://gateway.example.org/v1",
  apiKey: process.env.GATEWAY_KEY,
  maxRetries: 0,
});
const response = await client.chat.completions.create({
  model: "coding",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(response.choices[0].message.content);
```

Los SDK de OpenAI también leen las variables de entorno `OPENAI_BASE_URL` y `OPENAI_API_KEY`. La consola muestra estos valores en la página **Resumen**.

## SDK de Anthropic

```python
import os

import anthropic

client = anthropic.Anthropic(
    base_url="https://gateway.example.org",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
message = client.messages.create(
    model="writer",
    max_tokens=256,
    messages=[{"role": "user", "content": "Hello"}],
)
print(message.content[0].text)
```

Los métodos de `client.beta` funcionan para los mensajes y para el recuento de tokens. La puerta de enlace reenvía su parámetro de consulta `beta=true` y los encabezados `Anthropic-Version` y `Anthropic-Beta`. La versión 0.3.0 y las anteriores rechazan `beta=true` con el código de estado 400.

## SDK de Google Gen AI

```python
import os

from google import genai

client = genai.Client(
    api_key=os.environ["GATEWAY_KEY"],
    http_options={"base_url": "https://gateway.example.org"},
)
response = client.models.generate_content(model="gemini", contents="Hello")
print(response.text)
```

## Conectar un agente de programación {#coding-agents}

`delino-gateway setup` configura Claude Code, Codex u OpenCode 2 para un alias. Funciona en Linux y macOS y requiere una versión posterior a la 0.3.0. Las versiones publicadas solo contienen ejecutables para Linux, así que en macOS debe [compilar el comando a partir del código fuente](/es/guide/gateway/installation#build).

1. Prepare el alias. Su proveedor debe permitir la operación del cliente y sus rutas necesitan las características `streaming`, `tools` y `reasoning`:

   | Cliente     | Argumento     | Operación              | Archivo que cambia                  |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [Guarde un inicio de sesión](/es/guide/gateway/cli#saved-login). Después, revise los cambios y aplíquelos:

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. Reinicie las sesiones del cliente que estén en ejecución.

El comando solo cambia los ajustes de su usuario y conserva los demás ajustes y una copia de seguridad. `--issue-key` emite una clave virtual con el nombre del cliente y del equipo, y la escribe en un archivo privado que solo usted puede leer. Para usar una clave que ya tiene, defina `DELINO_GATEWAY_KEY` o pase la clave al comando mediante una tubería.

| Opción               | Significado                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| -------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | Alias para todo el trabajo del cliente, incluido el que hace en segundo plano.                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `--context <tokens>` | Tamaño del contexto del alias. Sin esta opción, el cliente usa su propio valor para un modelo desconocido. Claude Code usa un millón de tokens.                                                                                                                                                                                                                                                                                                                                                                               |
| `--issue-key`        | Emite una clave virtual con su inicio de sesión. Si repite el comando, se conserva la clave emitida. En las versiones posteriores a la 0.7.4, el comando se niega a reutilizar la clave para otro espacio de trabajo: ejecute `--undo`, revoque la clave anterior y vuelva a hacer la configuración. En la versión 0.9.0 y posteriores, tampoco reutiliza una clave sin un espacio de trabajo registrado, como las que emitió la versión 0.7.4 o una anterior. Siga los mismos pasos. Necesita los permisos `manage` y `use`. |
| `--cloud`            | Usa [Gateway Cloud](/es/guide/gateway/cloud) y su inicio de sesión.                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `--url <url>`        | Dirección de la puerta de enlace. Con `--issue-key`, el valor predeterminado es el servidor de su inicio de sesión guardado.                                                                                                                                                                                                                                                                                                                                                                                                  |
| `--dry-run`          | Muestra los cambios sin escribir ningún archivo ni emitir ninguna clave.                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `--undo`             | Restaura los ajustes anteriores. Los ajustes que usted haya cambiado después se conservan.                                                                                                                                                                                                                                                                                                                                                                                                                                    |

Para deshacer los cambios:

```bash
delino-gateway setup claude-code --undo
```

- La clave virtual sigue funcionando después de `--undo`. El comando muestra su ID para que usted pueda [revocarla](/es/guide/gateway/virtual-keys).
- Las respuestas largas necesitan un [límite de tiempo](/es/guide/gateway/inference-api#limits) mayor. Defina `TimeoutSeconds` en el espacio de trabajo y en cada ruta, por ejemplo, con el valor `1800`.
- Claude Code usa el pensamiento adaptativo (adaptive thinking). Seleccione un modelo compatible.
- No active la detección de modelos de un cliente, porque `GET /v1/models` no enumera los alias. Codex solicita esta lista por su cuenta y continúa cuando la puerta de enlace rechaza la solicitud.
- El comando no cambia un directorio de configuración que esté dentro de un repositorio de Git. Si una variable de su terminal tiene prioridad sobre los ajustes, por ejemplo `ANTHROPIC_AUTH_TOKEN`, la salida la menciona.

Para que el agente también administre la puerta de enlace, consulte [Operar con un agente de IA](/es/guide/gateway/ai-agents).

## Transmisión en continuo

Use la función de transmisión en continuo del SDK. Se deben cumplir dos condiciones:

- El proveedor debe admitir la operación.
- La ruta debe tener la [característica](/es/guide/gateway/routing#route-fields) `streaming`. Sin ella, la solicitud recibe el estado 422 con el código `no_eligible_route`.

La misma regla se aplica a `tools`, `structured_outputs`, `images` y `reasoning`.

Si se interrumpe la conexión durante una transmisión, la puerta de enlace no la reanuda ni envía la solicitud a otro proveedor.

## Reintentos {#retries}

Muchos SDK vuelven a enviar las solicitudes fallidas. La puerta de enlace ya prueba las demás rutas, por lo que los reintentos adicionales pueden multiplicar la carga y el coste. Desactive los reintentos automáticos del SDK, como en los ejemplos, y use la respuesta para decidir:

- Lea `X-Delino-Gateway-Retryable`. Si su valor es `true`, puede volver a enviar la solicitud. Si la respuesta incluye un encabezado `Retry-After`, espere el tiempo indicado.
- Si el valor es `false`, no vuelva a enviar la solicitud. Si recibe el código `uncertain`, es posible que el proveedor ya haya realizado el trabajo.

Si necesita asegurarse de que una solicitud se ejecute una sola vez, envíe un encabezado [`Idempotency-Key`](/es/guide/gateway/inference-api#idempotency).

## Guardar el ID de la solicitud

Cada respuesta incluye un encabezado `X-Request-ID`. Guárdelo en el registro de su aplicación. Con él puede localizar la solicitud en **Solicitudes**, en la consola, y en `request.get`.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Añadir etiquetas de costes {#labels}

Envíe un objeto JSON con valores de texto en `X-Delino-Gateway-Tags`. Después podrá [agrupar los costes](/es/guide/gateway/usage#group) por cada etiqueta.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

La puerta de enlace almacena las etiquetas junto con los datos de uso. No incluya datos personales ni secretos en ellas.

## Comparar modelos en el Playground {#playground}

El Playground envía una misma entrada a un máximo de 16 alias y muestra las respuestas, la latencia, los tokens y el coste.

1. Abra **Solicitudes** y, a continuación, la pestaña **Playground**.
2. Pegue el token de una clave virtual. Introduzca los alias y la entrada.
3. Seleccione **Autorizo estas llamadas y cargos** y, a continuación, **Comparar modelos**.

**Advertencia:** El Playground envía solicitudes reales. El proveedor cobra por ellas.

## Próximos pasos

- La [API de inferencia](/es/guide/gateway/inference-api) enumera las operaciones, los encabezados y los códigos de error.
- [Solución de problemas](/es/guide/gateway/troubleshooting) le ayuda con las solicitudes rechazadas.
