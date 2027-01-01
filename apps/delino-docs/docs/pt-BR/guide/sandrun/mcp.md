# Servidor MCP

A CLI do Delino inclui um servidor do Model Context Protocol (MCP). Com ele, um agente de programação no seu computador pode criar uma [sessão de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions), copiar seus arquivos, compilar o projeto e executar testes em outro sistema. Por exemplo, um agente no Linux pode executar os testes do macOS.

`delino mcp` é executado como um processo local do agente e usa a entrada e a saída padrão. Ele não abre nenhuma porta de rede.

As sessões de desenvolvimento do SandRun continuam com suporte para compatibilidade. Para novos fluxos de trabalho de desenvolvimento, use diretamente [sandboxes do OwnSand](/pt-BR/guide/ownsand/sandboxes), [sessões do SandCrew](/pt-BR/guide/sandcrew) ou [fluxos de trabalho do SandFlow](/pt-BR/guide/sandflow).

Substitua as entradas antigas dos servidores por uma única entrada `delino`. Use `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` ou `--service sandrun` para restringir o acesso. Por padrão, o gateway é somente leitura e cada serviço Sand é ativado quando você seleciona uma organização.

O cliente mostra duas ferramentas. Passe uma função JavaScript como `code` para `search` para encontrar operações ou para `execute` para chamá-las. Cada script é executado em um novo ambiente isolado. Envie separadamente as alterações que exigem aprovação.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => (await call('list_profiles')).profiles.map(p => p.name)"}}
```

## Antes de começar

1. Instale a CLI e crie uma chave de API pessoal, conforme explicado no [Guia de início rápido](/pt-BR/guide/sandrun/quickstart).
2. Verifique se `delino sandrun session profiles` lista um perfil com as ferramentas do seu projeto.
3. Defina `SANDRUN_API_KEY` no terminal em que você inicia o agente. No Bash:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   ```

   O [Guia de início rápido](/pt-BR/guide/sandrun/quickstart) mostra os comandos para zsh e PowerShell.

Não escreva a chave em um arquivo de configuração que você inclua em um commit.

## Configurar o Claude Code

Crie o arquivo `.mcp.json` na raiz do projeto. O Claude Code substitui `${SANDRUN_API_KEY}` pelo valor da variável no ambiente em que é executado. Assim, você pode incluir o arquivo em um commit.

```json
{
  "mcpServers": {
    "delino": {
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${SANDRUN_API_KEY}" }
    }
  }
}
```

Inicie o Claude Code e aprove o servidor. `/mcp` mostra o estado dele.

## Configurar o Codex

Adicione esta tabela a `~/.codex/config.toml` ou a `.codex/config.toml` no projeto. `env_vars` permite que o Codex passe a variável para o servidor.

```toml
[mcp_servers.delino]
command = "delino"
args = ["mcp", "--org", "<organization-id>"]
env_vars = ["SANDRUN_API_KEY"]
```

Por padrão, o Codex interrompe uma chamada de ferramenta após 60 segundos. As ferramentas do SandRun retornam em no máximo 50 segundos, portanto, você não precisa alterar `tool_timeout_sec`. No Codex, `/mcp` mostra o estado do servidor.

## Configurar o Cursor

Crie `.cursor/mcp.json` no projeto ou `~/.cursor/mcp.json` para todos os projetos:

```json
{
  "mcpServers": {
    "delino": {
      "type": "stdio",
      "command": "delino",
      "args": ["mcp", "--org", "<organization-id>"],
      "env": { "SANDRUN_API_KEY": "${env:SANDRUN_API_KEY}" }
    }
  }
}
```

Inicie o Cursor em um terminal com a variável definida ou defina a variável para sua conta de usuário.

## Configurar outro agente

Qualquer cliente MCP que inicie servidores locais pode usar o SandRun. O comando é `delino mcp`. Se você salvou a organização com `delino sandrun org use`, pode omitir `--org`.

No Windows, use o caminho completo para `delino.exe` se o agente não encontrar o comando.

## Opções

| Opção               | Efeito                                                                                                                                                                                                             |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--org <id>`        | ID da organização para os serviços Sand selecionados. Sem ele, cada serviço usa sua própria variável de organização (`OWNSAND_ORG`, `SANDCREW_ORG`, `SANDFLOW_ORG` ou `SANDRUN_ORG`) e depois a organização salva. |
| `--service <name>`  | Restringe o servidor a serviços específicos (`gateway`, `ownsand`, `sandcrew`, `sandflow` ou `sandrun`). Você pode repetir a opção.                                                                                |
| `--pass-env <name>` | Passa uma variável de ambiente do servidor para cada comando em uma sessão do SandRun. Você pode usar a opção mais de uma vez.                                                                                     |
| `--verbose`         | Grava mais logs na saída de erro padrão.                                                                                                                                                                           |

Para registrar o servidor automaticamente em um cliente compatível, execute `delino mcp install claude-code`, `delino mcp install codex` ou `delino mcp install opencode`.

Use `--pass-env` para passar segredos necessários à compilação, por exemplo, `--pass-env NPM_TOKEN`. A variável também precisa estar no ambiente do servidor, portanto, adicione-a a `env` ou `env_vars` na configuração. O agente não pode selecionar outras variáveis, e os resultados das ferramentas não contêm o valor. No entanto, se um comando exibir o valor, o agente o verá.

## Ferramentas

Todas as ferramentas usam a organização do servidor. Cada chamada aguarda no máximo 50 segundos. Se a operação demorar mais, ela continuará em execução, e o agente consultará o estado novamente.

| Ferramenta        | Argumentos                                                                                                 | Resultado                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `list_profiles`   | —                                                                                                          | Os perfis de sessão de desenvolvimento: nome, sistema convidado, recursos, caminho do espaço de trabalho e limites de tempo |
| `create_session`  | `profile`, `label`, `client_request_id` (os dois últimos são opcionais)                                    | O ID e o estado da sessão. Retorna sem aguardar.                                                                            |
| `wait_session`    | `session_id`, `wait_seconds` (opcional)                                                                    | O estado quando a sessão entra em execução ou termina, ou ao fim da espera                                                  |
| `list_sessions`   | `include_ended` (opcional)                                                                                 | Suas próprias sessões                                                                                                       |
| `get_session`     | `session_id`                                                                                               | Uma sessão                                                                                                                  |
| `delete_session`  | `session_id`                                                                                               | O estado final                                                                                                              |
| `sync`            | `session_id`, `local_path`, `force`, `wait_seconds` (os três últimos são opcionais)                        | As quantidades de arquivos copiados, excluídos e ignorados ou um `transfer_id`                                              |
| `exec`            | `session_id`, `command`, `cwd`, `env`, `timeout_seconds`, `wait_seconds` (os quatro últimos são opcionais) | O código de saída e a saída do comando ou `running: true` com um `exec_id`                                                  |
| `exec_output`     | `session_id`, `exec_id`, `stdout_offset`, `stderr_offset`, `wait_seconds` (opcional)                       | A saída a partir das posições indicadas e o código de saída se o comando já tiver terminado                                 |
| `download`        | `session_id`, `guest_path`, `local_path`, `wait_seconds` (opcional)                                        | O caminho local e as quantidades de arquivos e bytes ou um `transfer_id`                                                    |
| `transfer_status` | `transfer_id`, `wait_seconds` (opcional)                                                                   | O progresso ou o resultado de uma operação de `sync` ou `download`                                                          |

- `wait_seconds` é um número inteiro de 0 a 50. O padrão é 50.
- `command` é uma lista com o programa e seus argumentos, por exemplo, `["npm", "test"]`. Para usar pipes ou variáveis, o agente inicia um shell: `["sh", "-c", "npm test | tail"]`.
- `client_request_id` é um UUID v7. Quando o agente repete `create_session` com o mesmo ID, perfil e rótulo, ele recebe a primeira sessão em vez de uma segunda.
- `timeout_seconds` interrompe o comando após o tempo especificado. Por padrão, não há limite.
- `local_path` é relativo ao diretório em que o servidor é executado, que geralmente é a raiz do projeto. `sync` usa esse diretório se você omitir o argumento.
- `exec` retorna os primeiros 8 KiB e os últimos 24 KiB da nova saída. O campo `omitted` indica as posições do restante, que pode ser lido com `exec_output`.
- Cada sessão executa apenas um `sync` por vez. Enquanto ele está ativo, outra chamada a `sync` para a mesma sessão falha com `failed_precondition`, mesmo com `force`. A mensagem de erro informa o `transfer_id` do `sync` ativo, que o agente pode passar para `transfer_status`.

As regras e os limites para arquivos e comandos são os mesmos das [sessões de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions).

## Exemplo: corrigir um teste do macOS a partir do Linux

Você faz a seguinte solicitação ao agente no seu computador Linux:

```text
The test "keychain" fails on macOS. Use the sandrun tools with the profile macos-dev.
Fix the test, run it there until it passes, and delete the session at the end.
```

O agente executa estas etapas:

1. Chama `create_session` com o perfil `macos-dev` e, em seguida, `wait_session` até que o estado seja `running`.
2. Chama `sync` para copiar seus arquivos de trabalho. Você não precisa fazer commit antes.
3. Chama `exec` com `["make", "test-keychain"]`. O resultado mostra a falha:

   ```json
   {
     "exec_id": "01a2ab47-c970-7ae1-8fbe-cc6c3912e87e",
     "running": false,
     "exit_code": 2,
     "stdout": { "text": "FAIL keychain\n", "from": 0, "to": 14 },
     "stderr": { "text": "", "from": 0, "to": 0 },
     "next_stdout_offset": 14,
     "next_stderr_offset": 0
   }
   ```

4. Altera o código no seu computador, chama `sync` novamente e repete o teste. `sync` envia apenas os arquivos alterados.
5. Usa `download` para copiar um resultado, se você precisar dele.
6. Chama `delete_session` quando o teste passa.

Se você usa esse fluxo de trabalho com frequência, descreva-o no arquivo de instruções do projeto, como `CLAUDE.md` ou `AGENTS.md`. Especifique o perfil e os comandos e instrua o agente a excluir a sessão.

## Quando o agente para

As sessões de desenvolvimento não dependem do servidor MCP. Se o agente ou o servidor dele parar, a sessão continuará até que alguém a exclua ou que um limite de tempo a encerre. Em uma nova conversa, o agente pode encontrá-la com `list_sessions`. O servidor MCP não tem ferramentas para pausar ou retomar uma sessão. Use a [CLI](/pt-BR/guide/sandrun/cli) ou o console.

Uma operação de `sync` ou `download` ainda em andamento é interrompida quando o servidor para. A próxima operação de `sync` envia os arquivos que faltam.

## Segurança

- O agente atua em seu nome na organização, mas apenas nas sessões de desenvolvimento. Ele não pode alterar perfis, membros nem integrações.
- O agente pode enviar todos os arquivos selecionados por `sync` e salvar downloads em qualquer caminho local em que sua conta de usuário tenha permissão de gravação.
- Crie uma chave de API separada para cada computador ou agente, com uma data de expiração. Assim, você pode revogar uma chave sem afetar as outras.

## Próximas etapas

- [Sessões de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions)
- [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting)
