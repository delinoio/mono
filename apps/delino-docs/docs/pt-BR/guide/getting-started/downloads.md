# Downloads

As ferramentas de linha de comando e o agente de dispositivo do OwnSand estão disponíveis no GitHub Releases como arquivos executáveis individuais. Esta página explica como selecionar, verificar, instalar, atualizar e remover esses arquivos.

## Selecionar um arquivo

Para o aplicativo para desktop, consulte [Instalar o DeliDev](/pt-BR/guide/delidev/installation). Para o comando `byoa`, consulte o [guia do BYOA](/pt-BR/guide/byoa/command-line). Você pode usar o [SandCrew](/pt-BR/guide/sandcrew) e o [SandFlow](/pt-BR/guide/sandflow) no navegador sem instalar a CLI.

Cada ferramenta tem seus próprios lançamentos. O nome de um lançamento é composto pelo nome da ferramenta, pelo caractere `@` e pela versão, por exemplo, `delino-cli@<version>`. No GitHub, o rótulo **Latest** identifica apenas o lançamento mais recente entre todas as ferramentas. Por isso, selecione o lançamento da ferramenta de que você precisa.

| Ferramenta                       | Lançamentos                                                                                | Licença                                    |
| -------------------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------ |
| Delino CLI                       | [delino-cli](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true)         | Licença Apache 2.0                         |
| Agente de dispositivo do OwnSand | [ownsand-agent](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)   | Functional Source License (`FSL-1.1-ALv2`) |
| Delino Gateway                   | [delino-gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) | Licença Apache 2.0                         |

O Delino CLI corresponde ao comando `delino`. Ele inclui os comandos do OwnSand (`delino ownsand`), do SandCrew (`delino sandcrew`), do SandFlow (`delino sandflow`), do SandRun (`delino sandrun`) e o servidor MCP do Delino (`delino mcp`). Ele substitui as ferramentas independentes `ownsand` e `sandrun`, que não recebem mais novas versões.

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

Cada lançamento também contém os arquivos de licença e o arquivo `SHA256SUMS`, com a lista de somas de verificação. Essas ferramentas não estão disponíveis no Homebrew, no WinGet nem em repositórios de pacotes do Linux.

## Baixar o arquivo e as somas de verificação

Baixe o arquivo para o seu sistema e o arquivo `SHA256SUMS` do mesmo lançamento e salve ambos no mesmo diretório. Você pode usar um navegador ou um comando. Este exemplo baixa o Delino CLI para um Mac com Apple silicon. Substitua `<version>` pela versão indicada na página do lançamento:

```sh
release="https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
curl -fLO "$release/delino-darwin-arm64"
curl -fLO "$release/SHA256SUMS"
```

No PowerShell no Windows:

```powershell
$release = "https://github.com/delinoio/mono/releases/download/delino-cli@<version>"
Invoke-WebRequest "$release/delino-windows-amd64.exe" -OutFile delino-windows-amd64.exe
Invoke-WebRequest "$release/SHA256SUMS" -OutFile SHA256SUMS
```

## Verificar o download {#check}

A soma de verificação mostra que o arquivo está completo e corresponde ao arquivo listado no lançamento.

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

## Instalar no Linux e no macOS

Instale o arquivo com um nome curto em um diretório incluído no seu `PATH`. Depois dessa etapa, o nome do arquivo baixado não importa mais.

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

O comando `delino help` exibe a lista de comandos e serviços.

### macOS e Gatekeeper {#gatekeeper}

Os arquivos para macOS são assinados com um Apple Developer ID e notarizados pela Apple. Quando um navegador baixa um arquivo, o macOS o marca como proveniente de um download, e o Gatekeeper o verifica na primeira vez que você o executa. Os arquivos passam nessa verificação, portanto, você não precisa remover a marca nem alterar nenhuma configuração de segurança. A primeira execução pode exigir uma conexão com a internet, pois o macOS solicita à Apple o registro de notarização.

Se o macOS informar que não consegue verificar o arquivo, não selecione **Abrir Mesmo Assim**. Compare a soma de verificação novamente e confirme que o arquivo veio da página do lançamento.

Se o terminal exibir `permission denied`, o arquivo não tem permissão de execução. Use o comando `install` acima ou execute `chmod +x` no arquivo.

## Instalar no Windows

Estes comandos instalam o Delino CLI para a sua conta de usuário e adicionam o diretório de instalação à variável `Path`:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Delino"
New-Item -ItemType Directory -Force $dir | Out-Null
Move-Item -Force delino-windows-amd64.exe "$dir\delino.exe"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")
```

Abra um novo terminal e execute `delino help`. Quando atualizar o arquivo posteriormente, não adicione o diretório à variável `Path` novamente.

Os arquivos para Windows não têm assinatura de código. Por isso, o Windows pode exibir um aviso quando você abrir um arquivo baixado pelo navegador. Confira primeiro a soma de verificação. Para remover a marca de download, execute `Unblock-File` no arquivo.

O agente de dispositivo é executado como um serviço do Windows. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para instalá-lo.

## Conceder acesso às ferramentas {#access}

O Delino CLI usa uma chave de API para cada serviço:

- **OwnSand:** No [console do OwnSand](https://console.delino.io/products/ownsand), abra **Chaves de API**. Crie uma [chave pessoal ou da organização](/pt-BR/guide/ownsand/organizations#api-keys) e defina-a como valor da variável `OWNSAND_API_KEY`.
- **SandRun:** Crie uma chave pessoal em **Chaves de API** no [console do SandRun](https://console.delino.io/products/sandrun) e defina-a como valor da variável `SANDRUN_API_KEY`. Essa chave funciona apenas para sessões de desenvolvimento do SandRun e operações MCP do SandRun.
- **SandCrew e SandFlow:** O Delino Console não tem uma página **Chaves de API** para esses serviços. Crie chaves pessoais pela CLI após entrar como usuário Logto com `delino login` (requer `DELINO_LOGTO_ENDPOINT` e `DELINO_LOGTO_APP_ID` de um tenant e aplicativo Logto registrados; chaves de API existentes não podem gerenciar chaves). Selecione uma organização com `--org`, `SANDCREW_ORG` ou `SANDFLOW_ORG`, execute `delino sandcrew api-key create --name <name>` ou `delino sandflow api-key create --name <name>`, e defina o segredo retornado como `SANDCREW_API_KEY` ou `SANDFLOW_API_KEY`. Use `api-key list` e `api-key revoke <api-key-id>` no mesmo grupo de comandos para gerenciar chaves. Como `SANDCREW_API_KEY` e `SANDFLOW_API_KEY` têm precedência sobre o login Logto salvo, remova temporariamente `SANDCREW_API_KEY` ou `SANDFLOW_API_KEY` do ambiente antes de executar comandos `api-key`. Sem um aplicativo CLI Logto registrado, use o SandCrew e o SandFlow no [Delino Console](https://console.delino.io).

No Bash, este comando lê a chave sem exibi-la:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
```

A CLI também conta com o comando `delino login`, que permite entrar em todos os serviços de uma só vez. Os binários publicados são distribuídos sem configurações integradas do Logto, portanto `delino login` é interrompido com `logto: the tenant endpoint and the application ID are required`, a menos que `DELINO_LOGTO_ENDPOINT` e `DELINO_LOGTO_APP_ID` estejam definidos para um locatário e um aplicativo registrados. Caso contrário, use uma chave de API ou realize a tarefa no console.

## Atualizar {#update}

As ferramentas de linha de comando não se atualizam automaticamente nem avisam quando há novas versões. Para atualizar uma ferramenta, baixe o novo arquivo, verifique-o e instale-o sobre o arquivo antigo.

Para atualizar o agente de dispositivo no Linux, instale o novo arquivo e reinicie o serviço:

```sh
sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
sudo systemctl restart ownsand-agent
```

**Aviso:** Reiniciar o agente encerra todos os sandboxes em execução no dispositivo. Aguarde até que não haja nenhum sandbox em execução no dispositivo. A **Política de versão do agente** nas configurações da organização do OwnSand determina qual versão os dispositivos da organização instalam. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para saber mais sobre o agente.

Para atualizar o Delino Gateway, leia primeiro o [guia do Delino Gateway](/pt-BR/guide/gateway).

## Desinstalar {#uninstall}

1. Revogue a chave que a ferramenta usava. Para OwnSand e SandRun, abra **Chaves de API** no console. Para SandCrew e SandFlow, com sessão iniciada como usuário Logto, remova temporariamente `SANDCREW_API_KEY` ou `SANDFLOW_API_KEY` do ambiente e execute `delino sandcrew api-key revoke <api-key-id>` ou `delino sandflow api-key revoke <api-key-id>` antes de excluir o arquivo executável e o diretório de configurações.

2. Exclua o arquivo executável. No Linux e no macOS:

   ```sh
   sudo rm /usr/local/bin/delino
   ```

   No Windows, exclua `delino.exe` de `%LOCALAPPDATA%\Programs\Delino`.

3. Exclua o diretório de configurações, se existir:

   | Sistema | Diretório                              |
   | ------- | -------------------------------------- |
   | Linux   | `~/.config/delino`                     |
   | macOS   | `~/Library/Application Support/delino` |
   | Windows | `%AppData%\delino`                     |

Antes de remover o agente de dispositivo, remova o dispositivo no console do OwnSand. Consulte o [guia do OwnSand](/pt-BR/guide/ownsand) para saber mais sobre dispositivos.

## Próximos passos

- [Configurar o OwnSand](/pt-BR/guide/ownsand).
- [Configurar o SandRun](/pt-BR/guide/sandrun).
- [Iniciar o Delino Gateway](/pt-BR/guide/gateway).
