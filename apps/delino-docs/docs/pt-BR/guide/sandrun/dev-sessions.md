# Sessões de desenvolvimento

Uma sessão de desenvolvimento é um sandbox para um único usuário. Você copia seus arquivos de trabalho para ele, executa compilações e testes em outro sistema e baixa os resultados. Por exemplo, você pode testar uma compilação para macOS a partir de um computador com Linux.

As sessões de desenvolvimento são usadas com a [CLI](/pt-BR/guide/sandrun/cli), o [servidor MCP](/pt-BR/guide/sandrun/mcp) para agentes de programação ou o [SDK para Go](/pt-BR/guide/sandrun/go-sdk). No console, você pode ver a lista de sessões, pausá-las, retomá-las e excluí-las, mas não pode ver os comandos, a saída nem os arquivos.

As sessões de desenvolvimento do SandRun continuam com suporte para compatibilidade. Para novos fluxos de trabalho de desenvolvimento, use diretamente [sandboxes do OwnSand](/pt-BR/guide/ownsand/sandboxes), [sessões do SandCrew](/pt-BR/guide/sandcrew) ou [fluxos de trabalho do SandFlow](/pt-BR/guide/sandflow).

## Antes de começar

- Um administrador deve criar um perfil de executor com o tipo de carga de trabalho **Sessão de desenvolvimento**. A imagem desse perfil deve conter as ferramentas do seu projeto. Consulte [Perfis de executor](/pt-BR/guide/sandrun/profiles) e [Imagens de executor](/pt-BR/guide/sandrun/images).
- Você precisa da CLI do Delino e de uma chave de API pessoal. O [Guia de início rápido](/pt-BR/guide/sandrun/quickstart) explica como obter ambas.
- O `sync` requer o `git` no seu computador e um diretório em um repositório Git.

Os exemplos usam o perfil `macos-dev` com o caminho do espaço de trabalho `/Users/Shared/work`.

## Criar uma sessão

```sh
delino sandrun session profiles
delino sandrun session create --label "fix login" --wait 10m macos-dev
```

O `session profiles` lista os perfis com os respectivos sistemas, recursos, caminhos do espaço de trabalho e limites de tempo. O `session create` exibe a sessão com o `dev_session_id` e o estado dela.

- Sem `--wait`, o comando retorna imediatamente e, em geral, a sessão ainda está na fila.
- Com `--wait`, o comando retorna quando a sessão entra em execução ou termina, ou quando o tempo especificado se esgota. Ele é encerrado com o código `1` se a sessão não estiver em execução nesse momento. Uma sessão ainda em espera permanece na fila. Para aguardar novamente, execute `delino sandrun session wait --timeout 10m <session-id>`.
- O rótulo serve apenas para exibição e pode ter no máximo 100 caracteres.
- Para tentar novamente sem criar uma segunda sessão, por exemplo, depois de perder a conexão, informe o mesmo UUID v7 em `--client-request-id` na primeira tentativa e em cada nova tentativa. Uma nova tentativa com o mesmo ID, perfil e rótulo retorna a primeira sessão. O SandRun rejeita o ID com um perfil ou rótulo diferente.

Uma sessão pode ter os seguintes estados:

| Estado          | Significado                                                                                                                                             |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `queued`        | A sessão está aguardando capacidade disponível em um dispositivo.                                                                                       |
| `starting`      | O SandRun está preparando o sandbox.                                                                                                                    |
| `running`       | Você pode executar comandos e copiar arquivos.                                                                                                          |
| `pausing`       | O SandRun está pausando a sessão.                                                                                                                       |
| `paused`        | A sessão está em pausa. Ela mantém os arquivos e processos, mas você não pode executar comandos nem copiar arquivos.                                    |
| `resume-queued` | Você retomou a sessão, e ela está aguardando até que o dispositivo possa continuá-la.                                                                   |
| `resuming`      | A sessão está sendo retomada.                                                                                                                           |
| `ended`         | Você excluiu a sessão ou ela atingiu um limite de tempo.                                                                                                |
| `canceled`      | A sessão foi excluída antes de iniciar ou o perfil foi removido.                                                                                        |
| `expired`       | A sessão ultrapassou o tempo máximo de espera na fila.                                                                                                  |
| `failed`        | Não foi possível iniciar o sandbox, nenhum dispositivo pode executar o perfil, não foi possível restaurar uma sessão em pausa ou o sandbox foi perdido. |

O `delino sandrun session get <session-id>` mostra o estado no formato `REQUEST_STATE_RUNNING`. Para uma sessão encerrada, `end_reason` indica a causa. A página [Fila e executores](/pt-BR/guide/sandrun/queue) explica todos os motivos.

## Copiar seus arquivos para a sessão

Abra o repositório e execute:

```sh
delino sandrun session sync <session-id>
```

Para copiar outro diretório, adicione o caminho dele após o ID da sessão. O conteúdo do diretório é copiado para o caminho do espaço de trabalho do perfil. Use um único diretório local por sessão: se você copiar um segundo diretório, o `sync` excluirá os arquivos do primeiro.

O SandRun copia os arquivos rastreados pelo Git e os arquivos não rastreados que o Git não ignora. A próxima execução do `sync` envia apenas as alterações.

| Item                                                | O que o sync faz                                                                              |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| Arquivos alterados e novos                          | Copia os arquivos. Não é preciso fazer commit antes.                                          |
| Arquivos que você excluiu localmente                | Exclui os arquivos do espaço de trabalho.                                                     |
| Arquivos ignorados, como `.env` ou `node_modules`   | Não os copia.                                                                                 |
| O diretório `.git`                                  | Não o copia, por isso os comandos do Git no espaço de trabalho não encontram seu repositório. |
| Submódulos e repositórios aninhados                 | Ignora esses itens e emite um aviso. Um script na sessão deve baixá-los.                      |
| Arquivos que um comando criou no espaço de trabalho | Mantém os arquivos, por exemplo, os resultados da compilação.                                 |
| Arquivos copiados que um comando alterou            | Não os restaura até que você altere o arquivo local.                                          |
| Links simbólicos                                    | Cria links.                                                                                   |
| Permissão de execução                               | Mantém a permissão.                                                                           |

Uma execução do `sync` pode copiar no máximo 100 MiB por arquivo alterado e 2 GiB no total de arquivos alterados. Se um arquivo for grande demais, o `sync` não copia nada e lista o arquivo.

Um sistema convidado macOS não diferencia nomes que variam apenas no uso de maiúsculas e minúsculas. O `sync` é interrompido antes de copiar os arquivos se dois caminhos forem ficar com o mesmo nome nesse sistema.

Só é possível executar um `sync` por vez em uma sessão. Se você interromper um `sync` e a próxima execução indicar um bloqueio, execute `delino sandrun session sync --force <session-id>`. Faça isso somente quando nenhum outro `sync` estiver em execução.

## Executar comandos

Escreva o comando após `--`:

```sh
delino sandrun session exec <session-id> -- make test
```

O comando é iniciado no espaço de trabalho. A saída é enviada ao seu terminal e a CLI é encerrada com o código de saída do comando.

| Opção               | Efeito                                                                                                       |
| ------------------- | ------------------------------------------------------------------------------------------------------------ |
| `--cwd <directory>` | Inicia o comando em outro diretório: um caminho absoluto ou um caminho no espaço de trabalho.                |
| `--env KEY=VALUE`   | Define uma variável de ambiente. Você pode usar a opção mais de uma vez.                                     |
| `--timeout 10m`     | Interrompe o comando após esse tempo. A CLI é então encerrada com o código `124`. Por padrão, não há limite. |

O SandRun inicia o programa diretamente, sem um shell. Para usar pipes, variáveis ou mais de um comando, inicie um shell:

```sh
delino sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

Observações:

- Os comandos são executados como `root` nos sistemas convidados Linux e macOS.
- Os comandos não recebem dados pela entrada padrão. Programas que pedem entrada não funcionam, por isso use as opções não interativas deles, como `--yes`.
- **Aviso:** outros usuários do seu computador podem ver os valores de `--env` na lista de processos. O [servidor MCP](/pt-BR/guide/sandrun/mcp) pode passar variáveis sem esse risco.
- O comando, as variáveis e o diretório podem ter, juntos, no máximo 256 KiB.

### Comandos de longa duração

Um comando não depende do seu terminal. Quando você pressiona Ctrl-C ou a conexão é interrompida, o comando continua em execução no sandbox. Após Ctrl-C, a CLI exibe o comando para se reconectar à saída:

```text
error: interrupted. Detached from the output stream after the command started. Continue with: delino sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

O `attach` mostra a saída a partir das posições especificadas e é encerrado com o código de saída do comando. O sandbox mantém os últimos 8 MiB da saída padrão e os últimos 8 MiB da saída de erro padrão até 10 minutos após o término do comando. Se uma parte não estiver mais disponível, a CLI exibe um aviso e é encerrada com o código `255`.

Para interromper um comando, use `--timeout`, interrompa o processo com outro `exec` ou exclua a sessão.

## Baixar resultados

```sh
delino sandrun session download <session-id> dist ./dist-macos
```

O primeiro caminho fica no sistema convidado: um caminho absoluto ou um caminho no espaço de trabalho. O segundo caminho fica no seu computador. Você pode baixar um arquivo ou um diretório. O conteúdo de um diretório do sistema convidado passa a ser o conteúdo do diretório local.

**Aviso:** se o caminho local já existir, o download o substituirá. Um diretório local é substituído por completo, sem mesclar o conteúdo.

Quando você baixa um diretório, o SandRun mantém os arquivos de trabalho e o histórico do Git e remove as configurações e os hooks do Git do sistema convidado. O comando exibe um aviso quando altera um diretório do Git. As URLs dos repositórios remotos e as configurações de rastreamento de branches do sistema convidado são removidas. Você não pode baixar diretamente um caminho de configuração ou de hooks do Git.

Os limites são de 500 MiB por arquivo e 2 GiB no total. Para baixar um volume maior, compacte ou divida os arquivos na sessão.

## Pausar e retomar a sessão

```sh
delino sandrun session pause <session-id>
```

A pausa mantém os arquivos e os comandos em execução da sessão. Os comandos continuam quando você retoma a sessão:

```sh
delino sandrun session resume <session-id>
delino sandrun session wait --timeout 10m <session-id>
```

No console, selecione **Pausar** ou **Retomar** na página **Sessões de desenvolvimento**. Somente o proprietário de uma sessão pode pausá-la e retomá-la.

- Os dois comandos terminam imediatamente. Você pode retomar a sessão quando o estado dela é `paused`.
- Uma sessão retomada aguarda na fila com a prioridade e o tempo máximo de espera na fila do perfil. Ela só pode continuar no dispositivo em que está o sandbox dela.
- Se o tempo máximo de espera na fila acabar antes, a sessão volta para `paused` e você pode executar `resume` novamente. `wait` não termina enquanto a sessão está em `paused`, portanto defina `--timeout`.
- O **TTL de inatividade** não corre enquanto a sessão está em pausa, mas o **TTL máximo** sim.
- Uma sessão em pausa continua contando para o limite de sessões por usuário. Com as configurações padrão do agente do dispositivo, ela também mantém as vCPUs e a memória no dispositivo e é perdida se o dispositivo ou o agente for reiniciado. Consulte [Pausar e retomar no OwnSand](/pt-BR/guide/ownsand/sandboxes#pause).

## Excluir a sessão

```sh
delino sandrun session delete <session-id>
```

Isso exclui todos os arquivos da sessão e interrompe todos os comandos em execução. Você também pode selecionar **Excluir** na página **Sessões de desenvolvimento** do console.

Se você não excluir a sessão, o OwnSand a excluirá quando ela atingir um dos limites do perfil:

- o **TTL de inatividade**, se nenhum comando estiver em execução e ninguém copiar arquivos durante esse período
- o **TTL máximo** após a criação do sandbox, mesmo que haja um comando em execução ou que a sessão esteja em pausa. Um perfil pode não ter TTL máximo.

A sessão não termina quando você fecha o terminal. Para ver suas sessões, execute `delino sandrun session list`. Não é possível estender os limites de tempo de uma sessão.

## Quem pode usar uma sessão

| Ação                                                   | Proprietário da sessão | Proprietário e administrador da organização | Outros membros |
| ------------------------------------------------------ | ---------------------- | ------------------------------------------- | -------------- |
| Executar comandos, copiar e baixar arquivos            | Sim                    | Não                                         | Não            |
| Pausar e retomar a sessão                              | Sim                    | Não                                         | Não            |
| Ver a sessão, o rótulo, o estado e o proprietário dela | Sim                    | Sim                                         | Sim            |
| Excluir a sessão                                       | Sim                    | Sim                                         | Não            |

O `delino sandrun session list --all` mostra as sessões de todos os membros. Um administrador pode limitar o número de sessões por usuário em **Configurações**. Quando você atinge esse limite, o `session create` falha com a mensagem `the per-user dev session limit of the organization is reached`.

## Exemplo: testar uma compilação para Linux em um Mac

Este script Bash cria uma sessão, executa os testes, baixa o relatório e sempre exclui a sessão. Ele requer o `jq`.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(delino sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'delino sandrun session delete "$session" >/dev/null' EXIT

delino sandrun session wait --timeout 15m "$session" >/dev/null
delino sandrun session sync "$session"

status=0
delino sandrun session exec --timeout 30m "$session" -- make test || status=$?
delino sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## Próximos passos

- O [servidor MCP](/pt-BR/guide/sandrun/mcp) oferece as mesmas funções a um agente de programação.
- A [referência da CLI](/pt-BR/guide/sandrun/cli) lista todos os códigos de saída e a saída em JSON.
