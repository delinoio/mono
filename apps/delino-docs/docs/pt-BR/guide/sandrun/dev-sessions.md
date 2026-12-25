# Sessões de desenvolvimento

Uma sessão de desenvolvimento é um sandbox para um único usuário. Você copia seus arquivos de trabalho para ele, executa compilações e testes em outro sistema e baixa os resultados. Por exemplo, você pode testar uma compilação para macOS em um computador com Linux.

Você pode usar as sessões de desenvolvimento com a [CLI](/pt-BR/guide/sandrun/cli), o [servidor MCP](/pt-BR/guide/sandrun/mcp) para agentes de programação ou o [SDK para Go](/pt-BR/guide/sandrun/go-sdk). O console mostra a lista de sessões e permite excluí-las. Ele não mostra comandos, saídas nem arquivos.

## Antes de começar

- Um administrador deve criar um perfil de executor com o tipo de carga de trabalho **Sessão de desenvolvimento**. A imagem desse perfil deve conter as ferramentas do seu projeto. Consulte [Perfis de executor](/pt-BR/guide/sandrun/profiles) e [Imagens de executor](/pt-BR/guide/sandrun/images).
- Você precisa da CLI do SandRun e de uma chave de API pessoal. O [Guia de início rápido](/pt-BR/guide/sandrun/quickstart) explica como obter os dois.
- O `sync` requer o `git` no seu computador e um diretório em um repositório Git.

Os exemplos usam o perfil `macos-dev` com o caminho do espaço de trabalho `/Users/Shared/work`.

## Criar uma sessão

```sh
sandrun session profiles
sandrun session create --label "fix login" --wait 10m macos-dev
```

O `session profiles` lista os perfis com os respectivos sistemas, recursos, caminhos do espaço de trabalho e limites de tempo. O `session create` exibe a sessão com o `dev_session_id` e o estado dela.

- Sem `--wait`, o comando retorna imediatamente e, em geral, a sessão ainda está na fila.
- Com `--wait`, o comando retorna quando a sessão entra em execução ou termina, ou quando o tempo especificado se esgota. Ele é encerrado com o código `1` se a sessão não estiver em execução nesse momento. A sessão permanece na fila. Para aguardar novamente, execute `sandrun session wait --timeout 10m <session-id>`.
- O rótulo serve apenas para exibição e pode ter no máximo 100 caracteres.

Uma sessão pode ter os seguintes estados:

| Estado     | Significado                                                                                             |
| ---------- | ------------------------------------------------------------------------------------------------------- |
| `queued`   | A sessão aguarda capacidade disponível em um dispositivo.                                               |
| `starting` | O SandRun está preparando o sandbox.                                                                    |
| `running`  | Você pode executar comandos e copiar arquivos.                                                          |
| `ended`    | Você excluiu a sessão ou ela atingiu um limite de tempo.                                                |
| `canceled` | A sessão foi excluída antes de iniciar, ou o perfil dela ou o vínculo foi removido.                     |
| `expired`  | A sessão ultrapassou o tempo máximo de espera na fila.                                                  |
| `failed`   | Não foi possível iniciar o sandbox, nenhum dispositivo pode executar o perfil ou o sandbox foi perdido. |

O `sandrun session get <session-id>` mostra o estado no formato `REQUEST_STATE_RUNNING`. Para uma sessão encerrada, `end_reason` indica a causa. A página [Fila e executores](/pt-BR/guide/sandrun/queue) explica todos os motivos.

## Copiar seus arquivos para a sessão

Abra o repositório e execute:

```sh
sandrun session sync <session-id>
```

Para copiar outro diretório, adicione o caminho dele após o ID da sessão. O conteúdo do diretório é copiado para o caminho do espaço de trabalho do perfil. Use um único diretório local por sessão: se você copiar um segundo diretório, o `sync` excluirá os arquivos do primeiro.

O SandRun copia os arquivos rastreados pelo Git e os arquivos não rastreados que o Git não ignora. A próxima execução do `sync` envia apenas as alterações.

| Item                                                | O que o sync faz                                                                     |
| --------------------------------------------------- | ------------------------------------------------------------------------------------ |
| Arquivos alterados e novos                          | Copia os arquivos. Não é preciso fazer commit deles.                                 |
| Arquivos que você excluiu localmente                | Exclui os arquivos do espaço de trabalho.                                            |
| Arquivos ignorados, como `.env` ou `node_modules`   | Não os copia.                                                                        |
| O diretório `.git`                                  | Não o copia. Os comandos do Git no espaço de trabalho não encontram seu repositório. |
| Submódulos e repositórios aninhados                 | Ignora esses itens e emite um aviso. Um script na sessão deve baixá-los.             |
| Arquivos que um comando criou no espaço de trabalho | Mantém os arquivos, por exemplo, os resultados da compilação.                        |
| Arquivos copiados que um comando alterou            | Não os restaura até que você altere o arquivo local.                                 |
| Links simbólicos                                    | Cria links.                                                                          |
| Permissão de execução                               | Mantém a permissão.                                                                  |

Limites de uma execução do `sync`: 100 MiB por arquivo alterado e 2 GiB para todos os arquivos alterados juntos. Se um arquivo for grande demais, o `sync` não copia nada e lista o arquivo.

Um sistema convidado macOS não diferencia nomes que variam apenas no uso de maiúsculas e minúsculas. O `sync` é interrompido antes de copiar os arquivos se dois caminhos tiverem o mesmo nome nesse sistema.

Só é possível executar um `sync` por vez em uma sessão. Se você interromper um `sync` e a próxima execução indicar um bloqueio, execute `sandrun session sync --force <session-id>`. Faça isso somente quando nenhum outro `sync` estiver em execução.

## Executar comandos

Escreva o comando após `--`:

```sh
sandrun session exec <session-id> -- make test
```

O comando é iniciado no espaço de trabalho. A saída é enviada ao seu terminal e a CLI é encerrada com o código de saída do comando.

| Opção               | Efeito                                                                                                       |
| ------------------- | ------------------------------------------------------------------------------------------------------------ |
| `--cwd <directory>` | Inicia o comando em outro diretório: um caminho absoluto ou um caminho no espaço de trabalho.                |
| `--env KEY=VALUE`   | Define uma variável de ambiente. Você pode usar a opção mais de uma vez.                                     |
| `--timeout 10m`     | Interrompe o comando após esse tempo. A CLI é então encerrada com o código `124`. Por padrão, não há limite. |

O SandRun inicia o programa diretamente, sem um shell. Para usar pipes, variáveis ou mais de um comando, inicie um shell:

```sh
sandrun session exec <session-id> -- sh -c 'cd web && npm ci && npm test 2>&1 | tail -n 50'
```

Observações:

- Os comandos são executados como `root` nos sistemas convidados Linux e macOS.
- Os comandos não recebem dados pela entrada padrão. Programas que fazem perguntas não funcionam. Use as opções desses programas para scripts, como `--yes`.
- **Aviso:** outros usuários do seu computador podem ver os valores de `--env` na lista de processos. O [servidor MCP](/pt-BR/guide/sandrun/mcp) pode passar variáveis sem esse risco.
- O comando, as variáveis e o diretório têm, juntos, um limite de 256 KiB.

### Comandos de longa duração

Um comando não depende do seu terminal. Quando você pressiona Ctrl-C ou a conexão é interrompida, o comando continua em execução no sandbox. Após Ctrl-C, a CLI exibe o comando para continuar:

```text
error: interrupted. Detached from the output stream after the command started. Continue with: sandrun session attach <session-id> <exec-id> --stdout-offset 5120 --stderr-offset 0
```

O `attach` mostra a saída a partir das posições especificadas e é encerrado com o código de saída do comando. O sandbox mantém os últimos 8 MiB da saída padrão e os últimos 8 MiB da saída de erro padrão até 10 minutos após o término do comando. Se uma parte não estiver mais disponível, a CLI exibe um aviso e é encerrada com o código `255`.

Para interromper um comando, use `--timeout`, interrompa o processo com outro `exec` ou exclua a sessão.

## Baixar resultados

```sh
sandrun session download <session-id> dist ./dist-macos
```

O primeiro caminho fica no sistema convidado: um caminho absoluto ou um caminho no espaço de trabalho. O segundo caminho fica no seu computador. Você pode baixar um arquivo ou um diretório. O conteúdo de um diretório do sistema convidado passa a ser o conteúdo do diretório local.

**Aviso:** se o caminho local já existir, o download o substituirá. Um diretório local é substituído por completo, sem mesclar o conteúdo.

Os limites são de 500 MiB por arquivo e 2 GiB no total. Para baixar um volume maior, compacte ou divida os arquivos na sessão.

## Excluir a sessão

```sh
sandrun session delete <session-id>
```

Todos os arquivos e comandos em execução na sessão são perdidos. Você também pode selecionar **Excluir** na página **Sessões de desenvolvimento** do console.

Se você não excluir a sessão, o OwnSand a excluirá quando ela atingir um dos limites do perfil:

- o **TTL de inatividade**, se nenhum comando estiver em execução e ninguém copiar arquivos durante esse período
- o **TTL máximo** após a criação do sandbox, mesmo que haja um comando em execução

A sessão não termina quando você fecha o terminal. Para ver suas sessões, execute `sandrun session list`. Não é possível pausar uma sessão nem prolongar sua duração.

## Quem pode usar uma sessão

| Ação                                                   | Proprietário da sessão | Proprietário e administrador da organização | Outros membros |
| ------------------------------------------------------ | ---------------------- | ------------------------------------------- | -------------- |
| Executar comandos, copiar e baixar arquivos            | Sim                    | Não                                         | Não            |
| Ver a sessão, o rótulo, o estado e o proprietário dela | Sim                    | Sim                                         | Sim            |
| Excluir a sessão                                       | Sim                    | Sim                                         | Não            |

O `sandrun session list --all` mostra as sessões de todos os membros. Um administrador pode definir um limite para o número de sessões por usuário em **Configurações**. Quando você atinge esse limite, o `session create` falha com a mensagem `the per-user dev session limit of the organization is reached`.

## Exemplo: testar uma compilação para Linux em um Mac

Este script Bash cria uma sessão, executa os testes, baixa o relatório e sempre exclui a sessão. Ele requer o `jq`.

```bash
#!/usr/bin/env bash
set -euo pipefail

session=$(sandrun session create --output json --label "$(whoami) tests" linux-dev | jq -r .dev_session_id)
trap 'sandrun session delete "$session" >/dev/null' EXIT

sandrun session wait --timeout 15m "$session" >/dev/null
sandrun session sync "$session"

status=0
sandrun session exec --timeout 30m "$session" -- make test || status=$?
sandrun session download "$session" reports ./reports-linux
exit "$status"
```

## Próximos passos

- O [servidor MCP](/pt-BR/guide/sandrun/mcp) oferece as mesmas funções a um agente de programação.
- A [referência da CLI](/pt-BR/guide/sandrun/cli) lista todos os códigos de saída e a saída em JSON.
