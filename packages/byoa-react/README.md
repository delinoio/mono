# @delino/byoa-react

React hooks and components for [BYOA by Delino](https://github.com/delinoio/mono/tree/main/cmds/byoa). BYOA ("Bring Your Own Agent") lets an application run a coding agent with its user's login.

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

`openUrl` is a function in your application that opens a page in the browser. The guides describe the [components](https://docs.delino.io/guide/byoa/react-components), the [hooks](https://docs.delino.io/guide/byoa/react-hooks) and the [styles and text](https://docs.delino.io/guide/byoa/customization).

To report an issue, email [support@delino.io](mailto:support@delino.io).

License: Apache-2.0.
