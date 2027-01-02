# API de inferência

O gateway aceita as APIs HTTP nativas dos provedores em seu próprio endereço. Esta página lista as operações, os cabeçalhos, os códigos de status e os limites.

## Autenticação

Envie uma única chave virtual, em um destes locais:

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`, para clientes da Anthropic
- `X-Goog-Api-Key: <virtual-key>`, para clientes do Gemini

Uma solicitação com duas credenciais diferentes recebe o status 401. Nas versões posteriores à 0.3.0, a mesma chave pode estar em dois cabeçalhos. O gateway também aceita o parâmetro de consulta `key` dos clientes do Gemini. Não o use, pois os proxies podem registrar URLs em seus logs. O parâmetro é removido antes que a solicitação seja enviada ao provedor.

## Operações {#operations}

O provedor deve permitir a operação em `Operations`. Use os caminhos desta tabela. Por padrão, um provedor real permite apenas `/v1/chat/completions`.

| Grupo                 | Método e caminho                                                                                                              |
| --------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Texto da OpenAI       | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| Respostas armazenadas | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| Modelos               | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic             | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini                | `POST /v1/models/{model}:<method>` e `POST /v1beta/models/{model}:<method>`                                                   |
| Imagens               | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| Áudio                 | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime              | WebSocket em `GET /v1/realtime?model=<alias>`                                                                                 |
| Arquivos              | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| Lotes                 | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| Vídeo do OpenRouter   | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| Outros                | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

Os métodos do Gemini são `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents` e `predict`.

O gateway encaminha a solicitação em seu formato nativo. Consulte a documentação do provedor para verificar se ele oferece suporte à operação. O gateway reconhece os campos de nível superior de cada formato. Ele rejeita campos desconhecidos, parâmetros de consulta desconhecidos e campos duplicados com o status 400. Por isso, um recurso muito recente do provedor pode não funcionar. Nas operações da Anthropic, ele aceita o parâmetro de consulta `beta=true`. Nas operações do Gemini, ele aceita apenas `json`, `json;enum-encoding=int` e `sse` para os parâmetros de consulta `alt` e `$alt`, e rejeita `proto`, `media` e outros valores com HTTP 400 `invalid_request`.

## Níveis de serviço {#service-tiers}

Você pode omitir `service_tier` ou definir o valor como `null` em `/v1/chat/completions`, `/v1/responses` e `/v1/messages`. Chat Completions e Responses também aceitam `auto`, `default`, `flex` e `on_demand`. Messages também aceita `auto` e `standard_only`. O gateway encaminha os valores aceitos sem alterações.

O gateway não pode aplicar uma tarifa específica para um nível de serviço. Outros valores, como `fast` e `priority`, resultam em HTTP 400 `invalid_request` antes que a solicitação chegue ao provedor. Desative o modo rápido se o seu cliente enviar um desses valores. Se você deixar o provedor escolher o nível de serviço, verifique se o nível padrão da conta do provedor corresponde às tarifas da rota.

## Selecionar o modelo {#model}

- Envie o alias no campo `model`. No Gemini, o alias fica na URL: `/v1beta/models/<alias>:generateContent`.
- Se o espaço de trabalho tiver um `DefaultAlias`, estes caminhos funcionarão sem especificar um modelo: `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` e `/v1/audio/speech`. Sem um alias padrão, a solicitação recebe o status 400.
- As operações que não especificam um modelo, como `GET /v1/models`, arquivos e lotes, usam as rotas do alias padrão. Defina um `DefaultAlias` na [configuração do espaço de trabalho](/pt-BR/guide/gateway/configuration#settings) antes de usá-las.
- `GET /v1/models` retorna a lista de modelos do provedor associado ao alias padrão. Não lista os aliases.

Se o corpo de uma solicitação do Gemini repetir o modelo, o valor deverá ser `models/<alias>`. O gateway permite esse campo apenas em `embedContent`, nos itens de `batchEmbedContents` e em `generateContentRequest` de `countTokens`.

## Cabeçalhos da solicitação {#request-headers}

| Cabeçalho                   | Significado                                                                                                                               |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | Executa uma solicitação lógica apenas uma vez. Consulte [Idempotência](#idempotency).                                                     |
| `X-Delino-Gateway-Session`  | ID da sessão. O gateway dá preferência à chave de provedor que atendeu a [sessão](/pt-BR/guide/gateway/routing#sessions) pela última vez. |
| `X-Delino-Gateway-Task`     | Nome da tarefa para as [regras de roteamento](/pt-BR/guide/gateway/routing#rules).                                                        |
| `X-Delino-Gateway-Tags`     | Objeto JSON com rótulos de texto para os dados de uso, de até 4096 bytes.                                                                 |
| `X-Delino-Gateway-Customer` | ID do cliente. A política da chave deve ter [`TrustedCustomer`](/pt-BR/guide/gateway/policies#customers).                                 |
| `X-Delino-Gateway-Priority` | Classe de prioridade para a [fila](/pt-BR/guide/gateway/policies#queue).                                                                  |
| `X-Delino-Gateway-Run`      | [ID da execução](/pt-BR/guide/gateway/agent-runs).                                                                                        |

O gateway envia ao provedor apenas `Accept`, `Range`, `Content-Type`, `Anthropic-Version`, `Anthropic-Beta` e `OpenAI-Beta`, além de sua própria credencial. Ele remove os cookies e todos os outros cabeçalhos. Dois [campos do provedor](/pt-BR/guide/gateway/providers#fields) são uma exceção: `SessionHeader` envia um pseudônimo da sessão, e `ForwardUserAgent` envia o `User-Agent` do cliente.

## Cabeçalhos da resposta

| Cabeçalho                    | Significado                                                                                             |
| ---------------------------- | ------------------------------------------------------------------------------------------------------- |
| `X-Request-ID`               | ID da solicitação no gateway.                                                                           |
| `X-Delino-Gateway-Code`      | Código de erro. Presente apenas em caso de erro do gateway.                                             |
| `X-Delino-Gateway-Retryable` | `true` se a mesma solicitação puder ter êxito mais tarde sem risco de duplicar o trabalho.              |
| `X-Delino-Gateway-Cache`     | `hit` se a resposta vier do cache de resultados.                                                        |
| `Retry-After`                | Segundos até que a primeira rota volte a ficar disponível, ou o tempo de espera indicado pelo provedor. |

Os demais cabeçalhos do provedor não são encaminhados.

## Erros {#errors}

O corpo de um erro segue o formato da API que você chamou. Nos caminhos da OpenAI, `error.code` é o código do gateway. Nos outros formatos, consulte `X-Delino-Gateway-Code`. O gateway não encaminha o texto do erro do provedor, pois ele pode conter partes da solicitação.

```json
{
  "error": {
    "code": "no_eligible_route",
    "message": "Unprocessable Entity",
    "param": null,
    "type": "no_eligible_route"
  }
}
```

| Status             | Código                        | Permite nova tentativa | Causa                                                                                                                                                                                                                                                           |
| ------------------ | ----------------------------- | ---------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400                | `invalid_request`             | Não                    | Caminho, campo ou parâmetro de consulta desconhecido, JSON inválido ou ausência de modelo e de alias padrão.                                                                                                                                                    |
| 401                | `authentication`              | Não                    | Chave virtual ausente, desconhecida, expirada ou revogada, ou execução incorreta ou interrompida. No Gateway Cloud, uma falha na autenticação da chave retorna 401 `invalid_api_key` (e 503 `unavailable` se a consulta ao diretório ou ao faturamento falhar). |
| 402                | `budget_exhausted`            | Não                    | O orçamento, o limite de solicitações ou o limite de tokens foi esgotado.                                                                                                                                                                                       |
| 403                | `permission_denied`           | Não                    | Uma regra de conteúdo ou de ferramentas bloqueou a solicitação, o proprietário da chave perdeu o acesso ou o cabeçalho não é permitido.                                                                                                                         |
| 403                | `policy_denied`               | Não                    | Uma regra de conteúdo ou de ferramentas bloqueou a resposta.                                                                                                                                                                                                    |
| 404                | `resource_unavailable`        | Não                    | O arquivo, lote, vídeo ou resposta é desconhecido, expirou ou pertence a outra chave.                                                                                                                                                                           |
| 409                | `idempotency_conflict`        | Não                    | A `Idempotency-Key` foi usada para uma solicitação diferente.                                                                                                                                                                                                   |
| 409                | `unavailable`, `uncertain`    | Não                    | Uma solicitação com esta `Idempotency-Key` terminou e seu resultado não está disponível.                                                                                                                                                                        |
| 413                | `payload_too_large`           | Não                    | O corpo da solicitação é maior que 64 MiB.                                                                                                                                                                                                                      |
| 422                | `no_eligible_route`           | Não                    | Nenhuma rota pode atender à solicitação. [Simule a solicitação](/pt-BR/guide/gateway/routing#simulate) para ver o motivo.                                                                                                                                       |
| 429                | `rate_limit`                  | Sim                    | Foi atingido um limite de solicitações ou de tokens por minuto do gateway ou do provedor, ou todas as rotas esperam por causa de um limite ou de um [modelo não íntegro](/pt-BR/guide/gateway/routing#health).                                                  |
| 429                | `capacity`                    | Sim                    | Todas as vagas para solicitações simultâneas estão em uso.                                                                                                                                                                                                      |
| 429                | `queue_full`, `queue_expired` | Sim                    | A fila está cheia ou a solicitação esperou tempo demais.                                                                                                                                                                                                        |
| 499                | `cancelled`                   | Não                    | Alguém interrompeu a execução ou o cliente se desconectou.                                                                                                                                                                                                      |
| 502                | `uncertain`                   | Não                    | A conexão com o provedor foi interrompida. O provedor pode ter realizado o trabalho.                                                                                                                                                                            |
| 503                | `price_unknown`               | Não                    | A rota não tem preço definido.                                                                                                                                                                                                                                  |
| 503                | `dispatch_unavailable`        | Varia                  | A configuração mudou durante a solicitação ou não foi possível ler a chave do provedor.                                                                                                                                                                         |
| 503                | `settlement_pending`          | Não                    | O provedor respondeu, mas o gateway não conseguiu registrar o custo.                                                                                                                                                                                            |
| 503                | `verification_failed`         | Sim                    | O gateway não consegue usar o banco de dados ou está sendo desligado.                                                                                                                                                                                           |
| 504                | `timeout`                     | Varia                  | Um limite de tempo foi atingido. Só é possível tentar novamente se a solicitação não tiver chegado ao provedor.                                                                                                                                                 |
| Status do provedor | `credential_exhausted`        | Varia                  | A conta no provedor não tem saldo, cota ou assinatura.                                                                                                                                                                                                          |
| Status do provedor | `upstream_failure`            | Varia                  | O provedor recusou a solicitação, ou o gateway não conseguiu se conectar a ele. É possível tentar novamente se o status estiver entre 500 e 599.                                                                                                                |

Depois que um streaming começa, o gateway não pode alterar o status. Se o provedor falhar nesse momento, o streaming termina sem o evento final habitual.

## Idempotência {#idempotency}

Envie uma `Idempotency-Key` exclusiva para cada solicitação lógica. Assim, o gateway envia a solicitação a um provedor apenas uma vez.

| Segunda solicitação com a mesma chave         | Resposta                                                                                                         |
| --------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| A primeira solicitação está ativa             | 202 com `{"status":"pending","request_id":"<id>"}`                                                               |
| A primeira solicitação terminou               | 409 `unavailable`. Com o [cache de resultados](/pt-BR/guide/gateway/configuration#cache), a resposta armazenada. |
| A primeira solicitação criou um lote ou vídeo | O ID do lote ou vídeo.                                                                                           |
| O resultado da primeira solicitação é incerto | 409 `uncertain`                                                                                                  |
| A solicitação é diferente                     | 409 `idempotency_conflict`                                                                                       |

O `X-Request-ID` da segunda resposta é o ID da primeira solicitação, exceto em caso de conflito. O gateway mantém a chave por 24 horas após o término da solicitação. Se o resultado da solicitação for incerto, a chave será mantida até que você [liquide a solicitação](/pt-BR/guide/gateway/usage#settle). A chave também se aplica às chamadas recusadas pelo provedor, portanto use uma nova chave para uma nova tentativa.

## Arquivos, lotes, vídeos e respostas armazenadas {#resources}

O provedor armazena esses objetos. O gateway substitui os IDs do provedor por seus próprios IDs e só os aceita quando enviados com a mesma chave virtual.

- Use o ID retornado pelo gateway, inclusive em campos como `previous_response_id` e `input_file_id`.
- Todas as solicitações posteriores são enviadas à mesma conta do provedor. Mantenha essa chave de provedor e essa rota disponíveis.
- O gateway não consegue recuperar um objeto excluído pelo provedor. A opção `ResourceSeconds` na configuração do espaço de trabalho pode reduzir o tempo de acesso.
- Uma lista mostra apenas os objetos da chave virtual. Mesmo uma página vazia pode ter `"has_more": true`. Nesse caso, continue com o `last_id` dessa página.
- Solicitações que indicam um armazenamento de vetores ou um contêiner do provedor são recusadas com o status 404. Uma ferramenta `code_interpreter` com o contêiner `{"type": "auto"}` funciona. O campo `conversation` não é aceito, e uma solicitação que o contém recebe o status 400.
- Nas versões posteriores à 0.6.4, um arquivo de entrada de lote precisa ter a finalidade `batch`, e todas as linhas precisam indicar o mesmo ID de modelo do provedor em `body.model`. Outros arquivos são recusados com o status 400. A chave virtual precisa ter permissão para usar esse modelo, e o modelo precisa ter preços por token. Envie novamente os arquivos que você enviou com uma versão anterior.
- Nas versões posteriores à 0.6.4, o gateway registra o uso de um lote na primeira vez que você o consulta ou o lista pelo gateway depois que ele termina. Ele não verifica em segundo plano. Até lá, a solicitação fica [não liquidada](/pt-BR/guide/gateway/usage#settle) e mantém uma reserva para o arquivo inteiro.
- Nas versões posteriores à 0.7.4, o envio de um arquivo de entrada de lote também é recusado se o corpo de uma solicitação fizer referência a um objeto armazenado pelo provedor, como um arquivo ou uma resposta anterior. O erro indica a linha de entrada.
- Nas versões posteriores à 0.7.4, uma resposta em segundo plano (`"background": true`) em uma rota não gratuita mantém a reserva até que você a consulte ou cancele pelo gateway e o provedor informe o uso. O gateway não a verifica por conta própria.
- O gateway não consegue cancelar um vídeo no OpenRouter. `video.cancel` apenas registra sua solicitação, e o provedor ainda pode fazer a cobrança.

## Limites {#limits}

| Item                                                    | Limite                                                                                               |
| ------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| Corpo da solicitação                                    | 64 MiB                                                                                               |
| Corpo da resposta sem streaming                         | 64 MiB                                                                                               |
| Um evento enviado pelo servidor                         | 8 MiB                                                                                                |
| Uma mensagem do Realtime                                | 16 MiB                                                                                               |
| Tempo para receber a solicitação                        | 2 minutos                                                                                            |
| Tempo de uma solicitação, incluindo todas as tentativas | 120 segundos. Altere esse valor com [`TimeoutSeconds`](/pt-BR/guide/gateway/configuration#settings). |
| Corpos de solicitação compactados (`Content-Encoding`)  | Não há suporte                                                                                       |

O streaming e as sessões do Realtime também terminam quando o limite de tempo é atingido. Para respostas longas de agentes, aumente `TimeoutSeconds` no espaço de trabalho **e** em cada rota do alias. Cada tentativa em uma rota sem valor próprio termina após 120 segundos, mesmo que o espaço de trabalho permita mais tempo.

## Realtime

Abra uma conexão WebSocket com `/v1/realtime?model=<alias>`. Clientes de navegador que usam o subprotocolo `openai-insecure-api-key.<virtual-key>` também funcionam. A rota precisa do recurso `streaming` e de um provedor real. O gateway não transfere uma sessão para outro provedor.

## Próximas etapas

- [Conectar um aplicativo](/pt-BR/guide/gateway/applications) mostra exemplos de uso dos SDKs.
- [Solução de problemas](/pt-BR/guide/gateway/troubleshooting) lista causas e soluções.
