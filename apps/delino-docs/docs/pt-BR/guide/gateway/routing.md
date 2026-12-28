# Aliases e roteamento

Um alias é o nome do modelo que os aplicativos enviam. Suas rotas informam ao gateway quais provedores e modelos podem responder, em que ordem e a que preço.

Para alterar aliases, você precisa da permissão `manage` no espaço de trabalho.

## Vincular um alias {#bind}

No console:

1. Abra **Aliases** e selecione **Vincular alias**.
2. Insira o **Nome do alias** e os valores da primeira rota. Para usar um [pool das suas próprias contas](/pt-BR/guide/gateway/account-pools), selecione **Pool de contas** em **Rotear para** e insira o nome do pool.
3. Para adicionar outra rota, selecione **+ Adicionar rota de fallback**. Use **Mover para cima** e **Mover para baixo** para alterar a ordem.
4. Selecione **Vincular alias**.

Com a CLI:

```bash
printf '%s\n' '{
  "Name": "coding",
  "Routes": [
    {
      "Provider": "openai",
      "Key": "service",
      "Model": "<upstream-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    },
    {
      "Provider": "openrouter",
      "Key": "openrouter-service",
      "Model": "<fallback-model>",
      "Context": 128000,
      "Features": ["streaming", "tools", "structured_outputs"],
      "InputUSD": "<usd-per-input-token>",
      "OutputUSD": "<usd-per-output-token>"
    }
  ]
}' | delino-gateway rpc alias.set --input -
```

`alias.set` substitui o alias inteiro. O formulário do console mostra apenas parte das configurações e mantém as que não exibe. Se você mudar uma rota de um provedor para um pool, o formulário removerá as configurações que uma rota para um pool [não pode ter](/pt-BR/guide/gateway/account-pools#pool).

Nos caminhos do Gemini, o nome do alias faz parte da URL. Use apenas letras, dígitos, `.`, `_` e `-` nesse nome.

### Campos da rota {#route-fields}

| Campo                                          | Significado                                                                                                                                                                                       |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Provider`                                     | Nome do provedor. Obrigatório, exceto em uma rota com `Pool`.                                                                                                                                     |
| `Model`                                        | ID do modelo no provedor. Obrigatório.                                                                                                                                                            |
| `Key`                                          | Nome da chave do provedor. Obrigatório se o provedor exigir uma chave.                                                                                                                            |
| `Pool`                                         | Nome de um [pool das suas próprias contas](/pt-BR/guide/gateway/account-pools#pool). Ele substitui `Provider` e `Key`.                                                                            |
| `Context`                                      | Tamanho do contexto em tokens. Para um provedor real, defina o valor aqui ou no catálogo de modelos. Sem um valor, o gateway recusa a rota com `context_limit`. Uma rota simulada usa 8192.       |
| `Features`                                     | Recursos compatíveis com o modelo: `streaming`, `tools`, `structured_outputs`, `images`, `reasoning`. Se uma solicitação precisar de um recurso que não esteja na lista, o gateway recusa a rota. |
| `InputUSD`, `OutputUSD`                        | Preço em USD por token.                                                                                                                                                                           |
| `CachedUSD`, `CacheWriteUSD`, `ReasoningUSD`   | Preço de leituras e gravações em cache e de tokens de raciocínio. Por padrão: preço de entrada para o cache ([exceções](#price-tiers)) e de saída para raciocínio.                                |
| `Tiers`                                        | [Preços mais altos](#price-tiers) para solicitações com entradas grandes.                                                                                                                         |
| `ImageUSD`, `AudioSecondUSD`, `VideoSecondUSD` | Preço por imagem, por segundo de áudio e por segundo de vídeo.                                                                                                                                    |
| `Free`                                         | `true` se a rota não tiver custo. Não é possível combinar esse campo com um preço.                                                                                                                |
| `Priority`, `KeyPriority`                      | Ordem das rotas. O menor número vem primeiro. O padrão é 0.                                                                                                                                       |
| `Weight`                                       | Proporção das solicitações distribuídas entre rotas com a mesma prioridade.                                                                                                                       |
| `TimeoutSeconds`                               | Limite de tempo de uma tentativa nesta rota. O padrão é 120 segundos, e o limite de tempo do espaço de trabalho também se aplica.                                                                 |
| `Region`, `RetentionDays`                      | Informações sobre a rota que as [regras de acesso](/pt-BR/guide/gateway/policies#access) podem verificar. O gateway não as verifica.                                                              |
| `Version`                                      | Nome da versão do modelo. O [cache de resultados](/pt-BR/guide/gateway/configuration#cache) exige esse valor.                                                                                     |
| `ExpectedOutput`, `BytesPerToken`              | Valores para a estimativa de custo. Os padrões são 256 tokens de saída e 4 bytes por token.                                                                                                       |

**Uma rota sem preço conhecido não funciona.** O gateway não pode verificar um orçamento sem um preço, por isso responde com `price_unknown`. Para muitos provedores, o [catálogo de modelos](/pt-BR/guide/gateway/providers#models) fornece os preços. Para os outros, defina os preços ou marque a rota como gratuita. Um administrador pode permitir preços desconhecidos com `AllowUnknownPrice` nas [configurações do espaço de trabalho](/pt-BR/guide/gateway/configuration#settings).

O gateway usa os valores que você informar em `Free` e na lista de recursos. Confira-os na documentação do provedor.

### Preços para entradas grandes {#price-tiers}

Alguns modelos custam mais acima de determinado tamanho de entrada. `Tiers` descreve esses preços. Neste exemplo, uma solicitação com mais de 200.000 tokens de entrada usa os preços mais altos para todos os seus tokens:

```json
{
  "InputUSD": "0.000002",
  "OutputUSD": "0.000012",
  "CachedUSD": "0.0000002",
  "Tiers": [
    {
      "AboveInput": 200000,
      "InputUSD": "0.000004",
      "OutputUSD": "0.000018",
      "CachedUSD": "0.0000004"
    }
  ]
}
```

- O tamanho da entrada inclui leituras e gravações em cache. O gateway usa a faixa mais alta que a solicitação ultrapassa.
- Uma rota pode ter no máximo 16 faixas, com valores crescentes de `AboveInput`.
- Uma faixa sem `InputUSD` ou `OutputUSD` mantém o preço normal da entrada ou da saída, respectivamente. Uma faixa com preço de entrada, mas sem preço de cache, usa o preço de entrada para o cache.
- A Anthropic informa as gravações em cache em `cache_creation_input_tokens`, com tempo de vida de 5 minutos ou de 1 hora. Sem `CacheWriteUSD`, uma gravação de 5 minutos custa 1,25 vez o preço de entrada. Uma gravação de 1 hora custa 2 vezes o preço de entrada, ou `CacheWriteUSD`, se esse valor for mais alto. Um `CacheWriteUSD` igual a `0` torna todas as gravações gratuitas. Esses preços se aplicam a todos os provedores que informam as gravações em cache dessa forma. Se o seu provedor cobrar outro preço, insira-o em `CacheWriteUSD`.
- Todas as outras gravações em cache custam `CacheWriteUSD` ou, sem esse valor, o preço de entrada.
- `CacheWriteUSD` e `Tiers` exigem uma versão posterior à 0.3.0. Os preços por tempo de vida do cache exigem uma versão posterior à 0.6.4.

Os preços de uma rota têm prioridade sobre os preços do catálogo de modelos. Se uma rota definir `InputUSD`, o gateway não usará os preços de cache nem as faixas do catálogo para essa rota.

## Testar a rota antes de enviar tráfego {#simulate}

Uma simulação toma a mesma decisão que uma solicitação real, mas não envia nem reserva nada.

No console, abra **Aliases** e, em seguida, a aba **Simulador e estimador de custos**. Insira o ID da chave virtual (não o token), o alias e uma entrada. Selecione **Simular roteamento** ou **Estimar custo**.

Com a CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>","Model":"coding","Text":"Hello"}' |
  delino-gateway rpc simulate --input - --json |
  jq '{Routes: [.Routes[]? | {Provider, Model, Cost}], Denied, Denial, Selected}'
```

- `Routes` lista as rotas permitidas na ordem de uso. `Cost` é a estimativa em micro-USD.
- `Denied` lista cada rota recusada com seus [motivos](/pt-BR/guide/gateway/troubleshooting#denied).
- `Selected` é o índice da rota que os limites permitem no momento ou `-1`.

Para simular uma solicitação completa, envie `Path` e `Body` em vez de `Text`. Por exemplo, um corpo com `"stream": true` mostra se a rota é compatível com streaming.

## Como o gateway seleciona uma rota {#order}

Para cada solicitação, o gateway remove as rotas que a solicitação não pode usar. Em seguida, classifica as demais rotas de acordo com estas regras, nesta ordem:

1. O modelo da primeira [regra de roteamento](#rules) que corresponde à solicitação.
2. A chave do provedor que atendeu à mesma [sessão](#sessions) por último.
3. `Priority` e, em seguida, `KeyPriority`.
4. A estratégia do alias.
5. A cota restante informada pelo provedor.
6. O peso.
7. A ordem na lista.

A estratégia de um alias é um destes valores de `Strategy`:

| Estratégia          | Ordem entre rotas com a mesma prioridade                            |
| ------------------- | ------------------------------------------------------------------- |
| `priority` (padrão) | Nenhuma regra adicional.                                            |
| `cost`              | Menor custo estimado primeiro.                                      |
| `latency`           | Menor latência média primeiro. Rotas sem medições ficam por último. |
| `availability`      | Maior taxa de sucesso primeiro.                                     |

Para enviar cerca de 10% das solicitações a um novo modelo, atribua a mesma prioridade a duas rotas e os pesos 90 e 10.

Se os limites da primeira rota se esgotarem, por exemplo, o orçamento do provedor, o gateway usará a próxima rota na ordem.

Uma rota para um pool pode usar várias contas. A [estratégia do pool](/pt-BR/guide/gateway/account-pools#pool) define a ordem delas, e as rotas anteriores e posteriores mantêm seu lugar na lista.

### Sessões {#sessions}

Uma sessão é uma conversa de um cliente. O gateway mantém a sessão na chave do provedor que a atendeu por último para que o provedor possa reutilizar o cache de prompts. Se essa chave não puder atender a uma solicitação, o gateway usará outra rota permitida, e a sessão passará para a chave que atender à solicitação com sucesso. Uma sessão termina após 24 horas sem uma solicitação bem-sucedida.

O gateway usa o primeiro destes identificadores:

| Cliente                           | Identificador                                                                                  |
| --------------------------------- | ---------------------------------------------------------------------------------------------- |
| Seu aplicativo                    | Cabeçalho `X-Delino-Gateway-Session`                                                           |
| Claude Code                       | Cabeçalho `X-Claude-Code-Session-Id`                                                           |
| OpenCode                          | Cabeçalho `X-OpenCode-Session`                                                                 |
| Codex                             | Cabeçalho `Session-Id` ou `Session_id`                                                         |
| Claude Code                       | `session_id` na string JSON de `metadata.user_id` no corpo de uma solicitação a `/v1/messages` |
| Codex e outros clientes da OpenAI | `prompt_cache_key` no corpo de uma solicitação a `/v1/responses` ou `/v1/chat/completions`     |

- As sessões são separadas por espaço de trabalho, chave virtual e alias. O gateway armazena apenas um hash do identificador.
- O gateway ignora identificadores com mais de 512 bytes. Um valor simples de `metadata.user_id` não seleciona uma sessão.
- Uma sessão nunca se sobrepõe a uma política, a um limite ou ao bloqueio de uma chave de provedor.
- O gateway não encaminha esses cabeçalhos. Se um provedor tiver um [`SessionHeader`](/pt-BR/guide/gateway/providers#fields) ou estiver em `opencode.ai`, o gateway enviará a ele um pseudônimo da sessão.

### Regras de roteamento {#rules}

Uma regra dá preferência a um modelo do alias quando todas as suas condições são atendidas. As demais rotas continuam disponíveis para fallback.

```json
{
  "Name": "assistant",
  "Routes": [
    { "Provider": "demo", "Model": "small" },
    { "Provider": "demo", "Model": "large" }
  ],
  "Rules": [
    { "Name": "review", "Model": "large", "Task": "review" },
    { "Name": "sql", "Model": "large", "Keywords": ["select ", "join "] },
    { "Name": "long", "Model": "large", "MinComplexity": 2000 }
  ]
}
```

- `Task` é comparado com o cabeçalho `X-Delino-Gateway-Task`.
- `Keywords` corresponde à entrada se ela contiver uma das palavras. Não há distinção entre maiúsculas e minúsculas.
- `MinComplexity` é o tamanho mínimo da entrada em tokens estimados, com 4 bytes por token.

O gateway avalia as regras na ordem da lista. O formulário do console não mostra regras nem estratégias. Defina-as com a CLI ou na [configuração YAML](/pt-BR/guide/gateway/configuration).

### Aliases exclusivamente locais {#local-only}

Com `"LocalOnly": true`, o gateway aceita apenas rotas para provedores marcados como locais e provedores simulados. Ele não salva um alias que tenha qualquer outra rota.

## Fallback {#fallback}

O gateway tenta a próxima rota após estas falhas:

- O provedor responde com o status 401, 402, 403 ou 429, ou com um status de 500 a 599.
- O gateway não consegue se conectar ao provedor.
- O gateway não consegue ler a chave do provedor no armazenamento de segredos.

Após um status 401, 402 ou 403, o gateway não volta a usar a mesma chave do provedor para a solicitação. O mesmo se aplica quando um status 429 indica que a cota da conta se esgotou. Após qualquer outro status 429 ou um erro do servidor, ele pode usar um modelo diferente com a mesma chave.

Ele não tenta outra rota nestes casos:

- O provedor recusa a solicitação com outro status, como 400, 404 ou 422. O gateway retorna o status com o código `upstream_failure`.
- A solicitação faz referência a uma resposta armazenada, a um arquivo, a um lote ou a um vídeo. Ela permanece vinculada à chave do provedor à qual esse objeto pertence.
- A resposta já começou, mesmo que apenas um comentário de streaming tenha sido enviado.
- O gateway enviou a solicitação, mas a conexão foi interrompida ou o tempo limite foi atingido. O provedor pode ter realizado o trabalho, portanto, uma segunda solicitação poderia custar o dobro. O código é `uncertain` ou `timeout`. Consulte [Liquidar uma solicitação de custo incerto](/pt-BR/guide/gateway/usage#settle).

Se todas as rotas permitidas falharem, o aplicativo receberá a falha mais útil nesta ordem: um limite de taxa, uma indisponibilidade, uma conta sem saldo ou cota, uma recusa e uma chave de provedor rejeitada. No caso de um limite de taxa ou de uma conta sem cota, `Retry-After` informa quantos segundos faltam até que a primeira rota volte a ficar disponível. Se todas as rotas estiverem apenas aguardando esse prazo, o gateway responderá com o status 429 e `Retry-After`, sem chamar nenhum provedor.

O log de solicitações mostra cada tentativa com seu status, sua duração e o próximo provedor.

## Integridade e recuperação {#health}

O gateway registra o resultado de cada tentativa real para cada provedor e modelo.

- Após 3 falhas consecutivas (erros do servidor ou tempos limite atingidos), o modelo é considerado não íntegro. O gateway então recusa suas rotas por algum tempo com o motivo `provider_unhealthy`.
- Após a recusa de uma chave de provedor ou o esgotamento dos recursos de uma conta, o gateway [bloqueia a chave](#blocked-keys) por algum tempo. O motivo é `key_unavailable`. Esses resultados não contam como falha do modelo.
- Se o provedor informar a cota restante nos cabeçalhos da resposta, o gateway recusará uma rota sem cota suficiente até o horário de redefinição. O motivo é `quota_exhausted`. Se o gateway não conseguir ler o horário de redefinição, ignorará a cota após um minuto.

**Um modelo não íntegro é testado novamente após um tempo de espera.** A espera começa na última falha e dura um minuto, ou o valor de `Health.KeyCooldown`. Depois, uma solicitação testa o modelo. Se o teste falhar, a próxima espera dura o dobro, até 1 hora no máximo. O modelo volta a ficar íntegro após `Health.Recoveries` sucessos. Enquanto todas as rotas que poderiam atender a uma solicitação estiverem esperando dessa forma, o gateway responde com o status 429, o código `rate_limit` e `Retry-After`, sem chamar nenhum provedor. Na versão 0.7.1 e anteriores, a passagem do tempo não basta para recuperar um modelo; somente uma verificação de integridade bem-sucedida o recupera.

Uma verificação de integridade pode recuperar um modelo antes que uma solicitação precise testá-lo. As verificações ficam desativadas por padrão. Para ativá-las:

1. Adicione `/v1/models` a `Operations` do provedor. A verificação lê esse caminho e procura o ID do modelo na lista.
2. Defina um intervalo de verificação nas [configurações do espaço de trabalho](/pt-BR/guide/gateway/configuration). As durações são expressas em nanossegundos. Este exemplo verifica cada modelo a cada 30 segundos:

   ```yaml
   Health:
     Failures: 3
     Recoveries: 1
     ProbeInterval: 30000000000
     KeyCooldown: 60000000000
   ```

Uma verificação exige uma lista de modelos no formato da OpenAI, com autenticação Bearer, e nunca usa uma chave de provedor que tenha uma restrição de `Users` ou `Keys`. Se a política do espaço de trabalho restringir `CIDRs`, a lista deverá conter `127.0.0.1`, pois a verificação usa esse endereço. As APIs nativas da Anthropic e do Gemini não têm uma lista desse tipo. Para esses provedores, não adicione `/v1/models`, porque a recusa da verificação bloquearia a chave.

Na versão 0.7.1 e anteriores, defina `Failures` com um número alto, por exemplo, `1000000`, nos provedores que você não puder verificar. Se um modelo já estiver não íntegro e você não puder usar verificações, registre o mesmo endpoint como um provedor com um novo nome, adicione a chave dele e vincule as rotas a ele.

### Chaves de provedor bloqueadas {#blocked-keys}

A resposta de um provedor pode bloquear uma chave de provedor para todas as solicitações. `credential.list` mostra a causa em `Block.Reason` e o fim do bloqueio em `Block.Until`:

| Motivo         | Resposta do provedor                                                                                         | Duração                                                                                                                                |
| -------------- | ------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                                                          | O tempo informado pelo provedor. Sem essa informação, um minuto, com a duração dobrada a cada nova recusa, até o máximo de 1 hora.     |
| `unauthorized` | 401                                                                                                          | Um minuto.                                                                                                                             |
| `exhausted`    | 402, ou 403 ou 429 com um código de erro conhecido para falta de saldo, cota esgotada ou assinatura expirada | O tempo indicado em `Retry-After`. Sem essa informação, 10 minutos, com a duração dobrada a cada nova recusa, até o máximo de 6 horas. |

- Se o provedor informar um tempo maior, o gateway usará no máximo 24 horas.
- `Health.KeyCooldown` nas [configurações do espaço de trabalho](/pt-BR/guide/gateway/configuration) altera o período de um minuto. O primeiro bloqueio por `exhausted` dura 10 vezes esse valor.
- Qualquer outro status 403 recusa apenas a solicitação em questão e não bloqueia a chave.
- Uma solicitação bem-sucedida encerra o bloqueio. Após adicionar saldo ou renovar uma assinatura, [salve a chave do provedor novamente](/pt-BR/guide/gateway/providers#rotate) com o mesmo nome para encerrar o bloqueio imediatamente.

### Consultar a integridade

Para consultar a integridade dos modelos, abra **Provedores**. Com a CLI, use `provider.list`: `Status` pode ser `healthy`, `unhealthy`, `stale` (nenhum resultado na última hora) ou `unknown`.

## Próximas etapas

- [Políticas e orçamentos](/pt-BR/guide/gateway/policies) explica como restringir quem pode usar as rotas.
- [Chaves virtuais](/pt-BR/guide/gateway/virtual-keys) explica como dar acesso aos aplicativos.
