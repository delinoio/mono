# Estilos e textos

Você pode alterar as cores e os textos dos componentes completos ou criar sua própria marcação com componentes sem estilos.

## Cores e fontes

`AgentSetup` e `RunView` seguem o modo claro ou escuro do sistema. Defina variáveis CSS em um elemento que os envolva para alterar a aparência:

```css
:root {
  --byoa-color-scheme: light;
  --byoa-color-accent: #0b6e4f;
  --byoa-color-accent-hover: #095c42;
  --byoa-color-accent-graphic: #0b6e4f;
  --byoa-radius: 6px;
  --byoa-font: "Inter", sans-serif;
}
```

| Variável                                                                       | Uso                                                       |
| ------------------------------------------------------------------------------ | --------------------------------------------------------- |
| `--byoa-color-scheme`                                                          | `light` ou `dark`. O padrão `light dark` segue o sistema. |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | Texto principal e secundário                              |
| `--byoa-color-surface`                                                         | Plano de fundo                                            |
| `--byoa-color-line`, `--byoa-color-border`                                     | Linhas entre as partes e bordas dos controles             |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | Botões secundários                                        |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | Botões primários e seus textos                            |
| `--byoa-color-accent-graphic`                                                  | Contorno de foco e botão de opção selecionado             |
| `--byoa-color-selected`                                                        | Linha do agente selecionado                               |
| `--byoa-color-success`                                                         | Linhas adicionadas em uma alteração                       |
| `--byoa-color-warning`                                                         | Borda de uma solicitação de permissão                     |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | Botão de sair, erros e linhas removidas                   |
| `--byoa-font`, `--byoa-font-mono`                                              | Fontes. A fonte de texto padrão é a do seu aplicativo.    |
| `--byoa-radius`                                                                | Raio dos cantos da caixa externa. O padrão é `12px`.      |

Para definir uma cor para os modos claro e escuro, forneça os dois valores: `--byoa-color-surface: light-dark(#fff, #111)`.

Todas as regras do pacote estão na camada de cascata `byoa`. Uma regra do seu aplicativo que não esteja em uma camada tem prioridade, sem precisar de `!important`. Se o seu aplicativo usa camadas, defina a ordem:

```css
@layer byoa, app;
```

## Textos {#text}

Os textos dos componentes estão em inglês. Passe `messages` para `ByoaProvider` para substituir todos os textos ou parte deles. Algumas entradas são funções:

```tsx
import {
  AgentSetup,
  AgentState,
  ByoaProvider,
  defaultMessages,
  type Messages,
} from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();

const german: Partial<Messages> = {
  setupTitle: "Agent auswählen",
  checkAgain: "Erneut prüfen",
  logIn: "Anmelden",
  agentStatus: (agent) => {
    switch (agent.state) {
      case AgentState.NotInstalled:
        return "Nicht installiert";
      case AgentState.LoggedOut:
        return "Nicht angemeldet";
      default:
        return defaultMessages.agentStatus(agent);
    }
  },
};

export function GermanSetup() {
  return (
    <ByoaProvider transport={transport} messages={german}>
      <AgentSetup />
    </ByoaProvider>
  );
}
```

O tipo `Messages` do TypeScript lista todas as entradas. Mantenha o objeto `messages` fora do componente.

Os rótulos das opções de permissão, como **Allow once**, não estão em `messages`. Eles vêm do `byoa` ou do agente. Para traduzi-los, renderize as opções por conta própria e escolha um texto com base em `option.kind`: `ALLOW_ONCE`, `ALLOW_ALWAYS`, `REJECT_ONCE` ou `REJECT_ALWAYS`. Mantenha o rótulo original de `ALLOW_ALWAYS`, pois ele pode descrever o que é permitido.

## Componentes sem estilos

Os grupos `Agent`, `Login`, `Setup` e `Run` contêm pequenos componentes com comportamento e atributos de acessibilidade, mas sem estilos. Cada componente renderiza um elemento. Você não precisa de `styles.css` para usá-los.

```tsx
import { Agent, Login, Setup, useAgents } from "@delino/byoa-react";
import { useState } from "react";

export function AgentCards() {
  const { agents } = useAgents();
  const [selected, setSelected] = useState<number>();
  const problem = Setup.useCommandProblem();
  if (problem) {
    return (
      <p>
        {problem.title}. {problem.detail}
      </p>
    );
  }
  return (
    <Agent.List
      aria-label="Agents"
      className="cards"
      value={selected}
      onValueChange={setSelected}
    >
      {agents?.map((agent) => (
        <Agent.Root key={agent.agent} agent={agent} className="card">
          <label>
            <Agent.Radio /> <Agent.Name className="card-title" />
          </label>
          <Agent.Status />
          <Login.Trigger className="button" />
          <Login.Hint />
          <Login.DeviceCode />
          <Login.OpenPage className="button" />
          <Login.Cancel className="button" />
          <Login.LoginError />
          <Setup.InstallGuide>
            <Setup.Hint />
            <Setup.Command />
            <Setup.CopyCommand className="button" />
          </Setup.InstallGuide>
        </Agent.Root>
      ))}
      <Setup.Refresh className="button" />
    </Agent.List>
  );
}
```

Um componente não renderiza nada quando não tem função no estado atual. Por exemplo, `Login.DeviceCode` só fica visível durante um login com código.

### Componentes

| Componente                                                      | Finalidade                                                                                                              |
| --------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | O grupo de botões de opção, com `value` e `onValueChange`. Dê um nome ao grupo.                                         |
| `Agent.Root`                                                    | Um agente. Os componentes de `Agent`, `Login` e `Setup` dentro dele usam esse agente.                                   |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | A seleção, o nome e o estado do agente.                                                                                 |
| `Login.Trigger`                                                 | Inicia o login. A propriedade `method` seleciona um método.                                                             |
| `Login.Hint`, `Login.DeviceCode`                                | O que o usuário deve fazer agora e o código.                                                                            |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | Os controles de um login em andamento.                                                                                  |
| `Login.LoginError`                                              | O erro do último login ou logout.                                                                                       |
| `Login.Logout`, `Login.LogoutHint`                              | O logout. Mostre a dica antes que o usuário possa selecionar o botão.                                                   |
| `Login.CopyButton`                                              | Copia o valor da propriedade `text`.                                                                                    |
| `Setup.InstallGuide`                                            | Contém o próximo comando a executar no terminal: instalar, atualizar ou entrar.                                         |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | As partes do guia.                                                                                                      |
| `Setup.Refresh`                                                 | Lê os agentes novamente.                                                                                                |
| `Setup.useCommandProblem()`                                     | O título, o texto e o comando referentes a um problema com o próprio `byoa`.                                            |
| `Run.Root`                                                      | Contém uma execução. Requer a propriedade `run`.                                                                        |
| `Run.Output`                                                    | Renderiza cada item com a função que você fornece como elemento filho.                                                  |
| `Run.Diff`                                                      | Uma alteração no formato unificado. Cada linha tem o atributo `data-line`: `added`, `removed`, `position` ou `context`. |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | Uma solicitação de permissão, seu título e uma de suas opções.                                                          |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | O estado, a explicação de uma execução encerrada e o controle para interrompê-la.                                       |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | A execução do `Run.Root` mais próximo e o título de uma chamada de ferramenta com caminhos relativos.                   |

### Execuções gerenciadas pelo seu aplicativo

`Run.PermissionOptions`, `Run.CancelButton` e `Run.Diff` também funcionam sem `ByoaProvider` e `useRun`, por exemplo, para mostrar uma execução de uma sessão remota. Nesse caso, o seu aplicativo gerencia a conexão e trata os erros.

- `Run.PermissionOptions` mostra um botão para cada item de `options` e chama `onAnswer` com o ID da opção selecionada. Todos os botões ficam desabilitados até que a promise retornada por `onAnswer` seja concluída. Para usar o seu próprio botão, passe `renderButton`.
- `Run.CancelButton` mostra os elementos filhos como um botão enquanto `status` for `Starting`, `Running` ou `WaitingForPermission`, e chama `onCancel` quando o usuário o seleciona.

### Alterar o elemento

Cada componente aceita as propriedades usuais do seu elemento e a propriedade `render`. O valor de `render` é um elemento ou uma função que recebe as propriedades:

```tsx
import { Login, Run } from "@delino/byoa-react";
import type { ButtonHTMLAttributes } from "react";

function Button(props: ButtonHTMLAttributes<HTMLButtonElement>) {
  return <button {...props} className="my-button" />;
}

export const LoginTrigger = () => <Login.Trigger render={<Button />} />;

export const StopButton = () => (
  <Run.Cancel
    onClick={(event) => {
      if (!window.confirm("Stop the agent?")) event.preventDefault();
    }}
  />
);
```

Suas propriedades têm prioridade, e seu manipulador de eventos é executado primeiro. Quando ele chama `preventDefault()`, o componente não executa sua própria ação.

### Aplicar estilos por estado

Os componentes têm o atributo `data-state` para que você possa usar seletores CSS:

| Componentes                                                        | Valores de `data-state`                                                                                                             |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root` tem o atributo `data-selected` quando está selecionado. `Run.PermissionOption` tem o atributo `data-kind`: `allow-once`, `allow-always`, `reject-once` ou `reject-always`.

## Próximos passos

- [Hooks do React](/pt-BR/guide/byoa/react-hooks) fornecem o mesmo estado na forma de valores simples.
- [Execuções e permissões](/pt-BR/guide/byoa/runs) descreve o que uma solicitação de permissão deve mostrar.
