# React hooks

The hooks give the state and the actions of BYOA as plain values, without markup. Use them when the [complete components](/guide/byoa/react-components) do not fit your interface. All hooks need `ByoaProvider` above them.

## useAgents

`useAgents()` returns the agents on the machine of the user.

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

| Field        | Type                                | Meaning                                                                   |
| ------------ | ----------------------------------- | ------------------------------------------------------------------------- |
| `connection` | `ConnectionStatus`                  | The state of the connection to `byoa`.                                    |
| `agents`     | `readonly AgentView[] \| undefined` | All supported agents. `undefined` until the first answer.                 |
| `refreshing` | `boolean`                           | A check is active.                                                        |
| `error`      | `ByoaError \| undefined`            | The error of the last check.                                              |
| `refresh`    | `() => void`                        | Reads the agents again. It also opens the connection again when it ended. |

BYOA does not report a change on its own. Call `refresh` after the user installed an agent or logged in to it in a terminal.

`ConnectionStatus` has these values:

| Value             | Meaning                                                      |
| ----------------- | ------------------------------------------------------------ |
| `Connecting`      | The connection opens.                                        |
| `Connected`       | `byoa` answers.                                              |
| `CommandNotFound` | The `byoa` executable is missing.                            |
| `Incompatible`    | `byoa` does not support the protocol version of the package. |
| `Failed`          | `byoa` did not start or ended unexpectedly.                  |
| `Closed`          | The provider closed the connection.                          |

An `AgentView` has these fields:

| Field            | Type                     | Meaning                                                                               |
| ---------------- | ------------------------ | ------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | The agent, for example `AgentId.CODEX`.                                               |
| `name`           | `string`                 | The name for the user, for example `Codex`.                                           |
| `state`          | `AgentState`             | `NotInstalled`, `Incompatible`, `LoggedOut`, `LoggingIn`, `Ready` or `Unknown`.       |
| `version`        | `string`                 | The installed version. Empty when it is unknown.                                      |
| `minimumVersion` | `string`                 | The oldest version that BYOA supports.                                                |
| `account`        | `Account \| undefined`   | `kind`, `displayName` and `planName`. Only for a ready agent. The texts can be empty. |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` or `DEVICE_CODE`. Empty when the user logs in with the agent itself.        |
| `canLogOut`      | `boolean`                | BYOA can log the agent out.                                                           |

## useLogin

`useLogin(agent)` controls the login of one agent.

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

| Field        | Type                            | Meaning                                                                                                |
| ------------ | ------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `attempt`    | `LoginAttempt \| undefined`     | The active login. `attempt.progress` has the step for the user, or `undefined` while the login starts. |
| `error`      | `ByoaError \| undefined`        | The error of the last login or logout. A cancelled login has no error.                                 |
| `loggingOut` | `boolean`                       | A logout is active.                                                                                    |
| `logIn`      | `(method: LoginMethod) => void` | Starts a login. Use a method of `loginMethods`.                                                        |
| `cancel`     | `() => void`                    | Stops the active login.                                                                                |
| `logOut`     | `() => void`                    | Logs the agent out for all programs. Tell the user before you call it.                                 |

- After a login or a logout, `useAgents` has the new state of the agent.
- In a browser login, `step.value.openedByAgent` is true when the agent opened the page itself. Then show the link only as an alternative.
- A login URL can hold one-time login values. Do not log it. Open only `https` URLs, because the URL comes from another program.

## useRun {#use-run}

`useRun()` controls one run at a time.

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

This example continues the session of the last run. Each `start` clears the output of the earlier run, so store `items` when you show a complete conversation. When the user changes the agent or the directory, start without a session ID.

`start` gets a `RunRequest`:

| Field              | Type      | Meaning                                                                                          |
| ------------------ | --------- | ------------------------------------------------------------------------------------------------ |
| `agent`            | `AgentId` | Required. The agent must be ready.                                                               |
| `prompt`           | `string`  | Required. It cannot be empty.                                                                    |
| `workingDirectory` | `string`  | Required. An absolute path in a permitted directory.                                             |
| `sessionId`        | `string`  | Continues this session. The default starts a new one.                                            |
| `model`            | `string`  | The model name of the agent. The default is the default model of the agent.                      |
| `autoApprove`      | `boolean` | The agent acts without questions. The [policy](/guide/byoa/tauri#set-the-policy) must permit it. |

The result has these fields:

| Field         | Type                                               | Meaning                                                        |
| ------------- | -------------------------------------------------- | -------------------------------------------------------------- |
| `status`      | `RunStatus`                                        | See the next table.                                            |
| `sessionId`   | `string`                                           | Empty until the agent starts.                                  |
| `model`       | `string`                                           | The model that the agent reports. Can be empty.                |
| `items`       | `readonly RunItem[]`                               | Messages, reasoning and tool calls, in the order of the agent. |
| `permissions` | `readonly PermissionView[]`                        | The open permission requests.                                  |
| `error`       | `ByoaError \| undefined`                           | Set only when `status` is `Failed`.                            |
| `request`     | `RunRequest \| undefined`                          | The request of the current or the last run.                    |
| `start`       | `(request: RunRequest) => void`                    | Starts a run. It has no effect while a run is active.          |
| `cancel`      | `() => void`                                       | Stops the active run.                                          |
| `answer`      | `(permissionId: string, optionId: string) => void` | Answers a permission request.                                  |

| `RunStatus`            | Meaning                                                |
| ---------------------- | ------------------------------------------------------ |
| `Idle`                 | No run started yet.                                    |
| `Starting`             | The agent did not start yet.                           |
| `Running`              | The agent works.                                       |
| `WaitingForPermission` | At least one permission request is open.               |
| `Completed`            | The agent finished its turn.                           |
| `Refused`              | The model refused the request.                         |
| `LimitReached`         | The agent stopped at its own limit of tokens or steps. |
| `Rejected`             | The agent stopped after the user rejected an action.   |
| `Cancelled`            | The user stopped the run.                              |
| `Failed`               | The run failed. `error` has the reason.                |

**Warning:** When the component with `useRun` unmounts, the hook cancels its run. Put the hook in a component that stays mounted while the user opens other views.

For two runs at the same time, use the hook two times. One session can have only one active run.

## Errors

A `ByoaError` has these fields:

- `code` is an `ErrorCode`, or `undefined` when the connection ended before the answer.
- `retryTime` is a `Date`, when the agent reports when the usage limit resets.
- `message` is a text for developers, in English. Do not show it to the user. Select your own text from `code`.

[Troubleshooting](/guide/byoa/troubleshooting#error-codes) lists all codes.

## Next steps

- [Runs and permissions](/guide/byoa/runs) describes how runs behave.
- [Styles and text](/guide/byoa/customization) describes the unstyled components, which already connect these hooks to accessible markup.
