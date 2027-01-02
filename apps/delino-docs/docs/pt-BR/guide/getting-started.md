# Primeiros passos

Selecione o produto para sua tarefa, prepare sua conta e seu hardware e, em seguida, consulte o guia do produto.

## Selecione um produto

| Tarefa                                                                 | Produto                                                                          |
| ---------------------------------------------------------------------- | -------------------------------------------------------------------------------- |
| Enviar solicitações a modelos por um único endpoint                    | [Delino Gateway](/pt-BR/guide/gateway)                                           |
| Usar um gateway hospedado ou gerenciar um híbrido                      | [Gateway Cloud](/pt-BR/guide/gateway/cloud)                                      |
| Criar sandboxes isolados nos seus dispositivos                         | [OwnSand](/pt-BR/guide/ownsand)                                                  |
| Executar trabalhos de CI ou sessões de desenvolvimento em dispositivos | Primeiro [OwnSand](/pt-BR/guide/ownsand), depois [SandRun](/pt-BR/guide/sandrun) |
| Pedir a um agente de programação que trabalhe em um sandbox            | [SandCrew](/pt-BR/guide/sandcrew)                                                |
| Agendar tarefas ou aguardar aprovação                                  | [SandFlow](/pt-BR/guide/sandflow)                                                |
| Gerenciar agentes e dispositivos pelo desktop                          | [DeliDev](/pt-BR/guide/delidev)                                                  |
| Salvar notas pessoais e acompanhar lembretes                           | [Lino](/pt-BR/guide/lino) para usuários com acesso                               |
| Adicionar um agente de programação a um aplicativo para desktop        | [BYOA](/pt-BR/guide/byoa)                                                        |

## Verifique os requisitos

| Produto        | Conta Delino | Conta de faturamento      | Outros requisitos                                                                                                                                                                                                                                                              |
| -------------- | ------------ | ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Delino Gateway | Não          | Não                       | Um host Linux e um banco de dados PostgreSQL                                                                                                                                                                                                                                   |
| Gateway Cloud  | Sim          | Para inferência hospedada | Suas próprias credenciais de provedor para inferência hospedada ou um gateway local para o modo híbrido                                                                                                                                                                        |
| OwnSand        | Sim          | Sim                       | Um computador com Linux, macOS ou Windows que ofereça suporte à virtualização de hardware                                                                                                                                                                                      |
| SandRun        | Sim          | Via OwnSand               | Uma organização do OwnSand com pelo menos um dispositivo. Os trabalhos do GitHub Actions também exigem uma organização do GitHub e [serviços vinculados](/pt-BR/guide/accounts-billing#set-up-billing).                                                                        |
| SandCrew       | Sim          | Via OwnSand               | Uma credencial de fornecedor, além de um perfil de sessão de desenvolvimento do SandRun permitido ou um sandbox do OwnSand (pela CLI ou por MCP)                                                                                                                               |
| SandFlow       | Sim          | Via OwnSand               | [Serviços vinculados](/pt-BR/guide/accounts-billing#set-up-billing), um perfil de executor Linux (com o ambiente de execução JavaScript SJE na imagem Linux para fluxos de trabalho em TypeScript) ou o OwnSand diretamente, e o SandCrew configurado para tarefas com agentes |
| DeliDev        | Sim          | Depende do produto        | Um instalador para desktop e acesso aos produtos que você usa                                                                                                                                                                                                                  |
| Lino           | Sim          | Para tarefas de IA        | Uma versão do Lino. A configuração de um computador para tarefas de IA exige faturamento do OwnSand.                                                                                                                                                                           |
| BYOA           | Não          | Não                       | Um agente de programação instalado. Para criar um aplicativo, também são necessários Rust, Node.js e Tauri 3.                                                                                                                                                                  |

Uma conta de faturamento exige uma assinatura de US$ 10 por mês. [Contas e faturamento](/pt-BR/guide/accounts-billing) descreve a conta de faturamento, e [Preços e uso](/pt-BR/guide/accounts-billing/prices) lista os preços.

Para o Gateway auto-hospedado ou o BYOA, vá diretamente ao guia do produto. Para produtos hospedados, consulte [Acesso ao Delino Console](/pt-BR/guide/getting-started/console). Siga as etapas de configuração do faturamento somente se sua organização usar o OwnSand, o SandRun, o SandFlow ou a inferência hospedada do Gateway Cloud.

## Entrar {#sign-in}

Entre no [Delino Console](https://console.delino.io). O Delino cria sua organização pessoal automaticamente.

Depois que você entra, o console abre sua organização pessoal. Consulte [Conta Delino](/pt-BR/guide/accounts-billing/account) para conhecer os métodos de login.

## Crie uma organização ou entre em uma existente {#organization}

Uma organização tem uma única lista de membros para todos os produtos. O OwnSand gerencia dispositivos e sandboxes. O SandRun gerencia perfis de executor e integrações. Os links dos produtos abrem sua organização pessoal. Para trabalhar com uma equipe, primeiro selecione a organização da equipe no Delino Console e depois abra o produto nessa organização.

- Para criar uma organização para uma equipe, selecione **Criar organização** e informe um nome e uma URL. Você se torna o proprietário.
- Em **Configurações** → **Membros**, o proprietário ou um administrador da equipe informa o endereço de e-mail do membro e compartilha o link do convite. O destinatário deve entrar com esse endereço de e-mail principal verificado e aceitar o convite em até 7 dias.
- O proprietário tem acesso de administrador a todos os produtos. Para todos os demais membros, inclusive os administradores da organização, o proprietário concede acesso a cada produto em **Configurações** → **Permissões**.

Uma organização do OwnSand precisa de uma conta de faturamento desde o início. Sem essa conta, o OwnSand rejeita novos dispositivos, sandboxes e snapshots. Para configurar o faturamento:

1. No [Delino Accounts](https://accounts.delino.io), crie uma conta de faturamento e inicie a assinatura.
2. No Delino Accounts, abra **Organizações** na conta de faturamento. Digite o slug da organização e selecione **Vincular serviços**.

Consulte [Contas e faturamento](/pt-BR/guide/accounts-billing#set-up-billing) para ver o procedimento completo.

## Instale as ferramentas de linha de comando

Você pode realizar a maioria das tarefas no Delino Console. Baixe estas ferramentas quando precisar delas.

- **Agente de dispositivo do OwnSand:** Em cada computador que executa sandboxes.
- **[Delino CLI](/pt-BR/guide/getting-started/cli):** Para scripts, transferências de arquivos, sessões de desenvolvimento, sessões do SandCrew, fluxos de trabalho do SandFlow e o servidor MCP do Delino.
- **Delino Gateway:** No servidor que executa o gateway.

A página [Downloads](/pt-BR/guide/getting-started/downloads) lista os arquivos e explica como verificá-los, instalá-los, atualizá-los e removê-los.

## Continue com um produto

1. **OwnSand:** [Adicione um dispositivo e crie um sandbox](/pt-BR/guide/ownsand).
2. **SandRun:** [Crie um perfil de executor](/pt-BR/guide/sandrun).
3. **Delino Gateway:** [Inicie o gateway e envie uma solicitação de teste](/pt-BR/guide/gateway).
4. **BYOA:** [Crie um pequeno aplicativo que executa um agente](/pt-BR/guide/byoa/quickstart).
5. **SandCrew:** [Permita um perfil e conecte um agente de programação](/pt-BR/guide/sandcrew/setup).
6. **SandFlow:** [Execute um fluxo de trabalho](/pt-BR/guide/sandflow).
7. **DeliDev:** [Instale o aplicativo para desktop](/pt-BR/guide/delidev/installation).
8. **Lino:** [Salve sua primeira nota](/pt-BR/guide/lino).
9. **Gateway Cloud:** [Configure a inferência hospedada ou o modo híbrido](/pt-BR/guide/gateway/cloud).

## Obtenha ajuda {#get-help}

Para relatar um problema, [abra uma issue no GitHub](https://github.com/delinoio/mono/issues/new). As issues do GitHub são públicas. Inclua estas informações:

- O produto e sua versão ou o nome do console.
- O sistema operacional e a arquitetura do processador, se você usa uma ferramenta de linha de comando ou um agente.
- As etapas, o resultado esperado e o resultado obtido.
- A mensagem de erro completa.

Não inclua chaves de API, tokens, links de convite, faturas nem outros dados privados.

Não abra uma issue pública para relatar um problema de segurança. Em vez disso, [envie um relatório privado pelo GitHub](https://github.com/delinoio/mono/security/advisories/new).
