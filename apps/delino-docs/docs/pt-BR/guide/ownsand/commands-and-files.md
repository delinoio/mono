# Comandos e arquivos

Você usa um sandbox em execução com comandos e operações com arquivos. Esta página mostra como fazer isso com a CLI. O [SDK para Go](/pt-BR/guide/ownsand/go-sdk) faz o mesmo. O console não exibe a saída dos comandos nem os arquivos.

Os comandos exigem uma [chave de API](/pt-BR/guide/ownsand/organizations#api-keys) em `OWNSAND_API_KEY` e o ID da organização em `OWNSAND_ORG`.

## Executar um comando {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

Tudo o que vem após `--` é o programa e seus argumentos. A CLI grava a saída do comando em suas próprias saídas padrão e de erro padrão e termina com o código de saída do comando.

Se o sandbox estiver pausado, o `sandbox exec` não falha. Ele informa isso na saída de erro padrão e espera até que você retome o sandbox. Pressione Ctrl+C para parar de esperar. Um comando que já está em execução quando você pausa o sandbox continua depois que você o retoma, e a CLI pode não mostrar nenhuma mensagem durante a pausa.

O OwnSand não inicia um shell. Para usar pipes, variáveis ou mais de um comando, inicie um shell por conta própria:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

Em um sandbox Windows:

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### Opções

| Opção                  | Padrão                                     | Significado                                                    |
| ---------------------- | ------------------------------------------ | -------------------------------------------------------------- |
| `--env <name>=<value>` | nenhuma                                    | Variável de ambiente para o comando. Você pode repetir a opção |
| `--cwd <directory>`    | Diretório do auxiliar do sistema convidado | Diretório de trabalho. Em um sandbox Linux, o padrão é `/`     |
| `--timeout <duration>` | sem limite                                 | Interrompe o comando após esse período, por exemplo, `10m`     |
| `--output json`        | `text`                                     | Grava um objeto JSON para cada evento                          |
| `--binary`             | desativada                                 | Com `--output json`, grava a saída em Base64                   |

Coloque as opções antes do ID do sandbox ou logo após ele e antes de `--`.

Outros usuários do seu computador que podem listar processos conseguem ver os valores de `--env`. Para um segredo, grave um arquivo com o modo `0600` no sandbox e leia-o no comando.

### Recursos disponíveis para um comando

- **Usuário:** `root` em sandboxes Linux e macOS e `LocalSystem` em sandboxes Windows.
- **Ambiente:** em um sandbox Linux, `PATH` contém os diretórios habituais do sistema e `HOME` é `/root`. Em uma imagem cujo auxiliar convidado vem da versão 0.4.3 do agente ou de uma anterior, `HOME` é `/`. Nesse caso, use `--env HOME=/root` para programas que armazenam arquivos no diretório pessoal.
- **Entrada:** um comando não recebe entrada padrão nem tem um terminal. Programas que fazem perguntas não funcionam. Use as opções desses programas para fornecer respostas automáticas, como `apt-get install -y`.
- **Tamanho:** o comando, suas variáveis de ambiente e seu diretório de trabalho, juntos, podem ocupar no máximo 256 KiB. Grave scripts mais longos em um arquivo primeiro.

### Comandos de longa duração

O comando é executado no dispositivo, independentemente da conexão. Se a conexão cair, a CLI se reconecta e continua a exibir a saída.

- Ctrl+C encerra apenas a CLI. O comando continua em execução no sandbox. Para interromper um comando, use `--timeout` ou encerre o processo com um segundo comando.
- A CLI não pode se reconectar a um comando que iniciou anteriormente. O SDK permite fazer isso.
- Quando o tempo limite expira, o OwnSand solicita que os processos em um sandbox Linux ou macOS sejam encerrados e força o encerramento 10 segundos depois. Em um sandbox Windows, ele os encerra imediatamente.
- O dispositivo mantém os últimos 8 MiB da saída padrão e os últimos 8 MiB da saída de erro padrão para o caso de queda da conexão. Se a saída que a CLI deixou de receber passar desse limite, ela exibe `warning: output was lost`. Para uma saída grande, grave-a em um arquivo no sandbox e leia o arquivo.

Para iniciar um processo que continue em execução após o término do comando, coloque-o em segundo plano e redirecione a saída para um arquivo:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### Status de saída {#exit-status}

| Status      | Significado                                                                          |
| ----------- | ------------------------------------------------------------------------------------ |
| `0` a `255` | Código de saída do comando                                                           |
| `124`       | O tempo limite interrompeu o comando                                                 |
| `125`       | O sandbox foi encerrado antes do comando                                             |
| `127`       | Não foi possível iniciar o comando, por exemplo, porque o programa não existe        |
| `128` + n   | O sinal n encerrou o comando                                                         |
| `130`       | Você pressionou Ctrl+C                                                               |
| `255`       | A conexão falhou ou houve perda de dados de saída. O comando pode ter sido executado |

O próprio comando pode usar os mesmos números. Para obter um resultado inequívoco em um script, use a saída JSON.

### Saída JSON

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

A última linha contém o resultado: `exited`, `failed`, `sandbox_ended` ou `data_path_error`. Com `--output json`, o status de saída é 0 para cada resultado completo, mesmo se o comando falhar. Leia `exit_code` na última linha. O status é 255 se a conexão falhar ou houver perda de dados de saída.

## Copiar arquivos {#copy-files}

Copie um arquivo para o sandbox:

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

Copie um arquivo do sandbox:

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

Sem `--from` e `--to`, a CLI usa a entrada padrão e a saída padrão:

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

Não há um comando para copiar um diretório. Compacte-o com `tar`, como neste exemplo.

Regras:

- O caminho no sandbox deve ser absoluto, como `/root/file` ou `C:\work\file`.
- O diretório pai deve existir. Crie-o primeiro com um comando.
- `file write` substitui um arquivo existente. O novo conteúdo fica disponível de uma só vez ao final da transferência, para que nenhum programa leia um arquivo parcial. Se a transferência for interrompida, o arquivo antigo é mantido.
- `--mode` define as permissões como um número octal. O padrão é `0644`. Para um segredo, use `--mode 0600`. Os sandboxes Windows ignoram o modo.
- `file read` lê apenas arquivos regulares. O sandbox primeiro cria uma cópia privada do arquivo. Assim, você sempre recebe uma versão consistente, mas o sandbox precisa de espaço livre em disco equivalente ao tamanho do arquivo.
- `file read --to` substitui o arquivo local somente após a conclusão da transferência.

## Conexão direta e relay {#transport}

A CLI primeiro tenta estabelecer uma conexão direta e criptografada com o dispositivo. Se as redes não permitirem estabelecer essa conexão em cerca de 10 segundos, a CLI usa o relay da Delino. O relay encaminha os dados sem armazená-los, mas seu uso é [cobrado](/pt-BR/guide/accounts-billing/prices).

`--transport` ou a variável `OWNSAND_TRANSPORT` altera esse comportamento:

| Valor          | Efeito                                                                            |
| -------------- | --------------------------------------------------------------------------------- |
| `auto`         | Primeiro a conexão direta, depois o relay. Este é o padrão                        |
| `peer-to-peer` | Apenas conexão direta. A operação falha se não for possível estabelecer a conexão |
| `relay`        | Apenas relay                                                                      |

Para ver qual conexão um comando usou, adicione `--verbose` ou leia `transport` no resultado JSON. A página [Rede](/pt-BR/guide/ownsand/networking) apresenta as regras de firewall para conexões diretas.

## Próximas etapas

- [Ferramenta de linha de comando](/pt-BR/guide/ownsand/cli): todos os comandos e variáveis.
- [SDK para Go](/pt-BR/guide/ownsand/go-sdk): as mesmas operações em um programa.
