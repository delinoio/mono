# Sandboxes

Um sandbox é uma máquina virtual em um dos seus dispositivos. Cada membro e cada chave de API da organização pode criar, usar e excluir todos os sandboxes da organização.

## Criar um sandbox {#create}

Você precisa de um dispositivo que esteja online, tenha limites definidos e disponha da imagem base, do snapshot ou do modelo que você quer usar.

### No console

1. Abra **Sandboxes** e selecione **Criar sandbox**.
2. Escolha a **Origem**: uma imagem base, um modelo ou um snapshot.
3. Altere os recursos, os limites de tempo, a rede e o dispositivo conforme necessário. Os valores iniciais do formulário são 2 vCPUs, 4096 MiB de memória, 20 GiB de disco, TTL de inatividade de 60 minutos, TTL máximo de 24 horas e acesso de saída à rede.
4. Selecione **Criar**. O novo sandbox exibe o estado **Criando** e, em seguida, **Em execução**.

### Com a CLI

```sh
ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

O comando aguarda até que o sandbox esteja em execução. Se o sandbox falhar, o comando termina com o código de saída 1. Para retornar imediatamente, use `--wait=false`.

Em um script, use a saída JSON:

```bash
sandbox_id="$(ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --format json | jq -r .sandbox_id)"
```

## Opções de criação {#options}

| Opção                  | Flags da CLI                            | Obrigatória | Regras                                                                                          |
| ---------------------- | --------------------------------------- | ----------- | ----------------------------------------------------------------------------------------------- |
| Origem                 | `--image`, `--template` ou `--snapshot` | sim         | Exatamente uma. `--image` aceita `linux`, `macos` ou `windows`                                  |
| vCPUs                  | `--vcpu`                                | sim         | No mínimo 1 e no máximo o limite de vCPUs do dispositivo                                        |
| Memória                | `--memory`                              | sim         | Em MiB                                                                                          |
| Disco                  | `--disk`                                | sim         | Em GiB. No mínimo o tamanho da imagem base ou do disco do snapshot                              |
| TTL de inatividade     | `--idle-ttl`                            | sim         | Não pode exceder o TTL máximo. Sem um TTL máximo, o limite é de 7 dias                          |
| TTL máximo             | `--max-ttl`                             | não         | No máximo 7 dias (`7d` ou `168h`). Sem ele, o sandbox [não tem duração máxima](#no-maximum-ttl) |
| Rede                   | `--network`                             | não         | `outbound` (padrão) ou `none`. Sandboxes do Windows exigem `none`                               |
| Dispositivo            | `--device`                              | não         | ID do dispositivo a ser usado                                                                   |
| Filtros de dispositivo | `--os`, `--arch`                        | não         | `linux`, `macos` ou `windows` e `amd64` ou `arm64`                                              |
| Rótulos                | `--label <key>=<value>`                 | não         | No máximo 32. Cada chave deve ter de 1 a 63 bytes e cada valor pode ter até 255 bytes           |

A CLI aceita durações como `90s`, `30m`, `8h` e `7d`.

**Aviso:** Não coloque segredos nos rótulos. Todos os membros e todas as chaves de API podem lê-los.

Não é possível alterar os recursos, os limites de tempo, a rede ou os rótulos de um sandbox após a criação. A CLI não tem filtro por rótulos. No console, a pesquisa na página **Sandboxes** também abrange os rótulos.

## Como o OwnSand seleciona um dispositivo {#placement}

Sem `--device`, o OwnSand considera cada dispositivo que:

- esteja online e corresponda aos filtros,
- possa executar o sistema operacional do sandbox e disponha da origem,
- ofereça suporte ao acesso de saída, se o sandbox precisar dele,
- tenha vCPUs, memória e disco livres em quantidade suficiente dentro dos limites definidos e espaço livre suficiente no disco físico.

Entre esses dispositivos, o OwnSand seleciona o que apresenta a menor utilização dos limites definidos. Com `--device`, o OwnSand verifica as mesmas regras apenas para o dispositivo especificado.

Se nenhum dispositivo puder atender aos requisitos agora, mas algum puder atendê-los mais tarde, o código de erro será `unavailable`. Se nenhum dispositivo puder atender aos requisitos em momento algum, o código será `failed_precondition`. A mensagem informa o motivo. A seção [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting#placement-errors) lista os motivos. O OwnSand não mantém uma fila: tente novamente mais tarde.

## Estados {#states}

| Console         | CLI                         | Significado                                                                                                           |
| --------------- | --------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| **Criando**     | `SANDBOX_STATE_CREATING`    | O dispositivo prepara o disco e inicia a máquina virtual                                                              |
| **Em execução** | `SANDBOX_STATE_RUNNING`     | O sandbox aceita comandos e operações com arquivos                                                                    |
| **Pausado**     | `SANDBOX_STATE_PAUSED`      | A máquina virtual está parada e o conteúdo da memória é preservado                                                    |
| **Excluindo**   | `SANDBOX_STATE_DELETING`    | O dispositivo exclui o sandbox                                                                                        |
| **Excluído**    | `SANDBOX_STATE_DELETED`     | O sandbox foi encerrado. O disco foi excluído                                                                         |
| **Com falha**   | `SANDBOX_STATE_FAILED`      | O sandbox não foi iniciado ou o dispositivo o perdeu. O disco foi excluído                                            |
| **Inacessível** | `SANDBOX_STATE_UNREACHABLE` | O dispositivo está offline. O OwnSand também mostra o último estado conhecido. O sandbox ainda pode estar em execução |

O console e o comando `ownsand sandbox list` ocultam os sandboxes excluídos e os que apresentaram falha. Selecione **Mostrar sandboxes encerrados** ou use `--include-ended`. O OwnSand mantém o registro de um sandbox encerrado por 30 dias.

Um sandbox excluído ou com falha apresenta um dos seguintes motivos:

| Console                         | CLI                    | Causa                                                               |
| ------------------------------- | ---------------------- | ------------------------------------------------------------------- |
| **Excluído pelo solicitante**   | `deleted-by-caller`    | Uma pessoa ou um programa o excluiu                                 |
| **TTL de inatividade expirado** | `idle-ttl-expired`     | Não houve atividade durante o TTL de inatividade                    |
| **TTL máximo expirado**         | `max-ttl-expired`      | O sandbox atingiu a duração máxima                                  |
| **Dispositivo removido**        | `device-removed`       | O dispositivo foi removido da organização                           |
| **Organização excluída**        | `organization-deleted` | A organização foi excluída                                          |
| **Falha na criação**            | `create-failed`        | O dispositivo não conseguiu iniciar o sandbox                       |
| **Perdido no dispositivo**      | `lost-on-device`       | O agente ou o computador foi reiniciado, ou a máquina virtual parou |

`sandbox list` mostra os nomes abreviados da tabela. `sandbox get` e a saída JSON mostram os nomes completos, como `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Limites de tempo {#time-limits}

O **TTL máximo** é contado a partir da criação e inclui o tempo em que o sandbox fica pausado.

A contagem do **TTL de inatividade** recomeça a cada um destes eventos:

- um comando começa ou termina,
- um arquivo é lido ou gravado,
- o sandbox é retomado.

Enquanto um comando está em execução, o sandbox não é considerado inativo, mesmo que o comando não produza nenhuma saída. Um processo que você deixou em segundo plano não conta como atividade após o término do comando que o iniciou. O tempo de inatividade não é contabilizado enquanto o sandbox está pausado.

### Sandboxes sem TTL máximo {#no-maximum-ttl}

Para criar um sandbox sem duração máxima, omita `--max-ttl` na CLI ou selecione **Sem TTL máximo** no console. O sandbox é encerrado quando você o exclui, quando o TTL de inatividade expira, quando o dispositivo ou a organização é removido ou quando ocorre uma falha no sandbox. O console exibe **Sem limite** para o TTL máximo.

- O TTL de inatividade é obrigatório e não pode exceder 7 dias.
- A CLI rejeita um valor vazio ou igual a zero para `--max-ttl`, para que a ausência de uma variável de shell não remova o limite.
- O agente do dispositivo precisa oferecer suporte a esses sandboxes. O OwnSand não seleciona dispositivos com uma versão mais antiga do agente. Se nenhum dispositivo oferecer esse suporte, o comando falhará com a mensagem `the device agent does not support sandboxes without max_ttl; update the agent`.
- Um sandbox desse tipo pode atrasar uma [atualização do agente](/pt-BR/guide/ownsand/manage-devices#updates), pois o agente só instala uma atualização quando não há nenhum sandbox.

O dispositivo aplica todos os limites, mesmo quando não está conectado ao OwnSand. Não é possível prorrogá-los. Para preservar seu trabalho por mais tempo, copie os arquivos para fora do sandbox ou crie um [snapshot](/pt-BR/guide/ownsand/snapshots-and-templates) antes que o sandbox seja encerrado.

## Pausar e retomar {#pause}

A pausa interrompe os processadores da máquina virtual. O conteúdo da memória e todos os processos são preservados, e os processos continuam após a retomada.

```sh
ownsand sandbox pause <sandbox-id>
ownsand sandbox resume <sandbox-id>
```

No console, abra o sandbox e selecione **Pausar** ou **Retomar**.

- As vCPUs, a memória e o disco de um sandbox pausado continuam contando para os limites do dispositivo. A pausa não libera capacidade.
- Os comandos e as operações com arquivos falham enquanto o sandbox está pausado.
- Um sandbox pausado não é preservado se o agente ou o dispositivo for reiniciado.
- As operações de pausa ou retomada aguardam até 60 segundos pela resposta do dispositivo. Após um erro `unavailable`, consulte o estado do sandbox antes de tentar novamente, pois o dispositivo ainda pode concluir a operação.

## Excluir um sandbox {#delete}

```sh
ownsand sandbox delete <sandbox-id>
```

No console, abra o sandbox, selecione **Excluir** e, em seguida, **Excluir sandbox**. O disco é excluído do dispositivo. Os snapshots do sandbox são mantidos.

Se o dispositivo estiver offline, o OwnSand mantém a solicitação e exclui o sandbox quando o dispositivo se reconecta. Exclua os sandboxes de que você não precisa, pois um sandbox inativo consome capacidade até que o TTL de inatividade expire.

## Próximas etapas

- [Comandos e arquivos](/pt-BR/guide/ownsand/commands-and-files): trabalhe no sandbox.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): comece com um disco preparado.
