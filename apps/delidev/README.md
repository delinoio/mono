# delidev

DeliDev desktop and mobile app. Desktop builds run on the Chromium Embedded Framework (CEF); Android and iOS builds use the system webview.

```sh
pnpm --filter @apps/delidev tauri dev
pnpm --filter @apps/delidev tauri build
pnpm --filter @apps/delidev tauri android init
pnpm --filter @apps/delidev tauri ios init
```

Desktop commands also build the `byoa` sidecar, which needs Go.

Contract: [`docs/apps-delidev-foundation.md`](../../docs/apps-delidev-foundation.md).
