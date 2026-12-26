# Perfis de runner

Um perfil de runner descreve um tipo de runner. O SandRun usa o perfil para criar sandboxes para trabalhos e sessões. Você precisa de um perfil para cada combinação de carga de trabalho, imagem e tamanho.

Proprietários e administradores podem criar, alterar e excluir perfis. Todos os membros podem visualizá-los.

## Criar um perfil

1. Abra **Perfis de runner** no console do SandRun e selecione **Criar perfil de runner**.
2. Preencha os campos descritos na tabela.
3. Selecione **Criar perfil**.

| Campo                                       | Padrão                              | Regras e efeitos                                                                                                                                                                                                                             |
| ------------------------------------------- | ----------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Nome**                                    | —                                   | De 1 a 40 caracteres, entre letras minúsculas, dígitos e hífens não consecutivos. Deve ser exclusivo na organização. Um perfil de trabalho do GitHub recebe o rótulo `sandrun-<name>`.                                                       |
| **Tipo de carga de trabalho**               | **Trabalho do GitHub**              | **Trabalho do GitHub**, **Sessão de agente** ou **Sessão de desenvolvimento**. Não é possível alterar esse campo depois.                                                                                                                     |
| **Integração de agente**                    | —                                   | Somente para sessões de agente: a conta do fornecedor atendida por este perfil. Não é possível alterar esse campo depois.                                                                                                                    |
| **SO convidado**                            | **Linux**                           | **Linux** ou **macOS**. Não é possível salvar um perfil para Windows.                                                                                                                                                                        |
| **Caminho do espaço de trabalho**           | —                                   | Somente para sessões de desenvolvimento: o caminho absoluto do diretório no sistema convidado que recebe seus arquivos, por exemplo, `/root/work`. Os comandos são iniciados nesse diretório. O SandRun cria o diretório se ele não existir. |
| **Origem**                                  | Imagem base do OwnSand              | **Imagem base do OwnSand para o SO convidado** ou **Modelo do OwnSand**. Consulte [Imagens de runner](/pt-BR/guide/sandrun/images).                                                                                                          |
| **ID do modelo**                            | —                                   | O ID de um modelo do OwnSand com o mesmo sistema operacional convidado.                                                                                                                                                                      |
| **vCPUs**                                   | `2`                                 | De 1 a 1024                                                                                                                                                                                                                                  |
| **Memória (MiB)**                           | `4096`                              | De 1 a 16777216                                                                                                                                                                                                                              |
| **Disco (GiB)**                             | `32`                                | De 1 a 1048576 e, no mínimo, o tamanho do disco da imagem ou do modelo                                                                                                                                                                       |
| **TTL de inatividade (minutos)**            | `30`                                | Maior que zero e não superior ao TTL máximo                                                                                                                                                                                                  |
| **TTL máximo (horas)**                      | `6`                                 | Maior que zero e de até 168 horas (7 dias)                                                                                                                                                                                                   |
| **Espera máxima na fila (minutos)**         | `60`                                | Maior que zero e de até 1440 minutos (24 horas)                                                                                                                                                                                              |
| **Prioridade**                              | Padrão do tipo de carga de trabalho | **Alta**, **Normal** ou **Baixa**. O padrão é **Alta** para trabalhos do GitHub e **Normal** para sessões de agente e de desenvolvimento.                                                                                                    |
| **Quantidade de runners pré-inicializados** | `0`                                 | De 0 a 10 runners que aguardam trabalho                                                                                                                                                                                                      |

O modo de rede é sempre **Somente saída**. Um runner pode se conectar à internet, mas não ao dispositivo nem à rede local dele.

Os recursos também devem respeitar os limites de pelo menos um dispositivo. Se nenhum dispositivo tiver condições de executar o perfil, as solicitações desse perfil serão encerradas com o status **Nenhum dispositivo elegível**.

## Limites de tempo

- O **TTL máximo** é o tempo de vida máximo de um sandbox. A contagem começa na criação do sandbox e inclui a preparação e o tempo que um runner pré-inicializado passa aguardando trabalho. Quando esse prazo termina, o OwnSand exclui o sandbox e o trabalho em execução nele é interrompido. Defina um valor maior que a duração do trabalho ou da sessão mais longa.
- O **TTL de inatividade** determina quando excluir um sandbox em que nada está em execução. Um trabalho, agente ou comando em execução mantém o sandbox ativo. Em uma sessão de desenvolvimento, cada comando e transferência de arquivo reinicia a contagem do tempo.
- A **Espera máxima na fila** é o tempo máximo que uma solicitação aguarda por um runner. Depois desse prazo, a solicitação é encerrada com o status **Expirada**.

## Prioridade

O SandRun inicia primeiro as solicitações em espera com prioridade mais alta. As solicitações com a mesma prioridade são iniciadas na ordem de chegada. Cada solicitação mantém a prioridade que o perfil tinha quando ela chegou. O SandRun nunca interrompe um trabalho em execução para atender a uma solicitação de prioridade mais alta. Consulte [Fila e runners](/pt-BR/guide/sandrun/queue).

## Runners pré-inicializados

Um runner pré-inicializado é um sandbox que já está pronto antes da chegada do trabalho. Com ele, a primeira solicitação não precisa aguardar a criação do sandbox nem a instalação de programas.

- O SandRun só inicia runners pré-inicializados quando não há solicitações aguardando capacidade disponível.
- Quando outra solicitação precisa dessa capacidade, o SandRun exclui um runner pré-inicializado do perfil com a prioridade mais baixa.
- Enquanto aguarda, um runner pré-inicializado mantém suas vCPUs, memória e espaço em disco reservados no dispositivo.
- Para um perfil de trabalho do GitHub, o SandRun mantém a quantidade de runners pré-inicializados para cada organização do GitHub conectada. Com duas organizações e uma quantidade de 2 runners pré-inicializados, há até 4 runners pré-inicializados.
- Quando um runner pré-inicializado atinge um limite de tempo, o OwnSand o exclui e o SandRun cria outro. Um trabalho que o runner pré-inicializado recebe pouco antes de atingir o TTL máximo não ganha tempo adicional. Use um TTL máximo longo para perfis com runners pré-inicializados.
- Se uma integração de agente tiver mais de um perfil, somente o perfil mais antigo receberá solicitações. Não configure runners pré-inicializados para os outros perfis.

Se não for possível iniciar um runner pré-inicializado, o SandRun aguarda e tenta novamente. Quando o OwnSand rejeita o sandbox três vezes seguidas, por exemplo, porque o modelo não existe, o SandRun interrompe as tentativas. Salve o perfil novamente depois de corrigi-lo.

## Exemplos

| Uso                                               | Tipo de carga de trabalho | Origem               | Recursos                   | TTL de inatividade | TTL máximo | Espera na fila | Prioridade | Runners pré-inicializados |
| ------------------------------------------------- | ------------------------- | -------------------- | -------------------------- | ------------------ | ---------- | -------------- | ---------- | ------------------------- |
| Verificações de pull requests                     | Trabalho do GitHub        | Modelo `linux-ci`    | 4 vCPUs, 8192 MiB, 40 GiB  | 30 min             | 12 h       | 60 min         | Alta       | 1                         |
| Builds noturnos que podem esperar                 | Trabalho do GitHub        | Modelo `linux-ci`    | 8 vCPUs, 16384 MiB, 80 GiB | 30 min             | 12 h       | 1440 min       | Baixa      | 0                         |
| Sessões do Cursor                                 | Sessão de agente          | Modelo `linux-agent` | 4 vCPUs, 8192 MiB, 40 GiB  | 60 min             | 24 h       | 60 min         | Normal     | 1                         |
| Builds para macOS a partir de um computador Linux | Sessão de desenvolvimento | Modelo `macos-dev`   | 4 vCPUs, 8192 MiB, 80 GiB  | 60 min             | 8 h        | 30 min         | Normal     | 0                         |

## Alterar um perfil

Selecione **Editar** na página **Perfis de runner**. As alterações se aplicam aos runners iniciados após a mudança. Os trabalhos em execução mantêm suas configurações e as solicitações em espera mantêm a prioridade.

Se você alterar o nome de um perfil de trabalho do GitHub, o rótulo correspondente também mudará. Altere `runs-on` nos seus fluxos de trabalho ao mesmo tempo. O SandRun remove os runners em espera que têm o rótulo antigo. Enquanto um runner antigo ainda estiver concluindo um trabalho, você não poderá usar o nome antigo em outro perfil.

## Excluir um perfil

Selecione **Excluir** e confirme. O SandRun encerra as solicitações em espera do perfil com o status **Cancelada** e o motivo **Perfil excluído**, e exclui os runners pré-inicializados e em espera do perfil. Os runners ocupados concluem seus trabalhos.
