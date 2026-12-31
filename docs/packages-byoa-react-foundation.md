# packages-byoa-react foundation

## Scope

This contract owns the component `byoa-react` of [`byoa`](project-byoa.md): the npm package `@delino/byoa-react` at `packages/byoa-react/` (Apache-2.0).

## Runtime and Language

TypeScript and React 19. The package runs in each browser or webview that supports the CSS function `light-dark()`. It has no server rendering of agent state: before the connection opens, it renders the loading state.

## Users and Operators

- Application developers who give their users a choice of coding agents.
- The users of these applications.

## Interfaces and Contracts

### Provider

```tsx
<ByoaProvider transport={createTauriTransport()} openUrl={openUrl}>
  <AgentSetup value={agent} onValueChange={setAgent} />
</ByoaProvider>
```

- `ByoaProvider` opens one connection for its children and closes it when it unmounts. The application keeps the `transport` object between renders.
- `openUrl` opens a login page. The default is `window.open`, which does nothing in a Tauri window. The package calls it only with an `https` URL and only after a user action.
- `messages` replaces a part of the English text. `platform` selects the installation commands. `installCommand` is the command that installs `byoa`.
- `client` gives the name and version of the application for the log of `byoa`.

### Layers

An application can use any of the layers and combine them.

1. Hooks: `useAgents()`, `useLogin(agent)` and `useRun()` give state and actions with plain TypeScript values.
2. Unstyled components in the groups `Agent`, `Login`, `Setup` and `Run`. Each one renders one element, accepts `className` and `render`, and has a `data-state` attribute where a state exists. `render` is an element or a function that gets the properties. The properties of the application have priority. Its event handler runs first and can prevent the own action with `preventDefault()`.
3. Assembled components: `AgentSetup` and `RunView`.
4. Default styles in `@delino/byoa-react/styles.css`. The assembled components need them.

### AgentSetup

- It lists all agents. The user can select only an agent in the state `Ready`. The other rows show their next step in place, without a dialog.
- `AgentState` has one value for each user action: `NotInstalled` (installation command), `Incompatible` (update command), `LoggedOut` (login, or the login command of the agent), `LoggingIn` (login page and code), `Ready` and `Unknown`.
- When `byoa` is missing, incompatible or stopped, the component shows this problem in place of the list. "Check again" opens the connection again.
- The [application developer installs `byoa` and the agents](project-byoa.md#installation), so the installation commands are only a fallback for a missing program. The package itself never runs an installation, update or login command. It shows the command with a copy control. A copy control reports a copy only when it succeeded. When the copy fails, for example in an insecure context without the Clipboard API, the text stays visible for selection.
- The logout needs a confirmation, because it also affects other programs.
- If the user opens a setup guide or logout confirmation, it closes when the agent's state changes and stays closed until the user opens it again.
- The names of the agents are plain text. The package has no vendor logo.

### RunView and useRun

- `useRun()` controls one run at a time. `start` has no effect while a run is active. When the component unmounts, the hook cancels the run. A run without a connection opens a new one.
- The application continues a conversation with the `sessionId` of the earlier run. It owns the prompt field and the list of the conversations.
- `RunStatus` separates each end of a run: `Completed`, `Refused`, `LimitReached`, `Rejected`, `Cancelled` and `Failed`. `error` is set only for `Failed`.
- `RunView` shows the text, the reasoning in a closed section, the tool calls with their diffs, output and reported working directory, the open permission requests, the status and the control to stop. It warns when an execute call reports a directory outside the run directory, including when the path is omitted because it was too long.
- A permission request shows the command or the title, the reported working directory, all paths, the diffs and the reason. The default card keeps the line breaks and spaces in the reason, including the separation between requested access and the agent's explanation. It warns when an execute call reports a directory outside the run directory and says when the action was shortened.
- Directory text has control characters and direction-changing characters removed before it is rendered.
- The options of a permission request come from the agent. An answered or withdrawn request disappears.
- Paths in the working directory are relative.

### Application-managed runs

Applications with a remote session can use these unstyled parts without `ByoaProvider` or `useRun`. The application owns the connection and handles errors.

- `Run.PermissionOptions` displays the options of one request. It calls `onAnswer` with the selected option ID and blocks further choices until the returned promise settles. An application can pass `pendingOptionId` to keep all options disabled while an answer that it started elsewhere is outstanding. The application can supply a button with `renderButton`.
- `Run.CancelButton` shows its children as a button while the supplied `status` is active. It calls `onCancel` when pressed.
- `Run.Diff` displays unified diff lines as text. It accepts `lineClassName` for the spans and marks each one with `data-line`. An empty diff has no lines.

### Text

The components select their text from enum values such as `ErrorCode` and `AgentState`. They never show `Error.message` of the protocol.

### Accessibility

- The agents are native radio buttons, so the arrow keys select them.
- Each status is a live region. A new permission request changes the status and never moves the focus.
- When a control with the focus disappears, the focus moves to its row or to the run.
- The text contrast is at least 4.5:1, and the contrast of control borders and states is at least 3:1, in both color schemes. The signs `+` and `-` show the same information as the colors of a diff.
- The components work at a width of 320 px. Long commands and diffs scroll in their own box and can get the focus.

### Styles

- All rules are in the cascade layer `byoa`, so an unlayered rule of the application overrides them.
- The CSS variables `--byoa-color-*`, `--byoa-font`, `--byoa-font-mono` and `--byoa-radius` change the appearance. `--byoa-color-scheme` selects `light` or `dark`. The default follows the system.

## Storage

None. The application stores the selected agent and the session IDs.

## Security

- All text of an agent is untrusted. The package renders it as text and never as HTML. An application that gives `renderMessage` must sanitize the result.
- The package does not log messages, prompts or login data.

## Logging

None. The client gets each error through the hooks.

## Build and Test

- `pnpm exec turbo run build typecheck test --filter=@delino/byoa-react` checks the package. The tests use `FakeByoa`, a `byoa` in memory.
- `pnpm --filter @delino/byoa-react playground` starts a page with all states and an example run. It is not part of `pnpm dev`, because it needs no other service and no application uses it.
- Check a visual change in the playground in both color schemes at 390 px and 900 px.

## Dependencies and Integrations

- `@delino/byoa-protocol` and `@bufbuild/protobuf`. React is a peer dependency.
- The package does not depend on `delino-ui`, `@ui-sdk/core`, `@ui-sdk/react` or Tauri.
- The installation commands come from the official documentation of each agent.

## Change Triggers

- Add the name and the commands of a new agent in `src/agents.ts` in the same change as its enum value.
- Update the [project index](project-byoa.md) when a layer or a package boundary changes.
- Update the [protocol contract](protos-byoa-contract.md) in the same change as a message.

## References

- [project-byoa.md](project-byoa.md)
- [protos-byoa-contract.md](protos-byoa-contract.md)
- [crates-tauri-plugin-byoa-foundation.md](crates-tauri-plugin-byoa-foundation.md)
- [Repository defaults](repository-defaults.md)
- [Domain contract template](domain-template.md)
