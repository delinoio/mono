# SandRun

O SandRun executa jobs do GitHub Actions, sessões de agentes de programação e sessões de desenvolvimento nos dispositivos de uma organização do OwnSand. Cada job ou sessão recebe um novo sandbox. O SandRun exclui o sandbox quando o trabalho termina.

## Tipos de trabalho

| Trabalho                   | Como começa                                                                                    |
| -------------------------- | ---------------------------------------------------------------------------------------------- |
| Jobs do GitHub Actions     | Um job do workflow usa o rótulo de um perfil de executor.                                      |
| Sessões de agente          | O Claude Code, o Cursor ou o Devin solicita um executor para uma sessão.                       |
| Sessões de desenvolvimento | Um membro ou um agente de programação cria um sandbox para compilar e testar em outro sistema. |

Todo o trabalho aguarda em uma única fila. Quando um dispositivo tem capacidade livre, o SandRun inicia primeiro a solicitação com a prioridade mais alta.

O SandRun tem estes limites nesta versão:

- Os executores usam Linux ou macOS. Executores Windows não estão disponíveis.
- Os jobs do GitHub Actions precisam de uma organização do GitHub em github.com. Não há suporte para repositórios de contas pessoais.
- As sessões de agente precisam de um plano do fornecedor que inclua executores auto-hospedados. As sessões do OpenAI Codex não estão disponíveis.

## Preparar uma imagem de sandbox

A imagem base do Linux que você compila para o OwnSand é pequena demais para o trabalho do SandRun. Seus executores precisam de uma imagem com mais programas:

- **Jobs do GitHub Actions e sessões de agente:** Use uma distribuição Linux com um gerenciador de pacotes, `curl` ou `wget`, `tar` e `sha256sum`. O SandRun instala o programa do executor quando o executor inicia.
- **Sessões de desenvolvimento:** Instale as ferramentas de que seu projeto precisa para compilar e testar.

Primeiro, [forneça uma imagem Linux maior](/pt-BR/guide/ownsand). Depois, crie um sandbox, instale as ferramentas nele, salve um snapshot e crie um modelo a partir do snapshot. Ao criar um perfil de executor, selecione **Modelo do OwnSand** como origem e insira o ID do modelo.

## Configurar o SandRun

1. [Adicione um dispositivo ao OwnSand](/pt-BR/guide/ownsand). No console do OwnSand, crie uma chave em **Chaves de API**.
2. Entre no [console do SandRun](https://sandrun.delino.io) e crie uma organização.
3. Abra **Integrações** e selecione **Vincular OwnSand**. Insira o ID da organização do OwnSand e a chave de API.
4. Na mesma página, selecione **Conectar GitHub** para jobs do GitHub Actions ou **Criar integração de agente** para sessões de agente. As sessões de desenvolvimento não precisam de nenhuma das duas.
5. Abra **Perfis de executores** e crie um perfil. O perfil define o tipo de trabalho, o sistema operacional, os recursos e a prioridade.

## Executar um job do GitHub Actions

O rótulo de um perfil é `sandrun-` seguido do nome do perfil. Para um perfil com o nome `linux-build`, use este rótulo no workflow:

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Use somente um rótulo do SandRun em cada job. Você pode adicionar `self-hosted`, mas o SandRun ignora um job que tenha outros rótulos.

## Usar uma sessão de desenvolvimento

1. Crie um perfil de executor para sessões de desenvolvimento.
2. No console do SandRun, crie uma chave pessoal em **Chaves de API**. A chave funciona somente para sessões de desenvolvimento.
3. Instale a [CLI do SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) e forneça a chave a ela:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. Crie uma sessão, copie o diretório atual para ela e execute um comando:

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. Baixe os resultados de que você precisa e exclua a sessão:

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## Conectar um agente de programação

A CLI do SandRun inclui um servidor MCP. Com ele, um agente de programação no seu computador pode criar sessões de desenvolvimento, copiar arquivos e executar comandos em outro sistema operacional. Inicie o agente em um shell que tenha `SANDRUN_API_KEY` e adicione este servidor à configuração MCP do agente:

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

O nome e o formato do arquivo de configuração dependem do agente.

## Custos

O SandRun não cobra de você nesta versão. O OwnSand cobra seus [preços de uso](/pt-BR/guide/accounts-billing) habituais pelos sandboxes que o SandRun cria.
