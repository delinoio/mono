# React 훅

훅은 마크업 없이 BYOA의 상태와 동작을 일반 값으로 제공합니다. [완성형 컴포넌트](/ko/guide/byoa/react-components)가 인터페이스에 맞지 않을 때 사용하세요. 모든 훅의 상위에 `ByoaProvider`가 있어야 합니다.

## useAgents

`useAgents()`는 사용자 컴퓨터에 있는 에이전트 목록을 반환합니다.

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

| 필드         | 타입                                | 설명                                                                     |
| ------------ | ----------------------------------- | ------------------------------------------------------------------------ |
| `connection` | `ConnectionStatus`                  | `byoa`와의 연결 상태입니다.                                              |
| `agents`     | `readonly AgentView[] \| undefined` | 지원하는 모든 에이전트입니다. 첫 응답을 받기 전까지는 `undefined`입니다. |
| `refreshing` | `boolean`                           | 확인 작업이 진행 중인지 나타냅니다.                                      |
| `error`      | `ByoaError \| undefined`            | 마지막 확인 작업에서 발생한 오류입니다.                                  |
| `refresh`    | `() => void`                        | 에이전트 목록을 다시 읽습니다. 연결이 종료된 경우에는 다시 연결합니다.   |

BYOA는 변경 사항을 자동으로 알리지 않습니다. 사용자가 터미널에서 에이전트를 설치하거나 에이전트에 로그인한 후에는 `refresh`를 호출하세요.

`ConnectionStatus`에는 다음 값이 있습니다.

| 값                | 설명                                                   |
| ----------------- | ------------------------------------------------------ |
| `Connecting`      | 연결 중입니다.                                         |
| `Connected`       | `byoa`가 응답합니다.                                   |
| `CommandNotFound` | `byoa` 실행 파일이 없습니다.                           |
| `Incompatible`    | `byoa`가 패키지의 프로토콜 버전을 지원하지 않습니다.   |
| `Failed`          | `byoa`가 시작되지 않았거나 예기치 않게 종료되었습니다. |
| `Closed`          | 프로바이더가 연결을 종료했습니다.                      |

`AgentView`에는 다음 필드가 있습니다.

| 필드             | 타입                     | 설명                                                                                                            |
| ---------------- | ------------------------ | --------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | 에이전트 식별자입니다. 예: `AgentId.CODEX`.                                                                     |
| `name`           | `string`                 | 사용자에게 표시할 이름입니다. 예: `Codex`.                                                                      |
| `state`          | `AgentState`             | `NotInstalled`, `Incompatible`, `LoggedOut`, `LoggingIn`, `Ready` 또는 `Unknown`입니다.                         |
| `version`        | `string`                 | 설치된 버전입니다. 알 수 없으면 빈 문자열입니다.                                                                |
| `minimumVersion` | `string`                 | BYOA가 지원하는 가장 오래된 버전입니다.                                                                         |
| `account`        | `Account \| undefined`   | `kind`, `displayName`, `planName`을 포함합니다. 준비된 에이전트에만 제공됩니다. 문자열은 비어 있을 수 있습니다. |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` 또는 `DEVICE_CODE`입니다. 사용자가 에이전트 자체에서 로그인하는 경우에는 비어 있습니다.               |
| `canLogOut`      | `boolean`                | BYOA에서 에이전트를 로그아웃할 수 있는지 나타냅니다.                                                            |

## useLogin

`useLogin(agent)`는 에이전트 하나의 로그인을 제어합니다.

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

| 필드         | 타입                            | 설명                                                                                                                             |
| ------------ | ------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `attempt`    | `LoginAttempt \| undefined`     | 진행 중인 로그인입니다. `attempt.progress`에는 사용자가 수행할 단계가 들어 있으며, 로그인을 시작하는 동안에는 `undefined`입니다. |
| `error`      | `ByoaError \| undefined`        | 마지막 로그인 또는 로그아웃에서 발생한 오류입니다. 취소된 로그인에는 오류가 없습니다.                                            |
| `loggingOut` | `boolean`                       | 로그아웃이 진행 중인지 나타냅니다.                                                                                               |
| `logIn`      | `(method: LoginMethod) => void` | 로그인을 시작합니다. `loginMethods`에 있는 방법 중 하나를 사용하세요.                                                            |
| `cancel`     | `() => void`                    | 진행 중인 로그인을 중지합니다.                                                                                                   |
| `logOut`     | `() => void`                    | 모든 프로그램에서 에이전트를 로그아웃합니다. 호출하기 전에 사용자에게 알리세요.                                                  |

- 로그인하거나 로그아웃하면 `useAgents`에 에이전트의 새 상태가 반영됩니다.
- 브라우저 로그인에서 에이전트가 직접 페이지를 열면 `step.value.openedByAgent`가 true입니다. 이 경우 링크는 대안으로만 표시하세요.
- 로그인 URL에는 일회용 로그인 정보가 포함될 수 있습니다. URL을 로그에 기록하지 마세요. URL은 다른 프로그램에서 제공하므로 `https` URL만 여세요.

## useRun {#use-run}

`useRun()`은 한 번에 하나의 실행을 제어합니다.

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

이 예제에서는 마지막 실행의 세션을 이어갑니다. `start`를 호출할 때마다 이전 실행의 출력이 지워지므로 전체 대화를 표시하려면 `items`를 저장하세요. 사용자가 에이전트나 디렉터리를 변경하면 세션 ID 없이 실행을 시작하세요.

`start`는 `RunRequest`를 인수로 받습니다.

| 필드               | 타입      | 설명                                                                                                              |
| ------------------ | --------- | ----------------------------------------------------------------------------------------------------------------- |
| `agent`            | `AgentId` | 필수입니다. 에이전트가 준비된 상태여야 합니다.                                                                    |
| `prompt`           | `string`  | 필수입니다. 비워 둘 수 없습니다.                                                                                  |
| `workingDirectory` | `string`  | 필수입니다. 허용된 디렉터리 내의 절대 경로입니다.                                                                 |
| `sessionId`        | `string`  | 지정한 세션을 이어갑니다. 기본적으로 새 세션을 시작합니다.                                                        |
| `model`            | `string`  | 에이전트의 모델 이름입니다. 기본값은 에이전트의 기본 모델입니다.                                                  |
| `autoApprove`      | `boolean` | 에이전트가 사용자에게 묻지 않고 작업합니다. [정책](/ko/guide/byoa/tauri#set-the-policy)에서 이를 허용해야 합니다. |

반환값에는 다음 필드가 있습니다.

| 필드          | 타입                                               | 설명                                                             |
| ------------- | -------------------------------------------------- | ---------------------------------------------------------------- |
| `status`      | `RunStatus`                                        | 다음 표를 참고하세요.                                            |
| `sessionId`   | `string`                                           | 에이전트가 시작될 때까지는 빈 문자열입니다.                      |
| `model`       | `string`                                           | 에이전트가 보고한 모델입니다. 비어 있을 수 있습니다.             |
| `items`       | `readonly RunItem[]`                               | 에이전트가 제공한 순서대로 정렬된 메시지, 추론, 도구 호출입니다. |
| `permissions` | `readonly PermissionView[]`                        | 응답 대기 중인 권한 요청입니다.                                  |
| `error`       | `ByoaError \| undefined`                           | `status`가 `Failed`인 경우에만 설정됩니다.                       |
| `request`     | `RunRequest \| undefined`                          | 현재 실행 또는 마지막 실행의 요청입니다.                         |
| `start`       | `(request: RunRequest) => void`                    | 실행을 시작합니다. 실행이 진행 중이면 아무 효과가 없습니다.      |
| `cancel`      | `() => void`                                       | 진행 중인 실행을 중지합니다.                                     |
| `answer`      | `(permissionId: string, optionId: string) => void` | 권한 요청에 응답합니다.                                          |

| `RunStatus`            | 설명                                                               |
| ---------------------- | ------------------------------------------------------------------ |
| `Idle`                 | 아직 실행을 시작하지 않았습니다.                                   |
| `Starting`             | 에이전트가 아직 시작되지 않았습니다.                               |
| `Running`              | 에이전트가 작업 중입니다.                                          |
| `WaitingForPermission` | 응답 대기 중인 권한 요청이 하나 이상 있습니다.                     |
| `Completed`            | 에이전트가 자신의 턴을 마쳤습니다.                                 |
| `Refused`              | 모델이 요청을 거부했습니다.                                        |
| `LimitReached`         | 에이전트가 자체 토큰 수 또는 단계 수 한도에 도달해 중지되었습니다. |
| `Rejected`             | 사용자가 작업을 거부하여 에이전트가 중지되었습니다.                |
| `Cancelled`            | 사용자가 실행을 중지했습니다.                                      |
| `Failed`               | 실행에 실패했습니다. `error`에 원인이 들어 있습니다.               |

**경고:** `useRun`을 사용하는 컴포넌트가 마운트 해제되면 훅이 해당 실행을 취소합니다. 사용자가 다른 뷰를 열어도 마운트된 상태를 유지하는 컴포넌트에 훅을 배치하세요.

두 실행을 동시에 진행하려면 훅을 두 번 사용하세요. 한 세션에서는 한 번에 하나의 실행만 진행할 수 있습니다.

## 오류

`ByoaError`에는 다음 필드가 있습니다.

- `code`는 `ErrorCode`입니다. 응답을 받기 전에 연결이 종료되면 `undefined`입니다.
- `retryTime`은 에이전트가 사용량 한도 초기화 시점을 알려 주는 경우 해당 시점을 나타내는 `Date`입니다.
- `message`는 개발자용 영문 메시지입니다. 사용자에게 표시하지 마세요. `code`에 따라 직접 작성한 메시지를 표시하세요.

[문제 해결](/ko/guide/byoa/troubleshooting#error-codes)에서 모든 코드를 확인할 수 있습니다.

## 다음 단계

- [실행 및 권한](/ko/guide/byoa/runs)에서는 실행의 동작 방식을 설명합니다.
- [스타일과 텍스트](/ko/guide/byoa/customization)에서는 스타일이 없는 컴포넌트를 설명합니다. 이 컴포넌트에는 훅이 접근성을 갖춘 마크업에 이미 연결되어 있습니다.
