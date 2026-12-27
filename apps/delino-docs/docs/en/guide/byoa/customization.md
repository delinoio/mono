# Styles and text

You can change the colors and text of the complete components, or build your own markup from unstyled components.

## Colors and fonts

`AgentSetup` and `RunView` follow the system's light or dark mode. Set CSS variables on an element around them to change the appearance:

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

| Variable                                                                       | Used for                                                        |
| ------------------------------------------------------------------------------ | --------------------------------------------------------------- |
| `--byoa-color-scheme`                                                          | `light` or `dark`. The default `light dark` follows the system. |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | Text and secondary text                                         |
| `--byoa-color-surface`                                                         | Background                                                      |
| `--byoa-color-line`, `--byoa-color-border`                                     | Lines between parts, and borders of controls                    |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | Secondary buttons                                               |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | Primary buttons and their text                                  |
| `--byoa-color-accent-graphic`                                                  | Focus ring and selected radio button                            |
| `--byoa-color-selected`                                                        | Row of the selected agent                                       |
| `--byoa-color-success`                                                         | Added lines in a change                                         |
| `--byoa-color-warning`                                                         | Border of a permission request                                  |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | The logout button, errors and removed lines                     |
| `--byoa-font`, `--byoa-font-mono`                                              | Fonts. The default text font is your application's font.        |
| `--byoa-radius`                                                                | Corner radius of the outer box. The default is `12px`.          |

To set a color for both light and dark mode, give both values: `--byoa-color-surface: light-dark(#fff, #111)`.

All of the package's rules are in the cascade layer `byoa`. Any rule in your application that is not in a layer takes priority, without `!important`. If your application uses layers, set the order:

```css
@layer byoa, app;
```

## Text {#text}

The components' text is in English. Pass `messages` to `ByoaProvider` to replace all or part of it. Some entries are functions:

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

The TypeScript type `Messages` lists all entries. Keep the `messages` object outside the component.

The labels of permission options, for example **Allow once**, are not in `messages`. They come from `byoa` or from the agent. To translate them, render the options yourself and choose the text based on `option.kind`: `ALLOW_ONCE`, `ALLOW_ALWAYS`, `REJECT_ONCE` or `REJECT_ALWAYS`. Keep the original label for `ALLOW_ALWAYS`, because it can describe what is allowed.

## Unstyled components

The groups `Agent`, `Login`, `Setup` and `Run` contain small components that have the behavior and the accessibility attributes, but no styles. Each component renders one element. You do not need `styles.css` for them.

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

A component renders nothing when it has no purpose in the current state. For example, `Login.DeviceCode` is visible only in a login with a code.

### Components

| Component                                                       | Purpose                                                                                                               |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | The group of radio buttons, with `value` and `onValueChange`. Give it a name.                                         |
| `Agent.Root`                                                    | One agent. The `Agent`, `Login` and `Setup` components inside it use this agent.                                      |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | The selection, the name and the state of the agent.                                                                   |
| `Login.Trigger`                                                 | Starts the login. The property `method` selects a method.                                                             |
| `Login.Hint`, `Login.DeviceCode`                                | What the user needs to do now, and the code.                                                                          |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | The controls of an active login.                                                                                      |
| `Login.LoginError`                                              | The error from the last login or logout.                                                                              |
| `Login.Logout`, `Login.LogoutHint`                              | The logout. Show the hint before the user can select the button.                                                      |
| `Login.CopyButton`                                              | Copies the property `text`.                                                                                           |
| `Setup.InstallGuide`                                            | Contains the next command for a terminal: install, update or log in.                                                  |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | The parts of the guide.                                                                                               |
| `Setup.Refresh`                                                 | Reads the agents again.                                                                                               |
| `Setup.useCommandProblem()`                                     | The title, the text and the command for a problem with `byoa` itself.                                                 |
| `Run.Root`                                                      | Contains a run. It requires the property `run`.                                                                       |
| `Run.Output`                                                    | Renders each item with the function that you pass as its child.                                                       |
| `Run.Diff`                                                      | A change in the unified format. Each line has the attribute `data-line`: `added`, `removed`, `position` or `context`. |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | One permission request, its title and one of its options.                                                             |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | The state, the explanation for an ended run, and the control that stops it.                                           |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | The run of the nearest `Run.Root`, and the title of a tool call with relative paths.                                  |

### Runs that your application manages

`Run.PermissionOptions`, `Run.CancelButton` and `Run.Diff` also work without `ByoaProvider` and `useRun`, for example to show a run of a remote session. Your application then owns the connection and handles the errors.

- `Run.PermissionOptions` shows one button for each entry in `options` and calls `onAnswer` with the ID of the selected option. All buttons stay disabled until the promise that `onAnswer` returns settles. To use your own button, pass `renderButton`.
- `Run.CancelButton` shows its children as a button while `status` is `Starting`, `Running` or `WaitingForPermission`, and calls `onCancel` when the user selects it.

### Change the element

Each component accepts the normal properties of its element and the property `render`. `render` is an element or a function that receives the properties:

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

Your properties take priority, and your event handler runs first. If it calls `preventDefault()`, the component does not perform its own action.

### Style by state

The components have the attribute `data-state`, so that you can use CSS selectors:

| Components                                                         | Values of `data-state`                                                                                                              |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root` has the attribute `data-selected` when it is selected. `Run.PermissionOption` has `data-kind`: `allow-once`, `allow-always`, `reject-once` or `reject-always`.

## Next steps

- [React hooks](/guide/byoa/react-hooks) provide the same state as plain values.
- [Runs and permissions](/guide/byoa/runs) describes what a permission request must show.
