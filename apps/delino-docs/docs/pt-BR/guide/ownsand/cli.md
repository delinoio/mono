# Ferramenta de linha de comando

Use o `delino ownsand` para criar e usar sandboxes em um terminal, um script ou uma tarefa de CI.

## Instalação {#install}

1. Baixe o arquivo para o seu sistema e o arquivo `SHA256SUMS` da [versão mais recente da CLI do Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true).

   | Sistema | Arquivos                                               |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`, `delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

2. Compare o hash do arquivo com a entrada correspondente em `SHA256SUMS`. No Linux, execute `sha256sum --check --ignore-missing SHA256SUMS`. No macOS, execute `shasum -a 256 <file>`.
3. Coloque o arquivo em um diretório do seu `PATH` com o nome `delino`. No Linux e no macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. Execute `delino ownsand help`. Esse comando exibe a lista de comandos.

O mesmo arquivo também contém os comandos do [SandRun](/pt-BR/guide/sandrun/cli), do [SandCrew](/pt-BR/guide/sandcrew) e do [SandFlow](/pt-BR/guide/sandflow), além de comandos compartilhados como `delino mcp`, `delino whoami` e `delino version`. A CLI não se atualiza automaticamente. Para atualizá-la, instale o arquivo mais recente.

## Entrar {#sign-in}

A CLI usa uma [chave de API](/pt-BR/guide/ownsand/organizations#api-keys) da organização ou pessoal:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

O último comando mostra os dispositivos da organização. No PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

Alguns comandos exigem um usuário conectado e rejeitam chaves de API com o erro `permission_denied`. Nas tabelas abaixo, esses comandos estão marcados com **usuário**. A CLI oferece o comando `delino login` para isso, mas ele exige as configurações `DELINO_LOGTO_ENDPOINT` e `DELINO_LOGTO_APP_ID`, e a Delino não divulga os valores dessas configurações nesta versão. Use o console para essas tarefas.

## Comandos {#commands}

Todos os comandos aceitam `--help`. Use os IDs completos exibidos pela CLI e pelo console.

### Sandboxes e arquivos

| Comando                                                 | Opções                                                                                          |
| ------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | Consulte [Opções de criação](/pt-BR/guide/ownsand/sandboxes#options). `--wait` (padrão: `true`) |
| `delino ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                         |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                                 |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                                 |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                                 |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                                 |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                       |
| `delino ownsand file read <sandbox-id> <path>`          | `--to` (padrão: saída padrão)                                                                   |
| `delino ownsand file write <sandbox-id> <path>`         | `--from` (padrão: entrada padrão), `--mode` (padrão: `0644`)                                    |

A opção `--state` de `sandbox list` aceita `queued`, `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` ou `unreachable`. A página [Comandos e arquivos](/pt-BR/guide/ownsand/commands-and-files) explica `exec` e `file`.

### Pools pré-aquecidos

| Comando                                     | Opções                                                                                                                                                                        |
| ------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand pool create`                | `--name` (obrigatória), `--target-count` (de `0` a `50`, obrigatória) e [Opções de criação](/pt-BR/guide/ownsand/sandboxes#options), exceto `--priority` e `--max-queue-wait` |
| `delino ownsand pool list`                  | `--page-size`, `--page-token`                                                                                                                                                 |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                                               |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`, `--idle-ttl`, `--max-ttl`, `--clear-max-ttl`, `--label`, `--clear-labels`                                                                                   |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                                               |

### Snapshots e modelos

| Comando                                        | Opções                                                 |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot` (obrigatória), `--name` (obrigatória)     |
| `delino ownsand template list`                 | `--page-size`, `--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### Dispositivos

| Comando                                             | Acesso       | Opções                                                                                                                                                           |
| --------------------------------------------------- | ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | Chave de API | `--state` (`online`, `offline` ou `removed`), `--page-size`, `--page-token`                                                                                      |
| `delino ownsand device get <device-id>`             | Chave de API |                                                                                                                                                                  |
| `delino ownsand device set-limits <device-id>`      | usuário      | `--vcpu`, `--memory` (MiB) e `--disk` (GiB) são obrigatórias. Se você omitir `--vcpu-overcommit` (de 100 a 400 em incrementos de 25), o valor atual será mantido |
| `delino ownsand device remove <device-id>`          | usuário      |                                                                                                                                                                  |
| `delino ownsand enrollment-token create`            | usuário      | `--ttl` (padrão: `1h`, no máximo `24h`)                                                                                                                          |
| `delino ownsand enrollment-token list`              | usuário      | `--page-size`, `--page-token`                                                                                                                                    |
| `delino ownsand enrollment-token revoke <token-id>` | usuário      |                                                                                                                                                                  |
| `delino ownsand agent-version get`                  | Chave de API |                                                                                                                                                                  |
| `delino ownsand agent-version set`                  | usuário      | `--mode` (`follow-default`, `pin` ou `hold`), `--version` (somente com `pin`)                                                                                    |

O comando `device get --output json` mostra as verificações do hipervisor de um dispositivo e seus detalhes.

### Organização

Gerencie os membros da equipe no [Delino Console](https://console.delino.io) em **Configurações** → **Membros**. Só o proprietário pode nomear administradores ou transferir a propriedade. Um administrador pode remover membros comuns. O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

| Comando                                                        | Acesso       | Opções                                                                                             |
| -------------------------------------------------------------- | ------------ | -------------------------------------------------------------------------------------------------- |
| `delino ownsand billing status`                                | Chave de API | Com uma chave de API, não mostra o saldo nem o uso                                                 |
| `delino ownsand org list`                                      | usuário      | `--page-size`, `--page-token`                                                                      |
| `delino ownsand org get`                                       | usuário      |                                                                                                    |
| `delino ownsand api-key create`                                | usuário      | `--name` (obrigatória). Apenas chaves de API da organização (proprietário ou administrador)        |
| `delino ownsand api-key list`                                  | usuário      | `--page-size`, `--page-token`. Apenas chaves de API da organização (proprietário ou administrador) |
| `delino ownsand api-key revoke <api-key-id>`                   | usuário      | Apenas chaves de API da organização (proprietário ou administrador)                                |
| `delino login`, `delino logout`, `delino whoami`, `delino mcp` |              | Comandos compartilhados da CLI; consulte [Entrar](#sign-in)                                        |

Os subcomandos `api-key` gerenciam apenas chaves de API da organização. Use o console para gerenciar chaves de API pessoais.

**Aviso:** Os comandos `delete`, `remove` e `revoke` não pedem confirmação.

## Opções e variáveis globais {#global-flags}

| Opção                 | Variável            | Padrão                          | Significado                                                                                                             |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | nenhum                          | Chave de API. Não há uma opção para ela                                                                                 |
| `--org <id>`          | `OWNSAND_ORG`       | nenhum                          | ID da organização                                                                                                       |
| `--output text\|json` |                     | `text`                          | Formato de saída                                                                                                        |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` ou `relay`. Consulte [Conexão direta e relay](/pt-BR/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | desativada                      | Escreve linhas de diagnóstico na saída de erro padrão                                                                   |
| `--no-color`          | `NO_COLOR`          | cores ativadas                  | Desativa as cores                                                                                                       |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Endereço da API do OwnSand                                                                                              |

Uma opção tem prioridade sobre a variável correspondente. As linhas de diagnóstico de `--verbose` não contêm credenciais, comandos, saídas nem conteúdo de arquivos.

## Saída em scripts {#scripts}

- Com `--output json`, a CLI escreve um único objeto JSON. A exceção é `sandbox exec`, que [escreve um objeto JSON por linha](/pt-BR/guide/ownsand/commands-and-files#run-a-command) para cada evento, com o resultado (`exited`, `failed`, `sandbox_ended` ou `data_path_error`) na última linha. Os nomes dos campos seguem o formato `sandbox_id`, os estados seguem o formato `SANDBOX_STATE_RUNNING` e os números inteiros grandes, como `memory_mib`, são strings.
- As listas têm no máximo 50 entradas, ou até 200 com `--page-size`. Se houver mais entradas, o JSON conterá o campo `next_page_token`. No formato de texto, a CLI exibe `More results: pass --page-token <token>`. Passe esse valor para `--page-token`.
- Os resultados são enviados para a saída padrão. As mensagens e os erros são enviados para a saída de erro padrão.

Este exemplo exclui todos os sandboxes em execução com o rótulo `owner=ci` na primeira página da lista:

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### Código de saída

| Código | Significado                                                            |
| ------ | ---------------------------------------------------------------------- |
| `0`    | Sucesso                                                                |
| `1`    | A operação falhou. A mensagem na saída de erro padrão informa o motivo |
| `2`    | Comando ou opção inválidos. A CLI não enviou nenhuma solicitação       |
| `130`  | Você pressionou Ctrl+C                                                 |

O comando `sandbox exec` tem [seu próprio código de saída](/pt-BR/guide/ownsand/commands-and-files#exit-status).

## Próximos passos

- [Sandboxes](/pt-BR/guide/ownsand/sandboxes): opções de criação e estados.
- [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting): mensagens de erro.
