# Primeiros passos

Selecione o produto para sua tarefa, prepare sua conta e seu hardware e depois siga o guia desse produto.

## Selecione um produto

| Tarefa                                                            | Produto                                                                               |
| ----------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Enviar solicitações a modelos por um único endpoint               | [Delino Gateway](/pt-BR/guide/gateway)                                                |
| Criar sandboxes isolados nos seus dispositivos                    | [OwnSand](/pt-BR/guide/ownsand)                                                       |
| Executar jobs de CI ou sessões de desenvolvimento em dispositivos | Primeiro o [OwnSand](/pt-BR/guide/ownsand) e depois o [SandRun](/pt-BR/guide/sandrun) |
| Adicionar um agente de programação a um aplicativo para desktop   | [BYOA](/pt-BR/guide/byoa)                                                             |

## Verifique os requisitos

| Produto        | Conta Delino | Conta de faturamento | Outros requisitos                                                                                                              |
| -------------- | ------------ | -------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| Delino Gateway | Não          | Não                  | Um host Linux e um banco de dados PostgreSQL                                                                                   |
| OwnSand        | Sim          | Sim                  | Um computador com Linux, macOS ou Windows que ofereça suporte à virtualização de hardware                                      |
| SandRun        | Sim          | Pelo OwnSand         | Uma organização do OwnSand com pelo menos um dispositivo. Jobs do GitHub Actions também precisam de uma organização do GitHub. |
| BYOA           | Não          | Não                  | Um agente de programação instalado. Para criar um aplicativo, também Rust, Node.js e Tauri 3                                   |

Uma conta de faturamento exige uma assinatura de US$ 10 por mês. Consulte [Contas e faturamento](/pt-BR/guide/accounts-billing) para saber como a conta de faturamento funciona e [Preços e uso](/pt-BR/guide/accounts-billing/prices) para ver os preços.

Se você selecionou o Delino Gateway ou o BYOA, acesse agora o [guia do Delino Gateway](/pt-BR/guide/gateway) ou o [guia do BYOA](/pt-BR/guide/byoa). As próximas seções se aplicam ao OwnSand e ao SandRun.

## Entre na sua conta {#sign-in}

Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente.

Depois que você entra, o console mostra suas organizações. Consulte [Conta Delino](/pt-BR/guide/accounts-billing/account) para conhecer os métodos de login.

## Crie ou entre em uma organização {#organization}

Todos os produtos de uma organização usam a mesma lista de membros. O OwnSand gerencia dispositivos e sandboxes. O SandRun gerencia perfis de runner e integrações. Os links de produtos abrem sua organização pessoal. Para trabalhar em equipe, selecione a organização da equipe no Delino Console e abra o produto nela.

- Para uma equipe, selecione **Criar organização** e informe um nome e uma URL. Você será o proprietário.
- Em **Configurações** → **Membros**, o proprietário ou um administrador da equipe informa o e-mail do membro e compartilha o link de convite. O destinatário deve entrar com esse e-mail principal verificado e aceitar em até 7 dias.
- O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

Uma organização do OwnSand precisa de uma conta de faturamento desde o início. Sem ela, o OwnSand rejeita novos dispositivos, sandboxes e snapshots. Para prepará-la:

1. No [Delino Accounts](https://accounts.delino.io), crie uma conta de faturamento e inicie a assinatura.
2. No console do OwnSand, abra **Configurações**, depois **Faturamento e uso** e selecione **Vincular uma conta de faturamento**.

Consulte o procedimento completo em [Contas e faturamento](/pt-BR/guide/accounts-billing#set-up-billing).

## Instale as ferramentas de linha de comando

Você pode realizar a maioria das tarefas no Delino Console. Baixe estas ferramentas quando precisar delas.

- **Agente de dispositivo do OwnSand:** em cada computador que executa sandboxes.
- **CLI do Delino:** para scripts, transferências de arquivos, sessões de desenvolvimento e o servidor MCP do SandRun.
- **Delino Gateway:** no servidor que executa o gateway.

[Downloads](/pt-BR/guide/getting-started/downloads) lista os arquivos e explica como verificá-los, instalá-los, atualizá-los e removê-los.

## Prossiga com um produto

1. **OwnSand:** [Adicione um dispositivo e crie um sandbox](/pt-BR/guide/ownsand).
2. **SandRun:** [Criar um perfil de runner](/pt-BR/guide/sandrun).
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
