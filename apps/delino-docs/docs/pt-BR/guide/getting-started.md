# Primeiros passos

Selecione o produto para sua tarefa, prepare sua conta e seu hardware e, em seguida, prossiga para o guia do produto.

## Selecione um produto

| Tarefa                                                                                       | Produto                                                                               |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Enviar solicitações a modelos por um único endpoint                                          | [Delino Gateway](/pt-BR/guide/gateway)                                                |
| Criar sandboxes isoladas nos seus dispositivos                                               | [OwnSand](/pt-BR/guide/ownsand)                                                       |
| Executar tarefas de CI, agentes de programação ou sessões de desenvolvimento em dispositivos | Primeiro o [OwnSand](/pt-BR/guide/ownsand) e depois o [SandRun](/pt-BR/guide/sandrun) |
| Adicionar um agente de programação a um aplicativo para desktop                              | [BYOA](/pt-BR/guide/byoa)                                                             |

## Verifique os requisitos

| Produto        | Conta Delino | Conta de faturamento | Outros requisitos                                                                                                                        |
| -------------- | ------------ | -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Delino Gateway | Não          | Não                  | Um host Linux e um banco de dados PostgreSQL                                                                                             |
| OwnSand        | Sim          | Sim                  | Um computador com Linux, macOS ou Windows que ofereça suporte à virtualização de hardware                                                |
| SandRun        | Sim          | Pelo OwnSand         | Uma organização do OwnSand com pelo menos um dispositivo. Para tarefas do GitHub Actions, também é necessária uma organização do GitHub. |
| BYOA           | Não          | Não                  | Um agente de programação instalado. Para um aplicativo, Rust, Node.js e Tauri 3                                                          |

Uma conta de faturamento exige uma assinatura de US$ 10 por mês. [Contas e faturamento](/pt-BR/guide/accounts-billing) descreve a conta de faturamento, e [Preços e uso](/pt-BR/guide/accounts-billing/prices) lista os preços.

Se você selecionou o Delino Gateway ou o BYOA, acesse agora o [guia do Delino Gateway](/pt-BR/guide/gateway) ou o [guia do BYOA](/pt-BR/guide/byoa). As próximas seções se aplicam ao OwnSand e ao SandRun.

## Entre na sua conta {#sign-in}

1. Abra o [console do OwnSand](https://ownsand.delino.io) ou o [console do SandRun](https://sandrun.delino.io).
2. Se a página de login não abrir, selecione **Entrar com o Delino**.
3. Entre na sua conta ou crie uma. A mesma conta funciona nos dois consoles e no [Delino Accounts](https://accounts.delino.io).

Depois que você entra, o console mostra suas organizações. Consulte [Conta Delino](/pt-BR/guide/accounts-billing/account) para conhecer os métodos de login.

## Crie ou entre em uma organização {#organization}

Uma organização reúne os dispositivos ou os executores e os respectivos membros. O OwnSand e o SandRun têm organizações e listas de membros separadas.

- **Para criar uma organização:** selecione **Criar organização** e insira um nome. Você se torna o proprietário da organização.
- **Para entrar em uma organização:** abra o link de convite enviado por um administrador e aceite o convite. Você também pode colar o link na lista de organizações do console.

No OwnSand, a organização precisa de uma conta de faturamento desde o início. Sem ela, o OwnSand rejeita novos dispositivos, sandboxes e snapshots. Para configurar a conta:

1. No [Delino Accounts](https://accounts.delino.io), crie uma conta de faturamento e inicie a assinatura.
2. No console do OwnSand, abra **Configurações** e, em seguida, **Faturamento e uso**. Selecione **Vincular uma conta de faturamento**.

[Contas e faturamento](/pt-BR/guide/accounts-billing#set-up-billing) apresenta o procedimento completo.

## Instale as ferramentas de linha de comando

Os consoles permitem realizar a maioria das tarefas sem uma ferramenta de linha de comando. É necessário fazer o download nos seguintes casos:

- **Agente de dispositivo do OwnSand:** em cada computador que executa sandboxes.
- **CLI do OwnSand e CLI do SandRun:** para scripts, transferências de arquivos, sessões de desenvolvimento e o servidor MCP do SandRun.
- **Delino Gateway:** no servidor que executa o gateway.

[Downloads](/pt-BR/guide/getting-started/downloads) lista os arquivos e apresenta as etapas para verificá-los, instalá-los, atualizá-los e removê-los.

## Prossiga com um produto

1. **OwnSand:** [Adicione um dispositivo e crie uma sandbox](/pt-BR/guide/ownsand).
2. **SandRun:** [Vincule o OwnSand e crie um perfil de executor](/pt-BR/guide/sandrun).
3. **Delino Gateway:** [Inicie o gateway e envie uma solicitação de teste](/pt-BR/guide/gateway).
4. **BYOA:** [Crie um pequeno aplicativo que executa um agente](/pt-BR/guide/byoa/quickstart).

## Obtenha ajuda {#get-help}

Para relatar um problema, [abra uma issue no GitHub](https://github.com/delinoio/mono/issues/new). As issues do GitHub são públicas. Inclua as seguintes informações:

- O produto e sua versão ou o nome do console.
- O sistema operacional e a arquitetura do processador, se você usa uma ferramenta de linha de comando ou um agente.
- As etapas, o resultado esperado e o resultado obtido.
- A mensagem de erro completa.

Não inclua chaves de API, tokens, links de convite, faturas ou outros dados privados.

Não abra uma issue pública para relatar um problema de segurança. Em vez disso, [envie um relatório privado no GitHub](https://github.com/delinoio/mono/security/advisories/new).
