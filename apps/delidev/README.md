# delidev

DeliDev is the desktop and mobile client for SandCrew, SandRun, OwnSand, SandFlow and Delino Accounts. On desktop, it also runs local coding agents through [BYOA](../../docs/project-byoa.md). Set `DELIDEV_LOGTO_ENDPOINT` and `DELIDEV_LOGTO_APP_ID` for [native sign-in](../../docs/apps-delidev-foundation.md#sign-in). Desktop builds run on the Chromium Embedded Framework (CEF); Android and iOS builds use the system webview.

```sh
pnpm --filter @apps/delidev tauri dev
pnpm --filter @apps/delidev tauri build
pnpm --filter @apps/delidev tauri android dev
pnpm --filter @apps/delidev tauri ios dev
```

Desktop commands also build the `byoa` sidecar, which needs Go.

Contract: [`docs/apps-delidev-foundation.md`](../../docs/apps-delidev-foundation.md).
