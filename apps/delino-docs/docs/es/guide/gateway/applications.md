# Conectar una aplicación

Una aplicación necesita tres valores: la dirección de la puerta de enlace, una clave virtual y el nombre de un alias. La mayoría de los SDK no requieren ningún otro cambio.

## Valores para cada SDK {#values}

| SDK                      | URL base                         | Clave                           | Modelo           |
| ------------------------ | -------------------------------- | ------------------------------- | ---------------- |
| OpenAI y SDK compatibles | `https://gateway.example.org/v1` | Clave virtual como clave de API | Nombre del alias |
| Anthropic                | `https://gateway.example.org`    | Clave virtual como clave de API | Nombre del alias |
| Google Gen AI            | `https://gateway.example.org`    | Clave virtual como clave de API | Nombre del alias |

El formato de la solicitud debe ser el formato nativo del proveedor al que apunta el alias. La puerta de enlace no convierte formatos. Para el SDK de Anthropic, usa un alias con rutas a un proveedor que admita `/v1/messages`. Para el SDK de Google, usa un alias con rutas a un proveedor que admita las operaciones de Gemini.

Guarda la clave virtual en tu gestor de secretos y proporciónala como variable de entorno. No la incluyas en el código de una aplicación web o móvil.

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

Los métodos de `client.beta` no funcionan. Añaden el parámetro de consulta `beta=true` y la puerta de enlace lo rechaza con el código de estado 400. La puerta de enlace reenvía los encabezados `Anthropic-Version` y `Anthropic-Beta`.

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

## Transmisión en continuo

Usa la función de transmisión en continuo del SDK. Se deben cumplir dos condiciones:

- El proveedor debe admitir la operación.
- La ruta debe tener la [funcionalidad](/es/guide/gateway/routing#route-fields) `streaming`. Sin ella, la solicitud recibe el estado 422 con el código `no_eligible_route`.

La misma regla se aplica a `tools`, `structured_outputs`, `images` y `reasoning`.

Si se interrumpe la conexión durante una transmisión, la puerta de enlace no la reanuda ni envía la solicitud a otro proveedor.

## Reintentos {#retries}

Muchos SDK vuelven a enviar las solicitudes fallidas. La puerta de enlace ya prueba las demás rutas, por lo que los reintentos adicionales pueden multiplicar la carga y el coste. Desactiva los reintentos automáticos del SDK, como en los ejemplos, y decide en función de la respuesta:

- Lee `X-Delino-Gateway-Retryable`. Si su valor es `true`, puedes volver a enviar la solicitud. Si la respuesta incluye un encabezado `Retry-After`, espera el tiempo indicado.
- Si el valor es `false`, no vuelvas a enviar la solicitud. Si recibes el código `uncertain`, es posible que el proveedor ya haya realizado el trabajo.

Si necesitas asegurarte de que una solicitud se ejecute una sola vez, envía un encabezado [`Idempotency-Key`](/es/guide/gateway/inference-api#idempotency).

## Guardar el ID de la solicitud

Cada respuesta incluye un encabezado `X-Request-ID`. Guárdalo en el registro de tu aplicación. Permite identificar la solicitud en **Solicitudes** en la consola y en `request.get`.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Añadir etiquetas de costes {#labels}

Envía un objeto JSON con valores de texto en `X-Delino-Gateway-Tags`. Después podrás [agrupar los costes](/es/guide/gateway/usage#group) por cada etiqueta.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

La puerta de enlace almacena las etiquetas junto con los datos de uso. No incluyas datos personales ni secretos en ellas.

## Comparar modelos en el Playground {#playground}

El Playground envía una misma entrada a un máximo de 16 alias y muestra las respuestas, la latencia, los tokens y el coste.

1. Abre **Solicitudes** y, a continuación, la pestaña **Playground**.
2. Pega el token de una clave virtual. Introduce los alias y la entrada.
3. Selecciona **Autorizo estas llamadas y los cargos correspondientes** y, a continuación, **Comparar modelos**.

**Advertencia:** El Playground envía solicitudes reales. El proveedor cobra por ellas.

## Próximos pasos

- La [API de inferencia](/es/guide/gateway/inference-api) enumera las operaciones, los encabezados y los códigos de error.
- La sección [Solución de problemas](/es/guide/gateway/troubleshooting) te ayuda a resolver los problemas con las solicitudes rechazadas.
