# Hooks de React

Los hooks proporcionan el estado y las acciones de BYOA como valores simples, sin marcado. Úsalos cuando los [componentes completos](/es/guide/byoa/react-components) no se adapten a tu interfaz. Todos los hooks necesitan un `ByoaProvider` en un nivel superior del árbol de componentes.

## useAgents

`useAgents()` devuelve los agentes del equipo del usuario.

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

| Campo        | Tipo                                | Significado                                                                          |
| ------------ | ----------------------------------- | ------------------------------------------------------------------------------------ |
| `connection` | `ConnectionStatus`                  | El estado de la conexión con `byoa`.                                                 |
| `agents`     | `readonly AgentView[] \| undefined` | Todos los agentes compatibles. Su valor es `undefined` hasta la primera respuesta.   |
| `refreshing` | `boolean`                           | Hay una comprobación en curso.                                                       |
| `error`      | `ByoaError \| undefined`            | El error de la última comprobación.                                                  |
| `refresh`    | `() => void`                        | Vuelve a consultar los agentes. También vuelve a abrir la conexión si se ha cerrado. |

BYOA no notifica los cambios automáticamente. Llama a `refresh` después de que el usuario instale un agente o inicie sesión en él desde una terminal.

`ConnectionStatus` tiene los siguientes valores:

| Valor             | Significado                                            |
| ----------------- | ------------------------------------------------------ |
| `Connecting`      | Se está abriendo la conexión.                          |
| `Connected`       | `byoa` responde.                                       |
| `CommandNotFound` | No se encuentra el ejecutable `byoa`.                  |
| `Incompatible`    | `byoa` no admite la versión del protocolo del paquete. |
| `Failed`          | `byoa` no se inició o se cerró de forma inesperada.    |
| `Closed`          | El proveedor cerró la conexión.                        |

Un `AgentView` tiene los siguientes campos:

| Campo            | Tipo                     | Significado                                                                                           |
| ---------------- | ------------------------ | ----------------------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | El agente, por ejemplo, `AgentId.CODEX`.                                                              |
| `name`           | `string`                 | El nombre que se muestra al usuario, por ejemplo, `Codex`.                                            |
| `state`          | `AgentState`             | `NotInstalled`, `Incompatible`, `LoggedOut`, `LoggingIn`, `Ready` o `Unknown`.                        |
| `version`        | `string`                 | La versión instalada. El campo está vacío si se desconoce.                                            |
| `minimumVersion` | `string`                 | La versión más antigua que admite BYOA.                                                               |
| `account`        | `Account \| undefined`   | `kind`, `displayName` y `planName`. Solo para agentes listos. Los textos pueden estar vacíos.         |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` o `DEVICE_CODE`. La lista está vacía si el usuario inicia sesión directamente en el agente. |
| `canLogOut`      | `boolean`                | BYOA puede cerrar la sesión del agente.                                                               |

## useLogin

`useLogin(agent)` controla el inicio de sesión de un agente.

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

| Campo        | Tipo                            | Significado                                                                                                                                              |
| ------------ | ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `attempt`    | `LoginAttempt \| undefined`     | El inicio de sesión en curso. `attempt.progress` contiene el paso que debe seguir el usuario o tiene el valor `undefined` mientras se inicia el proceso. |
| `error`      | `ByoaError \| undefined`        | El error del último inicio o cierre de sesión. Un inicio de sesión cancelado no genera ningún error.                                                     |
| `loggingOut` | `boolean`                       | Hay un cierre de sesión en curso.                                                                                                                        |
| `logIn`      | `(method: LoginMethod) => void` | Inicia sesión. Usa uno de los métodos de `loginMethods`.                                                                                                 |
| `cancel`     | `() => void`                    | Detiene el inicio de sesión en curso.                                                                                                                    |
| `logOut`     | `() => void`                    | Cierra la sesión del agente en todos los programas. Informa al usuario antes de llamar a esta función.                                                   |

- Después de iniciar o cerrar sesión, `useAgents` contiene el nuevo estado del agente.
- En un inicio de sesión mediante el navegador, `step.value.openedByAgent` es verdadero cuando el propio agente ha abierto la página. En ese caso, muestra el enlace solo como alternativa.
- Una URL de inicio de sesión puede contener valores de un solo uso para iniciar sesión. No la guardes en los registros. Abre solo URL con el protocolo `https`, ya que la URL procede de otro programa.

## useRun {#use-run}

`useRun()` controla una sola ejecución a la vez.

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

Este ejemplo continúa la sesión de la última ejecución. Cada llamada a `start` borra la salida de la ejecución anterior, así que guarda `items` si quieres mostrar una conversación completa. Cuando el usuario cambie de agente o de directorio, inicia la ejecución sin un ID de sesión.

`start` recibe un `RunRequest`:

| Campo              | Tipo      | Significado                                                                                        |
| ------------------ | --------- | -------------------------------------------------------------------------------------------------- |
| `agent`            | `AgentId` | Obligatorio. El agente debe estar listo.                                                           |
| `prompt`           | `string`  | Obligatorio. No puede estar vacío.                                                                 |
| `workingDirectory` | `string`  | Obligatorio. Una ruta absoluta dentro de un directorio permitido.                                  |
| `sessionId`        | `string`  | Continúa esta sesión. De forma predeterminada, se inicia una nueva.                                |
| `model`            | `string`  | El nombre del modelo del agente. Si se omite, se usa el modelo predeterminado del agente.          |
| `autoApprove`      | `boolean` | El agente actúa sin preguntar. La [política](/es/guide/byoa/tauri#set-the-policy) debe permitirlo. |

El resultado tiene los siguientes campos:

| Campo         | Tipo                                               | Significado                                                                                |
| ------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `status`      | `RunStatus`                                        | Consulta la siguiente tabla.                                                               |
| `sessionId`   | `string`                                           | Está vacío hasta que se inicia el agente.                                                  |
| `model`       | `string`                                           | El modelo que indica el agente. Puede estar vacío.                                         |
| `items`       | `readonly RunItem[]`                               | Mensajes, razonamiento y llamadas a herramientas, en el orden en que los genera el agente. |
| `permissions` | `readonly PermissionView[]`                        | Las solicitudes de permiso pendientes.                                                     |
| `error`       | `ByoaError \| undefined`                           | Solo se establece cuando `status` es `Failed`.                                             |
| `request`     | `RunRequest \| undefined`                          | La solicitud de la ejecución actual o de la última ejecución.                              |
| `start`       | `(request: RunRequest) => void`                    | Inicia una ejecución. No tiene efecto si ya hay una ejecución en curso.                    |
| `cancel`      | `() => void`                                       | Detiene la ejecución en curso.                                                             |
| `answer`      | `(permissionId: string, optionId: string) => void` | Responde a una solicitud de permiso.                                                       |

| `RunStatus`            | Significado                                                              |
| ---------------------- | ------------------------------------------------------------------------ |
| `Idle`                 | Aún no se ha iniciado ninguna ejecución.                                 |
| `Starting`             | El agente aún no se ha iniciado.                                         |
| `Running`              | El agente está trabajando.                                               |
| `WaitingForPermission` | Hay al menos una solicitud de permiso pendiente.                         |
| `Completed`            | El agente ha terminado su turno.                                         |
| `Refused`              | El modelo ha rechazado la solicitud.                                     |
| `LimitReached`         | El agente se ha detenido al alcanzar su propio límite de tokens o pasos. |
| `Rejected`             | El agente se ha detenido después de que el usuario rechazara una acción. |
| `Cancelled`            | El usuario ha detenido la ejecución.                                     |
| `Failed`               | La ejecución ha fallado. `error` contiene el motivo.                     |

**Advertencia:** Cuando se desmonta el componente que usa `useRun`, el hook cancela su ejecución. Coloca el hook en un componente que permanezca montado mientras el usuario abre otras vistas.

Para tener dos ejecuciones simultáneas, usa el hook dos veces. Cada sesión solo puede tener una ejecución activa.

## Errores

Un `ByoaError` tiene los siguientes campos:

- `code` es un `ErrorCode` o tiene el valor `undefined` si la conexión se cerró antes de recibir la respuesta.
- `retryTime` es una `Date` si el agente indica cuándo se restablece el límite de uso.
- `message` es un texto en inglés dirigido a los desarrolladores. No se lo muestres al usuario. Elige tu propio texto en función de `code`.

En [Solución de problemas](/es/guide/byoa/troubleshooting#error-codes) se enumeran todos los códigos.

## Próximos pasos

- [Ejecuciones y permisos](/es/guide/byoa/runs) describe cómo se comportan las ejecuciones.
- [Estilos y texto](/es/guide/byoa/customization) describe los componentes sin estilos, que ya conectan estos hooks con marcado accesible.
