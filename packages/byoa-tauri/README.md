# @delino/byoa-tauri

Connects a Tauri 3 application to the `byoa` command of [BYOA by Delino](https://github.com/delinoio/mono/tree/main/cmds/byoa). BYOA ("Bring Your Own Agent") lets an application run a coding agent with its user's login.

```ts
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();
```

The application also needs the Rust plugin `tauri-plugin-byoa` and the permission `byoa:default`. The [Tauri contract](https://github.com/delinoio/mono/blob/main/docs/crates-tauri-plugin-byoa-foundation.md) describes both. Pass the transport to `ByoaProvider` from `@delino/byoa-react`.

License: Apache-2.0.
