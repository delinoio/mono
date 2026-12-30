# React components

The package `@delino/byoa-react` has two complete components: `AgentSetup` lists the agents and helps the user get one ready, and `RunView` shows a run. Both need `ByoaProvider`.

## Install

```sh
npm install @delino/byoa-react
```

The package needs React 19 and does not depend on Tauri. You pass it a connection, for example `createTauriTransport()` from `@delino/byoa-tauri`.

Import the styles once:

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` opens one connection to `byoa` and shares it with all components and hooks below it.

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

| Property         | Type                    | Default         | Purpose                                                                                                               |
| ---------------- | ----------------------- | --------------- | --------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | Required        | The connection to `byoa`. A new object closes the connection and opens a new one, so create it outside the component. |
| `client`         | `{ name?, version? }`   | Empty           | The name and version of your application, for the `byoa` log. A new value opens a new connection.                     |
| `openUrl`        | `(url: string) => void` | `window.open`   | Opens a login page. `window.open` does nothing in a Tauri window, so set this property there.                         |
| `messages`       | `Partial<Messages>`     | English         | Replaces the [text](/guide/byoa/customization#text).                                                                  |
| `platform`       | `Platform`              | The current one | Selects the installation commands: `Platform.MacOS`, `Platform.Linux` or `Platform.Windows`.                          |
| `installCommand` | `string`                | None            | A command that installs `byoa`. The setup shows it when `byoa` is missing. You do not need it when you ship `byoa`.   |

`openUrl` receives only `https` URLs, and only after the user selects a button.

## AgentSetup

`AgentSetup` lists all agents as radio buttons. The user can select only a ready agent. Every other agent shows its next step in its row, without a dialog.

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

| Property        | Type                       | Purpose                                                            |
| --------------- | -------------------------- | ------------------------------------------------------------------ |
| `value`         | `AgentId`                  | The selected agent. Without it, the component keeps the selection. |
| `defaultValue`  | `AgentId`                  | The initial selection, if you do not set `value`.                  |
| `onValueChange` | `(agent: AgentId) => void` | Called when the user selects an agent.                             |
| `className`     | `string`                   | An additional class for the root element.                          |

`AgentId` is an enum with the values `CODEX`, `CLAUDE_CODE`, `GROK`, `ANTIGRAVITY` and `OPENCODE`. BYOA does not store the selection. When a selected agent is no longer ready, `value` does not change, but the component shows no selected button.

### What the user sees

| State of the agent | Text                                                           | Controls                                                                                  |
| ------------------ | -------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| Ready              | The plan and the account, `Subscription`, `API key` or `Ready` | The radio button. **Log out** for Codex, Grok and Antigravity.                            |
| Not installed      | Not installed                                                  | **Set up** shows the installation command, **Copy** and **Check again**.                  |
| Too old            | Version 0.150.0 is too old. Update to 0.160.0 or later.        | **Update** shows the update command.                                                      |
| Logged out         | Not logged in                                                  | **Log in** starts the login. For Claude Code, it shows the command `claude auth login`.   |
| Login is active    | Waiting for your login                                         | **Open login page**, **Cancel** and, for a login with a code, the code and **Copy code**. |
| Unknown            | The login state is unknown                                     | None. **Check again** at the top of the list checks the state again.                      |

- **Log out** first explains that the logout also applies to the terminal and to other applications. The user must confirm it, or select **Keep me logged in**.
- The component does not update on its own when the user installs an agent or logs in to it in a terminal, so the user has to select **Check again**.
- When `byoa` itself has a problem, the component shows the problem instead of the list: **BYOA is not installed**, **BYOA needs an update** or **BYOA stopped**.

## RunView

`RunView` shows one run. It shows nothing before the first run. Your application provides the prompt field and starts the run with the hook `useRun`.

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

| Property        | Type                          | Purpose                                                                              |
| --------------- | ----------------------------- | ------------------------------------------------------------------------------------ |
| `run`           | `RunResult`                   | The result of `useRun`.                                                              |
| `renderMessage` | `(text: string) => ReactNode` | Renders the agent's text, for example as Markdown. The default shows the plain text. |
| `className`     | `string`                      | An additional class for the root element.                                            |

It shows these parts:

- The agent's text, and its reasoning in a collapsed **Reasoning** section.
- Each tool call with its status, its changes and its output. Paths in the working directory are relative.
- Each open permission request, with the command or the files, the changes, the reason and the agent's options. A request disappears once it is answered.
- In versions of the package later than 0.1.5, the working directory of a command when `byoa` reports it, with a warning when it is outside the run directory.
- The status of the run, an explanation if the run failed, and **Stop** while the run is active.

**Warning:** An agent's text is untrusted. It can contain content from files and web pages. If you use `renderMessage` with Markdown, do not allow raw HTML, or sanitize the result.

## Accessibility

- The arrow keys move between the agents, because the agents are native radio buttons.
- Screen readers announce each status change.
- A new permission request does not move the focus. When the focused control disappears, the focus moves to its row or to the run.
- The default styles have a text contrast of at least 4.5:1 in light and dark mode.

## Next steps

- [React hooks](/guide/byoa/react-hooks) provide the same state without markup.
- [Styles and text](/guide/byoa/customization) explains how to change the appearance and the language.
