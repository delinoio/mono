# React 컴포넌트

`@delino/byoa-react` 패키지는 완성된 컴포넌트 두 가지를 제공합니다. `AgentSetup`은 에이전트 목록을 표시하고 사용자가 에이전트를 사용할 수 있도록 설정 과정을 안내하며, `RunView`는 실행 내용을 표시합니다. 두 컴포넌트 모두 `ByoaProvider`가 필요합니다.

## 설치

```sh
npm install @delino/byoa-react
```

이 패키지에는 React 19가 필요합니다. Tauri에 대한 의존성은 없습니다. 연결은 `@delino/byoa-tauri`의 `createTauriTransport()` 등으로 직접 전달합니다.

스타일은 한 번만 가져오세요.

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider`는 `byoa`에 대한 연결을 하나 열고 모든 하위 컴포넌트 및 훅과 공유합니다.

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

| 속성             | 타입                    | 기본값        | 용도                                                                                                                                                 |
| ---------------- | ----------------------- | ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | 필수          | `byoa`에 대한 연결입니다. 새 객체를 전달하면 기존 연결을 닫고 새 연결을 열므로 컴포넌트 외부에서 생성하세요.                                         |
| `client`         | `{ name?, version? }`   | 비어 있음     | `byoa` 로그에 기록할 애플리케이션의 이름과 버전입니다. 새 값을 전달하면 새 연결이 열립니다.                                                          |
| `openUrl`        | `(url: string) => void` | `window.open` | 로그인 페이지를 엽니다. Tauri 창에서는 `window.open`이 작동하지 않으므로 이 속성을 설정하세요.                                                       |
| `messages`       | `Partial<Messages>`     | 영어          | [텍스트](/ko/guide/byoa/customization#text)를 바꿉니다.                                                                                              |
| `platform`       | `Platform`              | 현재 플랫폼   | 설치 명령어를 선택합니다. `Platform.MacOS`, `Platform.Linux` 또는 `Platform.Windows`를 사용할 수 있습니다.                                           |
| `installCommand` | `string`                | 없음          | `byoa`를 설치하는 명령어입니다. `byoa`가 설치되어 있지 않으면 설정 화면에 이 명령어가 표시됩니다. `byoa`를 함께 배포하는 경우에는 필요하지 않습니다. |

`openUrl`은 사용자가 버튼을 선택한 후에만 호출되며, `https` URL만 전달받습니다.

## AgentSetup

`AgentSetup`은 모든 에이전트를 라디오 버튼으로 나열합니다. 사용자는 준비된 에이전트만 선택할 수 있습니다. 나머지 에이전트는 별도의 대화 상자 없이 해당 행에 다음 단계가 표시됩니다.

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

| 속성            | 타입                       | 용도                                                                      |
| --------------- | -------------------------- | ------------------------------------------------------------------------- |
| `value`         | `AgentId`                  | 선택한 에이전트입니다. 지정하지 않으면 컴포넌트가 선택 상태를 관리합니다. |
| `defaultValue`  | `AgentId`                  | `value`를 설정하지 않았을 때의 초기 선택값입니다.                         |
| `onValueChange` | `(agent: AgentId) => void` | 사용자가 에이전트를 선택하면 호출됩니다.                                  |
| `className`     | `string`                   | 루트 요소에 추가할 클래스입니다.                                          |

`AgentId`는 `CODEX`, `CLAUDE_CODE`, `GROK`, `ANTIGRAVITY`, `OPENCODE` 값을 갖는 열거형입니다. BYOA는 선택한 에이전트를 저장하지 않습니다. 선택한 에이전트가 더 이상 준비 상태가 아니면 `value`는 변경되지 않지만 컴포넌트에는 선택된 버튼이 표시되지 않습니다.

### 사용자에게 표시되는 내용

| 에이전트 상태    | 텍스트                                                  | 컨트롤                                                                                                       |
| ---------------- | ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| 준비됨           | 요금제 및 계정, `Subscription`, `API key` 또는 `Ready`  | 라디오 버튼이 표시됩니다. Codex, Grok, Antigravity에는 **Log out**도 표시됩니다.                             |
| 설치되지 않음    | Not installed                                           | **Set up**을 선택하면 설치 명령어와 **Copy**, **Check again**이 표시됩니다.                                  |
| 버전이 너무 낮음 | Version 0.150.0 is too old. Update to 0.160.0 or later. | **Update**를 선택하면 업데이트 명령어가 표시됩니다.                                                          |
| 로그아웃 상태    | Not logged in                                           | **Log in**을 선택하면 로그인이 시작됩니다. Claude Code의 경우 `claude auth login` 명령어가 표시됩니다.       |
| 로그인 진행 중   | Waiting for your login                                  | **Open login page**, **Cancel**이 표시되며, 코드를 사용해 로그인하는 경우 코드와 **Copy code**도 표시됩니다. |
| 알 수 없음       | The login state is unknown                              | 없음. 목록 상단의 **Check again**을 선택하면 상태를 다시 불러옵니다.                                         |

- **Log out**을 선택하면 먼저 터미널과 다른 애플리케이션에서도 로그아웃된다는 안내가 표시됩니다. 사용자는 로그아웃을 확인하거나 **Keep me logged in**을 선택해야 합니다.
- 사용자가 터미널에서 에이전트를 설치하거나 에이전트에 로그인해도 컴포넌트가 자동으로 업데이트되지 않습니다. 사용자가 **Check again**을 선택해야 합니다.
- `byoa` 자체에 문제가 있으면 컴포넌트는 목록 대신 **BYOA is not installed**, **BYOA needs an update** 또는 **BYOA stopped**라는 문제 메시지를 표시합니다.

## RunView

`RunView`는 한 번의 실행 내용을 표시합니다. 첫 실행 전에는 아무것도 표시하지 않습니다. 애플리케이션에서 프롬프트 입력란을 제공하고 `useRun` 훅으로 실행을 시작합니다.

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

| 속성            | 타입                          | 용도                                                                                          |
| --------------- | ----------------------------- | --------------------------------------------------------------------------------------------- |
| `run`           | `RunResult`                   | `useRun`의 반환값입니다.                                                                      |
| `renderMessage` | `(text: string) => ReactNode` | 에이전트의 텍스트를 Markdown 등의 형식으로 렌더링합니다. 기본적으로 일반 텍스트로 표시합니다. |
| `className`     | `string`                      | 루트 요소에 추가할 클래스입니다.                                                              |

다음 내용이 표시됩니다.

- 에이전트의 텍스트와 기본적으로 접혀 있는 **Reasoning** 섹션의 추론 내용입니다.
- 각 도구 호출의 상태, 변경 사항 및 출력입니다. 작업 디렉터리 내의 경로는 상대 경로로 표시됩니다.
- 응답을 기다리는 각 권한 요청과 해당 명령어 또는 파일, 변경 사항, 요청 사유 및 에이전트가 제공하는 선택지입니다. 요청에 응답하면 해당 요청이 사라집니다.
- 패키지 0.1.5보다 새 버전에서는 `byoa`가 알려 주는 경우 명령의 작업 디렉터리도 표시되며, 실행 디렉터리 밖이면 경고가 표시됩니다.
- 실행 상태와 실행 실패 시 설명이 표시되며, 실행 중에는 **Stop** 버튼이 표시됩니다.

**경고:** 에이전트의 텍스트는 신뢰할 수 없습니다. 파일 및 웹 페이지의 콘텐츠가 포함될 수 있습니다. `renderMessage`로 Markdown을 렌더링하는 경우 원시 HTML을 허용하지 않거나 렌더링 결과에서 안전하지 않은 요소를 제거하세요.

## 접근성

- 기본 HTML 라디오 버튼을 사용하므로 화살표 키로 에이전트 간에 이동할 수 있습니다.
- 상태가 바뀔 때마다 스크린 리더가 알려 줍니다.
- 새 권한 요청이 표시되어도 포커스는 이동하지 않습니다. 포커스가 있는 컨트롤이 사라지면 포커스가 해당 행이나 실행 영역으로 이동합니다.
- 기본 스타일의 텍스트 명암비는 라이트 모드와 다크 모드 모두에서 4.5:1 이상입니다.

## 다음 단계

- [React 훅](/ko/guide/byoa/react-hooks)은 마크업 없이 동일한 상태를 제공합니다.
- [스타일과 텍스트](/ko/guide/byoa/customization)에서 모양과 언어를 변경하는 방법을 알아보세요.
