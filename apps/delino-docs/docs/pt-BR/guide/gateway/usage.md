# Uso e custos

O gateway registra os tokens e o custo de cada solicitação real. Ele usa esses registros para controlar orçamentos, gerar relatórios e comparar os custos com as faturas dos seus provedores. As solicitações simuladas não são registradas.

Os valores são expressos em micro-USD: USD 1 equivale a 1000000. O gateway calcula e compara os custos. Ele não paga ao provedor nem emite faturas para você.

## Consulte o custo

No console, abra **Uso**. A aba **Detalhamento** mostra o custo total, a quantidade de tokens e de solicitações em um período e a participação de cada grupo. A aba **Registros de uso** mostra uma linha para cada solicitação. Os horários são exibidos no seu fuso horário local.

Na CLI, `usage.get` retorna os totais e `usage.list` retorna os registros:

```bash
printf '%s\n' '{
  "From": "2027-01-01T00:00:00Z",
  "To": "2027-02-01T00:00:00Z",
  "GroupBy": "model"
}' | delino-gateway rpc usage.get --input - --json |
  jq '.Groups | map_values({Requests, Tokens, MicroUSD, Unpriced})'
```

`From` é inclusivo e `To` é exclusivo. Você precisa da permissão `view`.

### Agrupe e filtre {#group}

`GroupBy` aceita `workspace`, `user`, `team`, `customer`, `key`, `providerkey`, `model`, `alias`, `provider`, `account`, `run` e `tag:<name>`. Por exemplo, `tag:project` agrupa os registros pelo rótulo `project` do [cabeçalho `X-Delino-Gateway-Tags`](/pt-BR/guide/gateway/applications#labels). Os registros sem valor ficam no grupo de nome vazio. O console os exibe como `unknown`.

Estes filtros funcionam com as duas ações: `Provider`, `Account`, `ProviderKey`, `Key`, `Customer`, `Model`, `Alias`, `Run`, `Team`, `User` e `Tags`. `Tags` é um objeto, e o registro precisa conter todos os valores desse objeto.

## Como o custo é calculado {#basis}

O gateway usa o preço em vigor no momento da execução da solicitação. Uma alteração posterior no preço não modifica os registros antigos. O campo `Basis` de um registro indica a origem do valor:

| Base        | Significado                                                                                                     |
| ----------- | --------------------------------------------------------------------------------------------------------------- |
| `measured`  | Contagens de tokens fornecidas pelo provedor, multiplicadas pelo preço da rota.                                 |
| `provider`  | O provedor informou o custo, como faz o OpenRouter, ou alguém fez o acerto manual da solicitação.               |
| `estimated` | O provedor não informou as contagens de tokens. O gateway usou a própria estimativa feita antes da solicitação. |
| `free`      | A rota é gratuita.                                                                                              |
| `unknown`   | Falta o preço ou uma quantidade. `Unpriced` contabiliza essas solicitações, e o custo delas não entra no total. |

A estimativa considera 4 bytes por token de entrada e no máximo 256 tokens de saída. Por isso, pode ficar muito abaixo do custo real de uma resposta longa. Os fluxos compatíveis com a OpenAI só informam as contagens de tokens se a solicitação as pedir. Envie este campo em cada solicitação de chat com streaming:

```json
{ "stream": true, "stream_options": { "include_usage": true } }
```

As contagens de entrada e saída incluem os tokens em cache e os de raciocínio. Se uma rota não tiver `CachedUSD` ou `ReasoningUSD`, o gateway usará o preço normal para esses tokens.

## Faça o acerto de uma solicitação de custo incerto {#settle}

Uma solicitação fica com o acerto pendente quando o gateway não sabe o custo final. Isso pode ocorrer por interrupção da conexão, tempo limite excedido após o envio da solicitação, cancelamento do streaming, bloqueio da resposta ou interrupção de um processo do gateway. O status é `uncertain`, e a solicitação mantém o valor reservado em todos os orçamentos.

1. No console, abra **Solicitações** e selecione o filtro **Com acerto pendente**. Na CLI:

   ```bash
   delino-gateway rpc request.list --json |
     jq '.[] | select(.Unsettled) | {ID, At, Provider, Model, Estimated}'
   ```

2. Localize a solicitação nos registros de uso do provedor. Não presuma que uma solicitação interrompida não teve custo.
3. Em **Uso**, selecione **Fazer acerto de uma solicitação**. Insira o ID da solicitação e o valor confirmado da cobrança em USD. Na CLI, `ChargeUSD` é uma string com um valor decimal, e `Input` e `Output` são contagens opcionais de tokens:

   ```bash
   printf '%s\n' '{"ID":"<request-id>","ChargeUSD":"0.0042","Input":1200,"Output":300}' |
     delino-gateway rpc usage.reconcile --input -
   ```

O status muda para `reconciled`. O custo é contabilizado no período orçamentário em que a solicitação foi iniciada. Insira `0` somente se o provedor confirmar que não houve cobrança.

## Compare os custos com uma fatura do provedor {#statements}

Um demonstrativo indica o valor que um provedor cobrou de uma conta em um período. O gateway mostra a diferença entre esse valor e o total dos próprios registros.

1. Localize o nome da conta: abra a aba **Registros de uso** ou use `usage.list`. O valor tem o formato `<provider>/<account>`. Se a chave do provedor não tiver `Account`, a segunda parte será o nome da chave.
2. Na aba **Conciliação de faturamento**, selecione **Inserir demonstrativo**. Na CLI:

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

3. Para ver a comparação novamente, selecione **Comparar demonstrativo** ou use `billing.get` com a mesma conta, o mesmo provedor, o mesmo período e a mesma moeda.

`DeltaMicroUSD` é o valor do demonstrativo menos o valor registrado pelo gateway. Se a diferença for positiva, procure solicitações que não passaram pelo gateway, solicitações sem preço e preços incorretos. A única moeda aceita é `USD`.

### Importe os custos da OpenAI diariamente {#openai-billing}

O gateway pode consultar os custos diários de um projeto da OpenAI e registrá-los como demonstrativos. O operador configura `OPENAI_BILLING` em todos os processos do gateway:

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

| Campo             | Valor                                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------ |
| `Provider`        | Um provedor do espaço de trabalho com a URL base `https://api.openai.com`.                                         |
| `Account`         | O valor de `Account` da chave do provedor ou o nome da chave.                                                      |
| `Project`         | O ID do projeto da OpenAI. Use um projeto exclusivo dessa conta.                                                   |
| `TokenEnv`        | Nome da variável de ambiente que contém uma chave de administrador da OpenAI. O nome deve começar com `STORE_`.    |
| `Days`            | Número de dias completos em UTC a consultar, de 1 a 31. O período de `USAGE_TTL` deve ser pelo menos um dia maior. |
| `IntervalMinutes` | Tempo mínimo entre duas consultas referentes ao mesmo dia, de 15 a 1440 minutos.                                   |

Todas as pessoas com a permissão `view` no espaço de trabalho podem ver o custo do projeto inteiro.

Para um período de um dia em UTC, `billing.get` também retorna `Sync`. O valor de `Sync.Failed` permanece `true` enquanto nenhuma consulta for bem-sucedida após a última tentativa. Nesse caso, o último demonstrativo correto é mantido. Uma consulta posterior pode substituir um demonstrativo que você inseriu para o mesmo dia.

## Retenção

O gateway mantém os registros de uso por 365 dias e os detalhes das solicitações por 30 dias. As solicitações com acerto pendente são mantidas até que você faça o acerto. As configurações [`USAGE_TTL` e `REQUEST_TTL`](/pt-BR/guide/gateway/settings) permitem alterar esses prazos.

## Próximos passos

- [Políticas e orçamentos](/pt-BR/guide/gateway/policies): bloqueie solicitações quando o orçamento atingir o limite.
- [Solicitações e monitoramento](/pt-BR/guide/gateway/monitoring): envie uma notificação antes que o orçamento se esgote.
