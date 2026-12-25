# @delino/byoa-react

React hooks and components for [BYOA by Delino](https://github.com/delinoio/mono/tree/main/oss/byoa). BYOA ("Bring Your Own Agent") lets an application run a coding agent with the login of its user.

```sh
npm install @delino/byoa-react @delino/byoa-tauri
```

```tsx
import { AgentSetup, ByoaProvider } from "@delino/byoa-react";
import "@delino/byoa-react/styles.css";
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();

<ByoaProvider transport={transport} openUrl={openUrl}>
  <AgentSetup value={agent} onValueChange={setAgent} />
</ByoaProvider>;
```

`openUrl` is a function of your application that opens a page in the browser. The [React contract](https://github.com/delinoio/mono/blob/main/docs/packages-byoa-react-foundation.md) describes the hooks, the components and the styles.

License: Apache-2.0.
