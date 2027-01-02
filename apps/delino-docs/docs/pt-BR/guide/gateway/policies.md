# Políticas e orçamentos

Uma política restringe solicitações. Ela pode se aplicar ao espaço de trabalho, a uma chave virtual ou a um cliente. Todas as políticas aplicáveis devem permitir a solicitação.

Para alterar uma política, você precisa da permissão `manage` no espaço de trabalho.

## Quais políticas se aplicam

Para cada solicitação, o gateway verifica estes escopos:

1. A política do espaço de trabalho.
2. A política do cliente, se a solicitação identificar um cliente.
3. A política e os limites da chave virtual.
4. Os limites da chave efêmera e da execução do agente, se a solicitação os utilizar.
5. Os limites do provedor e da chave do provedor que a rota utiliza.

As listas de acesso são combinadas por interseção, portanto um provedor deve constar em todas as listas existentes. Cada escopo tem seus próprios contadores, e cada limite se aplica separadamente. Nenhuma política pode conceder mais acesso do que outra permite.

## Consultar a política efetiva

No console, abra **Políticas**. Selecione **Padrão do espaço de trabalho** ou **Efetiva da chave virtual**, ou use **Buscar por ID** para inserir um ID de chave virtual ou um ID de cliente opcional (deixar ambos em branco inspeciona a política do espaço de trabalho). A página mostra os limites, as regras de acesso, as regras de conteúdo e de ferramentas e as camadas herdadas.

Com a CLI:

```bash
printf '%s\n' '{"Key":"<virtual-key-id>"}' |
  delino-gateway rpc policy.get --input - --json
```

`Inherited` lista as camadas externas, `Direct` é a política da chave e `Effective` é a interseção das regras de acesso.

## Substituir uma política

**Aviso:** `policy.set` substitui a política inteira. Os campos que você omitir ficarão sem restrições depois disso. Leia a política atual primeiro.

No console, selecione **Substituir política**. Você pode direcionar a política do espaço de trabalho deixando os dois campos de ID em branco, ou inserir um ID de chave virtual opcional ou um ID de cliente (não ambos). O formulário começa com os valores atuais da política selecionada e salva somente as suas alterações, portanto as demais configurações são mantidas. Se você esvaziar um campo, removerá esse limite ou essa restrição.

- O formulário **Guiado** tem o orçamento, a taxa de solicitações, a simultaneidade, os tetos de solicitações e de tokens e os modelos e provedores permitidos. Para janelas de orçamento, limites de tokens por minuto, regras de rede e outras configurações, use **JSON avançado**.
- O campo **Regras de conteúdo e ferramentas (JSON)** está sempre vazio. Deixe-o vazio para manter as regras armazenadas ou insira `{}` para removê-las.

Para salvar, marque **Substituir a política selecionada** e depois selecione **Substituir política**. Na versão 0.6.4 e anteriores, o formulário não lê a política atual e redefine as configurações que ele não mostra.

Com a CLI, indique o escopo com `Key` ou `Customer`. Se você omitir ambos, substituirá a política do espaço de trabalho.

```bash
printf '%s\n' '{
  "Key": "<virtual-key-id>",
  "Limits": {
    "RPM": 60,
    "Concurrency": 5,
    "Windows": [
      {
        "Period": "daily",
        "Amount": 10000000,
        "Reset": "00:00",
        "TimeZone": "UTC",
        "Action": "block",
        "Thresholds": [80, 100]
      }
    ]
  }
}' | delino-gateway rpc policy.set --input -
```

## Limites {#limits}

O valor zero ou a omissão de um campo significa que não há limite.

| Campo         | Limite                                                                          | Código das solicitações recusadas                  |
| ------------- | ------------------------------------------------------------------------------- | -------------------------------------------------- |
| `RPM`         | Solicitações nos últimos 60 segundos.                                           | 429 `rate_limit`                                   |
| `TPM`         | Tokens nos últimos 60 segundos, com uma estimativa para as solicitações ativas. | 429 `rate_limit`                                   |
| `Concurrency` | Solicitações ativas. Um fluxo conta até ser encerrado.                          | 429 `capacity`, ou a solicitação [aguarda](#queue) |
| `Requests`    | Solicitações ao longo de toda a existência do escopo.                           | 402 `budget_exhausted`                             |
| `Tokens`      | Tokens ao longo de toda a existência do escopo.                                 | 402 `budget_exhausted`                             |
| `Budget`      | Custo em micro-USD ao longo de toda a existência do escopo.                     | 402 `budget_exhausted`                             |
| `Windows`     | [Orçamentos](#budgets) para um período do calendário.                           | 402 `budget_exhausted` se a ação for `block`       |

Os valores são expressos em micro-USD: US$ 1 equivale a 1000000 micro-USD. Os contadores acumulados ao longo da existência do escopo nunca são zerados. Para permitir um consumo maior, aumente o valor.

## Orçamentos por período do calendário {#budgets}

Uma janela é um orçamento que se renova a cada período. Um escopo pode ter uma janela para cada `Period`.

| Campo        | Valor                                                                                          |
| ------------ | ---------------------------------------------------------------------------------------------- |
| `Period`     | `daily`, `weekly` ou `monthly`. A semana começa na segunda-feira e o mês, no dia 1.            |
| `Amount`     | Orçamento em micro-USD. Aqui, zero significa um orçamento de zero, não um orçamento ilimitado. |
| `Reset`      | Horário de início do período, como `HH:MM` no formato de 24 horas.                             |
| `TimeZone`   | Fuso horário da IANA, como `UTC` ou `Asia/Seoul`.                                              |
| `Action`     | `block` recusa as solicitações. `warn` permite as solicitações e apenas registra alertas.      |
| `Thresholds` | Porcentagens de 1 a 100. Um alerta é registrado quando o custo liquidado atinge a porcentagem. |

### Como o orçamento é verificado

Antes de enviar uma solicitação, o gateway estima o custo e reserva esse valor. Ele recusa a solicitação se a soma dos custos já incorridos, reservados e estimados ultrapassar o orçamento. Após a resposta, ele substitui a reserva pelo custo real.

- A estimativa considera 4 bytes por token de entrada e até 256 tokens de saída. Uma resposta real pode custar mais, de modo que o total pode ultrapassar o orçamento em até o valor do custo das solicitações ativas. A partir daí, novas solicitações são recusadas.
- Uma solicitação com resultado incerto mantém a reserva até que você [a liquide](/pt-BR/guide/gateway/usage#settle).
- As solicitações simuladas não têm custo, mas contam como solicitações.

Para ver os alertas, abra **Integridade** e, em seguida, **Alertas de orçamento**, ou use `budget.alerts`. Os tipos são `threshold`, `overage` e `unknown_price`. Para receber uma notificação, adicione uma [regra de alerta](/pt-BR/guide/gateway/monitoring#alerts).

## Regras de acesso {#access}

`Access` restringe as rotas que uma solicitação pode usar. Se não restar nenhuma rota, a solicitação recebe o status 422 com o código `no_eligible_route`.

| Campo              | Significado                                                                                  |
| ------------------ | -------------------------------------------------------------------------------------------- |
| `Providers`        | Nomes dos provedores permitidos.                                                             |
| `Models`           | IDs dos modelos permitidos no provedor, não os nomes dos aliases.                            |
| `Regions`          | Valores permitidos para o campo `Region` de uma rota.                                        |
| `MaxRetentionDays` | Valor máximo permitido para `RetentionDays` de uma rota. Uma rota sem esse valor é recusada. |
| `LocalOnly`        | Permite apenas provedores marcados como locais e provedores simulados.                       |
| `CIDRs`            | Redes de clientes permitidas, por exemplo, `["10.0.0.0/8"]`.                                 |

Uma lista omitida não adiciona nenhuma restrição. Uma lista vazia não permite nada.

`CIDRs` compara o endereço da conexão direta. O gateway não lê `X-Forwarded-For`. Atrás de um proxy reverso, todas as solicitações têm o endereço do proxy. Por isso, filtre as redes dos clientes no proxy.

```bash
printf '%s\n' '{
  "Access": {"Providers": ["openai"], "MaxRetentionDays": 30},
  "Limits": {"RPM": 600}
}' | delino-gateway rpc policy.set --input -
```

## Regras de conteúdo e de ferramentas {#guard}

`Guard` examina solicitações e respostas.

```json
{
  "Guard": {
    "Rules": [
      { "ID": "email", "Pattern": "[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", "Action": "mask" },
      { "ID": "project-name", "Pattern": "(?i)project aurora", "Action": "block" }
    ],
    "DenyNames": ["delete_file"]
  }
}
```

- `Pattern` é uma expressão regular na sintaxe de Go, com até 4096 bytes. Ela não pode corresponder a um texto vazio. Uma política pode ter até 128 regras.
- `mask` substitui cada correspondência por `[REDACTED]`. `block` recusa a solicitação com o status 403.
- `AllowNames` e `DenyNames` comparam o nome da ferramenta. `AllowTypes` e `DenyTypes` comparam o tipo, como `function`. A comparação diferencia maiúsculas de minúsculas. Uma lista de permissões vazia nega o uso de todas as ferramentas.
- Nas versões posteriores à 0.7.4, as versões e grafias de uma ferramenta integrada de um provedor contam como uma única ferramenta. Por exemplo, `web_search` em uma lista também corresponde a `web_search_20250305` da Anthropic e a `web_search_preview` da OpenAI.
- As regras examinam o texto de cada campo JSON. Uma correspondência em um campo como `model`, `name` ou um ID bloqueia a solicitação mesmo no caso de uma regra `mask`.

Estas limitações se aplicam a uma política com regras de conteúdo ou de ferramentas:

- O gateway recusa uploads multipart, geração de fala, downloads de arquivos e vídeos e conexões Realtime porque não consegue examiná-los.
- O gateway retém partes de um fluxo até conseguir verificá-las, portanto o primeiro texto pode demorar mais para chegar.
- Se uma regra bloquear uma resposta, o provedor já terá realizado o trabalho. A solicitação passa para o estado `uncertain`, e você precisa [liquidar o custo](/pt-BR/guide/gateway/usage#settle).
- Com regras de conteúdo, nas versões posteriores à 0.6.4, uma solicitação de saída de áudio recebe o status 403, e o gateway bloqueia respostas que contêm áudio, porque não consegue inspecioná-lo. Uma política que só tem regras de ferramentas mantém a saída de áudio.
- Nas versões posteriores à 0.6.4, se uma regra `mask` corresponder a argumentos de ferramenta em JSON com chaves duplicadas ou mais de 128 níveis de aninhamento, o gateway bloqueará a chamada em vez de mascará-la.

O gateway nunca executa ferramentas. O programa que executa a ferramenta deve fazer sua própria verificação de autorização. O log de solicitações registra o ID da regra e o resultado, mas não o texto correspondente.

## Aguardar capacidade disponível {#queue}

Por padrão, uma solicitação que excede o limite de `Concurrency` recebe o status 429 imediatamente. Com uma fila, ela aguarda uma vaga. A fila se aplica apenas à simultaneidade, não aos limites de taxa nem aos orçamentos.

Configure a fila nas [configurações do espaço de trabalho](/pt-BR/guide/gateway/configuration):

```yaml
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
  Priorities:
    interactive: 10
    batch: 0
```

- `Depth` é o número máximo de solicitações em espera no espaço de trabalho. A solicitação seguinte recebe 429 `queue_full`.
- Após `MaxWaitSeconds`, uma solicitação em espera recebe 429 `queue_expired`.
- Uma solicitação seleciona uma classe de prioridade com o cabeçalho `X-Delino-Gateway-Priority`. A política da chave virtual deve permitir a classe em `Priorities`, por exemplo, `{"Key":"<virtual-key-id>","Priorities":["interactive"]}`. Caso contrário, a solicitação recebe o status 403.
- As solicitações com números maiores são executadas primeiro. Sem o cabeçalho, a prioridade é 0.

## Limites para seus clientes {#customers}

Se uma aplicação atende a vários clientes, ela pode identificar o cliente no cabeçalho `X-Delino-Gateway-Customer`. Nesse caso, o registro de uso inclui o ID do cliente, e a política do cliente se aplica.

1. Permita que a chave virtual da aplicação identifique clientes. Este campo pertence à política da chave:

   ```bash
   printf '%s\n' '{"Key":"<virtual-key-id>","TrustedCustomer":true}' |
     delino-gateway rpc policy.set --input -
   ```

2. Defina os limites de um cliente:

   ```bash
   printf '%s\n' '{"Customer":"acme","Limits":{"Budget":5000000}}' |
     delino-gateway rpc policy.set --input -
   ```

Uma chave sem `TrustedCustomer` recebe o status 403 se enviar o cabeçalho. O gateway não verifica se o cliente existe. Um cliente sem política não tem limites próprios.

## Próximas etapas

- [Solicitações e monitoramento](/pt-BR/guide/gateway/monitoring) explica como enviar alertas de orçamento.
- [Solução de problemas](/pt-BR/guide/gateway/troubleshooting) explica por que as solicitações são recusadas.
