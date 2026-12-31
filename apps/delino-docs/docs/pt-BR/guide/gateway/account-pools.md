# Pools das suas próprias contas

Um pool reúne, em um único alias, várias contas de provedor que pertencem a você, por exemplo, duas assinaturas. Se uma conta atingir um limite, o gateway continuará com outra conta do pool.

Os comandos `account` e a página **Contas** exigem a versão 0.6.0 ou posterior. As ações para contas e pools exigem a versão 0.5.0 ou posterior. Todos esses recursos funcionam na sua própria instalação e no [Gateway Cloud](/pt-BR/guide/gateway/cloud). Para o Gateway Cloud, adicione `--cloud` aos comandos `account` e use `cloud rpc` em vez de `rpc`.

## Regras para uma conta {#rules}

Uma conta em um pool deve ser sua. Ao conectá-la, você declara que estas duas condições são verdadeiras:

- A conta pertence a você.
- Os termos do provedor permitem que você use a conta por meio de um gateway.

O gateway registra quem fez essa declaração e quando. Ele não pode verificá-la, portanto leia os termos primeiro. O provedor pode mudar suas regras ou suspender uma conta que não as siga.

- Somente suas próprias chaves virtuais e as chaves virtuais das contas de serviço que você criou podem usar a conta. Ninguém mais pode usá-la, nem mesmo um administrador ou o proprietário da instalação. Eles podem apenas ver o status e remover a conta.
- O gateway usa somente APIs documentadas do provedor, com uma chave de API que você cria para essa finalidade. Ele nunca usa o login salvo de outra ferramenta.

### Assinaturas com uma predefinição {#subscriptions}

| Serviço                     | Formatos de API           | Regras do provedor                                                                                                                                  |
| --------------------------- | ------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `opencode-go`               | Chat, Responses, Messages | Para as solicitações habituais de agentes de programação. O gateway envia o ID da sessão e o `User-Agent` do seu cliente, como o OpenCode Go exige. |
| `minimax-m-plan`            | Chat, Responses, Messages | Para uso individual e interativo em ferramentas compatíveis com o formato da OpenAI ou da Anthropic. Não compartilhe a chave.                       |
| `kimi-code`, `kimi-code-cn` | Chat, Responses, Messages | Somente para uso interativo. Não altere o `User-Agent` do seu cliente nem dê acesso a outras pessoas.                                               |
| `synthetic`                 | Chat, Messages            | Não compartilhe a conta.                                                                                                                            |
| `stepfun-step-plan`         | Chat, Messages            | Para ferramentas e agentes de programação.                                                                                                          |
| `ollama-cloud`              | Chat, Responses, Messages | Não crie várias contas para contornar um limite.                                                                                                    |

Não há predefinições para o GLM Coding Plan da Z.AI nem para o Coding Plan e o Token Plan da Alibaba Cloud. Esses provedores permitem os planos apenas nas ferramentas que indicam ou não permitem aplicativos personalizados.

Um pool também pode conter uma conta cobrada por token, por exemplo, `openai` ou `openrouter`. Por padrão, o gateway usa uma conta desse tipo somente quando nenhuma assinatura pode responder.

## Conectar uma conta {#connect}

O `account connect` em si precisa somente da permissão `manage_keys`. A busca da etapa 1, a verificação gratuita, o status e os outros comandos `account` também precisam de `view`. O alias precisa de `manage`, e a chave virtual precisa de `manage` e `use`. Primeiro, [salve um login](/pt-BR/guide/gateway/cli#saved-login).

1. Encontre o serviço e leia a política do provedor no endereço indicado em `Policy`:

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. Conecte a conta. O comando pede a sua declaração, abre a página em que você cria a chave e lê a chave sem mostrá-la:

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   O comando adiciona os provedores que faltam, salva a chave uma única vez para todos os formatos de API do serviço e adiciona a conta ao pool. Se uma etapa falhar, nada será alterado. Em seguida, o comando aguarda até 30 segundos por uma verificação gratuita da chave.

3. Repita a etapa 2 com um `--name` diferente para cada conta.
4. Vincule um alias ao pool. Se você conectar outra conta depois, o alias a usará sem que você precise alterar nada.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. [Conecte um agente de programação](/pt-BR/guide/gateway/applications#coding-agents) ao alias ou [emita uma chave virtual](/pt-BR/guide/gateway/virtual-keys). Emita a chave você mesmo: uma chave que outra pessoa emitiu para você não pode usar suas contas.

No console, abra **Contas** e selecione **+ Conectar conta**. O formulário oferece apenas as assinaturas. Para outros serviços, use a CLI. Para vincular um alias ao pool, selecione **Pool de contas** em **Rotear para** no [formulário de alias](/pt-BR/guide/gateway/routing#bind).

### Resultado da verificação {#result}

| Resultado    | Significado                                                                                                                                                                                              |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | O provedor aceitou a chave.                                                                                                                                                                              |
| `unverified` | A chave foi salva, mas ainda não foi confirmado que o provedor a aceita. Consulte `account status` mais tarde. Sem a permissão `view`, o comando não consegue verificar a chave e mostra este resultado. |
| `rejected`   | A chave foi salva, mas o provedor a recusou. [Substitua a chave](#manage).                                                                                                                               |
| `failed`     | O gateway não salvou nada. A saída mostra o motivo.                                                                                                                                                      |

`--test` envia uma solicitação real curta com a conta. Isso pode gerar custos e exige as permissões `view`, `manage` e `use`. Selecione o modelo com `--test-model`. Se o provedor recusar a chave, o resultado será `rejected`, e a próxima etapa será `reconnect`.

A saída também mostra as próximas etapas. `add_models` significa que o gateway não conhece nenhum modelo da conta. Se o provedor permitir `/v1/models`, essa etapa oferecerá `model.sync`. Para outro provedor, adicione cada modelo e o preço dele com [`model.set`](/pt-BR/guide/gateway/providers#models).

### Formas de fornecer a chave {#key-input}

O comando nunca aceita a chave como argumento, nunca a exibe e nunca a grava em um arquivo. Sem uma opção, ele usa a primeira forma disponível desta tabela:

| Forma                         | Comportamento                                                                                                                                                                                                                                                                            |
| ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_PROVIDER_KEY` | Lê a chave da variável de ambiente.                                                                                                                                                                                                                                                      |
| Terminal, ou `--open`         | Mostra o endereço da página em que você cria a chave e lê a chave sem mostrá-la. `--open` também abre a página.                                                                                                                                                                          |
| `--stdin`                     | Lê uma chave de um pipe, por exemplo, de um gerenciador de segredos.                                                                                                                                                                                                                     |
| `--oauth`                     | Somente para `openrouter`: você aprova uma nova chave no OpenRouter em vez de copiar uma.                                                                                                                                                                                                |
| `--local-form`                | Abre em `127.0.0.1` uma página em que você cola a chave. Ela tem um endereço aleatório, aceita um único envio e fecha após 10 minutos. Um agente de IA não consegue ver a chave nela. No Linux, nas versões posteriores à 0.7.4, apenas o seu usuário e o root conseguem abrir a página. |

No terminal ou na página, você mesmo confirma a declaração sobre a conta. Com as outras formas, adicione `--own-account`. `--no-browser` exibe um endereço sem abri-lo.

No OpenRouter, você pode sugerir um limite de gastos e uma data de expiração para a nova chave:

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit` e `--key-expiration` definem valores somente para o login no OpenRouter. Nas versões posteriores à 0.7.3, o comando os recusa se a chave vier de outro método e não salva nada.

Em um computador remoto, adicione `--no-callback` e digite o código que o OpenRouter mostra.

### Conectar várias contas {#batch}

`--batch` lê da entrada padrão até 64 contas de um mesmo serviço. O comando verifica primeiro todas as linhas e depois conecta cada conta separadamente.

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

Cada linha é `<name>=<key>` ou um objeto JSON:

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

Crie o arquivo em um local protegido e exclua-o depois.

Nas versões posteriores à 0.7.3, se você interromper o comando, ele não fará mais chamadas e listará cada conta restante como `failed` com o código `not_attempted`.

## Alterar um pool {#pool}

No console, abra **Contas** e selecione **Editar pool**. Com a CLI, `pool.set` substitui o pool inteiro:

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **Nível:** O gateway usa uma conta de um nível superior somente quando nenhuma conta de um nível inferior pode responder. Uma sessão retorna quando um nível inferior volta a ficar disponível. O padrão é 0 para uma assinatura e 1 para uma conta cobrada por token.
- **Modelos:** Os provedores podem usar nomes diferentes para o mesmo modelo. `Models` associa o nome usado pelas suas rotas aos nomes dos provedores. Uma conta usa o primeiro nome que o provedor dela oferece.
- **Limites:** Um pool pode ter 64 contas e 256 nomes em `Models`. Um nível é um número de 0 a 100.

`Strategy` seleciona a conta de um nível para uma nova sessão:

| Estratégia               | Rótulo no console                     | Conta usada primeiro                                                                                                                             |
| ------------------------ | ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `reset_soonest` (padrão) | **Redefinição mais próxima primeiro** | A conta cuja [janela de uso](#usage) é redefinida primeiro e ainda tem franquia. Uma conta com uma janela esgotada fica por último no seu nível. |
| `balanced`               | **Balanceada**                        | A conta que está há mais tempo sem uso.                                                                                                          |
| `ordered`                | **Ordem da lista**                    | A primeira conta da lista.                                                                                                                       |

Para mudar a ordem da lista no console, selecione **Ordem da lista** em **Editar pool** e use **Mover para cima** e **Mover para baixo**. Isso requer a versão 0.10.1 ou posterior. Com a CLI, a ordem de `Members` é a ordem da lista.

Uma [sessão](/pt-BR/guide/gateway/routing#sessions) existente permanece na sua conta enquanto a conta puder responder. O [fallback](/pt-BR/guide/gateway/routing#fallback) e as [chaves bloqueadas](/pt-BR/guide/gateway/routing#blocked-keys) funcionam como nas outras rotas. Todos os formatos de API de uma conta compartilham a cota e o bloqueio dela.

Uma conta pode ter vários provedores, um para cada URL base do serviço. O gateway usa o primeiro provedor íntegro que oferece o modelo e que a chave virtual e os limites permitem. Se esse provedor falhar, o próximo provedor da mesma conta pode responder à solicitação.

Uma rota com `Pool` também pode ter `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features` e preços. Ela não pode ter `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version` nem `RetentionDays`. Um alias com `LocalOnly` não pode usar um pool.

Um alias pode conter pools de várias pessoas. Cada pessoa acessa somente o próprio pool. Apenas o proprietário pode criar ou alterar um pool. Um administrador pode excluí-lo. Quando você [restaura um backup](/pt-BR/guide/gateway/backup-upgrade#restore), os pools de outras pessoas permanecem como estão agora.

## Ver o plano e o uso {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

No console, **Contas** mostra os mesmos dados: as contas disponíveis, a próxima redefinição, o uso de cada janela e a comparação com a mensalidade.

| Status              | Significado                                                                                                                     |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `active`            | A conta pode responder às solicitações.                                                                                         |
| `waiting_for_reset` | Um limite do provedor termina no horário indicado em `Until`.                                                                   |
| `exhausted`         | Não há franquia restante e o provedor não informou quando ela será redefinida. O gateway tenta novamente no horário de `Until`. |
| `reconnect_needed`  | O provedor recusou a chave, a chave expirou ou você precisa confirmar a conta novamente. [Substitua a chave](#manage).          |
| `unknown`           | A conta ainda não foi usada e não há nenhum relatório do provedor.                                                              |

### Janelas oficiais e estimadas {#windows}

Uma janela de uso é um limite do plano para 5 horas, um dia, uma semana ou um mês.

- **Oficial:** No OpenCode Go e no MiniMax M Plan, o gateway lê com a sua chave a API de uso documentada do provedor. Ele a consulta a cada 5 minutos enquanto você usa a conta e a cada 30 minutos no restante do tempo. Se o relatório mostrar que não há franquia restante, o gateway não usará a conta até a redefinição.
- **Estimada:** Nos outros planos, o gateway soma o seu uso a preços de tabela desde o início da janela e compara o total com `LimitUSD`. Ele não consegue ver o seu uso em outras ferramentas. Uma estimativa nunca bloqueia uma conta. Ela só altera a ordem no pool e pode gerar um alerta. Sem `LimitUSD`, a parte utilizada é desconhecida.

### Descrever o plano {#plan}

O gateway precisa do plano e de uma data de renovação para comparar a mensalidade com o seu uso. Adicione `--plan Go --renews 2027-01-15` a `account connect` ou altere o plano depois. Esta chamada não precisa de uma chave:

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search` mostra em `Plans` os planos conhecidos de um serviço, com o valor e as janelas. Para outro plano, use `--fee` e, se o ciclo de cobrança for maior que um mês, `--cycle-months`.
- Com `credential.set`, você também pode informar `Windows`. Cada janela tem um `Kind` (`five_hour`, `daily`, `weekly` ou `monthly`), um `Anchor` (`first_use`, `rolling`, `calendar` ou `cycle`) e um `LimitUSD` opcional.
- `--key-expires` salva a data de expiração da chave do provedor para um alerta.

O valor a preços de tabela não é uma cobrança do provedor. Um plano sem preço de tabela, por exemplo, o Kimi Code, não mostra nenhum valor até que você defina os preços com `model.set`.

### Ler os dados com um programa {#data}

`account.usage` retorna os mesmos dados em JSON. Para a conta de outra pessoa, `Details` é `null`. Para o pool de outra pessoa, `DepletedAt` é `null` e, nas versões posteriores à 0.7.4, `NextReset` também é `null`.

```bash
delino-gateway rpc account.usage --json
```

| Campo                   | Significado                                                                                                                                                                                                                                                                           |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD`  | Valor do seu uso a preços de tabela desde `Details.Since`. Não inclui as cobranças que o provedor informa. É `null` se nenhuma das solicitações tinha um preço de tabela.                                                                                                             |
| `Details.Ratio`         | `ListValueUSD` dividido pela mensalidade.                                                                                                                                                                                                                                             |
| `Details.ModelListAt`   | Última vez que um provedor retornou a lista de modelos dele para a chave atual. É `null` se ainda não houve nenhuma lista para essa chave.                                                                                                                                            |
| `DepletedAt` de um pool | Momento em que nenhuma conta terá franquia disponível se você continuar no mesmo ritmo. É `null` se, antes disso, uma janela de uso for redefinida ou uma conta bloqueada se recuperar, ou se faltarem dados. Um horário no passado significa que a franquia provavelmente já acabou. |

## Receber um alerta {#alerts}

Estas regras registram um alerta quando metade de um pool não pode responder, quando a franquia vai acabar em até 24 horas, 7 dias antes da expiração de uma chave e 3 dias antes de uma renovação:

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure` substitui todas as regras e todas as entradas de status público. Consulte-as primeiro com `monitor.get` e inclua na entrada os itens de `Rules` e `Publish` que você já tem. Leia os alertas com `monitor.get` ou adicione um [webhook](/pt-BR/guide/gateway/monitoring#alerts). A regra do tipo `credential` também registra um alerta quando uma conta precisa de uma nova chave.

## Substituir uma chave ou remover uma conta {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect` substitui a chave, encerra o bloqueio e mantém o pool e o plano. Ele aceita as mesmas [formas de fornecer a chave](#key-input), exceto `--batch`. No console, selecione **Reconectar**.
- `remove` exclui a chave do gateway e a conta dos pools em que ela está. A chave continua válida no provedor, portanto exclua-a lá também.
- Depois de uma recuperação de senha, o gateway pede que você confirme cada conta novamente. Use `reconnect` com `--own-account`.

## Próximas etapas

- [Conectar um agente de programação](/pt-BR/guide/gateway/applications#coding-agents) explica como usar o alias no Claude Code, no Codex ou no OpenCode.
- [Operar com um agente de IA](/pt-BR/guide/gateway/ai-agents) explica como deixar um agente conectar contas sem ver as chaves.
- [Solução de problemas](/pt-BR/guide/gateway/troubleshooting#denied) explica por que uma conta ou um pool não respondeu a uma solicitação.
