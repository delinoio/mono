# @apps/gateway-cloud

## 0.3.7

### Patch Changes

- Updated dependencies [32b9a8a]
  - @apps/gateway@0.4.6

## 0.3.6

### Patch Changes

- 5b1ea98: Keep the saved page and tab when the user retries sign-in after a failed callback.
- 97d642e: Fix mobile and tablet layouts for Gateway and embedded Gateway Cloud: remove the duplicate sticky top bar when embedded in Delino Console, bridge the grouped slide-in mobile navigation drawer with the host top bar, scope `console.css` rules to Gateway shells, and adapt installation tables, secrets, and forms for narrow viewports.
- Updated dependencies [a1601d9]
- Updated dependencies [fd9af7c]
- Updated dependencies [4b0908c]
- Updated dependencies [97d642e]
- Updated dependencies [605bf9a]
- Updated dependencies [7b410c9]
- Updated dependencies [6a23d44]
  - delino-i18n@0.1.7
  - @apps/gateway@0.4.5

## 0.3.5

### Patch Changes

- Updated dependencies [1c03f5e]
- Updated dependencies [1c03f5e]
  - @apps/gateway@0.4.4

## 0.3.4

### Patch Changes

- Updated dependencies [237b8c5]
- Updated dependencies [6caa80f]
- Updated dependencies [bd4edd2]
- Updated dependencies [bd4edd2]
- Updated dependencies [bd4edd2]
- Updated dependencies [bd4edd2]
- Updated dependencies [bd4edd2]
- Updated dependencies [bafa26b]
- Updated dependencies [d91e9e7]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [d91e9e7]
- Updated dependencies [bafa26b]
- Updated dependencies [42d517e]
- Updated dependencies [6781317]
- Updated dependencies [bafa26b]
- Updated dependencies [d91e9e7]
- Updated dependencies [c7eaf19]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
- Updated dependencies [d91e9e7]
- Updated dependencies [6781317]
- Updated dependencies [c7eaf19]
- Updated dependencies [bafa26b]
- Updated dependencies [721a5fd]
- Updated dependencies [c7eaf19]
  - @apps/gateway@0.4.3
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - delino-auth@0.0.4

## 0.3.3

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.
- Updated dependencies [81eca3a]
- Updated dependencies [d94298e]
  - @apps/gateway@0.4.2
  - delino-ui@0.0.4
  - delino-auth@0.0.3

## 0.3.2

### Patch Changes

- c2a81b3: Share the access token refresh failure handling of the web consoles through `delino-auth`. No behavior changes.
- Updated dependencies [c2a81b3]
  - delino-auth@0.0.2

## 0.3.1

### Patch Changes

- d25d327: Show a lease as expired when the browser timer for its expiry fires early.
- 50078e8: On the Policies page, show only the policy of the selected virtual key when you change the selection quickly.
- c42fb87: Make the console text easier to read in every language.
- 88e03b8: Refresh the revision history on the Configuration page after you apply a configuration or roll back.
- e534c57: Show only the error when the console cannot load the revision history or your sessions, not a message that none exist.
- b86d038: Show the console in Korean, Japanese, Simplified Chinese, Spanish, French, German or Brazilian Portuguese. The console starts in the language of the browser. Select another language in the top bar.
- Updated dependencies [8f9ada9]
- Updated dependencies [350f74d]
- Updated dependencies [f146801]
- Updated dependencies [52f0aab]
- Updated dependencies [a5d347b]
- Updated dependencies [8b0d814]
- Updated dependencies [1743a24]
- Updated dependencies [20ff96b]
- Updated dependencies [0954341]
- Updated dependencies [e6885d5]
- Updated dependencies [50078e8]
- Updated dependencies [cc8825f]
- Updated dependencies [c42fb87]
- Updated dependencies [f28f1a9]
- Updated dependencies [88e03b8]
- Updated dependencies [6e38963]
- Updated dependencies [43f3814]
- Updated dependencies [e534c57]
- Updated dependencies [f323b2f]
  - @apps/gateway@0.4.1
  - delino-i18n@0.1.5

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
