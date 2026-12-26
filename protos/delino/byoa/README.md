# @delino/byoa-protocol

Message types and the `Transport` interface for [BYOA by Delino](https://github.com/delinoio/mono/tree/main/cmds/byoa). BYOA ("Bring Your Own Agent") lets an application run a coding agent with its user's login.

Most applications use this package through `@delino/byoa-react` and `@delino/byoa-tauri`. Use it directly to write your own transport or client.

```ts
import { AgentStatusSchema } from "@delino/byoa-protocol/v1/agent_pb";
import type { Transport } from "@delino/byoa-protocol/transport";
```

The [protocol contract](https://github.com/delinoio/mono/blob/main/docs/protos-byoa-contract.md) describes the messages and their order.

License: Apache-2.0.
