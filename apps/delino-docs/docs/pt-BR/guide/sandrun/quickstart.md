# Início rápido

Este guia mostra como configurar o SandRun e executar um comando em uma sessão de desenvolvimento.

## Antes de começar

Você precisa de:

- Uma organização do OwnSand com um dispositivo Linux online. O dispositivo deve ter a imagem base do Linux, e seus limites devem permitir 2 vCPUs, 2048 MiB de memória e 10 GiB de disco. O [guia de início rápido do OwnSand](/pt-BR/guide/ownsand/quickstart) explica como adicionar um dispositivo e vincular uma conta de faturamento.
- Acesso de administrador ao SandRun nessa organização.
- `git` no seu computador.

## 1. Selecione sua organização

Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente. Selecione a organização proprietária dos dispositivos.

O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

## 2. Verifique o grupo de dispositivos

O SandRun usa os dispositivos do OwnSand da mesma organização. Você não precisa fornecer uma chave de API do OwnSand ao SandRun.

Abra **SandRun** → **Visão geral** e verifique no **Pool de dispositivos** se o dispositivo Linux está online.

## 3. Crie um perfil de executor

1. Abra **Perfis de executores** e selecione **Criar perfil de executor**.
2. Insira os valores a seguir e mantenha os demais valores padrão:

   | Campo                             | Valor                                                           |
   | --------------------------------- | --------------------------------------------------------------- |
   | **Nome**                          | `linux-dev`                                                     |
   | **Tipo de carga de trabalho**     | **Sessão de desenvolvimento**                                   |
   | **SO convidado**                  | **Linux**                                                       |
   | **Caminho do espaço de trabalho** | `/root/work`                                                    |
   | **Origem**                        | **Imagem base do OwnSand para o sistema operacional convidado** |
   | **vCPUs**                         | `2`                                                             |
   | **Memória (MiB)**                 | `2048`                                                          |
   | **Disco (GiB)**                   | `10`                                                            |

3. Selecione **Criar perfil**.

A imagem base do Linux do OwnSand contém apenas os comandos básicos do BusyBox. Isso é suficiente para este guia. Para o trabalho do dia a dia, [crie uma imagem maior](/pt-BR/guide/sandrun/images).

## 4. Crie uma chave de API pessoal

1. Abra **Chaves de API** e selecione **Criar chave de API**.
2. Insira um nome, selecione um período em **Expira após** e selecione **Criar chave**.
3. Copie a chave. O console a exibe apenas uma vez. Ela começa com `sandrun_`.

## 5. Instale a CLI

Baixe o arquivo para o seu computador na página de [versões da CLI do Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true). O nome do arquivo segue o formato `delino-<system>-<architecture>`. A versão também inclui o arquivo `SHA256SUMS` para verificar o download.

No Linux e no macOS, instale o arquivo:

```sh
sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
delino version
```

No Windows, renomeie `delino-windows-<architecture>.exe` para `delino.exe` e mova-o para um diretório incluído no seu `PATH`.

O comando `delino version` exibe o número da versão.

## 6. Forneça a chave à CLI

Copie o ID da organização em **OwnSand** → **Configurações**. O SandRun usa o mesmo ID. O nome no URL não é o ID.

No Bash:

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

No zsh, o shell padrão do macOS, apenas a primeira linha é diferente:

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
delino sandrun org use <organization-id>
```

No PowerShell 7.1 ou posterior:

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
delino sandrun org use <organization-id>
```

O comando `delino sandrun org use` salva o ID da organização como padrão. A variável com a chave fica disponível apenas no terminal atual.

## 7. Execute um comando

1. Liste os perfis para sessões de desenvolvimento. A saída contém `linux-dev`.

   ```sh
   delino sandrun session profiles
   ```

2. Crie uma sessão de desenvolvimento e aguarde até que ela esteja em execução:

   ```sh
   delino sandrun session create --wait 10m linux-dev
   ```

   O comando exibe os dados da sessão. O estado é `REQUEST_STATE_RUNNING`. Copie o valor de `dev_session_id`.

3. Abra um diretório de um repositório Git e copie os arquivos dele para a sessão:

   ```sh
   delino sandrun session sync <session-id>
   ```

   A última linha da saída mostra o número de arquivos, por exemplo, `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Execute um comando. Ele é iniciado no espaço de trabalho, portanto lista seus arquivos.

   ```sh
   delino sandrun session exec <session-id> -- ls -l
   ```

5. Exclua a sessão:

   ```sh
   delino sandrun session delete <session-id>
   ```

Se alguma etapa não produzir o resultado esperado, consulte [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting).

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images) explica como adicionar suas ferramentas à imagem.
- [GitHub Actions](/pt-BR/guide/sandrun/github-actions) mostra como conectar uma organização do GitHub.
- [Servidor MCP](/pt-BR/guide/sandrun/mcp) permite que um agente de programação use sessões de desenvolvimento.
