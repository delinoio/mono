# 样式和文本

您可以更改完整组件的颜色和文本，也可以使用无样式组件构建自己的标记结构。

## 颜色和字体

`AgentSetup` 和 `RunView` 跟随系统的浅色或深色模式。在包裹它们的元素上设置 CSS 变量即可更改外观：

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

| 变量                                                                           | 用途                                              |
| ------------------------------------------------------------------------------ | ------------------------------------------------- |
| `--byoa-color-scheme`                                                          | `light` 或 `dark`。默认值 `light dark` 跟随系统。 |
| `--byoa-color-text`、`--byoa-color-text-muted`                                 | 文本和次要文本                                    |
| `--byoa-color-surface`                                                         | 背景                                              |
| `--byoa-color-line`、`--byoa-color-border`                                     | 各部分之间的分隔线和控件边框                      |
| `--byoa-color-neutral`、`--byoa-color-neutral-hover`                           | 次要按钮                                          |
| `--byoa-color-accent`、`--byoa-color-accent-hover`、`--byoa-color-on-accent`   | 主要按钮及其文本                                  |
| `--byoa-color-accent-graphic`                                                  | 焦点环和选中的单选按钮                            |
| `--byoa-color-selected`                                                        | 所选智能体所在的行                                |
| `--byoa-color-success`                                                         | 更改中新增的行                                    |
| `--byoa-color-warning`                                                         | 权限请求的边框                                    |
| `--byoa-color-danger`、`--byoa-color-danger-hover`、`--byoa-color-danger-text` | 退出登录按钮、错误和删除的行                      |
| `--byoa-font`、`--byoa-font-mono`                                              | 字体。默认文本字体为应用使用的字体。              |
| `--byoa-radius`                                                                | 外框的圆角半径。默认值为 `12px`。                 |

要分别为浅色和深色模式指定颜色，请提供两个值：`--byoa-color-surface: light-dark(#fff, #111)`。

此包的所有规则都位于级联层 `byoa` 中。应用中不属于任何层的规则具有更高的优先级，无需使用 `!important`。如果应用使用了级联层，请设置层的顺序：

```css
@layer byoa, app;
```

## 文本 {#text}

组件的文本默认为英文。向 `ByoaProvider` 传入 `messages` 即可替换全部或部分文本。部分条目是函数：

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

TypeScript 类型 `Messages` 列出了所有条目。请在组件外部定义 `messages` 对象。

权限选项的标签（例如 **Allow once**）不在 `messages` 中。这些标签来自 `byoa` 或智能体。要翻译这些标签，请自行渲染选项，并根据 `option.kind` 的值选择文本：`ALLOW_ONCE`、`ALLOW_ALWAYS`、`REJECT_ONCE` 或 `REJECT_ALWAYS`。请保留 `ALLOW_ALWAYS` 的原始标签，因为它可能会说明允许执行的操作。

## 无样式组件

`Agent`、`Login`、`Setup` 和 `Run` 这几个组件组提供了具备交互行为和无障碍属性、但不带样式的小组件。每个组件渲染一个元素。使用这些组件无需引入 `styles.css`。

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

如果组件在当前状态下没有作用，就不会渲染任何内容。例如，`Login.DeviceCode` 仅在使用验证码登录时可见。

### 组件

| 组件                                                            | 用途                                                                                                    |
| --------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | 单选按钮组，具有 `value` 和 `onValueChange` 属性。请为其指定名称。                                      |
| `Agent.Root`                                                    | 表示一个智能体。其中的 `Agent`、`Login` 和 `Setup` 组件都使用该智能体。                                 |
| `Agent.Radio`、`Agent.Name`、`Agent.Status`                     | 智能体的选择控件、名称和状态。                                                                          |
| `Login.Trigger`                                                 | 启动登录流程。通过 `method` 属性选择登录方式。                                                          |
| `Login.Hint`、`Login.DeviceCode`                                | 用户当前需要执行的操作和验证码。                                                                        |
| `Login.OpenPage`、`Login.CopyCode`、`Login.Cancel`              | 登录过程中可用的控件。                                                                                  |
| `Login.LoginError`                                              | 上次登录或退出登录时的错误。                                                                            |
| `Login.Logout`、`Login.LogoutHint`                              | 退出登录。请在用户可以点击按钮之前显示提示。                                                            |
| `Login.CopyButton`                                              | 复制 `text` 属性的值。                                                                                  |
| `Setup.InstallGuide`                                            | 包含下一步要在终端中执行的命令：安装、更新或登录。                                                      |
| `Setup.Hint`、`Setup.Command`、`Setup.CopyCommand`              | 指南的各个组成部分。                                                                                    |
| `Setup.Refresh`                                                 | 重新读取智能体列表。                                                                                    |
| `Setup.useCommandProblem()`                                     | `byoa` 本身出现问题时对应的标题、说明文本和命令。                                                       |
| `Run.Root`                                                      | 包含一次运行。需要提供 `run` 属性。                                                                     |
| `Run.Output`                                                    | 使用作为子元素传入的函数渲染每个条目。                                                                  |
| `Run.Diff`                                                      | 以统一差异格式显示的更改。每行都有 `data-line` 属性，值为 `added`、`removed`、`position` 或 `context`。 |
| `Run.Permission`、`Run.PermissionTitle`、`Run.PermissionOption` | 一项权限请求、其标题和其中一个选项。                                                                    |
| `Run.Status`、`Run.Detail`、`Run.Cancel`                        | 运行状态、运行结束后的说明和停止运行的控件。                                                            |
| `Run.useCurrentRun()`、`Run.useToolTitle(call)`                 | 最近的 `Run.Root` 所包含的运行，以及使用相对路径的工具调用标题。                                        |

### 由应用程序管理的运行

`Run.PermissionOptions`、`Run.CancelButton` 和 `Run.Diff` 不依赖 `ByoaProvider` 和 `useRun` 也能使用，例如用于显示远程会话中的运行。此时，连接和错误处理由您的应用程序负责。

- `Run.PermissionOptions` 为 `options` 中的每一项显示一个按钮，并使用所选选项的 ID 调用 `onAnswer`。在 `onAnswer` 返回的 Promise 结束之前，所有按钮都处于禁用状态。如需使用您自己的按钮，请传入 `renderButton`。
- 当 `status` 为 `Starting`、`Running` 或 `WaitingForPermission` 时，`Run.CancelButton` 将其子元素显示为按钮，并在用户选择该按钮时调用 `onCancel`。

### 更改元素

每个组件都接受其对应元素的常规属性以及 `render` 属性。`render` 可以是一个元素，也可以是一个接收这些属性的函数：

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

您传入的属性优先级更高，您的事件处理函数也会先执行。如果它调用了 `preventDefault()`，组件就不会执行自身的操作。

### 根据状态设置样式

组件具有 `data-state` 属性，方便您使用 CSS 选择器：

| 组件                                                               | `data-state` 的值                                                                                                                   |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`、`Agent.Radio`、`Agent.Name`、`Agent.Status`          | `not-installed`、`incompatible`、`logged-out`、`logging-in`、`ready`、`unknown`                                                     |
| `Login.Hint`、`Login.DeviceCode`、`Login.OpenPage`、`Login.Cancel` | `starting`、`browser`、`device-code`                                                                                                |
| `Run.Root`、`Run.Status`                                           | `idle`、`starting`、`running`、`waiting-for-permission`、`completed`、`refused`、`limit-reached`、`rejected`、`cancelled`、`failed` |

`Agent.Root` 被选中时具有 `data-selected` 属性。`Run.PermissionOption` 具有 `data-kind` 属性，值为 `allow-once`、`allow-always`、`reject-once` 或 `reject-always`。

## 后续步骤

- [React Hook](/zh-Hans/guide/byoa/react-hooks) 以普通值的形式提供相同的状态。
- [运行与权限](/zh-Hans/guide/byoa/runs) 介绍权限请求必须显示的内容。
