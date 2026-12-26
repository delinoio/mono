# delidev

DeliDev is the desktop and mobile client for SandCrew, SandRun and OwnSand. Set `DELIDEV_LOGTO_ENDPOINT` and `DELIDEV_LOGTO_APP_ID` for [native sign-in](../../docs/apps-delidev-foundation.md#sign-in). Desktop builds run on the Chromium Embedded Framework (CEF); Android and iOS builds use the system webview.

```sh
pnpm --filter @apps/delidev tauri dev
pnpm --filter @apps/delidev tauri build
pnpm --filter @apps/delidev tauri android init
pnpm --filter @apps/delidev tauri ios init
```

Desktop commands also build the `byoa` sidecar, which needs Go.

Contract: [`docs/apps-delidev-foundation.md`](../../docs/apps-delidev-foundation.md).
