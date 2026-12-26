# Solução de problemas

Procure o estado ou a mensagem que aparece para você. As páginas **Solicitações** e **Runners** no [console do SandRun](https://sandrun.delino.io) mostram o **Motivo do encerramento** das tarefas que falharam. A página [Fila e runners](/pt-BR/guide/sandrun/queue) explica todos os estados e motivos.

## Configuração

| Mensagem ou problema                                                                            | Causa e solução                                                                                                              |
| ----------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)`                    | Você inseriu outro tipo de chave. Crie uma chave no console do OwnSand, não no SandRun.                                      |
| `invalid ownsand_api_key: OwnSand rejected the key`                                             | A chave está incorreta ou foi revogada. Crie uma nova chave.                                                                 |
| `invalid ownsand_api_key: the key does not belong to OwnSand organization ...`                  | O ID da organização e a chave pertencem a organizações diferentes.                                                           |
| `another SandRun organization links this OwnSand organization`                                  | Uma organização do OwnSand só pode ser vinculada a uma organização do SandRun. Remova o outro vínculo primeiro.              |
| **O despacho foi interrompido**                                                                 | O OwnSand rejeitou a chave de API salva. [Substitua a chave](/pt-BR/guide/sandrun/ownsand-link).                             |
| **Nenhum dispositivo** em **Pool de dispositivos**                                              | A organização do OwnSand não tem dispositivos. [Adicione um dispositivo](/pt-BR/guide/ownsand/quickstart).                   |
| `invalid state: unknown, expired, already used or created by another user or organization; ...` | O link de instalação do GitHub foi criado há mais de 10 minutos ou já foi usado. Selecione **Conectar ao GitHub** novamente. |
| `the installation is on a personal account; ...`                                                | Instale o aplicativo em uma organização do GitHub.                                                                           |
| `the installation is linked to another SandRun organization`                                    | Primeiro, desvincule a instalação na outra organização do SandRun.                                                           |
| `invalid source.ownsand_template_id: the linked OwnSand organization has no such template`      | O ID do modelo está incorreto ou o modelo está em outra organização do OwnSand. Insira o ID do modelo, não o do snapshot.    |
| `a runner profile names this agent integration; delete the profile first`                       | Primeiro, exclua os perfis de runner da integração.                                                                          |

## Uma solicitação permanece na fila

1. Se o console mostrar **O despacho foi interrompido**, substitua a chave de API do OwnSand.
2. Na página **Visão geral**, examine o **Pool de dispositivos**. Um dispositivo precisa estar **Online** e ter vCPUs, memória e espaço em disco livres suficientes para o perfil. Os sandboxes que não foram criados pelo SandRun também consomem recursos.
3. No caso do macOS, conte os sandboxes do macOS no Mac. O limite é de dois. Com um modelo do macOS, apenas um sandbox dessa origem pode ser executado por vez, e o sandbox a partir do qual você criou o modelo também entra nessa contagem. Consulte [Imagens de runner](/pt-BR/guide/sandrun/images).
4. Se um runner permanecer no estado **Em criação**, verifique a situação do faturamento no OwnSand. Sem créditos ou uma assinatura ativa, o OwnSand rejeita novos sandboxes. A solicitação prossegue depois que você regulariza o [faturamento](/pt-BR/guide/accounts-billing/non-payment).
5. Se outras solicitações tiverem prioridade mais alta, aguarde ou altere a prioridade no perfil. A alteração se aplica apenas a novas solicitações.

## Nenhum dispositivo elegível

Nenhum dispositivo consegue executar o perfil, mesmo quando está ocioso. As causas mais comuns são:

- O perfil exige mais vCPUs, memória ou espaço em disco do que os limites de cada dispositivo permitem.
- Você não definiu limites para o dispositivo no OwnSand. Um dispositivo novo não executa sandboxes até que um administrador defina esses limites.
- O sistema operacional convidado é o macOS, mas nenhum Mac com chip da Apple tem a imagem base do macOS.
- O modelo foi criado a partir de um snapshot que não foi exportado, e o dispositivo com o snapshot não está mais disponível na organização.
- A arquitetura do modelo é diferente da arquitetura dos dispositivos.

## Falha ao iniciar o runner

O SandRun fez três tentativas. O console não mostra a causa detalhada. Crie um sandbox a partir da mesma origem no OwnSand e verifique os seguintes itens:

1. A imagem tem todas as [ferramentas para esse tipo de tarefa](/pt-BR/guide/sandrun/images). A imagem base do Linux que contém apenas o BusyBox não consegue executar trabalhos do GitHub Actions nem sessões de agente.
2. O sandbox consegue se conectar à internet e fazer downloads de `github.com`, `cursor.com` ou `cli.devin.ai`.
3. O disco do perfil é pelo menos tão grande quanto o disco do modelo e tem espaço para o programa do runner.
4. No caso de sessões de desenvolvimento, o caminho do espaço de trabalho não corresponde ao caminho de um arquivo existente.
5. No caso de um modelo do OwnSand, o modelo ainda existe.

## GitHub Actions

| Problema                                                                                        | Causa e solução                                                                                                                                                                                                                                           |
| ----------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| O trabalho está na fila do GitHub, mas o SandRun não mostra nenhuma solicitação                 | O aplicativo não está instalado no repositório, `runs-on` contém outros rótulos além de um único rótulo do SandRun e de `self-hosted`, nenhum perfil tem esse nome ou a instalação não está **Ativa**. Corrija o problema e execute o trabalho novamente. |
| Um runner está no estado **Aguardando trabalho**, mas o trabalho permanece na fila              | O grupo de runners não permite o uso pelo repositório. Altere o grupo nas configurações da organização do GitHub.                                                                                                                                         |
| A solicitação está **Expirada**, e o trabalho permanece na fila                                 | A solicitação esperou tempo demais. Cancele o trabalho no GitHub e execute-o novamente ou aumente o tempo máximo de espera na fila definido no perfil.                                                                                                    |
| O trabalho é interrompido e o GitHub informa que perdeu a conexão com o runner                  | Verifique o motivo do encerramento do runner. Para `MAX_TTL_EXPIRED`, aumente o TTL máximo. Para outros motivos, examine o dispositivo.                                                                                                                   |
| Uma etapa falha com `command not found`                                                         | A ferramenta não está na imagem. Adicione-a ao [modelo](/pt-BR/guide/sandrun/images) ou instale-a durante a execução do trabalho.                                                                                                                         |
| Não é possível salvar um perfil: `a previous runner profile still holds this GitHub label; ...` | Um runner de um perfil anterior com esse nome ainda está em execução. Aguarde até que ele termine e tente novamente.                                                                                                                                      |

## Sessões de agente

| Problema                                                         | Causa e solução                                                                                                                                                                                                  |
| ---------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Nenhuma solicitação aparece para uma sessão                      | A integração não tem um perfil de runner, o vínculo com o OwnSand não está ativo, a credencial é inválida ou o nome do pool ou do outpost está incorreto. Verifique esses itens e insira a credencial novamente. |
| `invalid guest_os: no guest OS is verified for OPENAI_CODEX yet` | O OpenAI Codex não está disponível nesta versão.                                                                                                                                                                 |
| A sessão é iniciada, mas não consegue clonar o repositório       | A imagem não tem uma credencial do Git para o repositório privado. Consulte a seção do seu fornecedor em [Sessões de agente](/pt-BR/guide/sandrun/agent-sessions).                                               |
| **Runner perdido** durante uma sessão                            | O sandbox atingiu um limite de tempo ou o programa do agente foi interrompido. Verifique o motivo do encerramento do runner.                                                                                     |
| Não é possível excluir a integração                              | Um perfil de runner ainda a utiliza ou uma sessão ainda está ativa.                                                                                                                                              |

## CLI e sessões de desenvolvimento

| Mensagem                                                                           | Causa e solução                                                                                                                             |
| ---------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'sandrun login' or set SANDRUN_API_KEY`                        | A variável `SANDRUN_API_KEY` não está definida neste terminal.                                                                              |
| `logto: the tenant endpoint and the application ID are required ...`               | O comando `sandrun login` não está disponível nesta versão. Use uma chave de API. Consulte a [Referência da CLI](/pt-BR/guide/sandrun/cli). |
| `unauthenticated: invalid personal API key`                                        | A chave está incorreta, expirou ou foi revogada. Crie uma nova chave.                                                                       |
| `permission_denied: a personal API key is accepted only on DevSessionService RPCs` | O comando exige que você faça login. Use o console.                                                                                         |
| `not_found: organization not found`                                                | A chave pertence a outra organização ou você não é mais membro da organização. Verifique `--org` e `SANDRUN_ORG`.                           |
| `this command needs an organization: ...`                                          | Execute `sandrun org use <organization-id>`.                                                                                                |
| `no dev session profile is named "..."`                                            | Use um nome listado por `sandrun session profiles`. Os perfis de outros tipos de tarefa não aparecem nessa lista.                           |
| `the per-user dev session limit of the organization is reached`                    | Exclua uma sessão de que não precisa ou peça a um administrador que aumente o limite.                                                       |
| `the dev session is not RUNNING`                                                   | A sessão está aguardando, está sendo iniciada ou já terminou. Execute `sandrun session get <session-id>`.                                   |
| `only the session owner can run commands and transfer files`                       | Você não pode usar a sessão de outro membro. Crie sua própria sessão.                                                                       |
| `the command could not start (program-not-found): ...`                             | O programa não está na imagem ou no `PATH`. Para comandos de shell, use `sh -c`.                                                            |
| `rate limit exceeded; retry in ... s`                                              | Houve muitas tentativas malsucedidas com uma chave de API. Verifique a chave e aguarde.                                                     |

## Sincronização e download

| Mensagem                                                                 | Causa e solução                                                                                                                             |
| ------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `the local directory is not in a Git working tree`                       | O comando `sync` só funciona em um repositório Git. Para um diretório novo, execute `git init`. Não é necessário fazer commit dos arquivos. |
| `sandrun: sync needs git on the local machine`                           | Instale o Git e verifique se ele está no `PATH`.                                                                                            |
| `another sync runs in this dev session (the sync lock exists); ...`      | Aguarde a conclusão da outra execução de `sync`. Se não houver nenhuma em andamento, adicione `--force`.                                    |
| `sync limit exceeded (at most 100 MiB per file and 2 GiB in total): ...` | Adicione o arquivo ao `.gitignore` ou faça o download dele na sessão com um comando.                                                        |
| `paths differ only in case, and the guest file system ignores case: ...` | Renomeie um dos arquivos. O macOS não consegue salvar os dois.                                                                              |
| Um arquivo não aparece no espaço de trabalho                             | O Git ignora o arquivo ou ele está em um submódulo. O comando `git status --ignored` mostra os arquivos ignorados.                          |
| `the guest path ... does not exist`                                      | Os caminhos relativos partem do caminho do espaço de trabalho. Verifique o arquivo com `sandrun session exec <session-id> -- ls`.           |

## Servidor MCP

| Problema                                                 | Causa e solução                                                                                                                                                                                       |
| -------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| O agente não encontra `sandrun`                          | Use o caminho completo do programa em `command`.                                                                                                                                                      |
| As ferramentas retornam `unauthenticated: not signed in` | O agente não passou `SANDRUN_API_KEY` para o servidor. Verifique `env` ou `env_vars` na [configuração](/pt-BR/guide/sandrun/mcp) e inicie o agente em um terminal no qual a variável esteja definida. |
| `exec` retorna o nome da variável em `missing_env`       | A variável indicada por `--pass-env` não está definida no ambiente do servidor.                                                                                                                       |
| `transfer_status` retorna `not_found`                    | O servidor foi reiniciado ou a transferência é antiga demais. Inicie novamente a operação de `sync` ou `download`.                                                                                    |

## Obter ajuda

Se o problema persistir, abra uma issue no [repositório da Delino no GitHub](https://github.com/delinoio/mono/issues). Informe a versão da CLI, o ID da solicitação ou do runner e o horário. A página **Runners** e o comando `sandrun session get` mostram os IDs. Não inclua chaves nem dados sigilosos da saída dos comandos.
