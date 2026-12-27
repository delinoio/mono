# Downloads

As ferramentas de linha de comando e o agente de dispositivo do OwnSand estão disponíveis como arquivos executáveis individuais no GitHub Releases. Esta página explica como selecionar, verificar, instalar, atualizar e remover esses arquivos.

## Selecione um arquivo

Esta página não aborda o comando `byoa`. Consulte o [guia do BYOA](/pt-BR/guide/byoa/command-line) para instalá-lo.

Cada ferramenta tem suas próprias versões publicadas. O nome de cada versão publicada é composto pelo nome da ferramenta, pelo caractere `@` e pelo número da versão, por exemplo, `delino-cli@<version>`. O rótulo **Latest** no GitHub indica apenas a versão mais recente entre todas as ferramentas, portanto, selecione a versão da ferramenta de que você precisa.

| Ferramenta                       | Versões                                                                                    | Licença                                    |
| -------------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI                       | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Licença Apache 2.0                         |
| Agente de dispositivo do OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway                   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licença Apache 2.0                         |

O Delino CLI corresponde ao comando `delino`. Ele inclui os comandos do OwnSand (`delino ownsand`) e do SandRun (`delino sandrun`). Ele substitui as ferramentas independentes `ownsand` e `sandrun`, que não recebem mais novas versões.

Use `amd64` para processadores Intel e AMD. Use `arm64` para Apple silicon e outros processadores ARM de 64 bits.

| Sistema          | Delino CLI                 | Agente de dispositivo do OwnSand  |
| ---------------- | -------------------------- | --------------------------------- |
| Linux, `amd64`   | `delino-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `delino-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `delino-darwin-amd64`      | Não disponível                    |
| macOS, `arm64`   | `delino-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `delino-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `delino-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

O Delino Gateway está disponível apenas para Linux:

- **Arquivo compactado:** `delino-gateway-v<version>-linux-amd64.tar.gz` ou `delino-gateway-v<version>-linux-arm64.tar.gz`. O arquivo compactado contém o executável `delino-gateway` e os arquivos de licença.
- **Imagem de contêiner:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. O Docker seleciona a arquitetura.

Cada versão também inclui os arquivos de licença e o arquivo `SHA256SUMS`, que contém a lista de somas de verificação. Essas ferramentas não estão disponíveis no Homebrew, no WinGet nem em repositórios de pacotes do Linux.

## Baixe o arquivo e as somas de verificação

Baixe o arquivo para o seu sistema e o `SHA256SUMS` da mesma versão e salve os dois no mesmo diretório. Você pode usar o navegador ou um comando. Este exemplo baixa o Delino CLI para um Mac com Apple silicon. Substitua `<version>` pelo número da versão indicado na página da versão:

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

No PowerShell do Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Verifique o download {#check}

A soma de verificação confirma que o arquivo está completo e corresponde ao arquivo listado na versão.

No Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

No macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

O comando deve exibir o nome do arquivo e `OK`, por exemplo, `delino-darwin-arm64: OK`. Se exibir `FAILED`, exclua o arquivo e baixe-o novamente.

No Windows, informe o nome do arquivo na primeira linha:

```powershell
$file = "delino-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

O último comando deve exibir `True`.

## Instale no Linux e no macOS

Instale o arquivo com um nome curto em um diretório que esteja no seu `PATH`. Depois desta etapa, o nome do arquivo baixado não importa mais.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 delino-darwin-arm64 /usr/local/bin/delino
```

Use o mesmo comando para os outros arquivos:

| Arquivo baixado          | Instalar como                  |
| ------------------------ | ------------------------------ |
| `delino-<system>`        | `/usr/local/bin/delino`        |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Para o Delino Gateway, extraia primeiro o arquivo compactado:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Para verificar a instalação, abra um novo terminal e execute um destes comandos:

```sh
delino version
ownsand-agent version
```

`delino help` exibe a lista de comandos e serviços.

### macOS e Gatekeeper {#gatekeeper}

Os arquivos para macOS são assinados com um Apple Developer ID e autenticados pela Apple. Quando um navegador baixa um arquivo, o macOS o marca como um download, e o Gatekeeper o verifica na primeira execução. Os arquivos passam nessa verificação, portanto, não é necessário remover a marca nem alterar nenhuma configuração de segurança. A primeira execução pode exigir uma conexão com a internet, pois o macOS solicita à Apple o registro de autenticação.

Se o macOS informar que não consegue verificar o arquivo, não selecione **Abrir Mesmo Assim**. Compare a soma de verificação novamente e confirme se o arquivo veio da página da versão.

Se o terminal exibir `permission denied`, o arquivo não tem permissão de execução. Use o comando `install` acima ou execute `chmod +x` no arquivo.

## Instale no Windows

Estes comandos instalam o Delino CLI para o seu usuário e adicionam o diretório de instalação ao seu `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Abra um novo terminal e execute `delino help`. Quando atualizar o arquivo posteriormente, não adicione o diretório ao `Path` novamente.

Os arquivos para Windows não têm assinatura de código, por isso o Windows pode exibir um aviso quando você abrir um arquivo baixado pelo navegador. Confira primeiro a soma de verificação. Para remover a marca de download, execute `Unblock-File` no arquivo.

O agente de dispositivo é executado como um serviço do Windows. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para instalá-lo.

## Conceda acesso às ferramentas {#access}

O Delino CLI usa uma chave de API para cada serviço:

- **OwnSand:** crie uma chave de organização em **Chaves de API** no [console do OwnSand](https://console.delino.io/products/ownsand) e defina-a como `OWNSAND_API_KEY`.
- **SandRun:** crie uma chave pessoal em **Chaves de API** no [console do SandRun](https://console.delino.io/products/sandrun) e defina-a como `SANDRUN_API_KEY`. Essa chave funciona apenas para sessões de desenvolvimento e para o servidor MCP.

No Bash, este comando lê a chave sem exibi-la:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

A CLI também tem o comando `delino login`, que permite entrar em todos os serviços de uma só vez, mas ele ainda não funciona nos arquivos publicados. Ele para com um erro que começa com `logto: the tenant endpoint and the application ID are required`. Use uma chave de API ou realize a tarefa no console.

## Atualize {#update}

As ferramentas de linha de comando não se atualizam automaticamente nem avisam quando há uma nova versão. Para atualizar uma ferramenta, baixe o novo arquivo, verifique-o e instale-o sobre o arquivo antigo.

Para atualizar o agente de dispositivo no Linux, instale o novo arquivo e reinicie o serviço:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Aviso:** reiniciar o agente encerra todos os sandboxes em execução no dispositivo. Aguarde até que não haja nenhuma em execução. A **Política de versão do agente** nas configurações da organização do OwnSand determina qual versão os dispositivos da organização instalam. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para saber mais sobre o agente.

Para atualizar o Delino Gateway, leia primeiro o [guia do Delino Gateway](/pt-BR/guide/gateway).

## Desinstale {#uninstall}

1. Exclua o arquivo executável. No Linux e no macOS:

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   No Windows, exclua `delino.exe` de `%LOCALAPPDATA%\Programs\Delino`.

2. Exclua o diretório de configurações, se existir:

   | Sistema | Diretório                              |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

3. No console, abra **Chaves de API** e revogue a chave usada pela ferramenta.

Antes de remover o agente de dispositivo, remova o dispositivo no console do OwnSand. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para saber mais sobre os dispositivos.

## Próximas etapas

- [Configure o OwnSand](/pt-BR/guide/ownsand).
- [Configure o SandRun](/pt-BR/guide/sandrun).
- [Inicie o Delino Gateway](/pt-BR/guide/gateway).
