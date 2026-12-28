# Agentes compatíveis

O BYOA executa cinco agentes de programação. Esta página lista os requisitos de cada agente, como o usuário entra, quando o agente pede permissão e quais termos dos fornecedores você precisa conhecer.

## Visão geral

| Agente          | Nome no `byoa` | Programa   | Versão mínima | Login iniciado pelo BYOA           | Logout pelo BYOA |
| --------------- | -------------- | ---------- | ------------- | ---------------------------------- | ---------------- |
| Codex           | `codex`        | `codex`    | 0.160.0       | Navegador ou código de dispositivo | Sim              |
| Claude Code     | `claude-code`  | `claude`   | 2.1.300       | Nenhum                             | Não              |
| Grok Build      | `grok`         | `grok`     | 1.0.116       | Código de dispositivo              | Sim              |
| Antigravity CLI | `antigravity`  | `agy`      | 1.6.4         | Navegador                          | Sim              |
| OpenCode        | `opencode`     | `opencode` | 1.19.0        | Nenhum                             | Não              |

Todos os cinco agentes oferecem suporte a solicitações de permissão e à retomada de sessões. Quando o BYOA não consegue ler a versão de um programa, ele não bloqueia o agente.

O BYOA usa o login existente do agente e não cria um perfil separado. Portanto, um login feito no BYOA também vale no terminal, e vice-versa.

## Instalação {#install}

O BYOA nunca instala nem atualiza um agente. Estes são os comandos que os componentes React mostram ao usuário:

| Agente          | macOS e Linux                                                  | Windows (PowerShell)                                    | Atualização        |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## Como o BYOA encontra um agente {#search}

O `byoa` usa o primeiro programa que encontra, nesta ordem:

1. O caminho que você seleciona com `--agent-path` ou, em um aplicativo Tauri, com `agent_path`. O caminho selecionado deve ser absoluto. Se ele não funcionar, o agente será considerado não instalado, e o `byoa` não procurará em outro lugar.
2. Os diretórios de `PATH`. O `byoa` ignora programas no diretório atual.
3. Os diretórios de instalação habituais. No macOS, um aplicativo de desktop não recebe o `PATH` do seu shell, por isso essa etapa é importante nesse sistema.

Os diretórios habituais são:

- No diretório pessoal: `.local/bin`, `.grok/bin`, `.opencode/bin`, `.bun/bin`, `.volta/bin`, `.npm-global/bin`, `.local/share/mise/shims`, `.asdf/shims`, a versão padrão do fnm e as versões instaladas do nvm, começando pela mais recente.
- No macOS e no Linux: `/opt/homebrew/bin`, `/usr/local/bin` e `/home/linuxbrew/.linuxbrew/bin`.
- No Windows: `%APPDATA%\npm`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` e `%LOCALAPPDATA%\agy\bin`.

## Quando um agente pede permissão {#permissions}

O agente decide quais ações exigem uma solicitação de permissão. O BYOA inicia cada agente em um modo que pede permissão, mesmo quando as configurações do próprio agente selecionam um modo automático. Cada agente ainda realiza algumas ações sem pedir permissão, como ler um arquivo.

| Agente          | Execução com solicitação de permissão                                                                                                                                                          | Execução com aprovação automática                                                                                        |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| Codex           | Pede permissão antes de cada comando que não reconhece como somente leitura. Os comandos são executados no sandbox do Codex, que pode gravar no diretório de trabalho e não tem acesso à rede. | Nunca pede permissão e tem acesso total, sem o sandbox.                                                                  |
| Claude Code     | Usa o modo de permissão `default`. As regras de permissão e negação das suas configurações continuam ativas.                                                                                   | Permanece no mesmo modo. O BYOA responde a cada solicitação com **Allow once**. Suas regras de negação continuam ativas. |
| Grok Build      | Usa o modo de permissão `default`. O Grok executa uma lista fixa de comandos sem pedir permissão, como `ls`, `git status`, `mkdir` e `touch`.                                                  | Permanece no mesmo modo, e o BYOA responde a cada solicitação.                                                           |
| Antigravity CLI | Usa o modo de sessão `default`.                                                                                                                                                                | Permanece no mesmo modo, e o BYOA responde a cada solicitação.                                                           |
| OpenCode        | Pede permissão antes de cada ação, exceto leituras, pesquisas e algumas ferramentas internas. A leitura de um arquivo `.env` também exige permissão.                                           | Usa suas próprias regras do OpenCode, e o BYOA responde às solicitações restantes.                                       |

[Execuções e permissões](/pt-BR/guide/byoa/runs) descreve como um aplicativo exibe as solicitações e responde a elas.

## Diferenças entre os agentes

### Codex

- Uma conta que usa uma chave de API exibe `API key`. Um provedor de modelos que não exige login na OpenAI aparece como pronto para uso.
- Quando a cota de uso do plano se esgota, o erro pode incluir o horário em que o limite será redefinido.

### Claude Code

- Uma sessão pertence ao diretório em que foi iniciada. Uma execução em outro diretório não pode retomá-la.
- Uma resposta "sempre" a uma solicitação de permissão só é válida para a execução atual. O BYOA nunca altera seus arquivos de configuração do Claude Code.
- O Claude Code não pode fazer uma pergunta com opções de resposta ao usuário, pois o BYOA desativa a ferramenta `AskUserQuestion` do agente.
- Quando um limite de uso é atingido, o erro pode incluir o horário em que ele será redefinido.

### Grok Build

- Quando uma ação é rejeitada, o Grok encerra seu turno. A execução recebe então o resultado "rejeitada".
- O BYOA não consegue distinguir um limite de uso de outra falha. A execução falha com o erro genérico do agente.

### Antigravity CLI

- O próprio agente abre o navegador para o login.
- O BYOA não consegue distinguir um limite de uso de outra falha.

### OpenCode {#opencode}

- O OpenCode sempre aparece como pronto para uso, pois tem modelos que não exigem login. Adicione outros provedores com `opencode auth login`.
- Em uma execução com solicitação de permissão, o BYOA define as regras gerais de permissão do OpenCode. Uma ação que você negou nas regras gerais passa a gerar uma solicitação de permissão. As regras específicas de cada agente do OpenCode continuam ativas.
- O BYOA pode configurar o OpenCode 1 e o OpenCode 2 para pedir permissão. Com qualquer outra versão principal, uma execução com solicitação de permissão falha por incompatibilidade.
- Com o OpenCode 2, o BYOA adiciona suas regras à variável de ambiente `OPENCODE_CONFIG_CONTENT`. Se o valor existente não for um JSON válido, a execução falhará. Com o OpenCode 1, o `byoa` 0.2.5 e as versões anteriores substituem a variável `OPENCODE_PERMISSION`. As versões posteriores adicionam as regras do BYOA ao seu valor, trocam `allow` por `ask` nele e fazem a execução falhar se o valor não for válido.
- O BYOA não consegue distinguir um limite de uso de outra falha.

## Termos dos fornecedores {#vendor-terms}

O usuário é quem tem um contrato com o fornecedor do agente, e um aplicativo que executa um agente deve seguir os termos desse fornecedor. Leia os termos vigentes antes de lançar seu aplicativo. Esta seção é um resumo e não constitui aconselhamento jurídico.

### Claude Code

A Anthropic publica suas regras em [Aspectos jurídicos e conformidade](https://code.claude.com/docs/en/legal-and-compliance). Na data de lançamento do BYOA 0.1.0, elas incluíam os seguintes pontos:

- A Anthropic não permite que desenvolvedores externos ofereçam o login do Claude.ai em seus aplicativos, encaminhem solicitações usando as credenciais dos planos de seus usuários ou manipulem essas credenciais. Por esse motivo, o BYOA não inicia, exibe nem conclui um login no Claude. Ele mostra o comando `claude auth login`, e o usuário o executa em um terminal.
- Os usuários podem entrar no programa Claude Code sem modificações usando a própria assinatura.
- Um produto que pré-instala ou executa o Claude Code deve aceitar os Termos Comerciais da Anthropic, não pode alterar o programa nem seus métodos de login e não pode pagar pelo uso que seus usuários fazem do programa nem revender esse uso. Qualquer exceção exige um acordo com a Anthropic.
- Você pode informar em texto simples que seu produto executa o Claude Code. Não use o nome nem o logotipo como parte do nome do seu produto, recurso ou empresa.

Não crie seu próprio botão de login no Claude Code usando o BYOA.

### Antigravity CLI

A seção 6 dos [termos do Antigravity](https://antigravity.google/terms) proíbe o uso de credenciais do Antigravity em software de terceiros fora do programa oficial. Ela permite uma interface de usuário de terceiros que execute o programa sem modificações por meio das interfaces compatíveis, como o Agent Client Protocol. O BYOA usa esse protocolo e o programa sem modificações.

### Outros agentes

Leia os termos da OpenAI, da xAI, do projeto OpenCode e do provedor de modelos que o usuário configurou. O BYOA sempre executa o programa sem modificações e exibe os nomes dos agentes em texto simples, sem logotipo.

## Próximos passos

- [Linha de comando](/pt-BR/guide/byoa/command-line) mostra como entrar em um agente e executá-lo.
- [Segurança e dados](/pt-BR/guide/byoa/security) descreve o que um agente pode acessar.
