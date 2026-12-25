# Provedores e chaves

Um provedor é um endpoint de API upstream. Uma chave de provedor é a credencial da sua conta nesse provedor. Os aplicativos nunca recebem uma chave de provedor.

Para alterar provedores e chaves de provedor, você precisa da permissão `manage_keys` no espaço de trabalho. As [funções de proprietário e administrador](/pt-BR/guide/gateway/access#roles) têm essa permissão.

**Aviso:** Uma chamada a um provedor real pode gerar cobranças desse provedor. Defina [limites](/pt-BR/guide/gateway/policies) antes de rotear aplicativos para ele.

## Adicionar um provedor pelo console

1. Abra **Provedores** e selecione a aba **Catálogo de predefinições**.
2. Procure o provedor. Um provedor com valores padrão de configuração exibe a URL base e a opção **Usar predefinição**. Para as demais entradas, selecione **Configurar manualmente**.
3. Confira os valores e altere-os se necessário:

   | Campo                                                  | Significado                                                                                                                                  |
   | ------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------- |
   | **Nome**                                               | O nome usado pelas rotas. Não pode conter `/`.                                                                                               |
   | **URL base**                                           | A origem da API, sem o caminho da operação. Por exemplo, `https://api.openai.com`.                                                           |
   | **Provedor auto-hospedado**                            | Marca o provedor como local. Apenas [aliases exclusivamente locais](/pt-BR/guide/gateway/routing#local-only) e políticas usam essa marcação. |
   | **Exigir uma chave de provedor**                       | Recusa uma rota que não tenha uma chave de provedor.                                                                                         |
   | **Caminhos de API permitidos, separados por vírgulas** | As operações que o gateway pode enviar a esse provedor.                                                                                      |

4. Selecione **Adicionar provedor**.

Uma predefinição é apenas um conjunto de valores sugeridos. Ela não comprova que sua conta tem acesso à API e não contém preços.

O console só adiciona provedores com nomes novos. Se o nome já existir, ele exibirá `That provider already exists. Choose a new name.` Para alterar um provedor, use a CLI.

## Adicionar um provedor pela CLI

1. Encontre os valores padrão de configuração:

   ```bash
   printf '%s\n' '{"Query":"openai"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.BaseURL) | {ID, BaseURL, RequiresKey, Operations}'
   ```

2. Cadastre o provedor:

   ```bash
   printf '%s\n' '{
     "Name": "openai",
     "BaseURL": "https://api.openai.com",
     "RequiresKey": true,
     "Operations": ["/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/models"],
     "CreateOnly": true
   }' | delino-gateway rpc provider.set --input -
   ```

`provider.set` substitui toda a configuração do provedor. Com `"CreateOnly": true`, ele recusa um nome que já exista. Ao alterar um provedor, omita `CreateOnly` e envie todos os campos novamente. Não é possível alterar a `BaseURL` enquanto o provedor tiver uma chave de provedor. Primeiro, revogue as chaves ou adicione um provedor com outro nome.

### Campos do provedor {#fields}

| Campo         | Padrão                    | Significado                                                                                                                               |
| ------------- | ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `Name`        | Obrigatório               | Nome de até 512 bytes, sem `/`.                                                                                                           |
| `BaseURL`     | Obrigatório               | Origem HTTPS, com um prefixo de caminho opcional. Não pode conter nome de usuário, consulta nem fragmento.                                |
| `RequiresKey` | `false`                   | Recusa uma rota sem chave de provedor.                                                                                                    |
| `Operations`  | Apenas conclusões de chat | [Caminhos de operação](/pt-BR/guide/gateway/inference-api#operations) permitidos. Sem esse campo, apenas `/v1/chat/completions` funciona. |
| `Local`       | `false`                   | As solicitações permanecem nos seus próprios sistemas. Defina esse campo somente após verificar onde o provedor processa as solicitações. |
| `Limits`      | Nenhum                    | [Limites](/pt-BR/guide/gateway/policies#limits) para todas as solicitações do espaço de trabalho a esse provedor.                         |
| `Mock`        | `false`                   | Cria um [provedor simulado](#mock). Ele não tem `BaseURL` nem chave.                                                                      |
| `Steps`       | Nenhum                    | Respostas programadas de um provedor simulado.                                                                                            |

O HTTP sem criptografia funciona apenas para `localhost` e endereços IP de loopback, como no caso do Ollama, LM Studio ou vLLM no host do gateway. Em um contêiner, um endereço de loopback aponta para o próprio contêiner.

Escreva as operações do Gemini com o texto literal `{model}`, por exemplo, `/v1beta/models/{model}:generateContent`.

O gateway envia a chave de provedor no cabeçalho da API nativa: `X-Api-Key` para `/v1/messages`, `X-Goog-Api-Key` para os caminhos do Gemini e `Authorization: Bearer` para todos os demais caminhos. Ele não oferece suporte a outros esquemas de autenticação, como solicitações assinadas.

## Adicionar uma chave de provedor {#keys}

No console, abra **Chaves de provedor** e selecione **+ Salvar chave de provedor**. Insira o nome do provedor, um nome para a chave e o segredo e selecione **Salvar chave de provedor**.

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

| Campo        | Significado                                                                                                                                 |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `Account`    | Um nome para a conta upstream. Chaves com o mesmo `Account` contam como uma única conta no cálculo de uso. Não é possível alterá-lo depois. |
| `QuotaGroup` | Um nome para chaves que compartilham uma mesma cota upstream.                                                                               |
| `Users`      | IDs dos usuários e das contas de serviço cujas chaves virtuais podem usar esta chave.                                                       |
| `Keys`       | IDs das chaves virtuais que podem usar esta chave.                                                                                          |
| `Models`     | Modelos upstream que esta chave pode chamar.                                                                                                |
| `Limits`     | [Limites](/pt-BR/guide/gateway/policies#limits) para esta chave.                                                                            |

Se você omitir uma lista, ela não adicionará nenhuma restrição. Uma lista vazia não permite nada.

### Usar um repositório de segredos {#secret-reference}

O gateway pode ler uma chave de provedor do Vault, Infisical, AWS Secrets Manager, Google Secret Manager ou Azure Key Vault. O operador cadastra o segredo na [configuração `SECRET_STORES`](/pt-BR/guide/gateway/settings#secret-stores). Em seguida, envie o nome de referência em vez do segredo:

```bash
printf '%s\n' '{"Name":"service","Provider":"openai","Ref":"team-inference"}' |
  delino-gateway rpc credential.set --input -
```

O gateway consulta o repositório a cada solicitação. Se o repositório não responder, o gateway não usará um valor antigo. Ele ignorará as rotas dessa chave por 30 segundos e tentará outra rota, caso o alias tenha uma.

### Rotacionar uma chave de provedor {#rotate}

1. Crie uma nova chave no provedor.
2. Salve-a com o mesmo nome e o mesmo provedor. No console, selecione **Rotacionar** na linha da chave. As restrições são mantidas e as novas solicitações passam a usar o novo segredo imediatamente.
3. Revogue a chave antiga no provedor.

### Revogar uma chave de provedor {#revoke}

No console, selecione **Revogar**. Na CLI:

```bash
printf '%s\n' '{"Name":"service"}' |
  delino-gateway rpc credential.revoke --input -
```

**Aviso:** Esse comando também remove todas as rotas que usam a chave. Um alias que não tenha outra rota é excluído. Se você salvar uma chave com o mesmo nome posteriormente, precisará vincular as rotas novamente.

## Sincronizar o catálogo de modelos {#models}

O catálogo de um espaço de trabalho armazena o tamanho do contexto, os preços, os recursos e a data de desativação dos modelos. O gateway usa esses valores nas rotas que não os especificam.

Para ler a lista de modelos de um provedor, abra **Modelos** e selecione **Sincronizar modelos** ou use a CLI:

```bash
printf '%s\n' '{"Provider":"openai","Key":"service"}' |
  delino-gateway rpc model.sync --input -
delino-gateway rpc model.list
```

- A sincronização lê `<BaseURL>/v1/models` com um token Bearer e espera uma lista no formato da OpenAI. Ela não funciona com as listas de modelos nativas da Anthropic e do Gemini.
- A maioria dos provedores retorna apenas os IDs dos modelos. O OpenRouter também retorna preços, tamanhos de contexto e recursos. Para os demais provedores, adicione esses valores ao modelo ou à rota.
- Se uma sincronização falhar, o gateway marcará todos os modelos desse provedor como desatualizados e recusará as rotas para eles com o motivo `stale_model`. Corrija o problema e sincronize novamente. Os modelos que não estão no catálogo não são afetados.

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

### Desativação de modelos {#retirement}

Um modelo pode ter uma data de desativação e um substituto. A partir dessa data, o gateway recusa o modelo com o motivo `retired_model`.

Abra a aba **Próximas desativações** ou use `model.retirements` com `{"Days":90}`. O resultado mostra os aliases que usam cada modelo, as chaves que podem chamá-lo e as solicitações dos últimos 30 dias. Uma [regra de alerta](/pt-BR/guide/gateway/monitoring#alerts) pode enviar um webhook antes da data.

## Usar um provedor simulado {#mock}

Um provedor simulado retorna respostas programadas. Use-o para testes, demonstrações e para examinar o comportamento de fallback.

Sem etapas, ele retorna uma conclusão de chat com o conteúdo `Mock` ou o mesmo conteúdo em streaming. Para os formatos da Anthropic e do Gemini, forneça um corpo no formato correspondente.

Este provedor falha uma vez e depois retorna uma resposta bem-sucedida:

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

Cada solicitação usa a próxima etapa. Após a última etapa, o provedor a repete. Quando você salva o provedor novamente, ele recomeça na primeira etapa.

| Campo da etapa | Significado                                                                                                  |
| -------------- | ------------------------------------------------------------------------------------------------------------ |
| `Status`       | Código de status HTTP de 200 a 599. O padrão é 200.                                                          |
| `Body`         | Corpo da resposta.                                                                                           |
| `ContentType`  | O padrão é `application/json`.                                                                               |
| `Chunks`       | Lista de eventos brutos enviados pelo servidor para streaming. Cada bloco deve terminar com uma linha vazia. |
| `Delay`        | Tempo antes da resposta, em nanossegundos.                                                                   |
| `Ambiguous`    | Simula uma conexão interrompida após a solicitação. O resultado é `uncertain`.                               |

Um mesmo alias não pode ter rotas simuladas e rotas reais ao mesmo tempo.

## Excluir um provedor

Não é possível excluir um provedor que tenha uma rota ou uma chave de provedor. Exclua os aliases ou as rotas, revogue as chaves e, em seguida, exclua o provedor em **Provedores** ou usando `provider.delete` com `{"Name":"<provider>"}`.

## Próximas etapas

- [Aliases e roteamento](/pt-BR/guide/gateway/routing) mostra como disponibilizar o provedor para os aplicativos.
