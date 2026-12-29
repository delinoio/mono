# BYOA

O BYOA da Delino ("Bring Your Own Agent", ou "Traga seu próprio agente") permite que um aplicativo de desktop execute um agente de programação que o usuário já tem, com o login e o plano desse usuário. Ele é compatível com Codex, Claude Code, Grok Build, Antigravity CLI e OpenCode.

O BYOA não é um agente. Ele não faz chamadas a modelos, não tem ferramentas nem um ciclo de execução de agente. Ele localiza e inicia o programa instalado do agente, converte as mensagens dele em um protocolo único e encaminha as solicitações de permissão ao usuário.

## A quem se destina

- **Desenvolvedores de aplicativos:** adicione um agente de programação a um aplicativo de desktop Tauri sem precisar de um agente, uma conta de acesso a modelos ou uma chave de API próprios.
- **Pessoas que trabalham no terminal:** use um único comando `byoa` para listar os agentes da sua máquina, entrar neles e executá-los.
- **Desenvolvedores Go e TypeScript:** controle os agentes pelo seu próprio programa usando o protocolo ou os pacotes Go.

## Componentes

| Componente              | O que faz                                                                                            | Onde obter                                         |
| ----------------------- | ---------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| `byoa`                  | O comando que localiza os agentes, entra neles e os executa. `byoa serve` atende a um aplicativo.    | GitHub Releases                                    |
| `tauri-plugin-byoa`     | O plugin Rust que inicia o `byoa` para um aplicativo Tauri e define o que o conteúdo web pode fazer. | Uma dependência Git do repositório `delinoio/mono` |
| `@delino/byoa-tauri`    | A conexão entre o conteúdo web e o plugin Rust.                                                      | npm                                                |
| `@delino/byoa-react`    | Hooks e componentes React para configuração, login, execução e solicitações de permissão.            | npm                                                |
| `@delino/byoa-protocol` | Os tipos de mensagem e a interface `Transport` para seu próprio cliente ou sua própria conexão.      | npm                                                |

Em um aplicativo Tauri, os componentes trabalham juntos nesta ordem:

```text
React components -> @delino/byoa-tauri -> tauri-plugin-byoa -> byoa serve -> agent
```

## Conceitos

- Um **agente** é um programa de agente de programação de outro fornecedor, como `codex` ou `claude`. O agente mantém seu próprio login, suas configurações e suas sessões.
- Uma **execução** corresponde a um turno: um prompt, os eventos do agente e um resultado.
- Uma **sessão** é uma conversa. Cada execução informa um ID de sessão. Uma execução posterior pode usar esse ID para continuar a sessão.
- Uma **solicitação de permissão** é uma pergunta que o agente faz antes de agir, por exemplo, antes de executar um comando. O usuário responde à pergunta.
- Uma **política** define o que o aplicativo permite: os diretórios em que uma execução pode começar e se um agente pode agir sem pedir permissão. Somente o código nativo do aplicativo pode definir a política.
- Uma **conexão** é um processo `byoa serve` que atende a uma janela. A política permanece a mesma do início ao fim da conexão.

## Plataformas compatíveis

- O comando `byoa` funciona no Linux, no macOS 12 ou posterior e no Windows, nas arquiteturas `amd64` e `arm64`.
- O plugin Rust é compatível apenas com o Tauri `3.0.0-alpha.7` em desktops. Ele não é compatível com o Tauri 2.
- O pacote React requer o React 19. Seus estilos padrão exigem um mecanismo de navegador compatível com a função CSS `light-dark()`, como o Chromium 123 ou o Safari 17.5.

## Limitações atuais

- O comando `byoa` está na versão `0.2.6`, e os pacotes npm, na versão `0.1.5`.
- Aplicativos móveis não podem usar o plugin porque não conseguem iniciar o `byoa`.
- O BYOA não instala nem atualiza agentes. Os componentes React mostram ao usuário o comando de instalação.
- O BYOA não tem um campo para chave de API. Um agente que já usa uma chave de API funciona normalmente, e o BYOA indica esse uso.
- O BYOA não pode iniciar o login no Claude Code nem no OpenCode. O usuário entra pelo programa do agente.
- O prompt contém apenas texto. Não é possível anexar imagens nem arquivos.
- O BYOA encaminha ao usuário apenas solicitações de permissão, não outras perguntas do agente.
- O BYOA não mantém uma lista de conversas. Seu aplicativo armazena os IDs de sessão de que precisa.

O BYOA não exige uma conta da Delino. O uso dos modelos é contabilizado no plano ou na chave de API do usuário. Todos os componentes têm a licença Apache-2.0.

O BYOA não tem vínculo com a OpenAI, a Anthropic, a xAI, o Google nem o projeto OpenCode.

## Encontre sua tarefa

| Tarefa                                                  | Página                                                        |
| ------------------------------------------------------- | ------------------------------------------------------------- |
| Criar um pequeno aplicativo Tauri que executa um agente | [Início rápido](/pt-BR/guide/byoa/quickstart)                 |
| Instalar o `byoa` e usá-lo no terminal                  | [Linha de comando](/pt-BR/guide/byoa/command-line)            |
| Ver o que cada agente exige e permite                   | [Agentes compatíveis](/pt-BR/guide/byoa/agents)               |
| Adicionar o plugin e definir a política                 | [Integração com o Tauri](/pt-BR/guide/byoa/tauri)             |
| Incluir o `byoa` no instalador                          | [Distribua seu aplicativo](/pt-BR/guide/byoa/distribution)    |
| Usar os componentes completos                           | [Componentes React](/pt-BR/guide/byoa/react-components)       |
| Criar sua própria interface                             | [Hooks do React](/pt-BR/guide/byoa/react-hooks)               |
| Alterar as cores, o texto ou a marcação                 | [Estilos e textos](/pt-BR/guide/byoa/customization)           |
| Gerenciar permissões, cancelamentos e sessões           | [Execuções e permissões](/pt-BR/guide/byoa/runs)              |
| Criar um cliente ou uma conexão sem o Tauri             | [Protocolo e transportes](/pt-BR/guide/byoa/protocol)         |
| Executar um agente a partir de um programa Go           | [Pacotes Go](/pt-BR/guide/byoa/go)                            |
| Consultar um comando ou uma opção                       | [Referência de comandos](/pt-BR/guide/byoa/command-reference) |
| Saber o que é armazenado e quais dados saem da máquina  | [Segurança e dados](/pt-BR/guide/byoa/security)               |
| Identificar a causa de um erro                          | [Solução de problemas](/pt-BR/guide/byoa/troubleshooting)     |
