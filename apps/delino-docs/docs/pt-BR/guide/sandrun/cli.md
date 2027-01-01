# Referência da CLI

O comando `delino sandrun` permite usar sessões de desenvolvimento em um terminal ou script. O Delino CLI também inclui o [servidor MCP](/pt-BR/guide/sandrun/mcp) para agentes de programação.

## Instalação e atualização

Baixe o arquivo para o seu sistema na página de [versões da CLI do Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). Ele também inclui os comandos do [OwnSand](/pt-BR/guide/ownsand/cli), do [SandCrew](/pt-BR/guide/sandcrew) e do [SandFlow](/pt-BR/guide/sandflow).

| Sistema | Arquivos                                               |
| ------- | ------------------------------------------------------ |
| Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
| macOS   | `delino-darwin-amd64`, `delino-darwin-arm64`           |
| Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

Cada versão também inclui o arquivo `SHA256SUMS`. No Linux, verifique o download no mesmo diretório:

```sh
sha256sum --ignore-missing -c SHA256SUMS
```

No macOS, use `shasum -a 256 --ignore-missing -c SHA256SUMS`.

Em seguida, instale o arquivo. No Linux e no macOS:

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
```

A CLI não se atualiza automaticamente. Para atualizá-la, instale o arquivo de uma versão mais recente. Para removê-la, exclua o arquivo e o diretório de configuração.

## Autenticação

A CLI precisa de uma [chave de API pessoal](/pt-BR/guide/sandrun/organization) na variável de ambiente `SANDRUN_API_KEY`. Não há uma opção para informar a chave, pois outros usuários do computador podem ler as linhas de comando.

Uma chave de API pessoal funciona apenas com `delino sandrun session` e `delino mcp`. Todos os outros comandos que leem ou alteram dados exigem que você entre com `delino login`. Esse login exige um ID de aplicativo que a Delino não divulga nesta versão. Por isso, `delino login` é interrompido com o seguinte erro:

```text
error: logto: the tenant endpoint and the application ID are required (DELINO_LOGTO_ENDPOINT and DELINO_LOGTO_APP_ID)
```

Use o [console](https://console.delino.io/products/sandrun) para estas tarefas:

| Comandos                      | Página no console                                           |
| ----------------------------- | ----------------------------------------------------------- |
| `org list`                    | O seletor de organizações e **Configurações** → **Membros** |
| `org-settings`                | **SandRun** → **Configurações**                             |
| `github`                      | **Integrações**                                             |
| `profile`                     | **Perfis de executores**                                    |
| `request`, `runner`, `status` | **Solicitações**, **Executores**, **Visão geral**           |
| `api-key`                     | **Chaves de API**                                           |

## Selecionar a organização

Copie o ID da organização em **OwnSand** → **Configurações**. O SandRun usa o mesmo ID. O nome no URL não é o ID.

A CLI usa o primeiro valor disponível nesta ordem:

1. a opção `--org <organization-id>`
2. a variável de ambiente `SANDRUN_ORG`
3. o ID salvo por `delino sandrun org use <organization-id>`

Ao usar uma chave de API, selecione a organização em que você criou a chave. Se selecionar outra organização, a CLI exibirá `not_found: organization not found`.

## Opções globais

| Opção                 | Efeito                                                                 |
| --------------------- | ---------------------------------------------------------------------- |
| `--org <id>`          | Seleciona a organização.                                               |
| `--output text\|json` | Seleciona o formato de saída. O padrão é `text`.                       |
| `--no-color`          | Desativa as cores.                                                     |
| `--verbose`           | Grava logs de depuração na saída de erro padrão.                       |
| `--api-url <url>`     | Usa outro endereço da API. O padrão é `https://sandrun.api.delino.io`. |

Você pode especificar as opções globais antes ou depois do comando. Em comandos com o separador `--`, especifique-as antes dele.

## Comandos de sessão

| Comando                                                                     | Função                                                                                       |
| --------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| `delino sandrun session profiles`                                           | Lista os perfis de executor para sessões de desenvolvimento.                                 |
| `delino sandrun session create [flags] <profile-name>`                      | Cria uma sessão e exibe seus dados.                                                          |
| `delino sandrun session wait [flags] <session-id>`                          | Aguarda até que a sessão entre em execução ou termine.                                       |
| `delino sandrun session list [flags]`                                       | Lista suas sessões que ainda não terminaram.                                                 |
| `delino sandrun session get <session-id>`                                   | Exibe os dados de uma sessão.                                                                |
| `delino sandrun session sync [flags] <session-id> [<local-dir>]`            | Copia uma árvore de trabalho do Git para o espaço de trabalho. O padrão é o diretório atual. |
| `delino sandrun session exec [flags] <session-id> -- <command> [arguments]` | Executa um comando.                                                                          |
| `delino sandrun session attach [flags] <session-id> <exec-id>`              | Exibe a saída e o resultado de um comando iniciado por `exec`.                               |
| `delino sandrun session download <session-id> <guest-path> <local-path>`    | Copia um arquivo ou diretório para o seu computador.                                         |
| `delino sandrun session pause <session-id>`                                 | Pausa uma sessão.                                                                            |
| `delino sandrun session resume <session-id>`                                | Coloca uma sessão em pausa na fila para continuá-la.                                         |
| `delino sandrun session delete <session-id>`                                | Exclui uma sessão ou a cancela enquanto ela está em espera.                                  |

| Comando  | Opção                        | Padrão             | Efeito                                                        |
| -------- | ---------------------------- | ------------------ | ------------------------------------------------------------- |
| `create` | `--label <text>`             | —                  | Um nome de exibição de até 100 caracteres                     |
| `create` | `--client-request-id <uuid>` | —                  | Um UUID v7 para que uma nova tentativa retorne a mesma sessão |
| `create` | `--wait <duration>`          | sem espera         | Aguarda até que a sessão entre em execução ou termine         |
| `wait`   | `--timeout <duration>`       | sem limite         | Para de aguardar após esse período                            |
| `list`   | `--all`                      | desativada         | Inclui as sessões de outros membros                           |
| `list`   | `--include-ended`            | desativada         | Inclui as sessões encerradas                                  |
| `sync`   | `--force`                    | desativada         | Remove o bloqueio de um `sync` interrompido                   |
| `exec`   | `--cwd <directory>`          | espaço de trabalho | O diretório de execução do comando                            |
| `exec`   | `--env KEY=VALUE`            | —                  | Uma variável de ambiente. Você pode repetir a opção.          |
| `exec`   | `--timeout <duration>`       | sem limite         | Interrompe o comando após esse período                        |
| `attach` | `--stdout-offset <bytes>`    | `0`                | O primeiro byte da saída padrão a ser exibido                 |
| `attach` | `--stderr-offset <bytes>`    | `0`                | O primeiro byte da saída de erro padrão a ser exibido         |

Uma duração é um número com uma unidade, como `30s`, `10m`, `2h` ou `1h30m`. Para dias, use um número inteiro, como `2d`.

A página [Sessões de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions) explica como usar os comandos.

## Outros comandos

| Comando                                             | Função                                                                                                                      |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `delino mcp [--service <name>] [--pass-env <name>]` | Inicia o [servidor MCP](/pt-BR/guide/sandrun/mcp).                                                                          |
| `delino mcp install claude-code\|codex\|opencode`   | Registra o servidor MCP do Delino no cliente selecionado.                                                                   |
| `delino sandrun org use <organization-id>`          | Salva a organização padrão. Ao usar uma chave de API, a CLI salva o ID sem verificá-lo.                                     |
| `delino sandrun version`                            | Exibe a versão.                                                                                                             |
| `delino sandrun help`                               | Lista todos os comandos. Para ver as opções de um comando, use `--help`, por exemplo, `delino sandrun session exec --help`. |

## Variáveis de ambiente

| Variável            | Uso                                                           |
| ------------------- | ------------------------------------------------------------- |
| `SANDRUN_API_KEY`   | A chave de API pessoal                                        |
| `SANDRUN_ORG`       | O ID da organização                                           |
| `SANDRUN_API_URL`   | O endereço da API, equivalente a `--api-url`                  |
| `DELINO_CONFIG_DIR` | Substitui o diretório de configuração compartilhado do Delino |
| `NO_COLOR`          | Desativa as cores                                             |

Por padrão, a CLI salva a organização selecionada em `~/.config/delino/sandrun/config.json` no Linux, `~/Library/Application Support/delino/sandrun/config.json` no macOS e `%AppData%\delino\sandrun\config.json` no Windows. Se você definir `DELINO_CONFIG_DIR`, a CLI salva a organização em `$DELINO_CONFIG_DIR/sandrun/config.json`. A CLI não salva a chave de API.

## Códigos de saída

| Código | Significado                                                             |
| ------ | ----------------------------------------------------------------------- |
| `0`    | Sucesso                                                                 |
| `1`    | A operação falhou ou uma sessão não estava em execução ao fim da espera |
| `2`    | A linha de comando está incorreta                                       |
| `130`  | Você interrompeu `exec` ou `attach`                                     |

No formato de texto, `session exec` e `session attach` retornam o código de saída do comando ou um destes códigos:

| Código    | Significado                                                                    |
| --------- | ------------------------------------------------------------------------------ |
| `124`     | A opção `--timeout` interrompeu o comando.                                     |
| `125`     | A sessão terminou antes do comando.                                            |
| `127`     | Não foi possível iniciar o comando, por exemplo, porque o programa não existe. |
| `128` + n | O sinal n encerrou o comando.                                                  |
| `255`     | A conexão falhou ou parte da saída foi perdida.                                |

O próprio comando também pode retornar esses códigos. Para saber o resultado exato em um script, use o formato JSON.

## Saída JSON

Com `--output json`, cada comando grava JSON na saída padrão. Os erros são enviados como texto para a saída de erro padrão.

As listas têm um campo com um array:

```sh
delino sandrun session list --output json | jq -r '.dev_sessions[] | "\(.dev_session_id) \(.state)"'
```

`session exec` e `session attach` exibem um objeto por linha. Nesse formato, a CLI retorna `255` após um `stream_error` ou se parte da saída for perdida. Nos demais casos, retorna `0` após um resultado final. Leia `exit_code` para saber o resultado.

```text
{"event":"started","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6"}
{"data":"ok\n","event":"stdout","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","offset":0}
{"event":"exited","exec_id":"01a2ab42-8636-76a3-a1bc-d0c2cd4e46b6","exit_code":0,"incomplete":false,"stderr_offset":0,"stdout_offset":3,"timed_out":false}
```

| Evento             | Significado                                                                                      |
| ------------------ | ------------------------------------------------------------------------------------------------ |
| `started`          | O comando foi iniciado.                                                                          |
| `stdout`, `stderr` | Uma parte da saída em `data`, com sua posição em `offset`                                        |
| `output_truncated` | Parte da saída não está mais disponível.                                                         |
| `exited`           | O comando terminou, com `exit_code` ou `signal`, além de `timed_out`.                            |
| `failed`           | Não foi possível iniciar o comando. `reason` e `message` indicam a causa.                        |
| `sandbox_ended`    | A sessão terminou antes do comando.                                                              |
| `stream_error`     | A conexão falhou, mas o comando ainda pode estar em execução. Use `attach` com os deslocamentos. |
