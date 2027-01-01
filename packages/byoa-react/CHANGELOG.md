# @delino/byoa-react

## 0.1.7

### Patch Changes

- ae61073: Keep the options of an outstanding SandCrew permission answer disabled across chat visits until the call settles, and let `Run.PermissionOptions` receive that pending option.
- @delino/byoa-protocol@0.1.7

## 0.1.6

### Patch Changes

- 1c6ef35: Show ACP execute tool working directories and warn when they are outside the run directory.
- ce62e4e: Show requested Codex access before the agent's reason so it stays visible when the reason is shortened. Decline requests with access descriptions over 32 KiB without prompting.

  Preserve the line break between requested access and the agent's reason in React permission cards.

- d61a5d6: Reword the help for `byoa status --json`. In the React components, the message for a login that is already in progress no longer says that another window is logging in.
- Updated dependencies [1c6ef35]
  - @delino/byoa-protocol@0.1.6

## 0.1.5

### Patch Changes

- 3ed46a9: Close agent details when the agent's state changes so a logout confirmation stays closed after signing in again.
- df096ae: The copy controls no longer throw in a page without the Clipboard API, for example in an insecure context. The text stays visible, so the user can select it.
- 2b4711b: Show file paths relative to the working directory in tool titles and permission requests when the working directory is the POSIX root (`/`).
- df096ae: `RunView` now shows the path and the accessible label of each diff relative to the working directory, in tool calls and permission requests.
- 600681b: `Run.Output` now accepts the `render` prop in its TypeScript type, like the other unstyled components.
- @delino/byoa-protocol@0.1.5

## 0.1.4

### Patch Changes

- 81d6742: Clarify the doc comments of the public components, hooks and provider properties.
- @delino/byoa-protocol@0.1.4

## 0.1.3

### Patch Changes

- b08e728: Link the package READMEs to the public BYOA guides.
- Updated dependencies [b08e728]
  - @delino/byoa-protocol@0.1.3

## 0.1.2

### Patch Changes

- f5aba16: Rewrite the messages for an empty agent list, a login in another window and shortened output so that they read naturally.
- @delino/byoa-protocol@0.1.2

## 0.1.1

### Patch Changes

- 48be7d4: Move the `byoa` command, the BYOA npm packages and the Tauri plugin to the repository directories for their kind. The names of the packages, the command, the crate and the release files stay the same.
- c27377f: Make the package descriptions and READMEs easier to read.
- 74e1e0e: Use BYOA React for permission choices, cancellation and tool diffs in SandCrew. Applications can now use these controls with a remote session.
- Updated dependencies [48be7d4]
- Updated dependencies [c27377f]
  - @delino/byoa-protocol@0.1.1

## 0.1.0

### Minor Changes

- 1a12423: Publish the BYOA packages for applications on npm: the protocol with its `Transport` interface, the transport for Tauri 3 and the React hooks and components.

### Patch Changes

- Updated dependencies [1a12423]
  - @delino/byoa-protocol@0.1.0
