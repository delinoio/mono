# Ferramenta de linha de comando

O `ownsand` cria e usa sandboxes a partir de um terminal, de um script ou de uma tarefa de CI.

## Instalação {#install}

1. Baixe o arquivo para o seu sistema e o arquivo `SHA256SUMS` na [versão mais recente da CLI do OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true).

   | Sistema | Arquivos                                                 |
   | ------- | -------------------------------------------------------- |
   | Linux   | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS   | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. Compare o hash do arquivo com a entrada correspondente em `SHA256SUMS`. No Linux, execute `sha256sum --check --ignore-missing SHA256SUMS`. No macOS, execute `shasum -a 256 <file>`.
3. Coloque o arquivo em um diretório do seu `PATH` com o nome `ownsand`. No Linux e no macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. Execute `ownsand help`. Esse comando exibe a lista de comandos.

A CLI não se atualiza automaticamente e não tem um comando que exiba a versão. Para atualizá-la, instale o arquivo mais recente.

## Fazer login {#sign-in}

A CLI usa uma [chave de API](/pt-BR/guide/ownsand/organizations#api-keys) da organização:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

O último comando mostra os dispositivos da organização. No PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

Alguns comandos exigem que uma pessoa tenha feito login e rejeitam chaves de API com o erro `permission_denied`. Nas tabelas abaixo, esses comandos estão marcados com **usuário**. A CLI oferece o comando `ownsand login` para isso, mas ele exige as configurações `OWNSAND_LOGTO_ENDPOINT` e `OWNSAND_LOGTO_APP_ID`, e a Delino não divulga os valores dessas configurações nesta versão. Use o console para essas tarefas.

## Comandos {#commands}

Cada comando aceita `--help`. Use os IDs completos exibidos pela CLI e pelo console.

### Sandboxes e arquivos

| Comando                                          | Opções                                                                                          |
| ------------------------------------------------ | ----------------------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | Consulte [Opções de criação](/pt-BR/guide/ownsand/sandboxes#options). `--wait` (padrão: `true`) |
| `ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                         |
| `ownsand sandbox get <sandbox-id>`               |                                                                                                 |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                                 |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                                 |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                                 |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                       |
| `ownsand file read <sandbox-id> <path>`          | `--to` (padrão: saída padrão)                                                                   |
| `ownsand file write <sandbox-id> <path>`         | `--from` (padrão: entrada padrão), `--mode` (padrão: `0644`)                                    |

A opção `--state` de `sandbox list` aceita `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` ou `unreachable`. A página [Comandos e arquivos](/pt-BR/guide/ownsand/commands-and-files) explica `exec` e `file`.

### Snapshots e modelos

| Comando                                 | Opções                                                 |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot` (obrigatória), `--name` (obrigatória)     |
| `ownsand template list`                 | `--page-size`, `--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### Dispositivos

| Comando                                      | Acesso       | Opções                                                                                                                                                      |
| -------------------------------------------- | ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ownsand device list`                        | Chave de API | `--state` (`online`, `offline` ou `removed`), `--page-size`, `--page-token`                                                                                 |
| `ownsand device get <device-id>`             | Chave de API |                                                                                                                                                             |
| `ownsand device set-limits <device-id>`      | usuário      | `--vcpu`, `--memory` (MiB) e `--disk` (GiB) são obrigatórias. `--vcpu-overcommit` (de 100 a 400 em incrementos de 25) mantém o valor atual se você a omitir |
| `ownsand device remove <device-id>`          | usuário      |                                                                                                                                                             |
| `ownsand enrollment-token create`            | usuário      | `--ttl` (padrão: `1h`, máximo: `24h`)                                                                                                                       |
| `ownsand enrollment-token list`              | usuário      | `--page-size`, `--page-token`                                                                                                                               |
| `ownsand enrollment-token revoke <token-id>` | usuário      |                                                                                                                                                             |
| `ownsand agent-version get`                  | Chave de API |                                                                                                                                                             |
| `ownsand agent-version set`                  | usuário      | `--mode` (`follow-default`, `pin` ou `hold`), `--version` (somente com `pin`)                                                                               |

O comando `device get --format json` mostra as verificações do hipervisor de um dispositivo e os respectivos detalhes.

### Organização

| Comando                                            | Acesso       | Opções                                             |
| -------------------------------------------------- | ------------ | -------------------------------------------------- |
| `ownsand billing status`                           | Chave de API | Com uma chave de API, não mostra o saldo nem o uso |
| `ownsand org list`                                 | usuário      | `--page-size`, `--page-token`                      |
| `ownsand org create`                               | usuário      | `--name` (obrigatória)                             |
| `ownsand org get`                                  | usuário      |                                                    |
| `ownsand org transfer <user-id>`                   | usuário      |                                                    |
| `ownsand org delete`                               | usuário      |                                                    |
| `ownsand member list`                              | usuário      | `--page-size`, `--page-token`                      |
| `ownsand member invite`                            | usuário      | `--role` (`member` ou `admin`, padrão: `member`)   |
| `ownsand member invitations`                       | usuário      | `--page-size`, `--page-token`                      |
| `ownsand member revoke-invitation <invitation-id>` | usuário      |                                                    |
| `ownsand member accept`                            | usuário      | `--secret-file` (padrão: entrada padrão)           |
| `ownsand member set-role <user-id>`                | usuário      | `--role` (obrigatória)                             |
| `ownsand member remove <user-id>`                  | usuário      |                                                    |
| `ownsand api-key create`                           | usuário      | `--name` (obrigatória)                             |
| `ownsand api-key list`                             | usuário      | `--page-size`, `--page-token`                      |
| `ownsand api-key revoke <api-key-id>`              | usuário      |                                                    |
| `ownsand login`, `ownsand logout`                  |              | Consulte [Fazer login](#sign-in)                   |

**Aviso:** Os comandos `delete`, `remove` e `revoke` não solicitam confirmação.

## Opções e variáveis globais {#global-flags}

| Opção                 | Variável            | Padrão                          | Significado                                                                                                                     |
| --------------------- | ------------------- | ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | nenhum                          | Chave de API. Não há uma opção correspondente                                                                                   |
| `--org <id>`          | `OWNSAND_ORG`       | nenhum                          | ID da organização                                                                                                               |
| `--format text\|json` |                     | `text`                          | Formato de saída                                                                                                                |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` ou `relay`. Consulte [Conexão direta e retransmissão](/pt-BR/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | desativada                      | Escreve linhas de diagnóstico na saída de erro padrão                                                                           |
| `--no-color`          | `NO_COLOR`          | cores ativadas                  | Desativa as cores                                                                                                               |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Endereço da API do OwnSand                                                                                                      |

Uma opção tem prioridade sobre a variável correspondente. As linhas de diagnóstico de `--verbose` não contêm credenciais, comandos, saídas nem conteúdo de arquivos.

## Saída em scripts {#scripts}

- Com `--format json`, a CLI escreve um único objeto JSON. Os nomes dos campos seguem o formato `sandbox_id`, os estados seguem o formato `SANDBOX_STATE_RUNNING` e os números inteiros grandes, como `memory_mib`, são strings.
- As listas têm no máximo 50 entradas, ou até 200 com `--page-size`. Se houver mais entradas, o JSON incluirá o campo `next_page_token`. No formato de texto, a CLI exibe `More results: pass --page-token <token>`. Passe esse valor para `--page-token`.
- Os resultados são enviados para a saída padrão. As mensagens e os erros são enviados para a saída de erro padrão.

Este exemplo exclui todos os sandboxes em execução com o rótulo `owner=ci` na primeira página da lista:

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
```

### Código de saída

| Código | Significado                                                            |
| ------ | ---------------------------------------------------------------------- |
| `0`    | Sucesso                                                                |
| `1`    | A operação falhou. A mensagem na saída de erro padrão informa o motivo |
| `2`    | Comando ou opção incorretos. A CLI não enviou nenhuma solicitação      |
| `130`  | Você pressionou Ctrl+C                                                 |

O comando `sandbox exec` tem [seu próprio código de saída](/pt-BR/guide/ownsand/commands-and-files#exit-status).

## Próximos passos

- [Sandboxes](/pt-BR/guide/ownsand/sandboxes): opções de criação e estados.
- [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting): mensagens de erro.
