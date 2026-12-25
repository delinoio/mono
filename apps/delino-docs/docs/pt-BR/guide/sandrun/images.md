# Imagens de runners

Um runner é iniciado a partir de uma imagem do OwnSand. A imagem deve conter as ferramentas necessárias para o trabalho, pois cada runner é iniciado como um novo sandbox e o SandRun o exclui após a conclusão do trabalho.

Um perfil de runner tem duas fontes possíveis:

- **Imagem base do OwnSand do sistema operacional convidado:** a imagem que você instalou nos dispositivos.
- **Modelo do OwnSand:** o disco salvo de um sandbox no qual você instalou suas ferramentas.

A imagem base do Linux que você cria para o OwnSand contém apenas o BusyBox. Ela é suficiente para testar sessões de desenvolvimento, mas não para jobs do GitHub Actions, sessões de agentes ou compilações comuns. Primeiro, [forneça uma imagem do Linux maior](/pt-BR/guide/ownsand/larger-linux-image), por exemplo, uma do Debian ou do Ubuntu. Depois, adicione suas ferramentas usando um modelo.

## Requisitos para cada tipo de trabalho

Todos os runners precisam de acesso à internet. O SandRun cria todos os sandboxes com acesso de saída à rede.

| Trabalho                   | A imagem deve conter                                                                                                                                                        | O que o SandRun instala se estiver ausente        |
| -------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------- |
| Jobs do GitHub Actions     | `/bin/sh`, `curl` ou `wget`, `tar` com gzip, `sha256sum` ou `shasum`. No Linux: uma distribuição compatível com o runner do GitHub Actions, com seu gerenciador de pacotes. | Runner do GitHub Actions em `/opt/actions-runner` |
| Claude Code                | `/bin/sh`, `git` 2.24 ou posterior, `curl`, `bash`                                                                                                                          | Claude Code 2.1.224 ou posterior                  |
| Cursor                     | `/bin/sh`, `curl`, `bash`                                                                                                                                                   | CLI do Cursor (`agent`)                           |
| Devin                      | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                            | CLI do Devin (`devin`)                            |
| Sessões de desenvolvimento | `/bin/sh`, `tar`, `xargs` e as ferramentas do seu projeto                                                                                                                   | Nada                                              |

- Se a imagem já tiver o runner do GitHub Actions em `/opt/actions-runner`, o SandRun o usará. O mesmo vale para `claude`, `agent` e `devin` no `PATH` ou em `~/.local/bin`. O SandRun só reinstala o `claude` quando a versão é anterior à 2.1.224.
- O SandRun instala esses programas sempre que um runner é iniciado. Se a imagem já contiver esses programas, os runners serão iniciados mais rapidamente e não dependerão do download.
- Um agente só precisa de `curl` e `bash` quando o SandRun precisa instalar o programa do agente. Os instaladores dos fornecedores também usam comandos comuns, como `tar`, `mktemp` e `sha256sum`.
- O Cursor não precisa do `git` para ser iniciado, mas seu agente precisa do `git` para clonar um repositório.
- Para o GitHub Actions, o GitHub oferece suporte às seguintes distribuições Linux, entre outras: Debian 10, Ubuntu 20.04, Fedora 29 e Red Hat Enterprise Linux 8, ou versões posteriores. O Alpine Linux não está na lista.

## Propriedades de um runner

- Comandos, jobs e sessões são executados como `root` em sistemas convidados Linux e macOS. Algumas ferramentas, como o Homebrew, se recusam a ser executadas como `root`. Use outro usuário para executá-las nos seus scripts.
- Um sistema convidado Linux não tem um gerenciador de serviços como o `systemd`. Os serviços que você instala não são iniciados automaticamente. Inicie-os no job ou na sessão.
- O SandRun não instala nem inicia o Docker. Os jobs em contêineres, os contêineres de serviço e as ações do Docker no GitHub Actions precisam do Docker. Portanto, só use esses recursos se já os tiver testado com sua imagem.
- A arquitetura da imagem deve corresponder à do dispositivo. Um modelo `amd64` não funciona em um dispositivo `arm64`.

## Criar um modelo

Você precisa da [CLI do OwnSand](/pt-BR/guide/ownsand) ou do console do OwnSand e de uma chave de API do OwnSand. Os comandos usam uma imagem base do Debian ou do Ubuntu.

1. Crie um sandbox. Use o menor disco que atenda às suas necessidades, pois um perfil de runner não pode usar um disco menor que o do modelo.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Instale as ferramentas. Este exemplo adiciona as ferramentas para agentes e compilações em C ou C++.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Opcional: instale o programa de um agente para que os runners sejam iniciados mais rapidamente. Este exemplo instala o Claude Code.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsSL https://claude.ai/install.sh | bash'
   ```

4. Salve um snapshot e copie o ID dele. Repita o segundo comando até que o estado seja `SNAPSHOT_STATE_READY`.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. Se você tiver mais de um dispositivo para esse trabalho, exporte o snapshot. Sem a exportação, apenas o dispositivo que contém o snapshot pode iniciar runners a partir dele.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   O OwnSand cobra pelo armazenamento de snapshots exportados. Um snapshot exportado funciona em dispositivos com o mesmo sistema operacional e a mesma arquitetura.

6. Crie o modelo e copie o ID dele da saída do comando:

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Exclua o sandbox:

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. No console do SandRun, crie ou edite um perfil de runner. Selecione **Modelo do OwnSand** em **Fonte** e insira o **ID do modelo**.

Quando o vínculo está ativo, o SandRun verifica o modelo ao salvar o perfil. Ele rejeita modelos que não existem ou que têm um sistema operacional convidado diferente.

**Aviso:** Todo o conteúdo do modelo fica disponível para cada job ou sessão que o utiliza. Não salve credenciais de longa duração no modelo. Se uma ferramenta precisar de uma credencial, use uma com o menor nível de acesso possível.

## Modelos do macOS

- Primeiro, crie a imagem base do macOS no Mac. O [guia do OwnSand](/pt-BR/guide/ownsand) explica como fazer isso.
- Um Mac executa no máximo dois sandboxes do macOS ao mesmo tempo. Esse é um limite imposto pela Apple e inclui sandboxes que não foram criados pelo SandRun.
- O OwnSand executa no máximo um sandbox da mesma origem do macOS por vez. Todos os sandboxes e modelos que você criou a partir do mesmo sandbox do macOS têm a mesma origem. Portanto, um perfil com um modelo do macOS executa um runner por vez, mesmo que você tenha mais de um Mac.
- Exclua o sandbox de origem depois de criar o modelo. Enquanto ele existir, nenhum runner poderá ser iniciado a partir do modelo.

Para executar dois runners do macOS ao mesmo tempo, use a imagem base como fonte ou crie um segundo modelo a partir de outro sandbox e use-o em um segundo perfil.

## Atualizar uma imagem

1. Crie um sandbox a partir do modelo atual com `ownsand sandbox create --template <template-id>`.
2. Atualize as ferramentas, salve um novo snapshot e crie um novo modelo.
3. Altere o **ID do modelo** no perfil de runner.

Os runners que já foram iniciados continuam usando a imagem antiga. Os novos runners usam a nova imagem. Após o encerramento do último runner, exclua o modelo antigo e o snapshot dele no OwnSand.

## Testar uma imagem

O SandRun exclui o runner quando há uma falha na inicialização, por isso você não pode examiná-lo. Em vez disso, teste a imagem no OwnSand. Crie um sandbox a partir do modelo com os mesmos recursos do perfil e execute os comandos necessários para o seu trabalho:

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

O comando exibe o caminho de cada ferramenta, a arquitetura e o status HTTP do GitHub. A ausência de um caminho indica qual ferramenta você precisa instalar.
