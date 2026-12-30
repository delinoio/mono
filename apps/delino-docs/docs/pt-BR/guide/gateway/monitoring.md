# Solicitações e monitoramento

O gateway registra como processou cada solicitação, a integridade de cada modelo e todas as operações de gerenciamento. Ele pode enviar alertas aos seus sistemas. Nunca armazena o texto de uma solicitação nesses registros.

## Examinar uma solicitação

No console, abra **Requisições**. A lista tem os filtros **Todos**, **Falhou**, **Não liquidada** e **Em cache**. Selecione uma solicitação para ver as tentativas. Para abrir uma solicitação a partir do log de um aplicativo, selecione **Buscar por ID** e insira o valor de `X-Request-ID`.

Com a CLI:

```bash
printf '%s\n' '{"ID":"<request-id>"}' |
  delino-gateway rpc request.get --input - --json
```

| Campo                        | Significado                                                                                             |
| ---------------------------- | ------------------------------------------------------------------------------------------------------- |
| `Alias`, `Provider`, `Model` | O nome solicitado e a rota selecionada.                                                                 |
| `Status`                     | Consulte a próxima tabela.                                                                              |
| `Attempts`                   | Cada tentativa com a chave do provedor, o status, o código, a duração e o próximo provedor.             |
| `Attempts[].Reason`          | Por que a rota foi selecionada: `eligible`, `session` ou o nome de uma regra de roteamento.             |
| `Events`                     | Regras de conteúdo e de ferramentas que mascararam ou bloquearam algo.                                  |
| `Estimated`, `MicroUSD`      | A estimativa de custo e o custo liquidado, em micro-USD.                                                |
| `FirstMS`, `DurationMS`      | Tempo até a primeira saída e tempo total.                                                               |
| `Hit`, `Shadow`, `Mock`      | Indica se a resposta veio do cache, se a solicitação é uma cópia espelhada ou se o provedor é simulado. |

| Status                 | Significado                                                                             |
| ---------------------- | --------------------------------------------------------------------------------------- |
| `queued`, `running`    | A solicitação aguarda capacidade disponível ou está ativa.                              |
| `completed`            | O provedor respondeu.                                                                   |
| `failed`               | Todas as tentativas permitidas falharam.                                                |
| `denied`               | O gateway recusou a solicitação. Nenhum provedor a recebeu.                             |
| `cancelled`, `expired` | A solicitação saiu da fila sem nenhuma tentativa.                                       |
| `uncertain`            | O resultado é desconhecido. [Liquide a solicitação](/pt-BR/guide/gateway/usage#settle). |
| `reconciled`           | Alguém liquidou uma solicitação de resultado incerto.                                   |

Uma solicitação recusada não mostra o motivo da recusa para cada rota. [Simule](/pt-BR/guide/gateway/routing#simulate) a mesma solicitação para ver o motivo. Uma solicitação com uma chave virtual desconhecida ou um formato inválido não aparece na lista.

## Acompanhar a integridade dos modelos

Abra **Integridade**. A aba **Integridade do serviço** mostra uma linha para cada combinação de provedor e modelo com tráfego real nos últimos 30 dias, com a disponibilidade de cada dia e os incidentes. Com a CLI, use `status.get`.

| Integridade | Significado                                          |
| ----------- | ---------------------------------------------------- |
| `healthy`   | A última solicitação foi bem-sucedida.               |
| `degraded`  | A última solicitação falhou. Há um incidente aberto. |
| `stale`     | Não houve nenhuma solicitação na última hora.        |

Somente erros de servidor, interrupções de conexão e tempos limite excedidos contam como falhas aqui. Solicitações recusadas e problemas com a chave do provedor não contam.

A página **Integridade** mostra os resultados das solicitações reais. O gateway segue outras regras para decidir se deixa de usar uma rota. Consulte [Integridade e recuperação](/pt-BR/guide/gateway/routing#health). A página **Provedores** mostra esse estado.

## Enviar alertas para um webhook {#alerts}

1. O operador registra o destino na [configuração `WEBHOOKS`](/pt-BR/guide/gateway/settings#webhooks).
2. Em **Integridade**, selecione **+ Configurar monitoramento** e insira as regras em JSON. Com a CLI:

   ```bash
   printf '%s\n' '{
     "Rules": [
       {"Name": "budget 80", "Kind": "budget", "Threshold": 80, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "provider down", "Kind": "incident", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "retirement", "Kind": "retirement", "Threshold": 30, "Destination": "ops", "MaxAttempts": 5},
       {"Name": "cost spike", "Kind": "anomaly", "Dimension": "key", "Metric": "cost", "Threshold": 3, "Destination": "ops", "MaxAttempts": 5}
     ],
     "Publish": []
   }' | delino-gateway rpc monitor.configure --input -
   ```

Essa operação substitui todas as regras e todas as entradas de status público. Consulte-as primeiro com `monitor.get`. Você precisa da permissão `manage`.

| Tipo         | `Threshold`                                                                                                                     |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------- |
| `budget`     | Porcentagem de um orçamento, até 100. Aplica-se a cada orçamento e a cada janela orçamentária.                                  |
| `incident`   | Número de falhas consecutivas de um modelo. A regra envia um evento por incidente.                                              |
| `retirement` | Dias antes da data de desativação de um modelo usado por um alias.                                                              |
| `anomaly`    | Fator maior que 1. Compara a hora atual com a mesma hora nas quatro semanas anteriores.                                         |
| `pool`       | Porcentagem das contas de um pool que não podem responder. Com `"Metric": "depletion"`: horas até que a franquia do pool acabe. |
| `credential` | Dias até a expiração de uma chave do provedor. A regra também envia um evento quando uma conta precisa de uma nova chave.       |
| `renewal`    | Dias até o fim do ciclo de cobrança. A regra envia um evento por ciclo.                                                         |

Para `anomaly`, defina também `Dimension` (`workspace`, `key`, `provider` ou `model`) e `Metric` (`requests`, `tokens`, `cost` ou `error_rate`). Sem dados das semanas anteriores, a regra não envia nada.

Os tipos `pool`, `credential` e `renewal` monitoram [suas próprias contas](/pt-BR/guide/gateway/account-pools#alerts). Eles exigem uma versão posterior à 0.4.0.

### Receber um webhook {#receive}

O gateway envia uma solicitação HTTPS `POST` com um corpo em JSON:

```json
{
  "ID": "01a2ab43-7825-7079-844b-a0188f3db9b6",
  "Workspace": "<workspace-id>",
  "Scope": "openai/<upstream-model>",
  "Rule": {
    "Name": "provider down",
    "Kind": "incident",
    "Dimension": "",
    "Metric": "",
    "Threshold": 3,
    "Destination": "ops",
    "MaxAttempts": 5
  },
  "Start": "2027-01-15T03:04:05Z",
  "Baseline": 0,
  "Observed": 3
}
```

- `X-Delino-Gateway-Signature` contém `sha256=` seguido do HMAC-SHA256 em hexadecimal do corpo bruto, calculado com o segredo do webhook. Verifique essa assinatura no corpo bruto antes de analisá-lo ou usá-lo.
- Depois de verificar a assinatura, deduplique as entregas pelo campo `ID` do corpo assinado. O cabeçalho `X-Delino-Gateway-Event-ID` leva o mesmo valor para roteamento e registros, mas a assinatura não cobre esse cabeçalho. Não o use como chave de deduplicação.
- Responda com um código de status de 200 a 299 em até 10 segundos. O gateway não segue redirecionamentos.

Se uma entrega falhar, o gateway tenta novamente após 1 segundo, depois 2, depois 4 segundos e assim por diante. Após `MaxAttempts` tentativas, ele retém o evento. Para enviá-lo novamente com o mesmo ID, abra **Regras de alerta e Webhooks** em **Integridade** e selecione **Reenviar por ID do evento** ou use `monitor.replay` com o `ID`.

Nas versões posteriores à 0.6.4, o gateway mantém um evento retido por 30 dias. Depois ele o descarta, e você não pode mais reenviá-lo. O campo `Discarded` de `monitor.get` conta esses eventos.

### Registrar alertas sem um webhook {#recorded-alerts}

Omita `Destination` e `MaxAttempts` para manter os alertas de uma regra no gateway. Nesse caso, o gateway não faz nenhuma chamada externa para a regra. Esse recurso requer a versão 0.3.0 ou posterior.

```bash
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

Consulte os alertas no campo `Alerts` de `monitor.get`. O gateway mantém os alertas por 30 dias e armazena, no máximo, os 1.000 alertas mais recentes de cada espaço de trabalho. O console não os exibe.

## Publicar um status {#public-status}

`GET /status` mostra apenas as entradas que você publica, sem exigir autenticação. Por padrão, a lista está vazia. Na configuração de monitoramento, adicione uma entrada para cada modelo:

```json
{
  "Provider": "openai",
  "Model": "<upstream-model>",
  "Label": "Chat",
  "Fields": ["health", "availability", "incidents", "updated"]
}
```

A resposta contém o rótulo e os campos selecionados. Não use nomes internos nos rótulos.

Nas versões posteriores à 0.7.4, a porcentagem de `availability` de cada dia é arredondada para baixo em duas casas decimais.

Nas versões posteriores à 0.6.4, `monitor.configure` rejeita um novo `Label` que outro espaço de trabalho já publica.

## Coletar métricas e rastreamentos {#metrics}

- `GET /metrics` retorna contadores no formato do Prometheus. A contagem começa quando cada processo do gateway é iniciado. Por isso, colete as métricas de cada processo.

  | Métrica                                         | Significado                         |
  | ----------------------------------------------- | ----------------------------------- |
  | `delino_gateway_requests_total`                 | Solicitações finalizadas.           |
  | `delino_gateway_errors_total`                   | Solicitações finalizadas com falha. |
  | `delino_gateway_request_duration_seconds_total` | Soma das durações das solicitações. |

  O rótulo `traffic` tem o valor `live` ou `mock`. Não há rótulos para espaços de trabalho, chaves ou modelos.

- Para exportar um span de rastreamento por solicitação, configure um [endpoint OTLP](/pt-BR/guide/gateway/settings#telemetry). O span contém o ID da solicitação, e o nome do serviço é `delino-gateway`.
- O servidor grava o log na saída de erro padrão, com uma linha para cada solicitação e cada operação de gerenciamento. As linhas contêm IDs de solicitação e códigos, mas não contêm conteúdo nem credenciais.

`/metrics` não exige autenticação. Não o disponibilize em uma rede pública.

## Próximas etapas

- [Uso e custos](/pt-BR/guide/gateway/usage) explica os valores.
- [Solução de problemas](/pt-BR/guide/gateway/troubleshooting) explica os códigos de erro.
