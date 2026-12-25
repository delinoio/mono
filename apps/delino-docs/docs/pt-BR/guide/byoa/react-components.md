# Componentes React

O pacote `@delino/byoa-react` tem dois componentes completos: `AgentSetup` lista os agentes e orienta o usuário até que um agente esteja pronto para uso, e `RunView` exibe uma execução. Ambos precisam de `ByoaProvider`.

## Instalação

```sh
npm install @delino/byoa-react
```

O pacote requer o React 19. Ele não depende do Tauri. Você fornece uma conexão, por exemplo, `createTauriTransport()` do pacote `@delino/byoa-tauri`.

Importe os estilos uma única vez:

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` abre uma única conexão com o `byoa` e a compartilha com todos os componentes e hooks abaixo dele.

```tsx
import { ByoaProvider } from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";
import { openUrl } from "@tauri-apps/plugin-opener";
import type { ReactNode } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "1.4.0" };
const openPage = (url: string) => void openUrl(url);

export function Agents({ children }: { children: ReactNode }) {
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      {children}
    </ByoaProvider>
  );
}
```

| Propriedade      | Tipo                    | Padrão           | Finalidade                                                                                                                                                    |
| ---------------- | ----------------------- | ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | Obrigatório      | A conexão com o `byoa`. Um novo objeto fecha a conexão e abre outra, portanto, crie-o fora do componente.                                                     |
| `client`         | `{ name?, version? }`   | Vazio            | O nome e a versão do seu aplicativo, para o log do `byoa`. Um novo valor abre uma nova conexão.                                                               |
| `openUrl`        | `(url: string) => void` | `window.open`    | Abre uma página de login. `window.open` não tem efeito em uma janela do Tauri, portanto, defina essa propriedade nesse caso.                                  |
| `messages`       | `Partial<Messages>`     | Inglês           | Substitui o [texto](/pt-BR/guide/byoa/customization#text).                                                                                                    |
| `platform`       | `Platform`              | Plataforma atual | Seleciona os comandos de instalação: `Platform.MacOS`, `Platform.Linux` ou `Platform.Windows`.                                                                |
| `installCommand` | `string`                | Nenhum           | Um comando que instala o `byoa`. A configuração o exibe quando o `byoa` não está instalado. Ele não é necessário se você distribui o `byoa` com o aplicativo. |

`openUrl` recebe apenas URLs `https` e somente depois que o usuário seleciona um botão.

## AgentSetup

`AgentSetup` lista todos os agentes como botões de opção. O usuário só pode selecionar um agente pronto para uso. Para cada um dos demais agentes, a próxima etapa aparece na própria linha, sem uma caixa de diálogo.

```tsx
import { AgentId, AgentSetup } from "@delino/byoa-react";
import { useState } from "react";

function storedAgent(): AgentId | undefined {
  const value = Number(localStorage.getItem("agent"));
  return value in AgentId && value !== AgentId.UNSPECIFIED ? value : undefined;
}

export function AgentSettings() {
  const [agent, setAgent] = useState(storedAgent);
  return (
    <AgentSetup
      value={agent}
      onValueChange={(next) => {
        setAgent(next);
        localStorage.setItem("agent", String(next));
      }}
    />
  );
}
```

| Propriedade     | Tipo                       | Finalidade                                                                 |
| --------------- | -------------------------- | -------------------------------------------------------------------------- |
| `value`         | `AgentId`                  | O agente selecionado. Sem essa propriedade, o componente mantém a seleção. |
| `defaultValue`  | `AgentId`                  | A seleção inicial, quando você não define `value`.                         |
| `onValueChange` | `(agent: AgentId) => void` | O usuário selecionou um agente.                                            |
| `className`     | `string`                   | Uma classe adicional para o elemento raiz.                                 |

`AgentId` é uma enumeração com os valores `CODEX`, `CLAUDE_CODE`, `GROK`, `ANTIGRAVITY` e `OPENCODE`. O BYOA não armazena a seleção. Quando um agente selecionado deixa de estar pronto para uso, `value` não muda, mas o componente não exibe nenhum botão selecionado.

### O que o usuário vê

| Estado do agente   | Texto                                                                         | Controles                                                                                             |
| ------------------ | ----------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- |
| Pronto             | O plano e a conta, `Subscription`, `API key` ou `Ready`                       | O botão de opção. **Sair** para Codex, Grok e Antigravity.                                            |
| Não instalado      | Não instalado                                                                 | **Configurar** exibe o comando de instalação, **Copiar** e **Verificar novamente**.                   |
| Desatualizado      | A versão 0.150.0 é muito antiga. Atualize para a versão 0.160.0 ou posterior. | **Atualizar** exibe o comando de atualização.                                                         |
| Desconectado       | Login não efetuado                                                            | **Entrar** inicia o login. Para o Claude Code, exibe o comando `claude auth login`.                   |
| Login em andamento | Aguardando seu login                                                          | **Abrir página de login**, **Cancelar** e, no caso de login com código, o código e **Copiar código**. |
| Desconhecido       | O estado do login é desconhecido                                              | Nenhum. **Verificar novamente**, no topo da lista, consulta o estado outra vez.                       |

- **Sair** primeiro explica que a sessão também será encerrada no terminal e em outros aplicativos. O usuário deve confirmar a ação ou selecionar **Manter minha sessão**.
- O componente não é atualizado automaticamente quando o usuário instala um agente ou faz login nele pelo terminal. O usuário deve selecionar **Verificar novamente**.
- Quando há um problema com o próprio `byoa`, o componente exibe o problema no lugar da lista: **O BYOA não está instalado**, **O BYOA precisa de uma atualização** ou **O BYOA parou**.

## RunView

`RunView` exibe uma execução. Não exibe nada antes da primeira execução. Seu aplicativo fornece o campo de prompt e inicia a execução com o hook `useRun`.

```tsx
import { type AgentId, RunView, useRun } from "@delino/byoa-react";

export function Explain({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  return (
    <>
      <button
        type="button"
        onClick={() =>
          run.start({
            agent,
            prompt: "Explain this project",
            workingDirectory: directory,
          })
        }
      >
        Explain
      </button>
      <RunView run={run} />
    </>
  );
}
```

| Propriedade     | Tipo                          | Finalidade                                                                                         |
| --------------- | ----------------------------- | -------------------------------------------------------------------------------------------------- |
| `run`           | `RunResult`                   | O resultado de `useRun`.                                                                           |
| `renderMessage` | `(text: string) => ReactNode` | Renderiza o texto do agente, por exemplo, como Markdown. Por padrão, exibe o texto sem formatação. |
| `className`     | `string`                      | Uma classe adicional para o elemento raiz.                                                         |

O componente exibe os seguintes elementos:

- O texto do agente e seu raciocínio em uma seção recolhida chamada **Raciocínio**.
- Cada chamada de ferramenta com seu status, suas alterações e sua saída. Os caminhos dentro do diretório de trabalho são relativos.
- Cada solicitação de permissão pendente, com o comando ou os arquivos, as alterações, o motivo e as opções do agente. A solicitação desaparece após a resposta.
- O status da execução, uma explicação em caso de falha e **Parar** enquanto a execução está ativa.

**Aviso:** O texto de um agente não é confiável. Ele pode conter conteúdo de arquivos e páginas da Web. Se você usar `renderMessage` com Markdown, não permita HTML bruto ou faça a sanitização do resultado.

## Acessibilidade

- As teclas de seta permitem navegar entre os agentes, pois os botões de opção são nativos.
- Um leitor de tela anuncia cada mudança de status.
- Uma nova solicitação de permissão não desloca o foco. Quando um controle com foco desaparece, o foco passa para a linha correspondente ou para a execução.
- Os estilos padrão têm uma taxa de contraste de texto de pelo menos 4,5:1 nos modos claro e escuro.

## Próximas etapas

- [Hooks do React](/pt-BR/guide/byoa/react-hooks) fornece o mesmo estado sem marcação.
- [Estilos e texto](/pt-BR/guide/byoa/customization) permite alterar a aparência e o idioma.
