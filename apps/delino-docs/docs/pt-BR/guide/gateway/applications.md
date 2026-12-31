# Conectar um aplicativo

Um aplicativo precisa de três valores: o endereço do gateway, uma chave virtual e o nome de um alias. A maioria dos SDKs não exige nenhuma outra alteração.

## Valores para cada SDK {#values}

| SDK                       | URL base                         | Chave                           | Modelo        |
| ------------------------- | -------------------------------- | ------------------------------- | ------------- |
| OpenAI e SDKs compatíveis | `https://gateway.example.org/v1` | Chave virtual como chave de API | Nome do alias |
| Anthropic                 | `https://gateway.example.org`    | Chave virtual como chave de API | Nome do alias |
| Google Gen AI             | `https://gateway.example.org`    | Chave virtual como chave de API | Nome do alias |

A solicitação deve usar o formato nativo do provedor por trás do alias. O gateway não converte formatos. Para o SDK da Anthropic, use um alias com rotas para um provedor que permita `/v1/messages`. Para o SDK do Google, use um alias com rotas para um provedor que permita as operações do Gemini.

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

Os métodos de `client.beta` funcionam para mensagens e para a contagem de tokens. O gateway encaminha o parâmetro de consulta `beta=true` desses métodos e os cabeçalhos `Anthropic-Version` e `Anthropic-Beta`. A versão 0.3.0 e as anteriores recusam `beta=true` com o status 400.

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

## Conectar um agente de programação {#coding-agents}

`delino-gateway setup` configura o Claude Code, o Codex ou o OpenCode 2 para um alias. Ele funciona no Linux e no macOS e exige uma versão posterior à 0.3.0. As versões publicadas contêm apenas executáveis para Linux, portanto, no macOS, [compile o comando a partir do código-fonte](/pt-BR/guide/gateway/installation#build).

1. Prepare o alias. O provedor dele deve permitir a operação do cliente, e as rotas precisam dos recursos `streaming`, `tools` e `reasoning`:

   | Cliente     | Argumento     | Operação               | Arquivo alterado                    |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [Salve um login](/pt-BR/guide/gateway/cli#saved-login). Depois, confira as alterações e aplique-as:

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. Reinicie as sessões do cliente que estiverem em execução.

O comando altera somente as configurações do seu usuário e mantém as outras configurações e um backup. `--issue-key` emite uma chave virtual com o nome do cliente e do computador e a grava em um arquivo privado que só você pode ler. Para usar uma chave que você já tem, defina `DELINO_GATEWAY_KEY` ou envie a chave ao comando por um pipe.

| Opção                | Significado                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | Alias para todo o trabalho do cliente, inclusive em segundo plano.                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `--context <tokens>` | Tamanho do contexto do alias. Sem essa opção, o cliente usa o próprio valor para um modelo desconhecido. O Claude Code usa um milhão de tokens.                                                                                                                                                                                                                                                                                                                                                                |
| `--issue-key`        | Emite uma chave virtual com o seu login. Se você repetir o comando, ele manterá a chave já emitida. Nas versões posteriores à 0.7.4, o comando se recusa a reutilizar a chave em outro espaço de trabalho: execute `--undo`, revogue a chave antiga e configure novamente. Na versão 0.9.0 e posteriores, o comando também se recusa a reutilizar uma chave sem espaço de trabalho registrado, como uma emitida pela versão 0.7.4 ou anterior. Siga os mesmos passos. Precisa das permissões `manage` e `use`. |
| `--cloud`            | Usa o [Gateway Cloud](/pt-BR/guide/gateway/cloud) e o login dele.                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `--url <url>`        | Endereço do gateway. Com `--issue-key`, o padrão é o servidor do seu login salvo.                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `--dry-run`          | Mostra as alterações sem gravar nenhum arquivo nem emitir nenhuma chave.                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `--undo`             | Restaura as configurações anteriores. Uma configuração que você alterou depois é mantida.                                                                                                                                                                                                                                                                                                                                                                                                                      |

Para desfazer as alterações:

```bash
delino-gateway setup claude-code --undo
```

- A chave virtual continua funcionando depois de `--undo`. O comando mostra o ID dela para que você possa [revogá-la](/pt-BR/guide/gateway/virtual-keys).
- Respostas longas precisam de um [limite de tempo](/pt-BR/guide/gateway/inference-api#limits) maior. Defina `TimeoutSeconds` no espaço de trabalho e em cada rota, por exemplo, como `1800`.
- O Claude Code usa o raciocínio adaptativo (adaptive thinking). Selecione um modelo compatível com ele.
- Não ative a descoberta de modelos de um cliente, porque `GET /v1/models` não lista os aliases. O Codex solicita essa lista por conta própria e continua quando o gateway recusa a solicitação.
- O comando não altera um diretório de configuração que esteja em um repositório Git. Se uma variável do seu terminal tiver prioridade sobre as configurações, por exemplo, `ANTHROPIC_AUTH_TOKEN`, a saída mostrará o nome dela.

Para que o agente também gerencie o gateway, consulte [Operar com um agente de IA](/pt-BR/guide/gateway/ai-agents).

## Streaming

Use o recurso de streaming do SDK. Duas condições se aplicam:

- O provedor deve permitir a operação.
- A rota deve ter o [recurso](/pt-BR/guide/gateway/routing#route-fields) `streaming`. Sem ele, a solicitação recebe o status 422 com o código `no_eligible_route`.

A mesma regra se aplica a `tools`, `structured_outputs`, `images` e `reasoning`.

Se a conexão cair durante o streaming, o gateway não retoma a transmissão nem envia a solicitação a outro provedor.

## Novas tentativas {#retries}

Muitos SDKs reenviam solicitações que falham. O gateway já tenta as outras rotas, portanto, novas tentativas podem multiplicar a carga e o custo. Desative as novas tentativas automáticas do SDK, como nos exemplos, e use a resposta para decidir:

- Leia `X-Delino-Gateway-Retryable`. Se o valor for `true`, você poderá reenviar a solicitação. Se a resposta tiver um cabeçalho `Retry-After`, aguarde o tempo indicado.
- Se o valor for `false`, não reenvie a solicitação. No caso do código `uncertain`, é possível que o provedor já tenha executado a tarefa.

Se precisar garantir que uma solicitação seja executada apenas uma vez, envie um [`Idempotency-Key`](/pt-BR/guide/gateway/inference-api#idempotency).

## Guarde o ID da solicitação

Cada resposta tem um cabeçalho `X-Request-ID`. Registre-o no log do seu aplicativo. Ele identifica a solicitação em **Requisições** no console e em `request.get`.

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

1. Abra **Requisições** e, em seguida, a aba **Playground**.
2. Cole o token de uma chave virtual. Insira os aliases e a entrada.
3. Selecione **Autorizo estas chamadas e cobranças** e, em seguida, **Comparar modelos**.

**Aviso:** o Playground envia solicitações reais. O provedor cobra por elas.

## Próximas etapas

- A [API de inferência](/pt-BR/guide/gateway/inference-api) lista as operações, os cabeçalhos e os códigos de erro.
- [Solução de problemas](/pt-BR/guide/gateway/troubleshooting) ajuda com solicitações recusadas.
