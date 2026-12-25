# Conectar um aplicativo

Um aplicativo precisa de três valores: o endereço do gateway, uma chave virtual e o nome de um alias. A maioria dos SDKs não exige nenhuma outra alteração.

## Valores para cada SDK {#values}

| SDK                       | URL base                         | Chave                           | Modelo        |
| ------------------------- | -------------------------------- | ------------------------------- | ------------- |
| OpenAI e SDKs compatíveis | `https://gateway.example.org/v1` | Chave virtual como chave de API | Nome do alias |
| Anthropic                 | `https://gateway.example.org`    | Chave virtual como chave de API | Nome do alias |
| Google Gen AI             | `https://gateway.example.org`    | Chave virtual como chave de API | Nome do alias |

O formato da solicitação deve ser o formato nativo do provedor por trás do alias. O gateway não converte formatos. Para o SDK da Anthropic, use um alias com rotas para um provedor que permita `/v1/messages`. Para o SDK do Google, use um alias com rotas para um provedor que permita as operações do Gemini.

Mantenha a chave virtual no seu gerenciador de segredos e forneça-a como variável de ambiente. Não a inclua no código de um aplicativo para navegador ou dispositivo móvel.

## SDK da OpenAI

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

Os SDKs da OpenAI também leem as variáveis de ambiente `OPENAI_BASE_URL` e `OPENAI_API_KEY`. O console mostra esses valores na página **Visão geral**.

## SDK da Anthropic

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

Os métodos de `client.beta` não funcionam. Eles adicionam o parâmetro de consulta `beta=true`, e o gateway recusa a solicitação com o status 400. O gateway encaminha os cabeçalhos `Anthropic-Version` e `Anthropic-Beta`.

## SDK do Google Gen AI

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

## Streaming

Use a função de streaming do SDK. Duas condições se aplicam:

- O provedor deve permitir a operação.
- A rota deve ter o [recurso](/pt-BR/guide/gateway/routing#route-fields) `streaming`. Sem ele, a solicitação recebe o status 422 com o código `no_eligible_route`.

A mesma regra se aplica a `tools`, `structured_outputs`, `images` e `reasoning`.

Se a conexão cair durante o streaming, o gateway não retoma a transmissão nem envia a solicitação a outro provedor.

## Novas tentativas {#retries}

Muitos SDKs reenviam solicitações que falham. O gateway já tenta as outras rotas, portanto, novas tentativas podem multiplicar a carga e o custo. Desative as novas tentativas automáticas do SDK, como nos exemplos, e decida o que fazer com base na resposta:

- Leia `X-Delino-Gateway-Retryable`. Se o valor for `true`, você poderá reenviar a solicitação. Se a resposta tiver um cabeçalho `Retry-After`, aguarde o tempo indicado.
- Se o valor for `false`, não reenvie a solicitação. No caso do código `uncertain`, é possível que o provedor já tenha executado a tarefa.

Se precisar garantir que uma solicitação seja executada apenas uma vez, envie um [`Idempotency-Key`](/pt-BR/guide/gateway/inference-api#idempotency).

## Guarde o ID da solicitação

Cada resposta tem um cabeçalho `X-Request-ID`. Registre-o no log do seu aplicativo. Ele identifica a solicitação em **Solicitações** no console e em `request.get`.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Adicionar rótulos de custo {#labels}

Envie um objeto JSON com valores de texto em `X-Delino-Gateway-Tags`. Assim, você poderá [agrupar os custos](/pt-BR/guide/gateway/usage#group) por rótulo.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

O gateway armazena os rótulos junto com os dados de uso. Não inclua dados pessoais nem segredos nos rótulos.

## Comparar modelos no Playground {#playground}

O Playground envia uma mesma entrada para até 16 aliases e mostra as respostas, a latência, os tokens e o custo.

1. Abra **Solicitações** e, em seguida, a aba **Playground**.
2. Cole o token de uma chave virtual. Insira os aliases e a entrada.
3. Selecione **Autorizo estas chamadas e cobranças** e, em seguida, **Comparar modelos**.

**Aviso:** o Playground envia solicitações reais. O provedor cobra por elas.

## Próximas etapas

- A [API de inferência](/pt-BR/guide/gateway/inference-api) lista as operações, os cabeçalhos e os códigos de erro.
- A seção [Solução de problemas](/pt-BR/guide/gateway/troubleshooting) ajuda a resolver problemas com solicitações recusadas.
