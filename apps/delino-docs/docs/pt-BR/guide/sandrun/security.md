# Segurança e dados

O SandRun controla o trabalho, e seus dispositivos o executam. Esta página explica para onde vão os dados, quem pode lê-los e como substituir credenciais.

## Onde o trabalho é executado

- Cada job ou sessão é executado em sua própria máquina virtual em um dispositivo da sua organização do OwnSand. O SandRun não executa código de clientes em seus servidores.
- O SandRun usa cada sandbox para apenas um job ou uma sessão e depois o exclui junto com o disco.
- Um executor pode se conectar à internet. Ele não pode se conectar ao dispositivo nem à rede local dele.
- Os comandos e os jobs são executados como `root` na máquina virtual, não no dispositivo.

## O que o SandRun armazena

| Dados                                                                                        | Armazenamento pelo SandRun                             |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| Configurações e perfis de runner                                                             | Até você excluir esses dados ou a organização          |
| Chave de API pessoal                                                                         | Apenas um hash e os primeiros caracteres para exibição |
| Solicitações e executores: horários, estados, dispositivo, nome do repositório e nome do job | Por pelo menos 30 dias após o término                  |
| Rótulos de sessões de desenvolvimento                                                        | Junto com a solicitação                                |
| Eventos de auditoria                                                                         | 90 dias                                                |
| Comandos, variáveis de ambiente, saídas e arquivos                                           | Não são armazenados                                    |

Os comandos, as saídas e os arquivos das sessões de desenvolvimento passam pelo serviço do SandRun no trajeto de ida e volta até o dispositivo. As conexões são criptografadas, mas o SandRun processa os dados na memória para encaminhá-los. O SandRun não armazena esses dados nem os registra em logs. Não inclua segredos em nomes ou rótulos.

## Dados em outros serviços

- **GitHub Actions:** o executor envia os logs, os caches e os artefatos de um job diretamente ao GitHub.
- **OwnSand:** os snapshots exportados ficam no armazenamento da Delino. Todos os outros dados dos sandboxes permanecem nos dispositivos.

## Credenciais

| Credencial                        | Quem pode lê-la                                                                |
| --------------------------------- | ------------------------------------------------------------------------------ |
| Registro de um executor no GitHub | Código executado no job. O registro é válido para apenas um executor e um job. |
| Chave de API pessoal              | A pessoa que a criou, somente no momento da criação                            |

Uma sessão de desenvolvimento não recebe nenhuma credencial do SandRun. Ela contém apenas o que você copia ou envia para ela.

O SandRun usa os dispositivos do OwnSand da mesma organização, por isso você não precisa fornecer a ele uma chave de API do OwnSand.

## Quem pode ver o quê

- Todos os membros da organização do SandRun podem ver as solicitações, os nomes dos repositórios e dos jobs, os rótulos das sessões de desenvolvimento e os eventos de auditoria.
- Somente o proprietário de uma sessão de desenvolvimento pode executar comandos e ler arquivos nela. Essa regra também se aplica aos administradores.
- Os membros e as chaves de API da organização não podem executar comandos nos sandboxes dos executores por meio do OwnSand. Uma pessoa com acesso de administrador a um dispositivo pode ler os sandboxes nele. Conceda esse acesso apenas a pessoas a quem você confiaria todo o seu trabalho.

## Recomendações

1. Não salve credenciais em modelos. Qualquer trabalho que use o modelo pode lê-las.
2. Defina prazos de validade curtos para as chaves de API pessoais e use uma chave para cada programa.
3. Não execute jobs de repositórios públicos, a menos que você aceite que um fork possa executar código nos seus dispositivos. Consulte [GitHub Actions](/pt-BR/guide/sandrun/github-actions).
4. Consulte os [eventos de auditoria](/pt-BR/guide/sandrun/organization) regularmente.

## Substituir uma credencial

| Credencial           | Etapas                                                                                                                                             |
| -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Chave de API pessoal | Crie uma nova chave, faça seus programas usarem a nova e depois revogue a chave antiga. Consulte [Organização](/pt-BR/guide/sandrun/organization). |
| GitHub App           | Nenhuma ação necessária. O SandRun cria um novo registro para cada executor.                                                                       |

Se uma chave de API pessoal tiver vazado, revogue-a primeiro. Os programas que a usam param de funcionar até você fornecer uma nova chave a eles.

## Acesso à rede

| Origem                         | Destino                                                                                    |
| ------------------------------ | ------------------------------------------------------------------------------------------ |
| Seu computador (CLI, MCP, SDK) | `https://sandrun.api.delino.io`                                                            |
| Navegador                      | `https://console.delino.io`, `https://sandrun.api.delino.io` e a página de login da Delino |
| Executor do GitHub Actions     | GitHub e os servidores que seus jobs usam                                                  |

O SandRun nunca se conecta diretamente à sua rede. Ele usa a conexão aberta pelo agente do OwnSand no dispositivo.

## Relatar um problema de segurança

Não abra uma issue pública. [Envie um relato privado no GitHub](https://github.com/delinoio/mono/security/advisories/new).
