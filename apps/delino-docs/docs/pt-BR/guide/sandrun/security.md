# Segurança e dados

O SandRun controla o trabalho, e seus dispositivos o executam. Esta página explica para onde vão os dados, quem pode lê-los e como substituir credenciais.

## Onde o trabalho é executado

- Cada tarefa ou sessão é executada em uma máquina virtual própria em um dispositivo da sua organização do OwnSand. O SandRun não executa código de clientes nos próprios servidores.
- O SandRun usa um sandbox para uma única tarefa ou sessão e depois o exclui junto com o disco.
- Um executor pode se conectar à internet. Ele não pode se conectar ao dispositivo nem à rede local do dispositivo.
- Os comandos e as tarefas são executados como `root` na máquina virtual, não no dispositivo.

## O que o SandRun armazena

| Dados                                                                                           | Armazenamento pelo SandRun                             |
| ----------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| Configurações e perfis de executores                                                            | Até você excluir esses itens ou a organização          |
| Chave de API pessoal                                                                            | Apenas um hash e os primeiros caracteres para exibição |
| Solicitações e executores: horários, estados, dispositivo, nome do repositório e nome da tarefa | Por pelo menos 30 dias após o término                  |
| Rótulos de sessões de desenvolvimento                                                           | Junto com a solicitação                                |
| Eventos de auditoria                                                                            | Por 90 dias                                            |
| Comandos, variáveis de ambiente, saídas e arquivos                                              | Não são armazenados                                    |

Os comandos, as saídas e os arquivos das sessões de desenvolvimento passam pelo serviço SandRun no trajeto de ida e volta ao dispositivo. As conexões são criptografadas, mas o SandRun processa os dados na memória para encaminhá-los. O SandRun não armazena esses dados nem os registra em logs. Não inclua segredos em nomes ou rótulos.

## Dados em outros serviços

- **GitHub Actions:** O executor envia os logs, os caches e os artefatos de uma tarefa diretamente ao GitHub.
- **OwnSand:** Os snapshots exportados são mantidos no armazenamento da Delino. Todos os outros dados dos sandboxes permanecem nos dispositivos.

## Credenciais

| Credencial                        | Quem pode lê-la                                                                    |
| --------------------------------- | ---------------------------------------------------------------------------------- |
| Registro de um executor no GitHub | O código da tarefa. O registro é válido para um único executor e uma única tarefa. |
| Chave de API pessoal              | A pessoa que a criou, apenas no momento da criação                                 |

Uma sessão de desenvolvimento não recebe nenhuma credencial do SandRun. Ela contém apenas o que você copia ou envia para ela.

O SandRun usa os dispositivos do OwnSand da mesma organização, portanto você não precisa compartilhar uma chave de API do OwnSand com o SandRun.

## Quem pode ver o quê

- Os membros do SandRun podem ver solicitações, nomes de repositórios e tarefas, rótulos de sessões de desenvolvimento e eventos de auditoria. As sessões que outro produto inicia em seu nome não aparecem na lista de sessões nem na fila do SandRun.
- Somente o proprietário de uma sessão de desenvolvimento pode executar comandos e ler arquivos nela. Essa regra também se aplica aos administradores.
- Os membros e as chaves de API da organização não podem executar comandos nos sandboxes dos executores por meio do OwnSand. Uma pessoa com acesso de administrador a um dispositivo pode ler os sandboxes nele. Conceda esse acesso apenas a pessoas em quem você confia para ter acesso a todo o trabalho.

## Recomendações

1. Não salve credenciais em modelos. Qualquer tarefa ou sessão que use o modelo poderá lê-las.
2. Use prazos de validade curtos para as chaves de API pessoais e uma chave para cada programa.
3. Não execute tarefas de repositórios públicos a menos que você aceite que um fork possa executar código nos seus dispositivos. Consulte [GitHub Actions](/pt-BR/guide/sandrun/github-actions).
4. Consulte os [eventos de auditoria](/pt-BR/guide/sandrun/organization) regularmente.

## Substituir uma credencial

| Credencial           | Etapas                                                                                                                                                |
| -------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| Chave de API pessoal | Crie uma nova chave, configure seus programas para usá-la e depois revogue a chave antiga. Consulte [Organização](/pt-BR/guide/sandrun/organization). |
| GitHub App           | Nenhuma ação necessária. O SandRun cria um novo registro para cada executor.                                                                          |

Se uma chave de API pessoal tiver vazado, revogue-a primeiro. Os programas que a usam deixarão de funcionar até que você forneça uma nova chave a eles.

## Acesso à rede

| Origem                         | Destino                                                                                    |
| ------------------------------ | ------------------------------------------------------------------------------------------ |
| Seu computador (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                            |
| Navegador                      | `https://console.delino.io`, `https://sandrun.api.delino.io` e a página de login da Delino |
| Executor do GitHub Actions     | GitHub e os servidores que suas tarefas usam                                               |

O SandRun nunca se conecta diretamente à sua rede. Ele usa a conexão que o agente do OwnSand abre no dispositivo.

## Relatar um problema de segurança

Não relate um problema de segurança em público. [Envie um relatório privado pelo GitHub](https://github.com/delinoio/mono/security/advisories/new).
