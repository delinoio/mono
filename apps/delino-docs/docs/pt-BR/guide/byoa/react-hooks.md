# Hooks do React

Os hooks fornecem o estado e as ações do BYOA como valores simples, sem marcação. Use-os quando os [componentes completos](/pt-BR/guide/byoa/react-components) não se adequarem à sua interface. Todos os hooks precisam ter o `ByoaProvider` acima deles na árvore de componentes.

## useAgents

`useAgents()` retorna os agentes na máquina do usuário.

```tsx
import { AgentState, ConnectionStatus, useAgents } from "@delino/byoa-react";

export function AgentSummary() {
  const { connection, agents, refreshing, refresh } = useAgents();
  if (connection === ConnectionStatus.CommandNotFound) {
    return <p>BYOA is missing. Install this application again.</p>;
  }
  if (!agents) return <p>Loading</p>;
  const ready = agents.filter(({ state }) => state === AgentState.Ready);
  return (
    <>
      <p>
        {ready.length > 0
          ? `Ready: ${ready.map(({ name }) => name).join(", ")}`
          : "No agent is ready."}
      </p>
      <button type="button" disabled={refreshing} onClick={refresh}>
        Check again
      </button>
    </>
  );
}
```

| Campo        | Tipo                                | Significado                                                                           |
| ------------ | ----------------------------------- | ------------------------------------------------------------------------------------- |
| `connection` | `ConnectionStatus`                  | O estado da conexão com o `byoa`.                                                     |
| `agents`     | `readonly AgentView[] \| undefined` | Todos os agentes compatíveis. `undefined` até a primeira resposta.                    |
| `refreshing` | `boolean`                           | Há uma verificação em andamento.                                                      |
| `error`      | `ByoaError \| undefined`            | O erro da última verificação.                                                         |
| `refresh`    | `() => void`                        | Consulta os agentes novamente. Também reabre a conexão caso ela tenha sido encerrada. |

O BYOA não informa alterações automaticamente. Chame `refresh` depois que o usuário instalar um agente ou fizer login nele pelo terminal.

`ConnectionStatus` tem os seguintes valores:

| Valor             | Significado                                                    |
| ----------------- | -------------------------------------------------------------- |
| `Connecting`      | A conexão está sendo aberta.                                   |
| `Connected`       | O `byoa` está respondendo.                                     |
| `CommandNotFound` | O executável `byoa` não foi encontrado.                        |
| `Incompatible`    | O `byoa` não é compatível com a versão do protocolo do pacote. |
| `Failed`          | O `byoa` não iniciou ou foi encerrado inesperadamente.         |
| `Closed`          | O provedor encerrou a conexão.                                 |

Um `AgentView` tem os seguintes campos:

| Campo            | Tipo                     | Significado                                                                                               |
| ---------------- | ------------------------ | --------------------------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | O agente, por exemplo, `AgentId.CODEX`.                                                                   |
| `name`           | `string`                 | O nome exibido ao usuário, por exemplo, `Codex`.                                                          |
| `state`          | `AgentState`             | `NotInstalled`, `Incompatible`, `LoggedOut`, `LoggingIn`, `Ready` ou `Unknown`.                           |
| `version`        | `string`                 | A versão instalada. O campo fica vazio quando a versão é desconhecida.                                    |
| `minimumVersion` | `string`                 | A versão mais antiga compatível com o BYOA.                                                               |
| `account`        | `Account \| undefined`   | `kind`, `displayName` e `planName`. Disponível apenas para agentes prontos. Os textos podem estar vazios. |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` ou `DEVICE_CODE`. A lista fica vazia quando o usuário faz login pelo próprio agente.            |
| `canLogOut`      | `boolean`                | O BYOA pode fazer logout do agente.                                                                       |

## useLogin

`useLogin(agent)` controla o login de um agente.

```tsx
import {
  type AgentView,
  ErrorCode,
  LoginMethod,
  useLogin,
} from "@delino/byoa-react";

export function LoginButton({
  agent,
  openPage,
}: {
  agent: AgentView;
  openPage: (url: string) => void;
}) {
  const { attempt, error, logIn, cancel } = useLogin(agent.agent);

  if (attempt) {
    const step = attempt.progress;
    return (
      <div>
        {step?.case === "browser" && (
          <button type="button" onClick={() => openPage(step.value.url)}>
            Open login page
          </button>
        )}
        {step?.case === "deviceCode" && (
          <>
            <output>{step.value.userCode}</output>
            <button
              type="button"
              onClick={() => openPage(step.value.verificationUrl)}
            >
              Open login page
            </button>
          </>
        )}
        <button type="button" onClick={cancel}>
          Cancel
        </button>
      </div>
    );
  }
  if (!agent.loginMethods.includes(LoginMethod.BROWSER)) return null;
  return (
    <>
      <button type="button" onClick={() => logIn(LoginMethod.BROWSER)}>
        Log in to {agent.name}
      </button>
      {error?.code === ErrorCode.LOGIN_FAILED && <p>The login failed.</p>}
    </>
  );
}
```

| Campo        | Tipo                            | Significado                                                                                                                                |
| ------------ | ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `attempt`    | `LoginAttempt \| undefined`     | A tentativa de login em andamento. `attempt.progress` contém a etapa que o usuário deve seguir ou `undefined` enquanto o login é iniciado. |
| `error`      | `ByoaError \| undefined`        | O erro do último login ou logout. Um login cancelado não gera erro.                                                                        |
| `loggingOut` | `boolean`                       | Há um logout em andamento.                                                                                                                 |
| `logIn`      | `(method: LoginMethod) => void` | Inicia um login. Use um dos métodos de `loginMethods`.                                                                                     |
| `cancel`     | `() => void`                    | Interrompe o login em andamento.                                                                                                           |
| `logOut`     | `() => void`                    | Faz logout do agente em todos os programas. Avise o usuário antes de chamar essa função.                                                   |

- Após um login ou logout, `useAgents` contém o novo estado do agente.
- No login pelo navegador, `step.value.openedByAgent` é verdadeiro quando o próprio agente abre a página. Nesse caso, exiba o link apenas como alternativa.
- Uma URL de login pode conter dados de login de uso único. Não a registre em logs. Abra apenas URLs `https`, pois a URL vem de outro programa.

## useRun {#use-run}

`useRun()` controla uma execução por vez.

```tsx
import {
  type AgentId,
  RunItemType,
  RunStatus,
  useRun,
} from "@delino/byoa-react";
import { useState } from "react";

export function Chat({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const [prompt, setPrompt] = useState("");
  const active =
    run.status === RunStatus.Starting ||
    run.status === RunStatus.Running ||
    run.status === RunStatus.WaitingForPermission;

  return (
    <>
      {run.items.map((item) =>
        item.type === RunItemType.ToolCall ? (
          <code key={item.id}>{item.call.title}</code>
        ) : (
          <p key={item.id}>{item.text}</p>
        ),
      )}
      {run.permissions.map(({ id, call, reason, options }) => (
        <fieldset key={id}>
          <legend>{call.command || call.title}</legend>
          {call.paths.map((path) => (
            <code key={path}>{path}</code>
          ))}
          {call.diffs.map(({ path, unifiedDiff }) => (
            <pre key={path}>{unifiedDiff}</pre>
          ))}
          <p>{reason}</p>
          {options.map((option) => (
            <button
              key={option.id}
              type="button"
              onClick={() => run.answer(id, option.id)}
            >
              {option.label}
            </button>
          ))}
        </fieldset>
      ))}
      <input
        aria-label="Message"
        value={prompt}
        onChange={(event) => setPrompt(event.target.value)}
      />
      {active ? (
        <button type="button" onClick={run.cancel}>
          Stop
        </button>
      ) : (
        <button
          type="button"
          onClick={() =>
            run.start({
              agent,
              prompt,
              workingDirectory: directory,
              sessionId: run.sessionId || undefined,
            })
          }
        >
          Send
        </button>
      )}
      <p role="status">{run.status}</p>
    </>
  );
}
```

Este exemplo dá continuidade à sessão da última execução. Cada chamada a `start` limpa a saída da execução anterior. Por isso, armazene `items` se quiser exibir a conversa completa. Quando o usuário mudar de agente ou de diretório, inicie a execução sem um ID de sessão.

`start` recebe um `RunRequest`:

| Campo              | Tipo      | Significado                                                                                                                 |
| ------------------ | --------- | --------------------------------------------------------------------------------------------------------------------------- |
| `agent`            | `AgentId` | Obrigatório. O agente precisa estar pronto.                                                                                 |
| `prompt`           | `string`  | Obrigatório. Não pode estar vazio.                                                                                          |
| `workingDirectory` | `string`  | Obrigatório. Um caminho absoluto dentro de um diretório permitido.                                                          |
| `sessionId`        | `string`  | Dá continuidade a essa sessão. Por padrão, inicia uma nova sessão.                                                          |
| `model`            | `string`  | O nome do modelo do agente. Por padrão, usa o modelo padrão do agente.                                                      |
| `autoApprove`      | `boolean` | O agente age sem fazer perguntas. A [política](/pt-BR/guide/byoa/tauri#set-the-policy) precisa permitir esse comportamento. |

O resultado tem os seguintes campos:

| Campo         | Tipo                                               | Significado                                                                          |
| ------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `status`      | `RunStatus`                                        | Consulte a próxima tabela.                                                           |
| `sessionId`   | `string`                                           | Fica vazio até o agente iniciar.                                                     |
| `model`       | `string`                                           | O modelo informado pelo agente. Pode estar vazio.                                    |
| `items`       | `readonly RunItem[]`                               | Mensagens, raciocínio e chamadas de ferramentas, na ordem em que o agente os produz. |
| `permissions` | `readonly PermissionView[]`                        | As solicitações de permissão em aberto.                                              |
| `error`       | `ByoaError \| undefined`                           | Definido apenas quando `status` é `Failed`.                                          |
| `request`     | `RunRequest \| undefined`                          | A solicitação da execução atual ou da última execução.                               |
| `start`       | `(request: RunRequest) => void`                    | Inicia uma execução. Não tem efeito enquanto houver uma execução em andamento.       |
| `cancel`      | `() => void`                                       | Interrompe a execução em andamento.                                                  |
| `answer`      | `(permissionId: string, optionId: string) => void` | Responde a uma solicitação de permissão.                                             |

| `RunStatus`            | Significado                                                       |
| ---------------------- | ----------------------------------------------------------------- |
| `Idle`                 | Nenhuma execução foi iniciada ainda.                              |
| `Starting`             | O agente ainda não iniciou.                                       |
| `Running`              | O agente está trabalhando.                                        |
| `WaitingForPermission` | Há pelo menos uma solicitação de permissão em aberto.             |
| `Completed`            | O agente concluiu seu turno.                                      |
| `Refused`              | O modelo recusou a solicitação.                                   |
| `LimitReached`         | O agente parou ao atingir seu próprio limite de tokens ou etapas. |
| `Rejected`             | O agente parou depois que o usuário rejeitou uma ação.            |
| `Cancelled`            | O usuário interrompeu a execução.                                 |
| `Failed`               | A execução falhou. `error` contém o motivo.                       |

**Aviso:** Quando o componente que usa `useRun` é desmontado, o hook cancela a execução. Coloque o hook em um componente que permaneça montado enquanto o usuário abre outras visualizações.

Para controlar duas execuções ao mesmo tempo, use o hook duas vezes. Uma sessão só pode ter uma execução ativa por vez.

## Erros

Um `ByoaError` tem os seguintes campos:

- `code` é um `ErrorCode`, ou `undefined` quando a conexão é encerrada antes da resposta.
- `retryTime` é um `Date` quando o agente informa quando o limite de uso será redefinido.
- `message` é um texto em inglês destinado a desenvolvedores. Não o exiba ao usuário. Escolha seu próprio texto com base em `code`.

A página [Solução de problemas](/pt-BR/guide/byoa/troubleshooting#error-codes) lista todos os códigos.

## Próximas etapas

- [Execuções e permissões](/pt-BR/guide/byoa/runs) descreve o comportamento das execuções.
- [Estilos e textos](/pt-BR/guide/byoa/customization) descreve os componentes sem estilos, que já conectam esses hooks a uma marcação acessível.
