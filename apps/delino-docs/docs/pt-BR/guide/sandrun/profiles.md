# Perfis de executor

Um perfil de executor descreve um tipo de executor. O SandRun o usa para criar sandboxes para jobs e sessões. Você precisa de um perfil para cada combinação de carga de trabalho, imagem e tamanho.

Proprietários e administradores podem criar, alterar e excluir perfis. Todos os membros podem vê-los.

## Criar um perfil

1. Abra **Perfis de executores** no console do SandRun e selecione **Criar perfil de executor**.
2. Preencha os campos descritos na tabela.
3. Selecione **Criar perfil**.

| Campo                                        | Padrão                              | Regras e efeitos                                                                                                                                                                                                                   |
| -------------------------------------------- | ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nome**                                     | —                                   | De 1 a 40 caracteres, entre letras minúsculas, dígitos e hífens não consecutivos. O nome deve ser único na organização. Um perfil de job do GitHub recebe o rótulo `sandrun-<name>`.                                               |
| **Tipo de carga de trabalho**                | **Job do GitHub**                   | **Job do GitHub**, **Sessão de agente** ou **Sessão de desenvolvimento**. Não é possível alterar esse campo depois.                                                                                                                |
| **Integração de agente**                     | —                                   | Somente para sessões de agente: a conta do fornecedor que este perfil atende. Não é possível alterar esse campo depois.                                                                                                            |
| **SO convidado**                             | **Linux**                           | **Linux** ou **macOS**. Não é possível salvar um perfil para Windows.                                                                                                                                                              |
| **Caminho da área de trabalho**              | —                                   | Somente para sessões de desenvolvimento: o caminho absoluto do diretório no sistema convidado que recebe seus arquivos, por exemplo, `/root/work`. Os comandos são iniciados nesse diretório. O SandRun o cria se ele não existir. |
| **Origem**                                   | Imagem base do OwnSand              | **Imagem base do OwnSand para o sistema operacional convidado** ou **Modelo do OwnSand**. Consulte [Imagens de executor](/pt-BR/guide/sandrun/images).                                                                             |
| **ID do modelo**                             | —                                   | O ID de um modelo do OwnSand com o mesmo sistema operacional convidado.                                                                                                                                                            |
| **vCPUs**                                    | `2`                                 | De 1 a 1024                                                                                                                                                                                                                        |
| **Memória (MiB)**                            | `4096`                              | De 1 a 16777216                                                                                                                                                                                                                    |
| **Disco (GiB)**                              | `32`                                | De 1 a 1048576, e pelo menos o tamanho do disco da imagem ou do modelo                                                                                                                                                             |
| **TTL de inatividade (minutos)**             | `30`                                | Maior que zero e não superior ao TTL máximo. Sem TTL máximo, no máximo 10080 minutos (7 dias)                                                                                                                                      |
| **TTL máximo (horas)**                       | `6`                                 | Maior que zero e de no máximo 168 horas (7 dias). Para sessões de desenvolvimento sem tempo de vida máximo, deixe o campo em branco                                                                                                |
| **Tempo máximo de espera na fila (minutos)** | `60`                                | Maior que zero e de no máximo 1440 minutos (24 horas)                                                                                                                                                                              |
| **Prioridade**                               | Padrão do tipo de carga de trabalho | **Alta**, **Normal** ou **Baixa**. O padrão é **Alta** para jobs do GitHub e **Normal** para sessões de agente e de desenvolvimento.                                                                                               |
| **Quantidade de sandboxes prontas**          | `0`                                 | De 0 a 10 executores que ficam aguardando trabalho                                                                                                                                                                                 |

O modo de rede é sempre **Somente saída**. Um executor pode se conectar à internet, mas não ao dispositivo nem à rede local dele.

Os recursos também precisam estar dentro dos limites de pelo menos um dispositivo. Se nenhum dispositivo tiver capacidade para executar o perfil, as solicitações dele terminarão com o status **Nenhum dispositivo elegível**.

## Limites de tempo

- O **TTL máximo** é o tempo máximo de vida de um sandbox. A contagem começa na criação do sandbox e inclui a preparação e o tempo que um executor pré-aquecido passa aguardando trabalho. Quando esse prazo termina, o OwnSand exclui o sandbox e o trabalho em execução nele é interrompido. Defina um valor maior que a duração do seu job ou da sua sessão mais longa. Somente um perfil de sessão de desenvolvimento pode não ter TTL máximo. As sessões dele continuam até que alguém as exclua, o TTL de inatividade termine ou elas falhem.
- O **TTL de inatividade** determina quando um sandbox sem nada em execução é excluído. Um job, agente ou comando em execução mantém o sandbox ativo. Em uma sessão de desenvolvimento, cada comando e transferência de arquivos reinicia a contagem. A contagem não avança enquanto uma sessão de desenvolvimento está em pausa.
- O **Tempo máximo de espera na fila** é o tempo máximo que uma solicitação aguarda um executor. Depois desse prazo, a solicitação termina com o status **Expirada**. Para o Claude Code, a espera é de no máximo 15 minutos, mesmo que o perfil tenha um valor maior.

## Prioridade

O SandRun inicia primeiro as solicitações em espera com prioridade mais alta. As solicitações com a mesma prioridade são iniciadas na ordem de chegada. Cada solicitação mantém a prioridade que o perfil tinha quando ela chegou. O SandRun nunca interrompe um trabalho em execução para atender a uma solicitação com prioridade mais alta. Consulte [Fila e executores](/pt-BR/guide/sandrun/queue).

## Executores pré-aquecidos

Um executor pré-aquecido é um sandbox que já está pronto antes da chegada do trabalho. Assim, a primeira solicitação não precisa aguardar a criação de um sandbox nem a instalação de programas.

- O SandRun só inicia executores pré-aquecidos quando não há solicitações aguardando capacidade disponível.
- Quando outra solicitação precisa dessa capacidade, o SandRun exclui um executor pré-aquecido do perfil com a prioridade mais baixa.
- Enquanto aguarda trabalho, um executor pré-aquecido ocupa suas vCPUs, memória e disco no dispositivo.
- Para um perfil de job do GitHub, o SandRun mantém a quantidade de sandboxes prontas para cada organização do GitHub conectada. Com duas organizações e uma quantidade de 2, há até 4 executores pré-aquecidos.
- Quando um executor pré-aquecido atinge um limite de tempo, o OwnSand o exclui e o SandRun cria outro. Um job que um executor pré-aquecido recebe pouco antes de atingir o TTL máximo não ganha tempo adicional. Use um TTL máximo longo para perfis com executores pré-aquecidos.
- Se uma integração de agente tiver mais de um perfil, somente o perfil mais antigo receberá solicitações. Não defina uma quantidade de sandboxes prontas para os outros perfis.

Se um executor pré-aquecido não conseguir iniciar, o SandRun aguarda e tenta novamente. Quando o OwnSand rejeita o sandbox três vezes seguidas, por exemplo, porque o modelo não existe, o SandRun para de tentar. Corrija o perfil e salve-o novamente.

## Exemplos

| Uso                                               | Tipo de carga de trabalho | Origem               | Recursos                   | TTL de inatividade | TTL máximo | Espera na fila | Prioridade | Sandboxes prontas |
| ------------------------------------------------- | ------------------------- | -------------------- | -------------------------- | ------------------ | ---------- | -------------- | ---------- | ----------------- |
| Verificações de pull requests                     | Job do GitHub             | Modelo `linux-ci`    | 4 vCPUs, 8192 MiB, 40 GiB  | 30 min             | 12 h       | 60 min         | Alta       | 1                 |
| Builds noturnos que podem esperar                 | Job do GitHub             | Modelo `linux-ci`    | 8 vCPUs, 16384 MiB, 80 GiB | 30 min             | 12 h       | 1440 min       | Baixa      | 0                 |
| Sessões do Claude Code                            | Sessão de agente          | Modelo `linux-agent` | 4 vCPUs, 8192 MiB, 40 GiB  | 60 min             | 24 h       | 15 min         | Normal     | 1                 |
| Builds para macOS a partir de um computador Linux | Sessão de desenvolvimento | Modelo `macos-dev`   | 4 vCPUs, 8192 MiB, 80 GiB  | 60 min             | 8 h        | 30 min         | Normal     | 0                 |

## Alterar um perfil

Selecione **Editar** na página **Perfis de executores**. As alterações se aplicam somente aos executores iniciados depois. Os trabalhos em execução mantêm suas configurações, e as solicitações em espera mantêm sua prioridade.

Se você alterar o nome de um perfil de job do GitHub, o rótulo dele também mudará. Altere `runs-on` nos seus fluxos de trabalho ao mesmo tempo. O SandRun remove os executores em espera que têm o rótulo antigo. Enquanto um executor antigo ainda estiver concluindo um job, você não poderá usar o nome antigo em outro perfil.

## Excluir um perfil

Selecione **Excluir** e confirme. O SandRun encerra as solicitações em espera do perfil com o status **Cancelada** e o motivo **Perfil excluído**, e exclui os executores pré-aquecidos e em espera do perfil. Os executores ocupados concluem o trabalho em execução.
