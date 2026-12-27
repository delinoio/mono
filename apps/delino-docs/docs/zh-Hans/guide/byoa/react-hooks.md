# React Hook

这些 Hook 以普通值的形式提供 BYOA 的状态和操作，不包含任何标记。当[完整组件](/zh-Hans/guide/byoa/react-components)不适合您的界面时，可以使用这些 Hook。所有 Hook 都需要在上层组件中设置 `ByoaProvider`。

## useAgents

`useAgents()` 返回用户计算机上的智能体。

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

| 字段         | 类型                                | 含义                                                   |
| ------------ | ----------------------------------- | ------------------------------------------------------ |
| `connection` | `ConnectionStatus`                  | 与 `byoa` 的连接状态。                                 |
| `agents`     | `readonly AgentView[] \| undefined` | 所有受支持的智能体。在收到首次响应之前为 `undefined`。 |
| `refreshing` | `boolean`                           | 是否正在检查。                                         |
| `error`      | `ByoaError \| undefined`            | 上次检查时发生的错误。                                 |
| `refresh`    | `() => void`                        | 重新读取智能体信息。如果连接已断开，还会重新建立连接。 |

BYOA 不会主动报告变化。用户安装智能体或在终端中登录智能体后，请调用 `refresh`。

`ConnectionStatus` 有以下取值：

| 值                | 含义                              |
| ----------------- | --------------------------------- |
| `Connecting`      | 正在建立连接。                    |
| `Connected`       | `byoa` 正常响应。                 |
| `CommandNotFound` | 找不到 `byoa` 可执行文件。        |
| `Incompatible`    | `byoa` 不支持此包使用的协议版本。 |
| `Failed`          | `byoa` 无法启动或意外退出。       |
| `Closed`          | Provider 已关闭连接。             |

`AgentView` 包含以下字段：

| 字段             | 类型                     | 含义                                                                             |
| ---------------- | ------------------------ | -------------------------------------------------------------------------------- |
| `agent`          | `AgentId`                | 智能体标识，例如 `AgentId.CODEX`。                                               |
| `name`           | `string`                 | 向用户显示的名称，例如 `Codex`。                                                 |
| `state`          | `AgentState`             | `NotInstalled`、`Incompatible`、`LoggedOut`、`LoggingIn`、`Ready` 或 `Unknown`。 |
| `version`        | `string`                 | 已安装的版本。未知时为空。                                                       |
| `minimumVersion` | `string`                 | BYOA 支持的最低版本。                                                            |
| `account`        | `Account \| undefined`   | 包含 `kind`、`displayName` 和 `planName`。仅在智能体就绪时提供。文本可以为空。   |
| `loginMethods`   | `readonly LoginMethod[]` | `BROWSER` 或 `DEVICE_CODE`。用户通过智能体本身登录时为空。                       |
| `canLogOut`      | `boolean`                | BYOA 是否能让智能体退出登录。                                                    |

## useLogin

`useLogin(agent)` 控制单个智能体的登录流程。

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

| 字段         | 类型                            | 含义                                                                                          |
| ------------ | ------------------------------- | --------------------------------------------------------------------------------------------- |
| `attempt`    | `LoginAttempt \| undefined`     | 当前的登录尝试。`attempt.progress` 包含用户需要执行的步骤，在登录流程启动期间为 `undefined`。 |
| `error`      | `ByoaError \| undefined`        | 上次登录或退出登录时发生的错误。取消登录不会产生错误。                                        |
| `loggingOut` | `boolean`                       | 是否正在退出登录。                                                                            |
| `logIn`      | `(method: LoginMethod) => void` | 开始登录。请使用 `loginMethods` 中的一种方式。                                                |
| `cancel`     | `() => void`                    | 停止当前的登录流程。                                                                          |
| `logOut`     | `() => void`                    | 让智能体在所有程序中退出登录。调用前请告知用户。                                              |

- 登录或退出登录后，`useAgents` 会提供智能体的最新状态。
- 通过浏览器登录时，如果智能体已自行打开页面，`step.value.openedByAgent` 为 true。此时，仅将链接作为备用方式显示。
- 登录 URL 可能包含一次性登录凭据。请勿将其记录到日志中。由于 URL 来自其他程序，请仅打开使用 `https` 的 URL。

## useRun {#use-run}

`useRun()` 一次控制一个运行任务。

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

此示例会继续上次运行的会话。每次调用 `start` 都会清除上次运行的输出，因此，如果要显示完整的对话，请保存 `items`。当用户更换智能体或目录时，请在启动运行时省略会话 ID。

`start` 接受一个 `RunRequest` 参数：

| 字段               | 类型      | 含义                                                                                         |
| ------------------ | --------- | -------------------------------------------------------------------------------------------- |
| `agent`            | `AgentId` | 必填。智能体必须处于就绪状态。                                                               |
| `prompt`           | `string`  | 必填。不能为空。                                                                             |
| `workingDirectory` | `string`  | 必填。允许访问的目录内的绝对路径。                                                           |
| `sessionId`        | `string`  | 继续指定的会话。默认启动新会话。                                                             |
| `model`            | `string`  | 智能体使用的模型名称。默认使用智能体的默认模型。                                             |
| `autoApprove`      | `boolean` | 智能体无需询问即可执行操作。必须得到[策略](/zh-Hans/guide/byoa/tauri#set-the-policy)的允许。 |

返回结果包含以下字段：

| 字段          | 类型                                               | 含义                                               |
| ------------- | -------------------------------------------------- | -------------------------------------------------- |
| `status`      | `RunStatus`                                        | 见下表。                                           |
| `sessionId`   | `string`                                           | 智能体启动前为空。                                 |
| `model`       | `string`                                           | 智能体报告的模型。可以为空。                       |
| `items`       | `readonly RunItem[]`                               | 按智能体输出顺序排列的消息、推理内容和工具调用。   |
| `permissions` | `readonly PermissionView[]`                        | 待处理的权限请求。                                 |
| `error`       | `ByoaError \| undefined`                           | 仅当 `status` 为 `Failed` 时设置。                 |
| `request`     | `RunRequest \| undefined`                          | 当前或上次运行的请求。                             |
| `start`       | `(request: RunRequest) => void`                    | 启动一次运行。已有运行任务时，调用此方法不会生效。 |
| `cancel`      | `() => void`                                       | 停止当前运行。                                     |
| `answer`      | `(permissionId: string, optionId: string) => void` | 响应权限请求。                                     |

| `RunStatus`            | 含义                                              |
| ---------------------- | ------------------------------------------------- |
| `Idle`                 | 尚未启动过运行任务。                              |
| `Starting`             | 智能体尚未启动。                                  |
| `Running`              | 智能体正在工作。                                  |
| `WaitingForPermission` | 至少有一个待处理的权限请求。                      |
| `Completed`            | 智能体已完成本轮任务。                            |
| `Refused`              | 模型拒绝了请求。                                  |
| `LimitReached`         | 智能体已达到自身的 Token 数或步数上限并停止运行。 |
| `Rejected`             | 用户拒绝某项操作后，智能体停止了运行。            |
| `Cancelled`            | 用户停止了运行。                                  |
| `Failed`               | 运行失败。`error` 包含失败原因。                  |

**警告：** 当使用 `useRun` 的组件卸载时，该 Hook 会取消当前运行。请将此 Hook 放在用户打开其他视图时仍保持挂载的组件中。

如果要同时控制两个运行任务，请调用此 Hook 两次。一个会话同一时间只能有一个正在执行的运行任务。

## 错误

`ByoaError` 包含以下字段：

- `code` 为 `ErrorCode`，如果在收到响应前连接已断开，则为 `undefined`。
- `retryTime` 为 `Date`，仅在智能体报告用量限额重置时间时提供。
- `message` 是面向开发者的英文文本。请勿向用户显示此文本。请根据 `code` 选择您自己的提示文本。

[故障排查](/zh-Hans/guide/byoa/troubleshooting#error-codes)列出了所有错误代码。

## 后续步骤

- [运行与权限](/zh-Hans/guide/byoa/runs)介绍运行任务的行为。
- [样式和文本](/zh-Hans/guide/byoa/customization)介绍无样式组件，这些组件已将上述 Hook 与支持无障碍访问的标记相结合。
