# @apps/sandflow

## 0.1.3

### Patch Changes

- 568bac1: Scope SandFlow console CSS under `.sandflow-root`, move the workflow library into `AppSidebar` inside `AppShell`, replace mobile run carousels with a run selector `<select>` at `<= 900px`, replace native confirm dialogs with `AlertDialog`, suppress mobile/touch `autoFocus`, and improve code block horizontal scrolling, step summary alignment, and inline validation layouts.

## 0.1.2

### Patch Changes

- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - delino-auth@0.0.4

## 0.1.1

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- d20cdd7: Author and monitor durable TypeScript and goal workflows, recover failed steps and manage workflow memory.
- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.
- Updated dependencies [81eca3a]
- Updated dependencies [d20cdd7]
- Updated dependencies [d94298e]
  - delino-ui@0.0.4
  - @delino/sandflow-protos@0.0.1
  - delino-auth@0.0.3
