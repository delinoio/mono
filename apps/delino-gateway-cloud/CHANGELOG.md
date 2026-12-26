# @apps/delino-gateway-cloud

## 0.3.0

### Minor Changes

- 9d441a2: Offer the Accounts page and the review of large price changes in the Gateway Cloud console.

### Patch Changes

- 9d441a2: Show `Error` on Provider keys for a key whose latest attempt failed, and do not count it as active. A key in cooldown also shows the cause: too many requests, a rejected key or a used-up quota.
- Updated dependencies [9d441a2]
- Updated dependencies [9d441a2]
- Updated dependencies [9d441a2]
  - @apps/delino-gateway@0.4.0

## 0.2.2

### Patch Changes

- 11de8f5: Name the field that a management action rejects. The error details contain a message, the path of the field and a hint, for example for an unknown field or a route to a provider that does not exist. The CLI, the console and the Gateway Cloud console show them. The error codes do not change.
- Updated dependencies [11de8f5]
- Updated dependencies [11de8f5]
- Updated dependencies [b85f59b]
- Updated dependencies [5b3445b]
  - @delino/gateway-protos@0.3.0
  - @apps/delino-gateway@0.3.1

## 0.2.1

### Patch Changes

- Updated dependencies [4400eaa]
- Updated dependencies [857a7b0]
- Updated dependencies [abc556b]
  - @apps/delino-gateway@0.3.0
  - @delino/gateway-protos@0.2.0

## 0.2.0

### Minor Changes

- d6f837a: Add the Gateway Cloud web console. Sign in with a Delino account to manage hosted workspaces, provider keys, aliases, virtual keys, policies, usage and Hybrid installations.

### Patch Changes

- Updated dependencies [89fea0e]
  - @apps/delino-gateway@0.2.0
