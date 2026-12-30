# @apps/gateway-cloud

## 0.4.1

### Patch Changes

- Updated dependencies [e79c506]
- Updated dependencies [cefd54f]
  - @apps/gateway@0.6.1

## 0.4.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 7611b3f: Open settings and switch products in the same organization without reloading Console or repeating the initial organization requests. Remove each product's styles when leaving it.
- Updated dependencies [6b32813]
  - delino-i18n@0.2.0
  - @apps/gateway@0.6.0

## 0.3.10

### Patch Changes

- Updated dependencies [c91dd5f]
- Updated dependencies [53d055a]
- Updated dependencies [504c205]
  - @apps/gateway@0.5.0
  - delino-i18n@0.1.10

## 0.3.9

### Patch Changes

- 15c5c6c: Validate Gateway installation names against the API's UTF-8 byte limit in the registration form.
- 8cf9de3: Mark partial list-price amounts and ratios on Accounts and show how many requests have no list price.
- 28b8bb8: Show missing held-event counts as unreported in installation details.
- b02c834: Treat an installation without a successful sync as not connected.
- 6a13dc8: Render the full Gateway Cloud warm wave in the hosted console and Gateway favicon.
- Updated dependencies [cb9e15b]
- Updated dependencies [68b2ed1]
- Updated dependencies [941927b]
- Updated dependencies [857bce0]
- Updated dependencies [742f3ab]
- Updated dependencies [ab5d3a5]
- Updated dependencies [8cf9de3]
- Updated dependencies [30f0e60]
- Updated dependencies [c364505]
- Updated dependencies [a6d0518]
- Updated dependencies [30459f3]
- Updated dependencies [dda8897]
- Updated dependencies [51ae404]
- Updated dependencies [9b2ab36]
- Updated dependencies [4c4b8c8]
- Updated dependencies [d7339db]
- Updated dependencies [6a13dc8]
- Updated dependencies [29e95df]
  - @apps/gateway@0.4.8
  - delino-i18n@0.1.9

## 0.3.8

### Patch Changes

- e01e178: Keep the Console session and the open workspace when the translation of OwnSand, SandRun, SandCrew or Gateway Cloud fails to load. The product keeps its current language and shows a message with a retry action.
- 02ed7ee: Reject an API or sign-in origin setting that has a control character in its authority, as the SandRun console already does. Before, a trailing control character could hide an empty port.
- fa95f0b: Show the year and UTC time on each Gateway Cloud installation usage row so repeated local hours and matching hours in different years are distinguishable.
- 0be452d: Explain the 128 UTF-8 byte limit of a Gateway installation name in the registration dialog instead of failing with a generic error.
- 3c66f44: Show the newest known Gateway installation report in Details during loading, after a failed refresh, and when a detail response contains an older report.
- f1a428e: Keep large Gateway installation policies publishable as loaded when editor formatting would exceed the 2 MiB limit.
- 8205e74: Disable editing and confirmation during Hybrid policy publication. Keep the draft available for editing and retry when publication fails or the policy service is unavailable.
- 13a6037: Reload the installation policy whenever Publish policy opens and use the loaded revision for publication. Keep a rejected draft available in the current editor.
- c937aea: Show when Gateway Cloud is refreshing the installation list. Keep the last successful update time until the list arrives, and mark retained results stale when the refresh fails.
- f61d39e: Keep the language that you chose last. A product translation that finishes loading late no longer overwrites a newer language choice that you made in another tab.
- 0fe1b95: Keep the Gateway operation dialog open while a change is pending so users can see the outcome and copy one-time tokens.
- Updated dependencies [e01e178]
- Updated dependencies [02ed7ee]
- Updated dependencies [3ba80e8]
- Updated dependencies [9387c00]
- Updated dependencies [fd50dda]
- Updated dependencies [49d605f]
- Updated dependencies [08f490e]
- Updated dependencies [301420b]
- Updated dependencies [f2da867]
- Updated dependencies [a502e64]
- Updated dependencies [7867c74]
- Updated dependencies [335da64]
- Updated dependencies [aea1965]
- Updated dependencies [ab4da7f]
- Updated dependencies [b89ff73]
- Updated dependencies [c937aea]
- Updated dependencies [1737f70]
- Updated dependencies [e98ad1a]
- Updated dependencies [122f2e7]
- Updated dependencies [0e0ce20]
- Updated dependencies [0df4b6f]
- Updated dependencies [82f4439]
- Updated dependencies [f7bd1f5]
- Updated dependencies [2b8f26d]
- Updated dependencies [347a575]
- Updated dependencies [019a110]
- Updated dependencies [7867c74]
- Updated dependencies [6995b93]
- Updated dependencies [694cf16]
- Updated dependencies [d1ca707]
- Updated dependencies [694cf16]
- Updated dependencies [e5db1ce]
- Updated dependencies [21c7c3f]
- Updated dependencies [a0a3543]
- Updated dependencies [ab4456a]
- Updated dependencies [be9a91b]
- Updated dependencies [0e0ce20]
- Updated dependencies [7867c74]
- Updated dependencies [f777c73]
- Updated dependencies [3de8a85]
- Updated dependencies [d59f073]
- Updated dependencies [881232a]
- Updated dependencies [fcad646]
- Updated dependencies [a00a9ce]
- Updated dependencies [019a110]
- Updated dependencies [75eb004]
- Updated dependencies [12d16f2]
- Updated dependencies [b148f9e]
- Updated dependencies [e98ad1a]
- Updated dependencies [b824595]
- Updated dependencies [b824595]
- Updated dependencies [8483053]
- Updated dependencies [b79918a]
- Updated dependencies [7d3fc61]
- Updated dependencies [5b0b9c5]
- Updated dependencies [e98ad1a]
- Updated dependencies [f61d39e]
- Updated dependencies [4d1c0fb]
- Updated dependencies [5b25099]
- Updated dependencies [0fe1b95]
- Updated dependencies [5b25099]
- Updated dependencies [5b25099]
- Updated dependencies [e8a98d8]
- Updated dependencies [60639a7]
  - delino-i18n@0.1.8
  - delino-auth@0.0.5
  - @apps/gateway@0.4.7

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
