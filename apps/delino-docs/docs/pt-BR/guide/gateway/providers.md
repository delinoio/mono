# Provedores e chaves

Um provedor é um endpoint de API upstream. Uma chave de provedor é a credencial da sua conta nesse provedor. Os aplicativos nunca recebem uma chave de provedor.

Para alterar provedores e chaves de provedor, você precisa da permissão `manage_keys` no espaço de trabalho. As [funções de proprietário e administrador](/pt-BR/guide/gateway/access#roles) têm essa permissão.

**Aviso:** Uma chamada a um provedor real pode gerar cobranças desse provedor. Defina [limites](/pt-BR/guide/gateway/policies) antes de direcionar aplicativos a ele.

## Adicionar um provedor pelo console

1. Abra **Provedores** e selecione a aba **Catálogo de predefinições**.
2. Pesquise o provedor. Se o provedor tiver valores de configuração padrão, serão exibidos a URL base e o botão **Usar predefinição**. Para as outras entradas, selecione **Configurar manualmente**.
3. Confira os valores e altere-os se necessário:

   | Campo                                                 | Significado                                                                                                                                           |
   | ----------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
   | **Nome**                                              | O nome que as rotas usam. Não pode conter `/`.                                                                                                        |
   | **URL base**                                          | A origem da API, sem o caminho da operação. Por exemplo, `https://api.openai.com`.                                                                    |
   | **Provedor auto-hospedado**                           | Marca o provedor como local. Apenas [aliases exclusivamente locais](/pt-BR/guide/gateway/routing#local-only) e políticas verificam essa configuração. |
   | **Exigir uma chave de provedor**                      | Recusa rotas que não tenham uma chave de provedor.                                                                                                    |
   | **Caminhos de API permitidos, separados por vírgula** | As operações que o gateway pode enviar a esse provedor.                                                                                               |

4. Selecione **Adicionar provedor**.

Uma predefinição é apenas um conjunto de valores sugeridos. Ela não garante que sua conta possa usar a API. O [catálogo de modelos](#models) fornece os preços.

Uma predefinição do tipo `subscription` serve para um plano com valor fixo. Para um plano desse tipo, leia primeiro as regras do provedor e depois siga [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools). Essas predefinições exigem uma versão posterior à 0.3.0.

O console só adiciona provedores com um nome novo. Se o nome já existir, ele exibirá **Esse provedor já existe. Escolha um novo nome.** Para alterar um provedor, use a CLI.

## Adicionar um provedor pela CLI

1. Encontre os valores de configuração padrão:

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, Kind, BaseURL, RequiresKey, Operations, Auth, SessionHeader, ForwardUserAgent, KeyURL}'
   ```

   Se `Auth`, `SessionHeader` ou `ForwardUserAgent` tiver um valor, copie-o também. `KeyURL` é a página em que você cria uma chave.

2. Registre o provedor:

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` substitui todo o provedor. Com `"CreateOnly": true`, o comando recusa nomes que já existem. Ao alterar um provedor, omita `CreateOnly` e envie todos os campos novamente. Você não pode alterar a `BaseURL` enquanto o provedor tiver uma chave de provedor. Primeiro, revogue as chaves ou adicione um provedor com um nome novo.

### Campos do provedor {#fields}

| Campo              | Padrão                  | Significado                                                                                                                                    |
| ------------------ | ----------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `Name`             | Obrigatório             | Nome de até 512 bytes, sem `/`.                                                                                                                |
| `BaseURL`          | Obrigatório             | Origem HTTPS, com um prefixo de caminho opcional. Não pode conter nome de usuário, consulta ou fragmento.                                      |
| `RequiresKey`      | `false`                 | Recusa rotas sem uma chave de provedor.                                                                                                        |
| `Operations`       | Apenas chat completions | [Caminhos de operação](/pt-BR/guide/gateway/inference-api#operations) permitidos. Sem esse campo, apenas `/v1/chat/completions` funciona.      |
| `Local`            | `false`                 | As solicitações permanecem nos seus próprios sistemas. Defina esse campo somente depois de verificar onde o provedor processa as solicitações. |
| `Limits`           | Nenhum                  | [Limites](/pt-BR/guide/gateway/policies#limits) para todas as solicitações do espaço de trabalho a esse provedor.                              |
| `Auth`             | Cabeçalho da API nativa | `bearer` envia a chave como token Bearer em todas as operações.                                                                                |
| `SessionHeader`    | Nenhum                  | `x-opencode-session` envia um pseudônimo da [sessão](/pt-BR/guide/gateway/routing#sessions). O OpenCode Go precisa dele.                       |
| `ForwardUserAgent` | `false`                 | Envia ao provedor o `User-Agent` do cliente.                                                                                                   |
| `Mock`             | `false`                 | Cria um [provedor simulado](#mock). Ele não tem `BaseURL` nem chave.                                                                           |
| `Steps`            | Nenhum                  | Respostas programadas de um provedor simulado.                                                                                                 |

O HTTP sem criptografia funciona apenas com `localhost` e endereços IP de loopback, como no caso do Ollama, do LM Studio ou do vLLM no host do gateway. Em um contêiner, um endereço de loopback aponta para o próprio contêiner.

Escreva as operações do Gemini com o texto literal `{model}`, por exemplo, `/v1beta/models/{model}:generateContent`.

O gateway envia a chave de provedor no cabeçalho da API nativa: `X-Api-Key` para `/v1/messages`, `X-Goog-Api-Key` para os caminhos do Gemini e `Authorization: Bearer` para todos os outros caminhos. Com `"Auth": "bearer"`, ele usa `Authorization: Bearer` para todos os caminhos. Ele não oferece suporte a outros esquemas de autenticação, como solicitações assinadas.

## Adicionar uma chave de provedor {#keys}

No console, abra **Chaves de provedor** e selecione **+ Salvar chave do provedor**. Insira o nome do provedor, um nome para a chave e o segredo e selecione **Salvar chave do provedor**.

Na CLI, envie o segredo pela entrada padrão:

```bash
read -rs -p 'Provider key: ' secret
printf '%s' "$secret" |
  jq -Rs '{Name: "service", Provider: "openai", Secret: .}' |
  delino-gateway rpc credential.set --input -
unset secret
```

O gateway criptografa o segredo com a chave de instalação. Nenhum comando ou página volta a exibi-lo.

### Restringir uma chave de provedor {#restrict}

| Campo        | Significado                                                                                                                                                                                     |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | Um nome para a conta no provedor upstream. Chaves com o mesmo `Account` contam como uma única conta nas métricas de uso. Não é possível alterá-lo depois.                                       |
| `QuotaGroup` | Um nome para as chaves que compartilham uma mesma cota no provedor upstream.                                                                                                                    |
| `Users`      | IDs dos usuários e das contas de serviço cujas chaves virtuais podem usar esta chave.                                                                                                           |
| `Keys`       | IDs das chaves virtuais que podem usar esta chave.                                                                                                                                              |
| `Models`     | Modelos upstream que esta chave pode chamar.                                                                                                                                                    |
| `Limits`     | [Limites](/pt-BR/guide/gateway/policies#limits) para esta chave.                                                                                                                                |
| `OwnAccount` | `true` declara que a conta é sua. Nesse caso, somente suas próprias chaves virtuais podem usar esta chave. Consulte [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools#rules). |
| `Endpoints`  | Outros provedores no mesmo host que aceitam esta chave, por exemplo, para outro formato de API. Eles compartilham uma cota.                                                                     |

Se você omitir uma lista, ela não adicionará nenhuma restrição. Uma lista vazia não permite nada.

### Usar um armazenamento de segredos {#secret-reference}

O gateway pode ler uma chave de provedor do Vault, do Infisical, do AWS Secrets Manager, do Google Secret Manager ou do Azure Key Vault. O operador registra o segredo na [configuração `SECRET_STORES`](/pt-BR/guide/gateway/settings#secret-stores). Depois disso, você envia o nome de referência em vez do segredo:

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

O gateway consulta o armazenamento a cada solicitação. Se o armazenamento não responder, o gateway não usará um valor antigo. Ele ignora as rotas dessa chave por 30 segundos e tenta outra rota, se o alias tiver uma.

### Rotacionar uma chave de provedor {#rotate}

1. Crie uma nova chave no provedor.
2. Salve-a com o mesmo nome e o mesmo provedor. No console, selecione **Rotacionar** na linha da chave. As restrições são mantidas, e as novas solicitações passam a usar o novo segredo imediatamente.
3. Revogue a chave antiga no provedor.

### Revogar uma chave de provedor {#revoke}

No console, selecione **Revogar**. Na CLI:

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Aviso:** Esse comando também remove todas as rotas que usam a chave. Um alias que não tenha outra rota é excluído. Se você salvar uma chave com o mesmo nome posteriormente, precisará vincular as rotas novamente.

## Catálogo de modelos e preços {#models}

O catálogo de um espaço de trabalho armazena o tamanho do contexto, os preços, os recursos e a data de desativação de cada modelo. O gateway usa esses valores para as rotas que não os especificam.

Para cada valor, o gateway usa a primeira destas fontes que o contém:

1. **Seu valor:** Você o define no console ou com `model.set`.
2. **O provedor:** O gateway lê a lista de modelos do provedor uma vez por dia e também logo depois que você salva uma nova chave de provedor. As `Operations` do provedor devem conter `/v1/models`.
3. **models.dev:** O catálogo público do [models.dev](https://models.dev) tem preços, tamanhos de contexto e recursos. O gateway o usa para um provedor cuja URL base é igual à de uma predefinição.

O gateway baixa o catálogo do models.dev no máximo uma vez por dia. A solicitação não contém dados sobre a sua instalação. Sem acesso à internet, o gateway usa a cópia incluída na versão dele. Com a [configuração `MODELS_DEV_URL`](/pt-BR/guide/gateway/settings), você pode selecionar um espelho ou interromper o download. As atualizações diárias exigem uma versão posterior à 0.3.0.

Para ler imediatamente a lista de modelos de um provedor, abra **Modelos** e selecione **Sincronizar modelos** ou use a CLI:

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- A sincronização lê `<BaseURL>/v1/models` com um token Bearer e espera uma lista no formato da OpenAI. Ela não funciona com as listas de modelos nativas da Anthropic e do Gemini.
- A maioria dos provedores retorna apenas os IDs dos modelos. O OpenRouter também retorna preços, tamanhos de contexto e recursos. Para um provedor que consta no models.dev, o gateway adiciona esses valores. Para os outros provedores, adicione-os ao modelo ou à rota.
- Se uma sincronização iniciada por você falhar, o gateway marcará todos os modelos desse provedor como desatualizados e recusará as rotas para eles com o motivo `stale_model`. Corrija o problema e sincronize novamente. Os modelos que não estão no catálogo não são afetados. Se a sincronização diária falhar, a última lista continuará em uso.
- A sincronização diária nunca usa uma chave de provedor compartilhada que tenha uma restrição `Users` ou `Keys`. Se um provedor tiver apenas chaves desse tipo, inicie a sincronização você mesmo.

Para adicionar ou corrigir valores, selecione **+ Atualizar modelo** ou use a CLI. Os preços são expressos em USD por token, como strings decimais. Por exemplo, USD 2,50 por milhão de tokens corresponde a `0.0000025`.

```bash
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "InputUSD": "<usd-per-input-token>",
  "OutputUSD": "<usd-per-output-token>",
  "Context": 128000,
  "Features": ["streaming", "tools", "structured_outputs"]
}' | delino-gateway rpc model.set --input -
```

Você também pode definir `CachedUSD`, `CacheWriteUSD` e [`Tiers`](/pt-BR/guide/gateway/routing#price-tiers). Se você definir `InputUSD`, defina também os preços de cache, porque os das outras fontes deixarão de se aplicar. Um valor que você definir será mantido mesmo que uma sincronização posterior informe outro valor. Para voltar ao valor da próxima fonte, indique o nome do campo em `Clear`:

```bash
printf '%s\n' '{"Provider":"openai","ID":"<upstream-model>","Clear":["InputUSD"]}' |
  delino-gateway rpc model.set --input -
```

`model.list` mostra a origem de cada valor em `Fields` e os valores que não estão em uso em `Hidden`. Esse comportamento requer uma versão posterior à 0.3.0.

### Revisar grandes alterações de preço {#price-review}

Uma sincronização aplica imediatamente o primeiro preço de um modelo e as pequenas alterações de preço. Uma alteração aguarda a sua decisão se zerar um preço, se multiplicá-lo por mais de 4 ou se reduzi-lo a menos de um quarto. Até lá, o preço atual continua em uso.

No console, abra **Modelos**. Se houver uma alteração pendente, a tabela **Mudanças de preço a revisar** mostrará o preço atual e o novo por um milhão de tokens. Compare o novo preço com a página de preços do provedor e selecione **Aceitar** ou **Manter o atual**.

Com a CLI:

```bash
delino-gateway rpc model.review --json |
  jq '.[] | {Provider, Model, Current, Proposed, Source, Proposal}'
printf '%s\n' '{
  "Provider": "openai",
  "ID": "<upstream-model>",
  "Proposal": "<proposal>",
  "Decision": "accept"
}' | delino-gateway rpc model.resolve --input -
```

- Com a decisão `keep`, o gateway só pergunta novamente quando o novo preço muda.
- Se o novo preço tiver mudado depois que você o leu, o comando falhará com o código `already_exists`. Leia a lista novamente.
- Um preço que você mesmo define é aplicado imediatamente e encerra a revisão.

### Preços zerados {#zero-prices}

O gateway nunca marca uma rota como gratuita só porque o preço no catálogo é zero.

- Em uma predefinição do tipo `subscription`, um preço zero do models.dev é um preço conhecido. As solicitações funcionam e contam para os limites de tokens e de solicitações, mas não para um orçamento.
- Em uma predefinição do tipo `metered`, um primeiro preço zero do models.dev também pode significar que o preço está ausente. Nesse caso, o preço continua desconhecido e o gateway recusa a rota. Se o modelo for gratuito, defina `Free` na rota.

### Desativação de modelos {#retirement}

Um modelo pode ter uma data de desativação e um substituto. A partir dessa data, o gateway recusa o modelo com o motivo `retired_model`.

Abra a aba **Próximas descontinuações** ou use `model.retirements` com `{"Days":90}`. O resultado mostra os aliases que usam cada modelo, as solicitações dos últimos 30 dias e duas listas separadas de chaves: `RecentKeys` para chaves que chamaram o modelo nos últimos 30 dias (incluindo chaves revogadas) e `PotentialKeys` para chaves ativas cujas concessões estáticas atuais permitem uma rota configurada. Uma [regra de alerta](/pt-BR/guide/gateway/monitoring#alerts) pode enviar um webhook antes da data.

## Usar um provedor simulado {#mock}

Um provedor simulado retorna respostas programadas. Use-o para testes e demonstrações e para verificar o comportamento de fallback.

Sem etapas, ele retorna uma resposta de chat com o conteúdo `Mock` ou o mesmo conteúdo em streaming. Para os formatos da Anthropic e do Gemini, forneça um corpo no formato correspondente.

Este provedor falha uma vez e depois funciona:

```bash
printf '%s\n' '{
  "Name": "flaky",
  "Mock": true,
  "Steps": [
    {"Status": 503},
    {"Status": 200, "Body": "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"Hello!\"}}]}"}
  ]
}' | delino-gateway rpc provider.set --input -
```

Cada solicitação usa a próxima etapa. Após a última etapa, o provedor a repete. Quando você salva o provedor novamente, ele recomeça pela primeira etapa.

| Campo da etapa | Significado                                                                                                         |
| -------------- | ------------------------------------------------------------------------------------------------------------------- |
| `Status`       | Status HTTP de 200 a 599. O padrão é 200.                                                                           |
| `Body`         | Corpo da resposta.                                                                                                  |
| `ContentType`  | O padrão é `application/json`.                                                                                      |
| `Chunks`       | Lista de eventos brutos enviados pelo servidor (SSE), para streaming. Cada bloco deve terminar com uma linha vazia. |
| `Delay`        | Tempo antes da resposta, em nanossegundos.                                                                          |
| `Ambiguous`    | Simula uma conexão que é interrompida após a solicitação. O resultado é `uncertain`.                                |

Um alias não pode ter rotas simuladas e rotas reais ao mesmo tempo.

## Excluir um provedor

Não é possível excluir um provedor que tenha uma rota ou uma chave de provedor. Exclua os aliases ou as rotas do provedor, revogue as chaves e, em seguida, exclua o provedor em **Provedores** ou com `provider.delete` e `{"Name":"<provider>"}`.

## Próximas etapas

- [Aliases e roteamento](/pt-BR/guide/gateway/routing) mostra como disponibilizar o provedor para os aplicativos.
- [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools) mostra como conectar várias assinaturas com um único comando.
