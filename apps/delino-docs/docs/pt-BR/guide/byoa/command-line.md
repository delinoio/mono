# Linha de comando

O comando `byoa` mostra os agentes de programação disponíveis na sua máquina, permite fazer login neles e os executa. Esta página explica como usá-lo em um terminal. Para usar o `byoa` em um aplicativo, consulte [Integração com o Tauri](/pt-BR/guide/byoa/tauri).

## Instalação

Baixe o executável para sua plataforma na [versão `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). Não há pacotes para Homebrew, npm ou outros gerenciadores de pacotes.

| Plataforma           | Arquivo                  |
| -------------------- | ------------------------ |
| Linux, `amd64`       | `byoa-linux-amd64`       |
| Linux, `arm64`       | `byoa-linux-arm64`       |
| macOS, Intel         | `byoa-darwin-amd64`      |
| macOS, Apple silicon | `byoa-darwin-arm64`      |
| Windows, `amd64`     | `byoa-windows-amd64.exe` |
| Windows, `arm64`     | `byoa-windows-arm64.exe` |

No macOS ou Linux:

1. Baixe o arquivo e o `SHA256SUMS`. Este exemplo é para Linux em `amd64`:

   ```sh
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/byoa-linux-amd64
   curl -fLO https://github.com/delinoio/mono/releases/download/byoa%400.1.0/SHA256SUMS
   ```

2. Verifique o arquivo baixado. No Linux:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   No macOS:

   ```sh
   shasum -a 256 --check --ignore-missing SHA256SUMS
   ```

   O comando exibe o nome do arquivo e `OK`.

3. Instale o executável em um diretório incluído no seu `PATH`:

   ```sh
   mkdir -p ~/.local/bin
   install -m 0755 byoa-linux-amd64 ~/.local/bin/byoa
   ```

4. Verifique a instalação:

   ```sh
   byoa version
   ```

   O comando exibe `0.1.0`.

No Windows, renomeie o arquivo para `byoa.exe` e mova-o para um diretório incluído no seu `PATH`. Os arquivos do macOS são assinados e notarizados. Os arquivos do Windows não têm assinatura, por isso o Windows pode exibir um aviso antes da primeira execução.

Para atualizar o `byoa`, substitua o arquivo pelo de uma versão mais recente. Para removê-lo, exclua o arquivo. O `byoa` não armazena configurações nem dados.

## Consulte seus agentes

```sh
byoa status
```

A saída contém uma linha para cada agente compatível:

```text
AGENT        VERSION  STATE
codex        0.179.0  ready (user@example.com, plus)
claude-code  2.1.352  logged out, run: claude auth login
grok         1.0.116  ready (API key)
antigravity  -        not installed
opencode     1.19.6   ready
```

| Estado                              | Significado e próxima etapa                                                                                            |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `ready`                             | Você pode executar o agente. A conta, o plano ou `API key` aparece em seguida quando o agente fornece essa informação. |
| `logged out`                        | Faça login com `byoa login` ou com o comando indicado na linha.                                                        |
| `not installed`                     | O `byoa` não encontrou o programa. [Instale o agente](/pt-BR/guide/byoa/agents#install).                               |
| `too old, needs <version> or later` | Atualize o agente.                                                                                                     |
| `login state unknown`               | O agente não respondeu. Inicie o próprio agente para descobrir o motivo.                                               |

O OpenCode está sempre no estado `ready`, pois oferece modelos que não exigem login.

Para usar em um script, execute `byoa status --json`. O comando exibe um único objeto JSON com os [campos do protocolo](/pt-BR/guide/byoa/protocol#agent-status).

## Faça login

O `byoa` inicia o processo de login do agente. O agente armazena a credencial, e o `byoa` nunca a lê.

```sh
byoa login codex
byoa login --device-code codex
byoa login grok
byoa login antigravity
```

- Para o Codex, o comando exibe o endereço de uma página. Abra a página e conclua o login nesta máquina. Com `--device-code`, o comando exibe o endereço de uma página e um código, e você pode usar um navegador em outra máquina.
- Para o Grok, o login sempre usa um código.
- Para o Antigravity, o agente abre seu navegador. O comando também exibe o endereço da página.
- Para o Claude Code e o OpenCode, o `byoa` não consegue iniciar o login. Ele exibe o comando do agente: `claude auth login` ou `opencode auth login`.

O comando aguarda até que você conclua o login e, em seguida, exibe, por exemplo, `Codex is logged in.` Para interrompê-lo, pressione Ctrl+C.

Para sair do Codex, Grok ou Antigravity:

```sh
byoa logout codex
```

**Aviso:** Ao sair, você encerra a sessão do agente instalado, não apenas no `byoa`. A sessão do agente também é encerrada no terminal e em todos os outros aplicativos.

## Execute um prompt {#run-a-prompt}

Acesse o diretório do seu projeto e passe o prompt como argumento:

```sh
cd ~/projects/my-app
byoa run --agent claude-code "Run the tests and explain the failures"
```

Sem `--agent`, o `byoa` usa o Codex. A resposta é enviada para stdout. As ações, as perguntas e o ID da sessão são enviados para stderr:

```text
Claude Code, claude-sonnet
I will run the tests.
Run: npm test
Claude Code asks for permission: npm test
Reason: This command requires approval
  1) Allow once
  2) Always allow this action in this run
  3) Reject
Select an option: 1
All tests pass.
Session: 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10
```

Digite o número de uma opção e pressione Enter. As opções são fornecidas pelo agente e podem variar.

Para interromper a execução, pressione Ctrl+C. As alterações que o agente já fez permanecem nos seus arquivos.

### Continue uma conversa

Informe o ID da sessão da execução anterior. Use o mesmo agente e o mesmo diretório:

```sh
byoa run --agent claude-code --session 3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10 "Now fix the first failure"
```

Cada execução usa o modelo padrão do agente, a menos que você adicione `--model`. O modelo da execução anterior não é reutilizado.

### Use em um script

Para ler o prompt de um arquivo ou de um pipe, use `-` como prompt:

```sh
byoa run --dir ~/projects/my-app - < prompt.txt > answer.txt
```

O `byoa` não pode fazer perguntas quando stdin ou stderr não é um terminal ou quando stdin contém o prompt. Nesse caso, ele rejeita todas as solicitações de permissão e exibe:

```text
Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.
```

Uma execução ainda pode terminar com o código de saída 0 após a rejeição de uma ação, pois o agente pode continuar sem executá-la. Confira a resposta.

Para permitir que o agente aja sem fazer perguntas, adicione `--auto-approve`.

**Aviso:** Com `--auto-approve`, o agente pode executar qualquer comando e alterar qualquer arquivo que sua conta de usuário tenha permissão para executar ou alterar. No caso do Codex, essa opção também desativa a sandbox do Codex. Use-a apenas em uma máquina virtual ou em um contêiner sem dados importantes.

Uma execução termina com o código de saída 1 quando falha, quando o modelo recusa a solicitação ou quando o agente para ao atingir seu próprio limite. Consulte [todos os códigos de saída](/pt-BR/guide/byoa/command-reference#exit-codes).

## Próximas etapas

- [Agentes compatíveis](/pt-BR/guide/byoa/agents) descreve as diferenças entre os agentes.
- [Referência de comandos](/pt-BR/guide/byoa/command-reference) lista todas as opções.
