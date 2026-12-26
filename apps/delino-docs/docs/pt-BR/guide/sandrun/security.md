# Segurança e dados

O SandRun controla o trabalho, e seus dispositivos o executam. Esta página explica para onde vão os dados, quem pode lê-los e como substituir credenciais.

## Onde o trabalho é executado

- Cada tarefa ou sessão é executada em sua própria máquina virtual em um dispositivo da sua organização do OwnSand. O SandRun não executa código de clientes em seus servidores.
- O SandRun usa cada sandbox para apenas uma tarefa ou sessão e depois o exclui junto com o disco.
- Um runner pode se conectar à internet. Ele não pode se conectar ao dispositivo nem à rede local dele.
- Os comandos e as tarefas são executados como `root` na máquina virtual, não no dispositivo.

## O que o SandRun armazena

| Dados                                                                                        | Armazenamento pelo SandRun                             |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| Organização, membros, convites, configurações e perfis de runners                            | Até você excluir esses dados ou a organização          |
| Chave de API do OwnSand e credenciais de fornecedores                                        | Criptografadas, até você substituí-las ou removê-las   |
| Chaves de API pessoais e links de convite                                                    | Apenas um hash e os primeiros caracteres para exibição |
| Solicitações e runners: horários, estados, dispositivo, nome do repositório e nome da tarefa | Por pelo menos 30 dias após o término                  |
| Rótulos de sessões de desenvolvimento                                                        | Junto com a solicitação                                |
| Eventos de auditoria                                                                         | 90 dias                                                |
| Comandos, variáveis de ambiente, saídas e arquivos                                           | Não são armazenados                                    |

Os comandos, as saídas e os arquivos das sessões de desenvolvimento passam pelo serviço do SandRun no trajeto de ida e volta até o dispositivo. As conexões são criptografadas, mas o SandRun processa os dados na memória para encaminhá-los. O SandRun não armazena esses dados nem os registra em logs. Não inclua segredos em nomes ou rótulos.

## Dados em outros serviços

- **GitHub Actions:** o runner envia os logs, os caches e os artefatos de uma tarefa diretamente ao GitHub.
- **Sessões de agentes:** o programa do agente envia o conteúdo da sessão, como arquivos, saídas de comandos e capturas de tela, ao fornecedor. Aplicam-se as políticas do fornecedor.
- **OwnSand:** os snapshots exportados ficam no armazenamento da Delino. Todos os outros dados dos sandboxes permanecem nos dispositivos.

## Credenciais

| Credencial                                 | Quem pode lê-la                                                                                     |
| ------------------------------------------ | --------------------------------------------------------------------------------------------------- |
| Chave de API do OwnSand                    | Ninguém depois que você a salva. O SandRun a usa para criar sandboxes. Ela nunca fica em um runner. |
| Chave de ambiente do Claude Code           | Ninguém. O runner recebe uma credencial válida para apenas uma sessão.                              |
| Token de API do Devin                      | Ninguém. Ele nunca fica em um runner.                                                               |
| Chave de API da conta de serviço do Cursor | Ninguém. Ela nunca fica em um runner.                                                               |
| Token de sessão do Cursor                  | Código executado nessa sessão do Cursor. Ele funciona apenas nessa sessão.                          |
| Token de outpost do Devin                  | Código executado em uma sessão do Devin                                                             |
| Registro de um runner no GitHub            | Código executado na tarefa. O registro é válido para apenas um runner e uma tarefa.                 |
| Chave de API pessoal                       | A pessoa que a criou, no momento da criação                                                         |

Uma sessão de desenvolvimento não recebe nenhuma credencial do SandRun. Ela contém apenas o que você copia ou envia para ela.

## Quem pode ver o quê

- Todos os membros da organização do SandRun podem ver as solicitações, os nomes dos repositórios e das tarefas, os rótulos das sessões de desenvolvimento e os eventos de auditoria.
- Somente o proprietário de uma sessão de desenvolvimento pode executar comandos e ler arquivos nela. Essa regra também se aplica aos administradores.
- Os membros e as chaves de API da organização do **OwnSand** podem executar comandos em todos os sandboxes. Uma pessoa com acesso de administrador a um dispositivo pode ler os sandboxes nele. Conceda esse acesso apenas a pessoas a quem você confiaria todo o seu trabalho.

## Recomendações

1. Use uma chave de API do OwnSand, uma conta de fornecedor e um outpost exclusivos para o SandRun.
2. Não salve credenciais em modelos. Qualquer trabalho que use o modelo pode lê-las.
3. Defina prazos de validade curtos para as chaves de API pessoais e use uma chave para cada programa.
4. Não execute tarefas de repositórios públicos, a menos que você aceite que um fork possa executar código nos seus dispositivos. Consulte [GitHub Actions](/pt-BR/guide/sandrun/github-actions).
5. Para o Claude Code, o Cursor e o Devin, limite quem pode iniciar sessões nas configurações do fornecedor.
6. Consulte os [eventos de auditoria](/pt-BR/guide/sandrun/organization) regularmente.

## Substituir uma credencial

| Credencial               | Etapas                                                                                                                                                                                         |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Chave de API do OwnSand  | Crie uma nova chave no OwnSand, selecione **Substituir chave de API** em **Integrações** e depois revogue a chave antiga. Consulte [Vínculo com o OwnSand](/pt-BR/guide/sandrun/ownsand-link). |
| Credencial de fornecedor | Crie uma nova credencial no serviço do fornecedor, selecione **Editar** na integração, insira o valor e depois revogue a credencial antiga.                                                    |
| Chave de API pessoal     | Crie uma nova chave, atualize seus programas e depois revogue a chave antiga. Consulte [Organização](/pt-BR/guide/sandrun/organization).                                                       |
| GitHub App               | Nenhuma ação necessária. O SandRun cria um novo registro para cada runner.                                                                                                                     |

Se outras pessoas tiverem tomado conhecimento de uma credencial, revogue-a primeiro. O trabalho fica interrompido até você inserir a nova credencial.

## Acesso à rede

| Origem                         | Destino                                                                                    |
| ------------------------------ | ------------------------------------------------------------------------------------------ |
| Seu computador (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                            |
| Navegador                      | `https://sandrun.delino.io`, `https://sandrun.api.delino.io` e a página de login da Delino |
| Runner do GitHub Actions       | GitHub e os servidores que suas tarefas usam                                               |
| Runner de sessões de agentes   | O fornecedor, seu serviço de hospedagem Git e os servidores que a sessão usa               |

O SandRun nunca se conecta diretamente à sua rede. Ele usa a conexão aberta pelo agente do OwnSand no dispositivo.

## Relatar um problema de segurança

Não abra uma issue pública. [Envie um relato privado no GitHub](https://github.com/delinoio/mono/security/advisories/new).
