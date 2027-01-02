# Uso e custos

O gateway registra os tokens e o custo de cada solicitação real. Ele usa esses registros para orçamentos, relatórios e comparações com as faturas dos seus provedores. As solicitações simuladas não são registradas.

Os valores são expressos em micro-USD: USD 1 equivale a 1000000. O gateway calcula e compara custos. Ele não paga ao provedor nem emite faturas para você.

## Ver o custo

No console, abra **Uso**. A aba **Detalhamento** mostra o custo total, os tokens e as solicitações de um período, além da participação de cada grupo. A aba **Registros de uso** mostra uma linha para cada solicitação. Os horários são exibidos no seu fuso horário local.

Em **Detalhamento**, um grupo cujas solicitações têm todas a base `unknown` exibe **Sem preço** em vez de `$0.00`. Um grupo que mistura solicitações sem preço e com preço, bem como **Gasto total** quando há alguma solicitação sem preço, são marcados como parciais. Em **Requisições**, o rastreamento da solicitação exibe **Não liquidada** em vez de um custo até que a solicitação seja liquidada.

Na CLI, `usage.get` retorna os totais e `usage.list` retorna os registros:

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

O período inclui `From` e exclui `To`. Você precisa da permissão `view`.

### Agrupar e filtrar {#group}

`GroupBy` aceita `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` e `tag:<name>`. Por exemplo, `tag:project` agrupa os registros pelo rótulo `project` do [cabeçalho `X-Delino-Gateway-Tags`](/pt-BR/guide/gateway/applications#labels). Os registros sem valor ficam no grupo com nome vazio. O console os exibe como **Não registrado**.

Estes filtros funcionam com as duas ações: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` e `Tags`. `Tags` é um objeto, e o registro precisa ter todos os valores desse objeto.

## Como o custo é calculado {#basis}

O gateway usa o preço vigente no momento da execução da solicitação. Uma alteração posterior no preço não muda os registros antigos. O campo `Basis` de um registro indica a origem do valor:

| Base        | Significado                                                                                                                                            |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `measured`  | Contagens de tokens informadas pelo provedor, multiplicadas pelo preço da rota.                                                                        |
| `provider`  | O provedor informou o custo, como faz o OpenRouter, ou uma pessoa liquidou a solicitação.                                                              |
| `estimated` | O provedor não informou as contagens de tokens de uma resposta que não é um streaming. O gateway usou a própria estimativa feita antes da solicitação. |
| `free`      | A rota é gratuita.                                                                                                                                     |
| `unknown`   | Falta o preço ou uma quantidade. `Unpriced` contabiliza essas solicitações, e o custo delas não entra no total.                                        |

Para a entrada, a estimativa usa o valor de `BytesPerToken` da rota (4 bytes por token por padrão). Para a saída, usa o menor valor entre `ExpectedOutput` da rota (256 tokens por padrão) e o limite de saída da operação, que pode ser definido na solicitação se a operação permitir. A estimativa pode ficar muito abaixo do custo real de uma resposta longa. Os fluxos de streaming compatíveis com a OpenAI só informam as contagens de tokens se a solicitação pedir esses dados. Envie este campo em cada solicitação de chat com streaming:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

Nas versões posteriores à 0.6.4, o gateway não estima um streaming concluído que não informa as contagens de tokens. A menos que a rota seja gratuita, a solicitação fica [não liquidada](#settle), e a base dela é `unknown` até você liquidá-la. Em fluxos de array JSON `:streamGenerateContent` do Gemini, o gateway liquida o uso com base no resumo cumulativo final de `usageMetadata` quando o array termina com um motivo de conclusão ou de bloqueio e não contém nenhum elemento de erro.

As contagens de entrada e saída incluem tokens em cache e tokens de raciocínio. `CacheWrite` conta os tokens que o provedor gravou no cache dele. Se nem a rota nem o [catálogo de modelos](/pt-BR/guide/gateway/providers#models) tiver `CachedUSD` ou `CacheWriteUSD`, o gateway usará o preço normal de entrada para esses tokens. As [gravações em cache da Anthropic](/pt-BR/guide/gateway/routing#price-tiers) são uma exceção: elas custam mais, conforme o tempo de vida. Sem `ReasoningUSD`, ele usará o preço de saída.

Em uma assinatura, o custo é o valor do uso a preços de tabela, e não uma cobrança do provedor. [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools#usage) mostra como compará-lo com a mensalidade.

## Liquidar uma solicitação de custo incerto {#settle}

Uma solicitação fica não liquidada quando o gateway não sabe o custo final. Isso pode ocorrer por interrupção da conexão, tempo limite atingido após o envio da solicitação, cancelamento do streaming, bloqueio da resposta ou interrupção de um processo do gateway. Nesses casos, o status é `uncertain`. Nas versões posteriores à 0.6.4, um streaming concluído sem contagens de tokens em uma rota não gratuita e um [lote](/pt-BR/guide/gateway/inference-api#resources) cujo uso ainda não foi registrado também ficam não liquidados, embora a solicitação não tenha falhado. Nas versões posteriores à 0.7.4, uma [resposta em segundo plano](/pt-BR/guide/gateway/inference-api#resources) em uma rota não gratuita também fica não liquidada até que uma consulta ou um cancelamento informe o uso. Uma solicitação não liquidada mantém sua reserva em todos os orçamentos.

1. No console, abra **Requisições** e selecione o filtro **Não liquidada**. Na CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Localize a solicitação nos registros de uso do provedor. Não presuma que uma solicitação interrompida não teve custo.
3. Em **Uso**, selecione **Liquidar uma requisição**. Insira o ID da solicitação e o valor verificado da cobrança em USD. Na CLI, `ChargeUSD` é uma string com um valor decimal, e `Input` e `Output` são contagens opcionais de tokens:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

O status muda para `reconciled`. O custo é contabilizado no período orçamentário em que a solicitação começou. Insira `0` somente se o provedor confirmar que não cobrou nada.

## Comparar com a fatura de um provedor {#statements}

Um extrato representa o valor que um provedor cobrou de uma conta em um período. O gateway mostra a diferença entre esse valor e o de seus próprios registros.

1. Para encontrar o nome da conta, abra a aba **Registros de uso** ou use `usage.list`. O valor tem o formato `<provider>/<account>`. Se a chave do provedor não tiver `Account`, a segunda parte será o nome da chave.
2. Na aba **Conciliação de faturamento**, selecione **Informar fatura**. Na CLI:

   ```bash
   printf '%s\n' '{
     "Account": "openai/service",
     "Provider": "openai",
     "From": "2027-01-01T00:00:00Z",
     "To": "2027-02-01T00:00:00Z",
     "Currency": "USD",
     "MicroUSD": 125000000
   }' | delino-gateway rpc billing.set --input - --json |
     jq '{MicroUSD, DeltaMicroUSD, Unpriced}'
   ```

3. Para ver a comparação novamente, selecione **Comparar fatura** ou use `billing.get` com a mesma conta, o mesmo provedor, o mesmo período e a mesma moeda.

`DeltaMicroUSD` é o valor do extrato menos o valor registrado pelo gateway. Se a diferença for positiva, procure solicitações que não passaram pelo gateway, solicitações sem preço e preços incorretos. A única moeda aceita é `USD`.

### Importar os custos da OpenAI diariamente {#openai-billing}

O gateway pode ler os custos diários de um projeto da OpenAI e registrá-los como extratos. O operador configura `OPENAI_BILLING` em todos os processos do gateway:

```json
[
  {
    "Workspace": "<workspace-id>",
    "Provider": "openai",
    "Account": "service",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

| Campo             | Valor                                                                                                    |
| ----------------- | -------------------------------------------------------------------------------------------------------- |
| `Provider`        | Um provedor do espaço de trabalho com a URL base `https://api.openai.com`.                               |
| `Account`         | O valor de `Account` da chave do provedor ou o nome da chave.                                            |
| `Project`         | O ID do projeto da OpenAI. Use um projeto que seja usado somente por essa conta.                         |
| `TokenEnv`        | Nome da variável de ambiente com uma chave de administrador da OpenAI. O nome deve começar com `STORE_`. |
| `Days`            | Número de dias completos em UTC a serem lidos, de 1 a 31. `USAGE_TTL` deve ser pelo menos um dia maior.  |
| `IntervalMinutes` | Tempo mínimo entre duas leituras do mesmo dia, de 15 a 1440 minutos.                                     |

Todas as pessoas com a permissão `view` no espaço de trabalho podem ver o custo do projeto inteiro.

Para um período de um dia em UTC, `billing.get` também retorna `Sync`. `Sync.Failed` permanece `true` enquanto nenhuma leitura for bem-sucedida após a última tentativa. Nesse caso, o último extrato correto é mantido. Uma leitura posterior pode substituir um extrato que você inseriu para o mesmo dia.

## Retenção

O gateway mantém os registros de uso por 365 dias e os detalhes das solicitações por 30 dias. As solicitações não liquidadas são mantidas até que você as liquide. As configurações [`USAGE_TTL` e `REQUEST_TTL`](/pt-BR/guide/gateway/settings) alteram esses prazos.

## Próximos passos

- [Políticas e orçamentos](/pt-BR/guide/gateway/policies) explica como interromper as solicitações ao atingir um orçamento.
- [Solicitações e monitoramento](/pt-BR/guide/gateway/monitoring) explica como enviar uma notificação antes que um orçamento se esgote.
