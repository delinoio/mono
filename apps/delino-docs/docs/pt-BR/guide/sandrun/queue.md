# Fila e executores

O SandRun tem uma fila para cada organização. Os jobs do GitHub e as sessões de desenvolvimento aguardam juntos nessa fila. Esta página explica a ordem da fila, os estados das solicitações e dos executores e os motivos pelos quais são encerrados.

## Onde acompanhar o trabalho

Para consultar as sessões que outro produto inicia em seu nome, acesse [Sessões do SandCrew](/pt-BR/guide/sandcrew/sessions) ou [Execuções do SandFlow](/pt-BR/guide/sandflow/runs). Essas sessões usam a mesma capacidade dos dispositivos, mas não aparecem na fila do SandRun nem na lista de sessões de desenvolvimento.

| Página no console              | Conteúdo                                                                                                                                       |
| ------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| **Visão geral**                | As solicitações em espera na ordem da fila, os executores por estado e os recursos de cada dispositivo. A página é atualizada automaticamente. |
| **Solicitações**               | Todas as solicitações, com filtros por tipo, perfil de executor e estado. Selecione **Mostrar solicitações encerradas** para ver o histórico.  |
| **Executores**                 | Todos os executores e seus respectivos dispositivos. Selecione **Mostrar executores encerrados** para ver o histórico.                         |
| **Sessões de desenvolvimento** | As sessões de desenvolvimento de todos os membros.                                                                                             |

O SandRun mantém os registros das solicitações e dos executores encerrados por pelo menos 30 dias.

## Ordem da fila

1. O SandRun inicia primeiro a solicitação com a prioridade mais alta. Entre as solicitações com a mesma prioridade, a mais antiga tem preferência. A prioridade é definida pelo perfil de executor.
2. Se o perfil tiver um executor pré-aquecido disponível, ele será atribuído à solicitação.
3. Caso contrário, o SandRun solicita um novo sandbox ao OwnSand. O OwnSand seleciona um dispositivo compatível com o sistema convidado e com vCPUs, memória e espaço em disco suficientes disponíveis.
4. Se nenhum dispositivo tiver recursos livres suficientes, a solicitação aguarda. Para liberar capacidade, o SandRun exclui um executor pré-aquecido de outro perfil, se houver algum.
5. O SandRun então passa para a próxima solicitação. Assim, uma solicitação pequena pode começar antes de uma grande para a qual não há recursos suficientes.

O SandRun nunca interrompe um trabalho em execução para atender a outra solicitação. Ele tenta atender novamente às solicitações em espera sempre que um executor é encerrado e, no mínimo, a cada 15 segundos.

Uma solicitação grande pode esperar por muito tempo enquanto solicitações pequenas usam a capacidade livre. Para evitar isso, atribua a ela uma prioridade mais alta ou use os limites do OwnSand para reservar um dispositivo para ela.

## Estados de uma solicitação

| Estado                  | Significado                                                                                                                                                                                                     |
| ----------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Na fila**             | A solicitação está aguardando um executor. Um job do GitHub permanece nesse estado até que o GitHub o atribua a um executor.                                                                                    |
| **Iniciando**           | Uma sessão de desenvolvimento já tem um sandbox e o SandRun está preparando a sessão.                                                                                                                           |
| **Em execução**         | O job ou a sessão está em execução.                                                                                                                                                                             |
| **Pausando**            | O SandRun está pausando uma sessão de desenvolvimento.                                                                                                                                                          |
| **Pausada**             | O proprietário pausou a sessão de desenvolvimento. Ela não está na fila.                                                                                                                                        |
| **Aguardando retomada** | O proprietário solicitou a retomada da sessão de desenvolvimento, que está na fila aguardando o dispositivo que contém seu sandbox.                                                                             |
| **Retomando**           | A sessão de desenvolvimento está sendo retomada.                                                                                                                                                                |
| **Encerrada**           | O trabalho terminou. O SandRun não mostra se um job do GitHub foi concluído com sucesso.                                                                                                                        |
| **Cancelada**           | A solicitação foi encerrada antes de começar por ação de um usuário ou da origem do trabalho ou devido à remoção de uma configuração.                                                                           |
| **Expirada**            | A solicitação ultrapassou o tempo máximo de espera na fila. Uma sessão de desenvolvimento em processo de retomada não expira. Quando o tempo máximo de espera na fila termina, ela volta ao estado **Pausada**. |
| **Falha**               | Não foi possível iniciar o executor ou ele foi perdido.                                                                                                                                                         |

## Motivos de encerramento de uma solicitação

| Motivo do encerramento                      | Causa                                                                                                    | O que você pode fazer                                                                                |
| ------------------------------------------- | -------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| **Concluída**                               | O job ou a sessão terminou normalmente.                                                                  | —                                                                                                    |
| **Cancelada pela origem**                   | O GitHub cancelou o trabalho antes que ele começasse.                                                    | —                                                                                                    |
| **Cancelada pelo usuário**                  | Um proprietário, um administrador ou o proprietário da sessão de desenvolvimento cancelou a solicitação. | —                                                                                                    |
| **Tempo máximo de espera na fila atingido** | Nenhum dispositivo teve capacidade livre a tempo.                                                        | Aumente o tempo máximo de espera na fila ou a prioridade, ou adicione capacidade.                    |
| **Nenhum dispositivo elegível**             | Nenhum dispositivo consegue executar o perfil, mesmo quando ocioso.                                      | Compare o sistema convidado, a imagem e os recursos do perfil com os dispositivos e seus limites.    |
| **Falha ao iniciar o executor**             | Três tentativas de iniciar um executor falharam.                                                         | Teste a imagem. Consulte [Imagens de executor](/pt-BR/guide/sandrun/images).                         |
| **Executor perdido**                        | O sandbox foi encerrado inesperadamente.                                                                 | Verifique o **Motivo do encerramento** do executor. Se for um limite de tempo, aumente o TTL máximo. |
| **Perfil excluído**                         | Alguém excluiu o perfil de executor.                                                                     | Crie o perfil novamente e reinicie o trabalho.                                                       |
| **Integração removida**                     | A instalação do GitHub foi removida ou suspensa.                                                         | Conecte-a novamente e reinicie o trabalho.                                                           |
| **Sessão excluída**                         | Alguém excluiu a sessão de desenvolvimento ou o executor dela.                                           | —                                                                                                    |
| **TTL da sessão expirado**                  | A sessão de desenvolvimento atingiu o TTL de inatividade ou o TTL máximo.                                | Aumente os limites de tempo do perfil.                                                               |
| **Falha na restauração**                    | O OwnSand não conseguiu restaurar a sessão de desenvolvimento pausada.                                   | Crie uma nova sessão.                                                                                |
| **Membro removido**                         | O proprietário da sessão de desenvolvimento saiu da organização.                                         | —                                                                                                    |

Quando ocorre uma falha ao iniciar um executor, o SandRun exclui o sandbox e recoloca a solicitação na posição que ela ocupava na fila. Após a terceira tentativa malsucedida, a solicitação é encerrada.

## Estados de um executor

| Estado                  | Significado                                                                                                                                    |
| ----------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| **Criando**             | O OwnSand está criando o sandbox. O SandRun aguarda no máximo 30 minutos.                                                                      |
| **Preparando**          | O SandRun está instalando o programa do executor ou criando o espaço de trabalho de uma sessão de desenvolvimento.                             |
| **Pré-aquecido**        | O executor está pronto e sem trabalho atribuído.                                                                                               |
| **Aguardando trabalho** | O programa do executor está conectado e aguarda o job ou a sessão.                                                                             |
| **Ocupado**             | O executor está atendendo a uma solicitação.                                                                                                   |
| **Excluindo**           | O SandRun está excluindo o sandbox. Se o dispositivo estiver offline, o SandRun continuará a exclusão quando ele estiver disponível novamente. |
| **Excluído**            | O sandbox foi excluído.                                                                                                                        |
| **Falha**               | Houve uma falha na inicialização ou o sandbox foi encerrado sem que o SandRun solicitasse o encerramento.                                      |

Motivos de encerramento de um executor:

| Motivo do encerramento                             | Causa                                                                                                                                                                                                                                                   |
| -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Trabalho concluído**                             | O job ou a sessão terminou.                                                                                                                                                                                                                             |
| **Excedente**                                      | O pool tinha mais executores aguardando trabalho do que jobs em espera, por exemplo, após você cancelar um fluxo de trabalho.                                                                                                                           |
| **Capacidade de executor pré-aquecido recuperada** | O SandRun precisou da capacidade de um executor pré-aquecido.                                                                                                                                                                                           |
| **Excluído pelo usuário**                          | Um proprietário ou administrador excluiu o executor, ou um usuário excluiu a sessão de desenvolvimento.                                                                                                                                                 |
| **Falha na inicialização**                         | Não foi possível iniciar o sandbox ou o programa do executor.                                                                                                                                                                                           |
| **Sandbox encerrado**                              | O OwnSand encerrou o sandbox. O texto entre parênteses indica o motivo informado pelo OwnSand: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (o sandbox não está mais no dispositivo), `CREATE_FAILED` ou `RESTORE_FAILED`. |
| **Limpeza**                                        | O SandRun removeu o executor porque o perfil, a integração ou a solicitação correspondente não existe mais.                                                                                                                                             |

## Cancelar uma solicitação

Proprietários e administradores podem cancelar uma solicitação que esteja no estado **Na fila**. Abra **Solicitações**, selecione **Cancelar** na linha da solicitação e confirme com **Cancelar solicitação**.

- **Job do GitHub:** o job permanece na fila do GitHub até que o GitHub o encerre após 24 horas. Cancele o fluxo de trabalho também no GitHub.
- **Sessão de desenvolvimento:** a sessão é encerrada. O proprietário também pode excluí-la com `delino sandrun session delete`.

Você não pode cancelar uma solicitação que já foi iniciada. Em vez disso, cancele o job no GitHub, exclua a sessão de desenvolvimento ou exclua o executor.

## Excluir um executor

Proprietários e administradores podem excluir um executor na página **Executores**. O trabalho em execução nele é interrompido imediatamente e todos os arquivos são perdidos. Use essa opção quando um job parar de responder. Se você excluir um executor pré-aquecido, o SandRun criará outro.

## Pool de dispositivos

A seção **Pool de dispositivos** na página **Visão geral** mostra quantas vCPUs e quanta memória e espaço em disco cada dispositivo usa e tem permissão para usar, além do número de executores do SandRun por estado. Os recursos utilizados incluem os de todos os sandboxes da organização do OwnSand. Se o limite de vCPUs for maior que o número de vCPUs, o dispositivo usa sobrealocação. Altere os limites no [console do OwnSand](https://console.delino.io/products/ownsand).

## Próximas etapas

- [Perfis de executor](/pt-BR/guide/sandrun/profiles)
- [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting)
