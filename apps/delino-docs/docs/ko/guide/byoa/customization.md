# 스타일과 텍스트

완성형 컴포넌트의 색상과 텍스트를 변경하거나, 스타일이 없는 컴포넌트로 직접 마크업을 구성할 수 있습니다.

## 색상과 글꼴

`AgentSetup`과 `RunView`는 시스템의 라이트 모드 또는 다크 모드를 따릅니다. 모양을 변경하려면 두 컴포넌트를 감싸는 요소에 CSS 변수를 설정하세요.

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

| 변수                                                                           | 용도                                                                 |
| ------------------------------------------------------------------------------ | -------------------------------------------------------------------- |
| `--byoa-color-scheme`                                                          | `light` 또는 `dark`. 기본값인 `light dark`는 시스템 설정을 따릅니다. |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | 텍스트와 보조 텍스트                                                 |
| `--byoa-color-surface`                                                         | 배경                                                                 |
| `--byoa-color-line`, `--byoa-color-border`                                     | 구성 요소 사이의 구분선과 컨트롤의 테두리                            |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | 보조 버튼                                                            |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | 기본 버튼과 버튼 텍스트                                              |
| `--byoa-color-accent-graphic`                                                  | 포커스 링과 선택된 라디오 버튼                                       |
| `--byoa-color-selected`                                                        | 선택된 에이전트의 행                                                 |
| `--byoa-color-success`                                                         | 변경 사항에서 추가된 줄                                              |
| `--byoa-color-warning`                                                         | 권한 요청의 테두리                                                   |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | 로그아웃 버튼, 오류, 삭제된 줄                                       |
| `--byoa-font`, `--byoa-font-mono`                                              | 글꼴. 기본 텍스트 글꼴은 애플리케이션의 글꼴입니다.                  |
| `--byoa-radius`                                                                | 외부 박스의 모서리 반경. 기본값은 `12px`입니다.                      |

라이트 모드와 다크 모드에 각각 색상을 지정하려면 두 값을 모두 입력하세요. 예: `--byoa-color-surface: light-dark(#fff, #111)`.

패키지의 모든 규칙은 `byoa` 캐스케이드 레이어에 있습니다. 레이어에 속하지 않는 애플리케이션의 규칙은 `!important` 없이도 우선 적용됩니다. 애플리케이션에서 레이어를 사용한다면 순서를 설정하세요.

```css
@layer byoa, app;
```

## 텍스트 {#text}

컴포넌트의 텍스트는 영어로 제공됩니다. 텍스트 전체 또는 일부를 바꾸려면 `ByoaProvider`에 `messages`를 전달하세요. 일부 항목은 함수입니다.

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

TypeScript의 `Messages` 타입에 모든 항목이 나열되어 있습니다. `messages` 객체는 컴포넌트 외부에 두세요.

**Allow once**와 같은 권한 옵션의 레이블은 `messages`에 포함되어 있지 않습니다. 이 레이블은 `byoa` 또는 에이전트에서 제공합니다. 레이블을 번역하려면 옵션을 직접 렌더링하고 `option.kind`의 값(`ALLOW_ONCE`, `ALLOW_ALWAYS`, `REJECT_ONCE` 또는 `REJECT_ALWAYS`)에 따라 텍스트를 선택하세요. `ALLOW_ALWAYS`의 레이블에는 허용되는 작업에 대한 설명이 포함될 수 있으므로 원래 레이블을 유지하세요.

## 스타일이 없는 컴포넌트

`Agent`, `Login`, `Setup`, `Run` 그룹에는 동작과 접근성 속성을 갖추고 있지만 스타일은 없는 작은 컴포넌트가 있습니다. 각 컴포넌트는 요소 하나를 렌더링합니다. 이러한 컴포넌트에는 `styles.css`가 필요하지 않습니다.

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

현재 상태에서 수행할 기능이 없는 컴포넌트는 아무것도 렌더링하지 않습니다. 예를 들어 `Login.DeviceCode`는 코드를 사용하는 로그인에서만 표시됩니다.

### 컴포넌트

| 컴포넌트                                                        | 용도                                                                                                                              |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | `value`와 `onValueChange`를 사용하는 라디오 버튼 그룹입니다. 그룹에 이름을 지정하세요.                                            |
| `Agent.Root`                                                    | 에이전트 하나를 나타냅니다. 내부의 `Agent`, `Login`, `Setup` 컴포넌트는 이 에이전트를 사용합니다.                                 |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | 에이전트 선택, 이름, 상태를 나타냅니다.                                                                                           |
| `Login.Trigger`                                                 | 로그인을 시작합니다. `method` 속성으로 로그인 방식을 선택합니다.                                                                  |
| `Login.Hint`, `Login.DeviceCode`                                | 사용자가 지금 해야 할 작업과 코드를 표시합니다.                                                                                   |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | 진행 중인 로그인을 제어하는 컨트롤입니다.                                                                                         |
| `Login.LoginError`                                              | 마지막 로그인 또는 로그아웃에서 발생한 오류를 표시합니다.                                                                         |
| `Login.Logout`, `Login.LogoutHint`                              | 로그아웃 기능을 제공합니다. 사용자가 버튼을 선택하기 전에 안내를 먼저 표시하세요.                                                 |
| `Login.CopyButton`                                              | `text` 속성의 값을 복사합니다.                                                                                                    |
| `Setup.InstallGuide`                                            | 터미널에서 다음에 실행할 설치, 업데이트 또는 로그인 명령어를 포함합니다.                                                          |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | 안내를 구성하는 요소입니다.                                                                                                       |
| `Setup.Refresh`                                                 | 에이전트 정보를 다시 읽습니다.                                                                                                    |
| `Setup.useCommandProblem()`                                     | `byoa` 자체에 문제가 있을 때 제목, 설명, 명령어를 제공합니다.                                                                     |
| `Run.Root`                                                      | 실행 하나를 포함합니다. `run` 속성이 필요합니다.                                                                                  |
| `Run.Output`                                                    | 자식으로 전달한 함수로 각 항목을 렌더링합니다.                                                                                    |
| `Run.Diff`                                                      | 통합 형식의 변경 사항을 표시합니다. 각 줄에는 `data-line` 속성이 있으며 값은 `added`, `removed`, `position` 또는 `context`입니다. |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | 권한 요청 하나와 해당 요청의 제목 및 옵션 하나를 나타냅니다.                                                                      |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | 실행 상태, 종료된 실행에 대한 설명, 실행 중지 컨트롤을 제공합니다.                                                                |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | 가장 가까운 `Run.Root`의 실행과 상대 경로를 사용하는 도구 호출 제목을 제공합니다.                                                 |

### 애플리케이션이 관리하는 실행

`Run.PermissionOptions`, `Run.CancelButton`, `Run.Diff`는 `ByoaProvider`와 `useRun` 없이도 작동합니다. 예를 들어 원격 세션의 실행을 표시할 때 사용할 수 있습니다. 이 경우 연결과 오류 처리는 애플리케이션이 담당합니다.

- `Run.PermissionOptions`는 `options`의 항목마다 버튼 하나를 표시하고, 선택한 옵션의 ID를 전달하여 `onAnswer`를 호출합니다. `onAnswer`가 반환한 Promise가 완료될 때까지 모든 버튼이 비활성화됩니다. 직접 만든 버튼을 사용하려면 `renderButton`을 전달하세요.
- `Run.CancelButton`은 `status`가 `Starting`, `Running` 또는 `WaitingForPermission`인 동안 자식 요소를 버튼으로 표시하고, 사용자가 선택하면 `onCancel`을 호출합니다.

### 요소 변경

각 컴포넌트는 해당 요소의 일반 속성과 `render` 속성을 받습니다. `render`에는 요소 또는 속성을 받는 함수를 지정합니다.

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

직접 지정한 속성이 우선 적용되고, 직접 지정한 이벤트 핸들러가 먼저 실행됩니다. 이 핸들러가 `preventDefault()`를 호출하면 컴포넌트는 자체 동작을 수행하지 않습니다.

### 상태별 스타일 지정

컴포넌트에는 `data-state` 속성이 있으므로 CSS 선택자를 사용할 수 있습니다.

| 컴포넌트                                                           | `data-state` 값                                                                                                                     |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root`가 선택되면 `data-selected` 속성이 추가됩니다. `Run.PermissionOption`에는 `data-kind` 속성이 있으며 값은 `allow-once`, `allow-always`, `reject-once` 또는 `reject-always`입니다.

## 다음 단계

- [React 훅](/ko/guide/byoa/react-hooks)은 동일한 상태를 일반 값으로 제공합니다.
- [실행 및 권한](/ko/guide/byoa/runs)에서는 권한 요청에 반드시 표시해야 하는 내용을 설명합니다.
