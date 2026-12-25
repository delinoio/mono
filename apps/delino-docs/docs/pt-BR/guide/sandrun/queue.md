# Fila e runners

O SandRun tem uma fila para cada organização. Os jobs do GitHub, as sessões de agente e as sessões de desenvolvimento aguardam juntos nessa fila. Esta página explica a ordem da fila, os estados das tarefas e os motivos do encerramento delas.

## Onde acompanhar as tarefas

| Página do console              | Conteúdo                                                                                                                                    |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------- |
| **Visão geral**                | As solicitações em espera na ordem da fila, os runners por estado e os recursos de cada dispositivo. A página é atualizada automaticamente. |
| **Solicitações**               | Todas as solicitações, com filtros por tipo, perfil de runner e estado. Selecione **Mostrar solicitações encerradas** para ver o histórico. |
| **Runners**                    | Todos os runners e seus respectivos dispositivos. Selecione **Mostrar runners encerrados** para ver o histórico.                            |
| **Sessões de desenvolvimento** | As sessões de desenvolvimento de todos os membros                                                                                           |

O SandRun mantém os registros das solicitações e dos runners encerrados por pelo menos 30 dias.

## Ordem da fila

1. O SandRun inicia primeiro a solicitação com a prioridade mais alta. Entre solicitações com a mesma prioridade, a mais antiga vem primeiro. A prioridade é definida pelo perfil de runner.
2. Se houver um runner pré-aquecido do perfil pronto para uso, ele será atribuído à solicitação.
3. Caso contrário, o SandRun solicita um novo sandbox ao OwnSand. O OwnSand seleciona um dispositivo compatível com o sistema convidado e com vCPUs, memória e espaço em disco livres suficientes.
4. Se nenhum dispositivo tiver recursos livres suficientes, a solicitação fica em espera. O SandRun exclui um runner pré-aquecido de outro perfil, se houver, para liberar capacidade.
5. O SandRun passa para a próxima solicitação. Uma solicitação pequena pode ser iniciada antes de uma grande para a qual não há recursos suficientes.

O SandRun nunca interrompe uma tarefa em execução para atender a outra solicitação. Ele tenta novamente quando um runner é encerrado e, no mínimo, a cada 15 segundos.

Uma solicitação grande pode esperar por muito tempo enquanto as pequenas usam a capacidade livre. Atribua a ela uma prioridade mais alta ou reserve um dispositivo para ela configurando limites no OwnSand.

## Estados de uma solicitação

| Estado          | Significado                                                                                                                          |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| **Na fila**     | A solicitação aguarda um runner. Um job do GitHub permanece nesse estado até que o GitHub o atribua a um runner.                     |
| **Iniciando**   | Uma sessão de agente ou de desenvolvimento já tem um sandbox, e o SandRun está preparando o ambiente.                                |
| **Em execução** | O job ou a sessão está em execução.                                                                                                  |
| **Encerrada**   | A tarefa foi encerrada. O SandRun não mostra se um job do GitHub foi concluído com êxito.                                            |
| **Cancelada**   | A solicitação foi encerrada antes de ser iniciada por ação de um usuário ou da origem da tarefa ou pela remoção de uma configuração. |
| **Expirada**    | A solicitação ultrapassou o tempo máximo de espera na fila.                                                                          |
| **Com falha**   | Não foi possível iniciar o runner ou ele foi perdido.                                                                                |

## Motivos de encerramento de uma solicitação

| Motivo do encerramento                      | Causa                                                                                                                            | O que você pode fazer                                                                                         |
| ------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| **Concluída**                               | O job ou a sessão terminou normalmente.                                                                                          | —                                                                                                             |
| **Cancelada pela origem**                   | O GitHub ou o fornecedor cancelou a tarefa antes do início.                                                                      | —                                                                                                             |
| **Cancelada pelo usuário**                  | Um proprietário, um administrador ou o proprietário da sessão de desenvolvimento cancelou a solicitação.                         | —                                                                                                             |
| **Tempo máximo de espera na fila atingido** | Nenhum dispositivo teve capacidade livre a tempo.                                                                                | Aumente o tempo máximo de espera na fila ou a prioridade ou adicione capacidade.                              |
| **Nenhum dispositivo elegível**             | Nenhum dispositivo pode executar o perfil, mesmo quando ocioso.                                                                  | Compare o sistema convidado, a imagem e os recursos do perfil com seus dispositivos e os respectivos limites. |
| **Falha ao iniciar o runner**               | Três tentativas de iniciar um runner falharam.                                                                                   | Teste a imagem. Consulte [Imagens de runner](/pt-BR/guide/sandrun/images).                                    |
| **Runner perdido**                          | O sandbox foi encerrado ou o programa do agente parou com um erro. Isso inclui sessões de agente que atingem um limite de tempo. | Verifique o **Motivo do encerramento** do runner. Aumente o TTL máximo se o motivo for um limite de tempo.    |
| **Perfil excluído**                         | Alguém excluiu o perfil de runner.                                                                                               | Crie o perfil novamente e reinicie a tarefa.                                                                  |
| **Integração removida**                     | Alguém removeu o vínculo com o OwnSand ou a instalação do GitHub, ou o GitHub suspendeu o aplicativo.                            | Restabeleça a conexão e reinicie a tarefa.                                                                    |
| **Sessão excluída**                         | Alguém excluiu a sessão de desenvolvimento ou o runner dela.                                                                     | —                                                                                                             |
| **TTL da sessão expirado**                  | A sessão de desenvolvimento atingiu o TTL de inatividade ou o TTL máximo.                                                        | Aumente os limites de tempo do perfil.                                                                        |
| **Membro removido**                         | O proprietário da sessão de desenvolvimento saiu da organização.                                                                 | —                                                                                                             |

Quando ocorre uma falha ao iniciar um runner, o SandRun exclui o sandbox e recoloca a solicitação na posição original da fila. Após a terceira tentativa malsucedida, a solicitação é encerrada.

## Estados de um runner

| Estado                | Significado                                                                                                               |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| **Criando**           | O OwnSand está criando o sandbox. O SandRun aguarda no máximo 30 minutos.                                                 |
| **Preparando**        | O SandRun está instalando o programa do runner ou criando o espaço de trabalho de uma sessão de desenvolvimento.          |
| **Pré-aquecido**      | O runner está pronto e sem tarefas.                                                                                       |
| **Aguardando tarefa** | O programa do runner está conectado e aguarda seu job ou sua sessão.                                                      |
| **Ocupado**           | O runner está atendendo a uma solicitação.                                                                                |
| **Excluindo**         | O SandRun está excluindo o sandbox. Se o dispositivo estiver offline, o SandRun continuará quando ele estiver disponível. |
| **Excluído**          | O sandbox foi excluído.                                                                                                   |
| **Com falha**         | A inicialização falhou ou o sandbox foi encerrado sem que o SandRun solicitasse o encerramento.                           |

Motivos de encerramento de um runner:

| Motivo do encerramento                           | Causa                                                                                                                                                                                                                     |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Tarefa concluída**                             | O job ou a sessão foi encerrado.                                                                                                                                                                                          |
| **Excedente**                                    | O pool tinha mais runners em espera do que jobs em espera, por exemplo, após o cancelamento de um fluxo de trabalho.                                                                                                      |
| **Capacidade de runner pré-aquecido recuperada** | O SandRun precisava da capacidade de um runner pré-aquecido.                                                                                                                                                              |
| **Excluído pelo usuário**                        | Um proprietário ou administrador excluiu o runner, ou um usuário excluiu a sessão de desenvolvimento.                                                                                                                     |
| **Falha na inicialização**                       | Não foi possível iniciar o sandbox ou o programa do runner.                                                                                                                                                               |
| **Sandbox encerrado**                            | O OwnSand encerrou o sandbox. O texto entre parênteses indica o motivo no OwnSand: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (o sandbox não está mais no dispositivo) ou `CREATE_FAILED`. |
| **Limpeza**                                      | O SandRun removeu o runner porque o perfil, a integração, o vínculo ou a solicitação correspondente não existe mais.                                                                                                      |

## Cancelar uma solicitação

Proprietários e administradores podem cancelar uma solicitação com o estado **Na fila**. Abra **Solicitações**, selecione **Cancelar** na linha da solicitação e confirme com **Cancelar solicitação**.

- **Job do GitHub:** o job permanece na fila do GitHub até que o GitHub o encerre após 24 horas. Cancele também o fluxo de trabalho no GitHub.
- **Sessão de agente:** o SandRun devolve a sessão ao fornecedor e não aceita a mesma solicitação novamente.
- **Sessão de desenvolvimento:** a sessão é encerrada. O proprietário também pode excluí-la com `sandrun session delete`.

Não é possível cancelar uma solicitação que já foi iniciada. Cancele o job no GitHub, interrompa a sessão no fornecedor, exclua a sessão de desenvolvimento ou exclua o runner.

## Excluir um runner

Proprietários e administradores podem excluir um runner na página **Runners**. A tarefa em execução nele é interrompida imediatamente, e todos os arquivos dele são perdidos. Use essa opção quando um job não responder. No caso de runners pré-aquecidos, o SandRun cria um novo runner.

## Pool de dispositivos

A seção **Pool de dispositivos** da página **Visão geral** mostra o uso e os limites de vCPUs, memória e espaço em disco de cada dispositivo, além do número de runners do SandRun por estado. Os recursos usados incluem todos os sandboxes da organização do OwnSand. Se o limite de vCPUs for maior que o número de vCPUs, o dispositivo usa sobrealocação (overcommit). Você pode alterar os limites no [console do OwnSand](https://ownsand.delino.io).

## Próximas etapas

- [Perfis de runner](/pt-BR/guide/sandrun/profiles)
- [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting)
