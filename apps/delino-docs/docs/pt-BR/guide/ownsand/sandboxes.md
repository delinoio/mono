# Sandboxes

Um sandbox é uma máquina virtual em um dos seus dispositivos. Todas as pessoas com [acesso ao OwnSand](/pt-BR/guide/ownsand/organizations#roles) e todas as chaves de API da organização podem criar sandboxes, além de usar e excluir os sandboxes da organização. Os sandboxes criados pelo [SandRun](/pt-BR/guide/sandrun) não são visíveis para essas pessoas e chaves de API, mas usam a capacidade dos mesmos dispositivos.

## Criar um sandbox {#create}

Você precisa de um dispositivo que esteja online, tenha os limites definidos e disponha da imagem base, do snapshot ou do modelo que você quer usar.

### No console

1. Abra **Sandboxes** e selecione **Criar sandbox**.
2. Escolha a **Origem**: uma imagem base, um modelo ou um snapshot.
3. Altere os recursos, os limites de tempo, a rede e o dispositivo conforme necessário. O formulário começa com 2 vCPUs, 4096 MiB de memória, 20 GiB de disco, um TTL de inatividade de 60 minutos, um TTL máximo de 24 horas e acesso de saída à rede.
4. Selecione **Criar**. O novo sandbox exibe o estado **Em criação** e, em seguida, **Em execução**.

### Com a CLI

```sh
delino ownsand sandbox create \
  --image linux \
  --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h \
  --label project=website --label owner=ci
```

O comando aguarda até que o sandbox esteja em execução. Se o sandbox falhar, o comando termina com o código de saída 1. Para retornar sem aguardar, use `--wait=false`.

Em um script, use a saída JSON:

```bash
sandbox_id="$(delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 \
  --idle-ttl 1h --max-ttl 24h --output json | jq -r .sandbox_id)"
```

## Opções de criação {#options}

| Opção                  | Flags da CLI                            | Obrigatória | Regras                                                                                                                        |
| ---------------------- | --------------------------------------- | ----------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Origem                 | `--image`, `--template` ou `--snapshot` | sim         | Exatamente uma. `--image` aceita `linux`, `macos` ou `windows`                                                                |
| vCPUs                  | `--vcpu`                                | sim         | No mínimo 1 e no máximo o limite de vCPUs do dispositivo                                                                      |
| Memória                | `--memory`                              | sim         | Em MiB                                                                                                                        |
| Disco                  | `--disk`                                | sim         | Em GiB. No mínimo o tamanho da imagem base ou do disco do snapshot                                                            |
| TTL de inatividade     | `--idle-ttl`                            | sim         | Não pode exceder o TTL máximo. Sem um TTL máximo, o limite é de 7 dias                                                        |
| TTL máximo             | `--max-ttl`                             | não         | No máximo 7 dias (`7d` ou `168h`). Sem essa opção, o sandbox [não tem limite máximo de duração](#no-maximum-ttl)              |
| Prioridade             | `--priority`                            | não         | `high`, `normal` (padrão) ou `low`. As solicitações na fila com maior prioridade iniciam primeiro. Apenas CLI e SDK           |
| Espera na fila         | `--max-queue-wait`                      | não         | Tempo de espera por capacidade, no máximo `24h`. Sem essa opção, apenas o posicionamento imediato é tentado. Apenas CLI e SDK |
| Rede                   | `--network`                             | não         | `outbound` (padrão) ou `none`. Sandboxes do Windows exigem `none`                                                             |
| Dispositivo            | `--device`                              | não         | ID do dispositivo a usar                                                                                                      |
| Filtros de dispositivo | `--os`, `--arch`                        | não         | `linux`, `macos` ou `windows` e `amd64` ou `arm64`                                                                            |
| Rótulos                | `--label <key>=<value>`                 | não         | No máximo 32. Uma chave tem de 1 a 63 bytes e um valor tem no máximo 255 bytes                                                |

A CLI aceita durações como `90s`, `30m`, `8h` e `7d`. Prioridade (`--priority`) e espera na fila (`--max-queue-wait`) são opções exclusivas da CLI e do SDK e não aparecem na caixa de diálogo **Criar um sandbox** do console.

**Aviso:** Não coloque segredos nos rótulos. Todos os membros e todas as chaves de API podem lê-los.

Depois de criar um sandbox, você não pode alterar seus recursos, limites de tempo, rede ou rótulos. A CLI não permite filtrar por rótulo. No console, a pesquisa na página **Sandboxes** também abrange os rótulos.

## Como o OwnSand seleciona um dispositivo {#placement}

Antes do posicionamento a frio, `CreateSandbox` verifica primeiro se há uma máquina virtual em execução correspondente em um pool pré-aquecido da organização. Se nenhuma corresponder, o OwnSand seleciona um dispositivo para o posicionamento a frio.

Sem `--device`, o OwnSand considera todos os dispositivos que:

- estão online e correspondem aos filtros,
- podem executar o sistema operacional do sandbox e dispõem da origem,
- oferecem suporte ao acesso de saída, se o sandbox precisar dele,
- têm vCPUs, memória e disco livres em quantidade suficiente dentro dos limites definidos, além de espaço livre em disco e memória disponível suficientes no computador.

Entre esses dispositivos, o OwnSand seleciona o menos ocupado. Para cada dispositivo, considera o maior dos seguintes valores: a proporção em uso de cada limite e as taxas de uso de CPU e memória do computador. Em seguida, seleciona o dispositivo em que esse valor é menor. No caso de um snapshot com estado da memória, o dispositivo que pode restaurar a memória tem prioridade. Com `--device`, o OwnSand aplica as mesmas regras somente ao dispositivo indicado.

Se nenhum dispositivo atender aos requisitos no momento, mas algum puder atendê-los mais tarde, o posicionamento imediato retorna o código de erro `unavailable`. Se nenhum dispositivo puder atender aos requisitos em nenhum momento, o código será `failed_precondition`. A mensagem informa o motivo, e a seção [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting#placement-errors) lista todos os motivos.

Com um tempo máximo de espera na fila, uma falta temporária de capacidade coloca o sandbox no estado **Na fila** em vez de retornar `unavailable`. Um sandbox na fila não ocupa capacidade de nenhum dispositivo. O OwnSand inicia os sandboxes na fila por ordem de prioridade (`high`, `normal` ou `low`; o padrão é `normal`) e, dentro da mesma prioridade, do mais antigo para o mais recente. Ele encerra o sandbox com **Tempo de espera na fila esgotado** (`queue-expired`) quando o tempo máximo de espera na fila termina. Se o TTL máximo terminar antes, ele encerra o sandbox com **TTL máximo expirado** (`max-ttl-expired`). Excluir um sandbox na fila o encerra com **Cancelado** (`canceled`).

## Estados {#states}

| Console         | CLI                         | Significado                                                                                                           |
| --------------- | --------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| **Na fila**     | `SANDBOX_STATE_QUEUED`      | O sandbox aguarda um dispositivo. Ele não ocupa capacidade de dispositivo.                                            |
| **Em criação**  | `SANDBOX_STATE_CREATING`    | O dispositivo está preparando o disco e iniciando a máquina virtual                                                   |
| **Em execução** | `SANDBOX_STATE_RUNNING`     | O sandbox aceita comandos e operações com arquivos                                                                    |
| **Pausado**     | `SANDBOX_STATE_PAUSED`      | A máquina virtual está parada e sua memória é preservada                                                              |
| **Em exclusão** | `SANDBOX_STATE_DELETING`    | O dispositivo está excluindo o sandbox                                                                                |
| **Excluído**    | `SANDBOX_STATE_DELETED`     | O sandbox foi encerrado. Seu disco foi excluído                                                                       |
| **Falhou**      | `SANDBOX_STATE_FAILED`      | O sandbox não foi iniciado ou o dispositivo o perdeu. Seu disco foi excluído                                          |
| **Inacessível** | `SANDBOX_STATE_UNREACHABLE` | O dispositivo está offline. O OwnSand também mostra o último estado conhecido. O sandbox ainda pode estar em execução |

O console e `delino ownsand sandbox list` ocultam os sandboxes excluídos e com falha. Para vê-los, selecione **Mostrar sandboxes encerrados** ou use `--include-ended`. O OwnSand mantém o registro de um sandbox encerrado por 30 dias.

Um sandbox excluído ou com falha apresenta um dos seguintes motivos:

| Console                              | CLI                    | Causa                                                                     |
| ------------------------------------ | ---------------------- | ------------------------------------------------------------------------- |
| **Excluído pelo solicitante**        | `deleted-by-caller`    | Uma pessoa ou um programa excluiu o sandbox                               |
| **TTL de inatividade expirado**      | `idle-ttl-expired`     | Não houve atividade durante o período definido pelo TTL de inatividade    |
| **TTL máximo expirado**              | `max-ttl-expired`      | O sandbox atingiu o tempo máximo de duração                               |
| **Dispositivo removido**             | `device-removed`       | O dispositivo foi removido da organização                                 |
| **Organização excluída**             | `organization-deleted` | A organização foi excluída                                                |
| **Falha na criação**                 | `create-failed`        | O dispositivo não conseguiu iniciar o sandbox                             |
| **Perdido no dispositivo**           | `lost-on-device`       | O agente ou o computador foi reiniciado, ou a máquina virtual parou       |
| **Falha na restauração**             | `restore-failed`       | Não foi possível restaurar o estado de memória salvo ao retomar o sandbox |
| **Tempo de espera na fila esgotado** | `queue-expired`        | A solicitação esperou mais do que o tempo máximo de espera na fila.       |
| **Cancelado**                        | `canceled`             | Uma pessoa ou um programa excluiu o sandbox na fila antes de ele iniciar. |

`sandbox list` mostra os nomes curtos da tabela. `sandbox get` e a saída JSON mostram os nomes completos, como `SANDBOX_END_REASON_IDLE_TTL_EXPIRED`.

## Limites de tempo {#time-limits}

A contagem do **TTL máximo** começa quando o sandbox é criado e continua enquanto ele está pausado.

A contagem do **TTL de inatividade** recomeça sempre que:

- um comando começa ou termina,
- um arquivo é lido ou gravado,
- o sandbox é retomado.

Enquanto um comando está em execução, o sandbox não é considerado inativo, mesmo que o comando não produza nenhuma saída. Um processo deixado em segundo plano não conta como atividade depois que o comando que o iniciou termina. A contagem do TTL de inatividade fica suspensa enquanto o sandbox está pausado.

### Sandboxes sem TTL máximo {#no-maximum-ttl}

Para criar um sandbox sem limite máximo de duração, omita `--max-ttl` na CLI ou selecione **Sem TTL máximo** no console. O sandbox é encerrado quando você o exclui, quando o TTL de inatividade expira, quando o dispositivo ou a organização é removido ou quando o sandbox falha. O console mostra **Sem limite** para o TTL máximo.

- O TTL de inatividade é obrigatório e pode ser de no máximo 7 dias.
- A CLI rejeita um valor vazio ou igual a zero para `--max-ttl`, de modo que a ausência de uma variável do shell não remova o limite.
- Um sandbox desse tipo pode atrasar uma [atualização do agente](/pt-BR/guide/ownsand/manage-devices#updates), pois o agente só instala uma atualização quando não há nenhum sandbox.

O dispositivo aplica todos os limites de tempo, mesmo sem conexão com o OwnSand. Você não pode estendê-los. Para preservar seu trabalho por mais tempo, copie os arquivos para fora do sandbox ou crie um [snapshot](/pt-BR/guide/ownsand/snapshots-and-templates) antes que o sandbox seja encerrado.

## Pausar e retomar {#pause}

Ao pausar o sandbox, você interrompe os processadores da máquina virtual. A memória e todos os processos são preservados, e os processos continuam quando você retoma o sandbox.

```sh
delino ownsand sandbox pause <sandbox-id>
delino ownsand sandbox resume <sandbox-id>
```

No console, abra o sandbox e selecione **Pausar** ou **Retomar**.

- Por padrão, um sandbox pausado mantém suas vCPUs, memória e disco. Ele não é preservado se o agente ou o dispositivo for reiniciado.
- As operações com arquivos falham enquanto o sandbox está pausado. Um comando iniciado com [`sandbox exec`](/pt-BR/guide/ownsand/commands-and-files#run-a-command) espera até que o sandbox seja retomado.
- As operações de pausa e retomada aguardam até 60 segundos pela resposta do dispositivo. Após um erro `unavailable`, verifique o estado do sandbox antes de tentar novamente, pois o dispositivo ainda pode concluir a operação.

### Salvar a memória em disco (experimental)

Esta opção ainda não passou pela verificação completa em nenhum ambiente de execução nativo. Para testá-la, defina [`OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`](/pt-BR/guide/ownsand/agent#environment-variables) e verifique se o dispositivo passa no teste `memory-state-pause` para o ambiente de execução. A configuração por si só não garante que o estado seja salvo.

Quando o agente salva o estado e interrompe a máquina virtual, o sandbox libera suas vCPUs e sua memória. Ele reserva espaço adicional em disco equivalente ao tamanho da memória, arredondado para cima em GiB inteiros. Se não houver espaço suficiente em disco, a pausa falhará com o erro `resource_exhausted` e o sandbox continuará em execução.

Um estado salvo por completo é preservado após a reinicialização ou atualização do agente ou a reinicialização do dispositivo. Ele não é um backup. O TTL máximo continua em vigor. Após uma reinicialização, os processos podem continuar quando você retoma o sandbox, mas não é possível se reconectar aos comandos anteriores, e eles deixam de impedir que o TTL de inatividade expire.

Para retomar o sandbox, você precisa do dispositivo original e de vCPUs e memória livres suficientes. Se o dispositivo estiver offline, ocupado ou instalando uma atualização, aguarde e tente novamente. Se a máquina virtual não conseguir restaurar o estado salvo, o sandbox será encerrado com `RESTORE_FAILED` em vez de iniciar com a memória vazia.

## Excluir um sandbox {#delete}

```sh
delino ownsand sandbox delete <sandbox-id>
```

No console, abra o sandbox, selecione **Excluir** e, em seguida, **Excluir sandbox**. O dispositivo exclui o disco. Os snapshots do sandbox são mantidos.

Se o dispositivo estiver offline, o OwnSand manterá a solicitação e excluirá o sandbox quando o dispositivo se reconectar. Exclua os sandboxes de que você não precisa, pois um sandbox inativo usa a capacidade do dispositivo até que o TTL de inatividade expire.

## Próximas etapas

- [Comandos e arquivos](/pt-BR/guide/ownsand/commands-and-files): trabalhe no sandbox.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): comece com um disco preparado.
