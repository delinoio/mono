# Downloads

As ferramentas de linha de comando e o agente de dispositivo do OwnSand estão disponíveis como arquivos executáveis individuais no GitHub Releases. Esta página explica como selecioná-los, verificá-los, instalá-los, atualizá-los e removê-los.

## Selecionar um arquivo

Esta página não aborda o comando `byoa`. Consulte o [guia do BYOA](/pt-BR/guide/byoa/command-line) para instalá-lo.

Cada ferramenta tem suas próprias versões. O nome de uma versão é composto pelo nome da ferramenta, pelo caractere `@` e pelo número da versão, por exemplo, `ownsand-cli@<version>`. O rótulo **Latest** no GitHub indica apenas a versão mais recente entre todas as ferramentas. Por isso, selecione a versão da ferramenta de que você precisa.

| Ferramenta                       | Versões                                                                                    | Licença                                    |
| -------------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| CLI do OwnSand                   | [ownsand-cli](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)       | Licença Apache 2.0                         |
| Agente de dispositivo do OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| CLI do SandRun                   | [sandrun-cli](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)       | Licença Apache 2.0                         |
| Delino Gateway                   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licença Apache 2.0                         |

Use `amd64` para processadores Intel e AMD. Use `arm64` para Apple Silicon e outros processadores ARM de 64 bits.

| Sistema          | CLI do OwnSand              | CLI do SandRun              | Agente de dispositivo do OwnSand  |
| ---------------- | --------------------------- | --------------------------- | --------------------------------- |
| Linux, `amd64`   | `ownsand-linux-amd64`       | `sandrun-linux-amd64`       | `ownsand-agent-linux-amd64`       |
| Linux, `arm64`   | `ownsand-linux-arm64`       | `sandrun-linux-arm64`       | `ownsand-agent-linux-arm64`       |
| macOS, `amd64`   | `ownsand-darwin-amd64`      | `sandrun-darwin-amd64`      | Não disponível                    |
| macOS, `arm64`   | `ownsand-darwin-arm64`      | `sandrun-darwin-arm64`      | `ownsand-agent-darwin-arm64`      |
| Windows, `amd64` | `ownsand-windows-amd64.exe` | `sandrun-windows-amd64.exe` | `ownsand-agent-windows-amd64.exe` |
| Windows, `arm64` | `ownsand-windows-arm64.exe` | `sandrun-windows-arm64.exe` | `ownsand-agent-windows-arm64.exe` |

O Delino Gateway está disponível apenas para Linux:

- **Arquivo compactado:** `delino-gateway-v<version>-linux-amd64.tar.gz` ou `delino-gateway-v<version>-linux-arm64.tar.gz`. O arquivo compactado contém o executável `delino-gateway` e os arquivos de licença.
- **Imagem de contêiner:** `ghcr.io/delinoio/mono/delino-gateway:v<version>`. O Docker seleciona a arquitetura.

Cada versão também contém os arquivos de licença e o arquivo `SHA256SUMS`, que lista as somas de verificação. Essas ferramentas não estão disponíveis no Homebrew, no WinGet nem em repositórios de pacotes do Linux.

## Baixar o arquivo e as somas de verificação

Baixe o arquivo para o seu sistema e o arquivo `SHA256SUMS` da mesma versão e salve-os no mesmo diretório. Você pode usar o navegador ou um comando. Este exemplo baixa a CLI do OwnSand para um Mac com Apple Silicon. Substitua `<version>` pelo número da versão indicado na página da versão:

```sh
release="https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
curl -fLO "$release/ownsand-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

No PowerShell do Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/ownsand-cli@<version>"
Invoke-WebRequest "$release/ownsand-windows-amd64.exe" -OutFile ownsand-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Verificar o download {#check}

A soma de verificação confirma que o arquivo está completo e corresponde ao arquivo listado na versão.

No Linux:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

No macOS:

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

O comando deve exibir o nome do arquivo e `OK`, por exemplo, `ownsand-darwin-arm64: OK`. Se exibir `FAILED`, exclua o arquivo e baixe-o novamente.

No Windows, defina o nome do arquivo na primeira linha:

```powershell
$file = "ownsand-windows-amd64.exe"
$expected = (Select-String -Path SHA256SUMS -Pattern "  $file$").Line.Split(" ")[0]
(Get-FileHash -Algorithm SHA256 $file).Hash -eq $expected
```

O último comando deve exibir `True`.

## Instalar no Linux e no macOS

Instale o arquivo com um nome curto em um diretório que esteja no seu `PATH`. Depois desta etapa, o nome do arquivo baixado não importa mais.

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 0755 ownsand-darwin-arm64 /usr/local/bin/ownsand
```

Use o mesmo comando para os outros arquivos:

| Arquivo baixado          | Instalar como                  |
| ------------------------ | ------------------------------ |
| `ownsand-<system>`       | `/usr/local/bin/ownsand`       |
| `sandrun-<system>`       | `/usr/local/bin/sandrun`       |
| `ownsand-agent-<system>` | `/usr/local/bin/ownsand-agent` |

Para o Delino Gateway, extraia primeiro o arquivo compactado:

```sh
tar -xzf delino-gateway-v<version>-linux-amd64.tar.gz
sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
```

Para verificar a instalação, abra um novo terminal e execute um destes comandos:

```sh
ownsand help
sandrun version
ownsand-agent version
```

`ownsand help` exibe a lista de comandos. A CLI do OwnSand não tem um comando que exiba sua versão.

### macOS e Gatekeeper {#gatekeeper}

Os arquivos para macOS são assinados com um Apple Developer ID e autenticados pela Apple. Quando um navegador baixa um arquivo, o macOS o marca como baixado, e o Gatekeeper o verifica na primeira vez que você o executa. Os arquivos passam nessa verificação, portanto, você não precisa remover a marca nem alterar nenhuma configuração de segurança. A primeira execução pode exigir uma conexão com a internet, pois o macOS solicita à Apple o registro de autenticação.

Se o macOS informar que não consegue verificar o arquivo, não selecione **Abrir Mesmo Assim**. Compare novamente a soma de verificação e confirme que o arquivo foi baixado da página da versão.

Se o terminal exibir `permission denied`, o arquivo não tem permissão de execução. Use o comando `install` acima ou execute `chmod +x` no arquivo.

## Instalar no Windows

Estes comandos instalam a CLI do OwnSand para o seu usuário e adicionam o diretório de instalação ao `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force ownsand-windows-amd64.exe "$dir\ownsand.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Abra um novo terminal e execute `ownsand help`. Para a CLI do SandRun, mova o arquivo para `$dir\sandrun.exe`. Não adicione o diretório ao `Path` novamente.

Os arquivos para Windows não têm assinatura de código, por isso o Windows pode exibir um aviso quando você abre um arquivo baixado pelo navegador. Confira primeiro a soma de verificação. Para remover a marca de download, execute `Unblock-File` no arquivo.

O agente de dispositivo é executado como um serviço do Windows. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para instalá-lo.

## Conceder acesso às ferramentas {#access}

As ferramentas de linha de comando usam uma chave de API:

- **CLI do OwnSand:** crie uma chave de organização em **Chaves de API** no [console do OwnSand](https://ownsand.delino.io) e atribua seu valor à variável `OWNSAND_API_KEY`.
- **CLI do SandRun:** crie uma chave pessoal em **Chaves de API** no [console do SandRun](https://sandrun.delino.io) e atribua seu valor à variável `SANDRUN_API_KEY`. Essa chave funciona apenas para sessões de desenvolvimento e para o servidor MCP.

No Bash, este comando lê a chave sem exibi-la:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

As ferramentas também têm os comandos `ownsand login` e `sandrun login`, mas eles ainda não funcionam nos arquivos publicados. Eles param com um erro que começa com `logto: the tenant endpoint and the application ID are required`. Use uma chave de API ou realize a tarefa no console.

## Atualizar {#update}

As ferramentas de linha de comando não se atualizam automaticamente nem avisam quando há uma nova versão. Para atualizar uma ferramenta, baixe o novo arquivo, verifique-o e instale-o por cima do antigo.

Para atualizar o agente de dispositivo no Linux, instale o novo arquivo e reinicie o serviço:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Aviso:** reiniciar o agente encerra todos os sandboxes em execução no dispositivo. Aguarde até que não haja nenhum em execução. A **Política de versão do agente** nas configurações da organização do OwnSand determina qual versão os dispositivos da organização instalam. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para saber mais sobre o agente.

Para atualizar o Delino Gateway, leia primeiro o [guia do Delino Gateway](/pt-BR/guide/gateway).

## Desinstalar {#uninstall}

1. Exclua o arquivo executável. No Linux e no macOS:

   ```sh
   sudo rm /usr/local/bin/ownsand
   sudo rm /usr/local/bin/sandrun
   ```

   No Windows, exclua `ownsand.exe` ou `sandrun.exe` de `%LOCALAPPDATA%\Programs\Delino`.

2. Exclua o diretório de configurações da ferramenta, se existir:

   | Sistema | CLI do OwnSand                          | CLI do SandRun                          |
   | ------- | --------------------------------------- | --------------------------------------- |
   | Linux   | `~/.config/ownsand`                     | `~/.config/sandrun`                     |
   | macOS   | `~/Library/Application Support/ownsand` | `~/Library/Application Support/sandrun` |
   | Windows | `%AppData%\ownsand`                     | `%AppData%\sandrun`                     |

3. No console, abra **Chaves de API** e revogue a chave usada pela ferramenta.

Antes de remover o agente de dispositivo, remova o dispositivo no console do OwnSand. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para saber mais sobre os dispositivos.

## Próximas etapas

- [Configurar o OwnSand](/pt-BR/guide/ownsand).
- [Configurar o SandRun](/pt-BR/guide/sandrun).
- [Iniciar o Delino Gateway](/pt-BR/guide/gateway).
