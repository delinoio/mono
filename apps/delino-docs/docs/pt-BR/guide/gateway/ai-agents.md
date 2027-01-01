# Operar com um agente de IA

Um agente de IA como o Claude Code, o Codex ou o OpenCode pode operar o gateway para você. Ele descobre por que as solicitações falham, mostra suas contas e seus custos, altera aliases e ajuda você a conectar uma conta. Ele nunca recebe uma chave de provedor.

Esta página trata de um agente que gerencia o gateway. Para enviar as solicitações de modelo de um agente pelo gateway, [conecte o agente de programação](/pt-BR/guide/gateway/applications#coding-agents). Para limitar uma execução de um agente, use as [execuções de agentes](/pt-BR/guide/gateway/agent-runs).

Instale a [Delino CLI](/pt-BR/guide/getting-started/downloads) para usar o MCP com sua própria instalação ou com o [Gateway Cloud](/pt-BR/guide/gateway/cloud).

## Conectar o servidor MCP {#mcp}

`delino mcp` é um servidor local para o Model Context Protocol (MCP). Ele usa o seu [login salvo](/pt-BR/guide/gateway/cli#saved-login) e chama as mesmas ações de gerenciamento que a CLI.

Substitua as entradas antigas dos servidores por uma única entrada `delino`. Use `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` ou `--service sandrun` para restringir o acesso. Por padrão, o gateway é somente leitura e cada serviço Sand é ativado quando você seleciona uma organização.

O cliente mostra duas ferramentas. Passe uma função JavaScript como `code` para `search` para encontrar operações ou para `execute` para chamá-las. Cada script é executado em um novo ambiente isolado. Envie separadamente as alterações que exigem aprovação.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. Salve um login. Se possível, use para o agente [uma conta de serviço própria](#access).
2. Confira a alteração e, depois, registre o servidor:

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   Use `codex` ou `opencode` para os outros clientes. Para o Gateway Cloud, adicione `--cloud`.

3. Reinicie o cliente. Depois pergunte, por exemplo: “Por que minhas solicitações pelo gateway falham?”

| Cliente     | Arquivo alterado                    |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` funciona no Linux e no macOS. Ele altera somente a própria entrada, mantém um backup e não grava nenhum token no arquivo. Para remover a entrada, use `--undo`.
- Para outro cliente, registre o comando `delino` com o argumento `mcp`. O servidor usa a entrada e a saída padrão.
- `--url` e `--workspace` selecionam outro gateway ou outro espaço de trabalho. A entrada mantém essas opções.

## Escolher o que o agente pode fazer {#levels}

`--allow` define o nível do servidor. Para alterá-lo, execute `mcp install` novamente.

| Nível           | O agente pode                                                                                                                                                     |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `read` (padrão) | Ver o estado: problemas e suas causas, contas, pools, aliases, modelos, alterações de preço, uso e configuração.                                                  |
| `configure`     | Alterar também as configurações que você pode reverter: pools, aliases, preços, regras de alerta, políticas e a configuração. Ele não pode alterar os provedores. |
| `manage`        | Além disso, conectar, reconectar e remover contas, configurar um agente de programação com uma nova chave virtual e executar as demais ações de gerenciamento.    |

Comece com `read`. Selecione um nível superior somente quando a tarefa exigir.

O nível limita apenas o servidor MCP. As [permissões](/pt-BR/guide/gateway/access#roles) do login limitam cada chamada. Um agente que pode executar comandos com o seu usuário também pode usar o seu login salvo diretamente.

## Dar ao agente um login próprio {#access}

Uma sessão pessoal termina após 12 horas e tem todas as suas permissões. Para um agente, crie uma [conta de serviço](/pt-BR/guide/gateway/access#service-accounts) com uma data de expiração e somente as permissões de que ele precisa:

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

No macOS, use `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ` na primeira linha. Depois, salve o token no computador do agente, com a conta de usuário dele, e exclua o arquivo:

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| Nível       | Permissões necessárias                 |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- O token salvo substitui o seu próprio login salvo para o mesmo gateway. Se você precisar dos dois, execute o agente com uma conta de usuário separada do computador.
- Uma conta de serviço age em nome da pessoa que a criou. Ela pode usar e conectar as suas [próprias contas](/pt-BR/guide/gateway/account-pools).
- Para encerrar o acesso, use `service.revoke`. As chaves virtuais que a conta de serviço emitiu para si mesma param de funcionar ao mesmo tempo.
- Para o Gateway Cloud, siga [Conceder acesso próprio a um programa](/pt-BR/guide/gateway/cloud#service-tokens).

## Aprovações {#approvals}

O agente precisa da sua aprovação antes de qualquer uma destas ações:

- Remover algo, por exemplo, uma conta.
- Emitir uma chave virtual ou conceder acesso.
- Substituir uma política, as regras de alerta ou toda a configuração.
- Executar uma ação de gerenciamento que pertence ao nível `manage`.

Se o cliente puder exibir uma caixa de diálogo, ele mostrará a alteração e pedirá sua aprovação. Caso contrário, o agente receberá uma prévia e um valor de confirmação. O valor é válido uma única vez, por 10 minutos e somente para essa alteração exata. O agente deve mostrar a prévia a você primeiro.

Para alterar uma política, o agente chama a operação `set_policy` por meio de `execute`, que mostra a você a nova política e a que será substituída. A operação geral `run_action` recusa `policy.set`.

**Aviso:** Sem uma caixa de diálogo, o gateway não consegue verificar se o agente perguntou a você. Use as solicitações de permissão do seu cliente para `execute`.

Estas tarefas sempre ficam com você:

- Declarar que uma conta é sua e que os termos do provedor permitem o uso dela por meio de um gateway.
- Entrar, comprar um plano e aceitar termos.
- Decidir sobre limites mais altos e sobre solicitações que geram custos.

## Como manter a chave fora da conversa {#keys}

Quando um agente conecta uma conta, a chave vai do seu navegador para o gateway. O agente nunca a vê:

1. O agente seleciona o serviço, o nome e o pool. Uma página é aberta no seu computador, com um endereço aleatório em `127.0.0.1`.
2. Você cria uma chave no provedor, cola a chave na página e confirma a declaração sobre a conta.
3. O gateway salva a chave criptografada. O agente recebe apenas o resultado da verificação e as próximas etapas.

A página aceita um único envio e fecha após 10 minutos. Ela está disponível somente no computador em que o servidor MCP é executado.

- No OpenRouter, o agente pode iniciar um login. Nesse caso, você aprova uma nova chave em vez de copiar uma.
- Quando o agente configura um agente de programação, a chave virtual vai para um arquivo privado. O agente recebe apenas o ID dela.
- O servidor recusa entradas com segredos e oculta os segredos nos resultados.

Não envie uma chave na conversa. Se você já enviou, exclua a chave no provedor e crie uma nova.

## Instalar a habilidade para agentes {#skill}

A habilidade informa a um agente os procedimentos habituais, as regras para segredos e as tarefas que precisam de você. Ela também ajuda um agente que usa apenas a CLI. O primeiro comando a instala e o segundo mostra o conteúdo dela:

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

Use `--undo` para remover a habilidade e `--dry-run` para ver o arquivo antes. O comando não substitui outra habilidade com o mesmo nome.

Se o diretório de habilidades do cliente mudou depois da instalação, uma nova instalação é interrompida e mostra o arquivo antigo. Primeiro, execute `skill install` com `--undo`, que remove o arquivo antigo. Depois, instale a habilidade novamente.

## Usar outro programa {#api}

- `delino-gateway actions --json` retorna todas as ações de gerenciamento com a permissão, o esquema de entrada e um exemplo. Outro programa pode chamar [`action.describe`](/pt-BR/guide/gateway/cli#actions). `Destructive` indica uma ação que precisa da aprovação de uma pessoa. O comando usa o seu [login salvo](/pt-BR/guide/gateway/cli#saved-login) ou `DELINO_GATEWAY_TOKEN`.
- `GET /llms.txt` no gateway é um texto público curto para agentes. Ele não contém dados sobre a sua instalação.

## Próximas etapas

- [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools) descreve as contas que um agente pode conectar.
- [Usuários e acesso](/pt-BR/guide/gateway/access) descreve as contas de serviço e o log de auditoria.
- [Referência de comandos](/pt-BR/guide/gateway/cli) lista todos os comandos.
