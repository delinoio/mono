# React 组件

`@delino/byoa-react` 包提供两个功能完整的组件：`AgentSetup` 列出所有智能体并引导用户完成设置，使智能体就绪；`RunView` 显示一次运行的情况。两者都需要 `ByoaProvider`。

## 安装

```sh
npm install @delino/byoa-react
```

该包需要 React 19，不依赖 Tauri。您需要为它提供一个连接，例如 `@delino/byoa-tauri` 的 `createTauriTransport()`。

导入一次样式即可：

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` 建立一个到 `byoa` 的连接，并与其下的所有组件和 Hook 共享该连接。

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

| 属性             | 类型                    | 默认值        | 用途                                                                                                |
| ---------------- | ----------------------- | ------------- | --------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | 必填          | 到 `byoa` 的连接。传入新对象会关闭当前连接并建立新连接，因此请在组件外创建该对象。                  |
| `client`         | `{ name?, version? }`   | 空            | 应用的名称和版本，用于 `byoa` 的日志。传入新值会建立新连接。                                        |
| `openUrl`        | `(url: string) => void` | `window.open` | 打开登录页面。`window.open` 在 Tauri 窗口中不起作用，因此请在 Tauri 中设置此属性。                  |
| `messages`       | `Partial<Messages>`     | 英语          | 替换[文本](/zh-Hans/guide/byoa/customization#text)。                                                |
| `platform`       | `Platform`              | 当前平台      | 选择对应平台的安装命令：`Platform.MacOS`、`Platform.Linux` 或 `Platform.Windows`。                  |
| `installCommand` | `string`                | 无            | 安装 `byoa` 的命令。未安装 `byoa` 时，设置界面会显示该命令。如果应用随附 `byoa`，则无需设置此属性。 |

`openUrl` 只会接收 `https` 网址，且仅在用户点击按钮后才会收到网址。

## AgentSetup

`AgentSetup` 以单选按钮的形式列出所有智能体。用户只能选择已就绪的智能体。其他智能体的下一步操作会直接显示在各自所在的行中，无需打开对话框。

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

| 属性            | 类型                       | 用途                                                     |
| --------------- | -------------------------- | -------------------------------------------------------- |
| `value`         | `AgentId`                  | 当前选中的智能体。未设置此属性时，组件自行维护选择状态。 |
| `defaultValue`  | `AgentId`                  | 未设置 `value` 时，初始选中的智能体。                    |
| `onValueChange` | `(agent: AgentId) => void` | 用户选择智能体时调用。                                   |
| `className`     | `string`                   | 根元素的附加类名。                                       |

`AgentId` 是一个枚举，取值包括 `CODEX`、`CLAUDE_CODE`、`GROK`、`ANTIGRAVITY` 和 `OPENCODE`。BYOA 不会保存用户的选择。当选中的智能体不再处于就绪状态时，`value` 不会改变，但组件中的所有单选按钮都会显示为未选中。

### 用户看到的内容

| 智能体状态 | 文本                                                    | 控件                                                                                       |
| ---------- | ------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| 已就绪     | 套餐和账号、`Subscription`、`API key` 或 `Ready`        | 单选按钮。Codex、Grok 和 Antigravity 还会显示 **Log out**。                                |
| 未安装     | Not installed                                           | 点击 **Set up** 会显示安装命令以及 **Copy** 和 **Check again** 按钮。                      |
| 版本过旧   | Version 0.150.0 is too old. Update to 0.160.0 or later. | 点击 **Update** 会显示更新命令。                                                           |
| 未登录     | Not logged in                                           | 点击 **Log in** 可开始登录。对于 Claude Code，会显示命令 `claude auth login`。             |
| 正在登录   | Waiting for your login                                  | **Open login page**、**Cancel**。如果登录需要验证码，还会显示验证码和 **Copy code** 按钮。 |
| 未知       | The login state is unknown                              | 无。点击列表顶部的 **Check again** 可重新读取状态。                                        |

- 点击 **Log out** 后，组件会先说明此操作也会让用户在终端和其他应用中退出登录。用户必须确认退出，或选择 **Keep me logged in**。
- 用户在终端中安装智能体或登录智能体后，组件不会自动更新。用户需要点击 **Check again**。
- 当 `byoa` 本身出现问题时，组件会显示相应的问题提示，而不是智能体列表：**BYOA is not installed**、**BYOA needs an update** 或 **BYOA stopped**。

## RunView

`RunView` 显示一次运行的情况。首次运行前，它不显示任何内容。您的应用负责提供提示词输入框，并使用 `useRun` Hook 启动运行。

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

| 属性            | 类型                          | 用途                                                              |
| --------------- | ----------------------------- | ----------------------------------------------------------------- |
| `run`           | `RunResult`                   | `useRun` 的返回结果。                                             |
| `renderMessage` | `(text: string) => ReactNode` | 渲染智能体输出的文本，例如将其渲染为 Markdown。默认以纯文本显示。 |
| `className`     | `string`                      | 根元素的附加类名。                                                |

组件会显示以下内容：

- 智能体输出的文本，以及默认折叠的 **Reasoning** 部分中的推理内容。
- 每次工具调用及其状态、所做的更改和输出。工作目录内的路径以相对路径显示。
- 每个待处理的权限请求，包括命令或文件、更改、原因以及智能体提供的选项。用户答复后，请求即会消失。
- 在该软件包 0.1.5 之后的版本中，当 `byoa` 报告时显示命令的工作目录；如果目录位于运行目录之外，还会显示警告。
- 运行状态、运行失败时的原因说明，以及运行期间的 **Stop** 按钮。

**警告：** 智能体输出的文本不可信，其中可能包含来自文件和网页的内容。如果使用 `renderMessage` 渲染 Markdown，请禁用原始 HTML，或对渲染结果进行安全清理。

## 无障碍功能

- 由于使用了原生单选按钮，用户可以通过方向键在智能体之间切换。
- 每次状态变化时，屏幕阅读器都会播报。
- 新的权限请求不会移动焦点。当获得焦点的控件消失时，焦点会移至该控件所在的行或运行视图。
- 在浅色和深色模式下，默认样式的文本对比度均至少为 4.5:1。

## 后续步骤

- [React Hook](/zh-Hans/guide/byoa/react-hooks) 提供相同的状态，不包含界面标记。
- [样式和文本](/zh-Hans/guide/byoa/customization) 介绍如何更改外观和语言。
