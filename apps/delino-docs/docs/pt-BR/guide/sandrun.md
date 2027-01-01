# SandRun

O SandRun executa jobs do GitHub Actions e sessões de desenvolvimento nos dispositivos de uma organização do OwnSand. Cada job ou sessão recebe um novo sandbox, e o SandRun exclui o sandbox quando o trabalho termina.

O SandRun é voltado para equipes que já têm algumas máquinas e querem usar todas elas para todos os tipos de trabalho. Jobs de CI e builds aguardam em uma única fila, de modo que nenhum dispositivo fica ocioso à espera de um tipo de trabalho enquanto outro aguarda na fila.

## Tipos de trabalho

| Trabalho                   | Como começa                                                                                    |
| -------------------------- | ---------------------------------------------------------------------------------------------- |
| Jobs do GitHub Actions     | Um job de um fluxo de trabalho usa o rótulo de um perfil de executor.                          |
| Sessões de desenvolvimento | Um membro ou um agente de programação cria um sandbox para compilar e testar em outro sistema. |

As sessões de desenvolvimento do SandRun continuam com suporte para compatibilidade. Para novos fluxos de trabalho de desenvolvimento, use diretamente [sandboxes do OwnSand](/pt-BR/guide/ownsand/sandboxes), [sessões do SandCrew](/pt-BR/guide/sandcrew) ou [fluxos de trabalho do SandFlow](/pt-BR/guide/sandflow).

## Conceitos

- Uma **organização** reúne os membros, as configurações e a fila. O SandRun usa os dispositivos do OwnSand da mesma organização, por isso você não precisa fornecer a ele uma chave de API do OwnSand.
- Um **perfil de executor** descreve um tipo de executor: o tipo de trabalho, o sistema operacional convidado, a imagem, os recursos, os limites de tempo e a prioridade.
- Uma **solicitação** é uma unidade de trabalho: um job ou uma sessão de desenvolvimento. Ela aguarda na fila até que um dispositivo tenha capacidade disponível.
- Um **executor** é um sandbox do OwnSand que o SandRun cria a partir de um perfil de executor. Ele atende a no máximo uma solicitação e nunca é reutilizado.

Todo trabalho segue estas etapas:

1. Um evento cria uma solicitação para um perfil de executor, e a solicitação entra na fila.
2. O SandRun solicita um sandbox ao OwnSand. O OwnSand seleciona um dispositivo com recursos livres suficientes.
3. O SandRun prepara o sandbox e inicia o trabalho.
4. O trabalho termina, e o SandRun exclui o sandbox com todos os seus arquivos.

## Plataformas compatíveis

| Item                               | Compatibilidade                                                                                                         |
| ---------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| Sistemas convidados dos executores | Linux e macOS                                                                                                           |
| Dispositivos                       | Todos os [dispositivos do OwnSand](/pt-BR/guide/ownsand). Os executores com macOS precisam de um Mac com chip da Apple. |
| CLI do Delino                      | Linux, macOS e Windows, nas arquiteturas `amd64` e `arm64`                                                              |
| Arquitetura de um executor         | A mesma arquitetura do dispositivo em que ele é executado                                                               |

## Limitações atuais

- Os executores ainda não podem usar o Windows. Os convidados Windows do OwnSand não têm a rede de saída de que o SandRun precisa, por isso os perfis de executor oferecem apenas Linux e macOS.
- Os jobs do GitHub Actions precisam de uma organização do GitHub no github.com. O SandRun não oferece suporte a repositórios de contas pessoais nem ao GitHub Enterprise Server.
- A CLI funciona com uma chave de API pessoal, e esse tipo de chave funciona apenas para sessões de desenvolvimento. Use o console para todas as outras tarefas. Consulte a [Referência da CLI](/pt-BR/guide/sandrun/cli).
- As sessões de desenvolvimento não têm terminal interativo nem entrada padrão. Também não é possível encaminhar uma porta.
- O SandRun não interrompe trabalhos em execução para dar lugar a trabalhos de prioridade mais alta.
- O SandRun não envia notificações e não tem um webhook público.

## Custos

O SandRun cobra 5 créditos por job de CI iniciado em um executor do SandRun. [Vincule uma conta de faturamento](/pt-BR/guide/accounts-billing#set-up-billing) antes de executar jobs. O OwnSand cobra os [preços de uso](/pt-BR/guide/accounts-billing/prices) habituais pelos sandboxes que o SandRun cria. O SandRun acessa os sandboxes por meio do relay da Delino, portanto a saída dos comandos e as transferências de arquivos das sessões de desenvolvimento contam como dados de relay.

## Encontre uma página

| Tarefa                                                               | Página                                                            |
| -------------------------------------------------------------------- | ----------------------------------------------------------------- |
| Configurar o SandRun e executar o primeiro comando                   | [Início rápido](/pt-BR/guide/sandrun/quickstart)                  |
| Verifique o pool de dispositivos                                     | [Usar dispositivos do OwnSand](/pt-BR/guide/sandrun/ownsand-link) |
| Criar uma imagem com as ferramentas necessárias para o trabalho      | [Imagens de executores](/pt-BR/guide/sandrun/images)              |
| Definir recursos, limites de tempo e prioridades                     | [Perfis de executor](/pt-BR/guide/sandrun/profiles)               |
| Executar jobs de CI                                                  | [GitHub Actions](/pt-BR/guide/sandrun/github-actions)             |
| Compilar e testar em outro sistema a partir do seu computador        | [Sessões de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions)   |
| Permitir que um agente de programação use sessões de desenvolvimento | [Servidor MCP](/pt-BR/guide/sandrun/mcp)                          |
| Entender por que um trabalho está aguardando ou terminou             | [Fila e executores](/pt-BR/guide/sandrun/queue)                   |
| Gerenciar pessoas, chaves e configurações                            | [Organização](/pt-BR/guide/sandrun/organization)                  |
| Consultar comandos e opções                                          | [Referência da CLI](/pt-BR/guide/sandrun/cli)                     |
| Usar sessões de desenvolvimento em um programa em Go                 | [SDK para Go](/pt-BR/guide/sandrun/go-sdk)                        |
| Verificar o que o SandRun armazena e quem pode ler esses dados       | [Segurança e dados](/pt-BR/guide/sandrun/security)                |
| Resolver um problema                                                 | [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting)      |
