# Configuração do espaço de trabalho

Todos os provedores, aliases e políticas de um espaço de trabalho fazem parte de um único documento de configuração. Você pode exportá-lo em YAML, examinar uma alteração antes de aplicá-la e voltar a uma revisão anterior. Algumas configurações estão disponíveis apenas nesse documento.

O documento não contém segredos. As chaves de provedor e as chaves virtuais não fazem parte dele.

## Alterar a configuração pelo console

1. Abra **Configuração**. O cartão **YAML declarativo do espaço de trabalho** mostra o documento atual. Selecione **Copiar YAML** e edite o texto no seu editor.
2. Selecione **Pré-visualizar YAML**, cole o texto e selecione **Pré-visualizar YAML** novamente. O gateway verifica o documento e lista os caminhos alterados.
3. Revise todos os caminhos e, em seguida, selecione **Aplicar revisão**.

Para aplicar e reverter alterações, você precisa das permissões `manage` e `manage_keys`.

**Aviso:** O YAML substitui toda a configuração. Qualquer provedor ou alias que não constar no texto será excluído.

## Alterar a configuração pela CLI

Você precisa do `jq`. Como JSON é um formato YAML válido, você pode editar diretamente a saída de `config.get`.

1. Salve a configuração atual e edite o arquivo:

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. Gere uma prévia da alteração:

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. Aplique o mesmo arquivo com a confirmação da prévia:

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

Se o arquivo ou a configuração em vigor tiver mudado após a prévia, o gateway recusará a confirmação com o código `failed_precondition`. Gere uma nova prévia.

## Exemplo

Este documento contém um provedor simulado, um alias, um orçamento diário de US$ 10 e uma fila:

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

As seguintes regras se aplicam ao documento:

- O documento deve ser um único mapeamento YAML de até 1 MiB, sem âncoras, aliases, tags personalizadas ou nomes duplicados.
- O `Name` de um provedor ou alias deve ser igual à respectiva chave no documento.
- Campos desconhecidos e campos com nome de segredo, como `api_key`, são recusados.
- Você não pode remover um provedor que tenha uma chave de provedor nem alterar sua `BaseURL`. Revogue a chave primeiro.

## Configurações do espaço de trabalho {#settings}

| Configuração                   | Padrão         | Significado                                                                                                                                                                                 |
| ------------------------------ | -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | Nenhum         | [Provedores](/pt-BR/guide/gateway/providers#fields) por nome.                                                                                                                               |
| `Aliases`                      | Nenhum         | [Aliases](/pt-BR/guide/gateway/routing#route-fields) por nome.                                                                                                                              |
| `Pools`                        | Nenhum         | [Pools de contas próprias](/pt-BR/guide/gateway/account-pools#pool) por nome. Você não pode adicionar nem alterar o pool de outra pessoa.                                                   |
| `DefaultAlias`                 | Nenhum         | Alias para solicitações [sem modelo](/pt-BR/guide/gateway/inference-api#model).                                                                                                             |
| `Policy`                       | Nenhuma        | [Política](/pt-BR/guide/gateway/policies) do espaço de trabalho.                                                                                                                            |
| `Keys`, `Customers`            | Nenhuma        | Políticas por ID de chave virtual e por ID de cliente.                                                                                                                                      |
| `Queue`                        | Desativada     | [Fila](/pt-BR/guide/gateway/policies#queue) para solicitações que excedem o limite de simultaneidade.                                                                                       |
| `Health.Failures`              | 3              | Falhas consecutivas que fazem com que um modelo seja considerado [não íntegro](/pt-BR/guide/gateway/routing#health).                                                                        |
| `Health.Recoveries`            | 1              | Sucessos consecutivos que fazem com que o modelo volte a ser considerado íntegro.                                                                                                           |
| `Health.ProbeInterval`         | 0 (desativado) | Intervalo entre verificações, em nanossegundos.                                                                                                                                             |
| `Health.KeyCooldown`           | 1 minuto       | Tempo base de bloqueio de uma [chave de provedor](/pt-BR/guide/gateway/routing#blocked-keys) e de espera de um [modelo não íntegro](/pt-BR/guide/gateway/routing#health), em nanossegundos. |
| `TimeoutSeconds`               | 120            | Tempo limite de uma solicitação, incluindo todas as tentativas. Cada rota também tem [seu próprio limite](/pt-BR/guide/gateway/inference-api#limits).                                       |
| `FirstSeconds`                 | 0 (desativado) | Tempo máximo até a primeira saída de uma tentativa.                                                                                                                                         |
| `IdleSeconds`                  | 0 (desativado) | Tempo máximo entre duas saídas de um fluxo.                                                                                                                                                 |
| `StoreResults`, `CacheSeconds` | Desativado     | [Cache de resultados](#cache).                                                                                                                                                              |
| `ResourceSeconds`              | 0 (desativado) | Tempo máximo de acesso a [arquivos, lotes, vídeos e respostas armazenadas](/pt-BR/guide/gateway/inference-api#resources).                                                                   |
| `ShadowAlias`, `ShadowPercent` | Desativado     | [Tráfego espelhado](#shadow).                                                                                                                                                               |
| `AllowUnknownPrice`            | `false`        | Permite rotas sem preço. Os orçamentos não podem contabilizar essas solicitações até que você [as liquide](/pt-BR/guide/gateway/usage#settle).                                              |

O console e a CLI não oferecem outra forma de definir `DefaultAlias`, `Queue`, `Health`, os limites de tempo, o cache e o tráfego espelhado. Defina essas opções neste documento.

## Histórico e reversão {#rollback}

Tanto `config.apply` quanto uma reversão adicionam uma revisão. Alterações feitas pelos formulários do console ou por ações como `alias.set` não adicionam revisões. Se precisar de um histórico completo, faça todas as alterações por meio do documento.

No console, abra a aba **Revisões e rollback**, selecione **Pré-visualizar rollback** na linha de uma revisão, revise as alterações e selecione **Reverter configuração**. Pela CLI:

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

Uma reversão adiciona uma nova revisão com o conteúdo anterior. Ela falha se o conteúdo anterior não for mais compatível, por exemplo, se uma chave de provedor necessária tiver sido revogada.

## Importar do LiteLLM {#litellm}

O gateway pode ler a lista de modelos de uma configuração do LiteLLM e sugerir rotas. Ele não altera nada.

1. Faça uma cópia do arquivo do LiteLLM e remova os segredos.
2. Em **Configuração**, abra a aba **Importação e backups** e selecione **Inspecionar importação do LiteLLM**. Pela CLI:

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. Revise `Routes` e `Warnings`. A importação lê `model_name`, `model`, `api_base`, `custom_llm_provider` e `fallbacks`. Ela informa as demais configurações, mas não as converte.
4. Adicione os provedores, as chaves de provedor e os preços. Em seguida, vincule os aliases.

## Cache de resultados {#cache}

O cache pode responder a uma solicitação idêntica sem fazer uma chamada ao provedor. Ele fica desativado por padrão porque armazena respostas. Os dados armazenados são criptografados com a chave da instalação.

1. Defina `StoreResults: true` e um valor positivo para `CacheSeconds` na configuração do espaço de trabalho.
2. Defina uma `Version` em cada rota que possa usar o cache.

Uma resposta só é armazenada se todas estas condições forem atendidas:

- A operação é `/v1/chat/completions` ou `/v1/embeddings`, sem streaming.
- A solicitação foi bem-sucedida e não é uma solicitação espelhada.

Para que haja uma correspondência no cache, a solicitação precisa ter o mesmo corpo, a mesma chave virtual, o mesmo cliente, a mesma execução, os mesmos rótulos e a mesma rota, e a configuração deve permanecer inalterada. A resposta contém o cabeçalho `X-Delino-Gateway-Cache: hit`. Ela não tem custo, mas conta como uma solicitação nos limites.

Cada alteração na configuração limpa o cache. Para limpá-lo manualmente, selecione **Limpar cache** em **Políticas** ou use `cache.invalidate`.

## Tráfego espelhado {#shadow}

O tráfego espelhado envia uma cópia de algumas solicitações a um segundo alias para comparar modelos com entradas reais. A aplicação recebe apenas a resposta do primeiro alias.

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**Aviso:** Solicitações espelhadas são solicitações reais. O provedor cobra por elas, e elas contam para os limites da chave virtual e do espaço de trabalho. O segundo provedor tem acesso às entradas dos seus usuários.

O gateway copia apenas conversas de texto enviadas a `/v1/chat/completions` sem ferramentas, imagens, pesquisa na web ou respostas armazenadas. Os dois aliases devem ser reais ou ambos devem ser simulados.

Para comparar os resultados, abra **Requisições** e, em seguida, **Comparação shadow**, ou use `shadow.compare` com os horários opcionais `From` e `To`. O resultado mostra o número de solicitações, a taxa de sucesso, a duração média, os tokens e o custo dos dois grupos. Ele não avalia a qualidade das respostas, e as respostas às solicitações espelhadas não são armazenadas.

## Próximas etapas

- [Backup e atualização](/pt-BR/guide/gateway/backup-upgrade) explica como salvar a configuração junto com os dados de uso.
