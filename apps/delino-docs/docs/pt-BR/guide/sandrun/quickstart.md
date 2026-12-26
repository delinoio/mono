# Início rápido

Este guia mostra como configurar o SandRun e executar um comando em uma sessão de desenvolvimento. Uma sessão de desenvolvimento não requer uma organização do GitHub nem um fornecedor de agentes, por isso é a maneira mais rápida de verificar todo o fluxo.

## Antes de começar

Você precisa de:

- Uma organização do OwnSand com um dispositivo Linux online. O dispositivo deve ter a imagem base do Linux, e seus limites devem permitir 2 vCPUs, 2048 MiB de memória e 10 GiB de disco. O [guia de início rápido do OwnSand](/pt-BR/guide/ownsand/quickstart) explica como adicionar um dispositivo e vincular uma conta de faturamento.
- A função de proprietário ou administrador na organização do OwnSand para criar uma chave de API.
- `git` no seu computador.

## 1. Crie uma organização

1. Abra o [console do SandRun](https://sandrun.delino.io) e selecione **Entrar com o Delino**.
2. Selecione **Criar organização**, insira um nome e selecione **Criar**.

Você é o proprietário da nova organização. A página **Visão geral** exibe o cartão **Configurar o SandRun** com as próximas etapas.

## 2. Vincule o OwnSand

1. No [console do OwnSand](https://ownsand.delino.io), abra **Chaves de API**, selecione **Criar chave de API** e copie a chave. Ela começa com `osk_`.
2. No console do SandRun, abra **Integrações** e selecione **Vincular OwnSand**.
3. Insira o **ID da organização OwnSand** e a **Chave de API do OwnSand** e selecione **Vincular**. O ID da organização é o UUID que aparece após `/orgs/` no endereço do console do OwnSand.

O vínculo aparece como **Ativo**, e a página **Visão geral** lista seus dispositivos em **Pool de dispositivos**.

## 3. Crie um perfil de executor

1. Abra **Perfis de executores** e selecione **Criar perfil de executor**.
2. Insira os valores a seguir e mantenha os demais valores padrão:

   | Campo                           | Valor                                                           |
   | ------------------------------- | --------------------------------------------------------------- |
   | **Nome**                        | `linux-dev`                                                     |
   | **Tipo de carga de trabalho**   | **Sessão de desenvolvimento**                                   |
   | **SO convidado**                | **Linux**                                                       |
   | **Caminho da área de trabalho** | `/root/work`                                                    |
   | **Origem**                      | **Imagem base do OwnSand para o sistema operacional convidado** |
   | **vCPUs**                       | `2`                                                             |
   | **Memória (MiB)**               | `2048`                                                          |
   | **Disco (GiB)**                 | `10`                                                            |

3. Selecione **Criar perfil**.

A imagem base do Linux do OwnSand contém apenas os comandos básicos do BusyBox. Isso é suficiente para este guia. Para o trabalho do dia a dia, [crie uma imagem maior](/pt-BR/guide/sandrun/images).

## 4. Crie uma chave de API pessoal

1. Abra **Chaves de API** e selecione **Criar chave de API**.
2. Insira um nome, selecione um período em **Expira após** e selecione **Criar chave**.
3. Copie a chave. O console a exibe apenas uma vez. Ela começa com `sandrun_`.

## 5. Instale a CLI

Baixe o arquivo para o seu computador na página de [versões da CLI do SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true). O nome do arquivo segue o formato `sandrun-<system>-<architecture>`. A versão também inclui o arquivo `SHA256SUMS` para verificar o download.

No Linux e no macOS, instale o arquivo:

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

No Windows, renomeie `sandrun-windows-<architecture>.exe` para `sandrun.exe` e mova-o para um diretório incluído no seu `PATH`.

O comando `sandrun version` exibe o número da versão.

## 6. Forneça a chave à CLI

O ID da organização é o UUID que aparece após `/orgs/` no endereço do console do SandRun.

No Bash:

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

No zsh, o shell padrão do macOS, apenas a primeira linha é diferente:

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

No PowerShell 7.1 ou posterior:

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

O comando `sandrun org use` salva o ID da organização como padrão. A variável com a chave fica disponível apenas no terminal atual.

## 7. Execute um comando

1. Liste os perfis para sessões de desenvolvimento. A saída contém `linux-dev`.

   ```sh
   sandrun session profiles
   ```

2. Crie uma sessão de desenvolvimento e aguarde até que ela esteja em execução:

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   O comando exibe os dados da sessão. O estado é `REQUEST_STATE_RUNNING`. Copie o valor de `dev_session_id`.

3. Abra um diretório de um repositório Git e copie os arquivos dele para a sessão:

   ```sh
   sandrun session sync <session-id>
   ```

   A última linha da saída mostra o número de arquivos, por exemplo, `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Execute um comando. Ele é iniciado na área de trabalho, portanto lista seus arquivos.

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. Exclua a sessão:

   ```sh
   sandrun session delete <session-id>
   ```

Se alguma etapa não produzir o resultado esperado, consulte [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting).

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images) explica como adicionar suas ferramentas à imagem.
- [GitHub Actions](/pt-BR/guide/sandrun/github-actions) mostra como conectar uma organização do GitHub.
- [Sessões de agentes](/pt-BR/guide/sandrun/agent-sessions) mostra como conectar o Claude Code, o Cursor ou o Devin.
- [Servidor MCP](/pt-BR/guide/sandrun/mcp) permite que um agente de programação use sessões de desenvolvimento.
