# @apps/lino

## 0.2.6

### Patch Changes

- dd9b71e: Remove abandoned share staging directories that are at least 15 minutes old when Lino reads the share inbox.
- 94b897c: Allow Lino to remove OwnSand on Windows when Hyper-V is disabled.
- d3ce673: Add the Lino assistant runner profile atomically so setup preserves concurrent organization settings changes.
- 45d3a3e: Reopen the running Lino window instead of starting a second process when Lino is launched again on Windows.
- Updated dependencies [e61e86e]
- Updated dependencies [cdc13e8]
- Updated dependencies [7e24c2d]
- Updated dependencies [1bc50ae]
- Updated dependencies [26f0930]
- Updated dependencies [d3ce673]
- Updated dependencies [86e8c4c]
- Updated dependencies [98dae2e]
- Updated dependencies [40a5f81]
- Updated dependencies [94e8349]
- Updated dependencies [8771090]
- Updated dependencies [3c3e621]
  - delino-ui@0.0.14
  - @delino/ownsand-protos@0.5.3
  - @delino/sandcrew-protos@0.1.2
  - @delino/sandrun-protos@0.4.2
  - delino-i18n@0.2.1

## 0.2.5

### Patch Changes

- 58a6e19: Fix Korean politeness and wording in Accounts, Lino, and Gateway UI copy.
- 62887a7: Use sha2 0.11 in `native-session` to align direct SHA-2 dependencies across the Rust workspace.
- Updated dependencies [f3484e4]
- Updated dependencies [c304386]
- Updated dependencies [b252e72]
- Updated dependencies [fce5045]
- Updated dependencies [0127e51]
- Updated dependencies [424bbed]
- Updated dependencies [0ac4e51]
- Updated dependencies [2ce3358]
- Updated dependencies [b442c5e]
  - delino-ui@0.0.13
  - @delino/sandrun-protos@0.4.1
  - @delino/sandcrew-protos@0.1.1

## 0.2.4

### Patch Changes

- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12

## 0.2.3

### Patch Changes

- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11

## 0.2.2

### Patch Changes

- Updated dependencies [8142a9b]
- Updated dependencies [1d94d29]
  - delino-ui@0.0.10
  - @delino/ownsand-protos@0.5.2

## 0.2.1

### Patch Changes

- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.
- Updated dependencies [c2b47f0]
  - @delino/ownsand-protos@0.5.1

## 0.2.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- Updated dependencies [6b32813]
- Updated dependencies [5046ae2]
- Updated dependencies [832bdf5]
  - delino-i18n@0.2.0
  - @delino/ownsand-protos@0.5.0
  - @delino/sandcrew-protos@0.1.0
  - @delino/sandrun-protos@0.4.0

## 0.1.13

### Patch Changes

- cf3e352: Keep IME confirmation Enter keystrokes from submitting Chat messages in WebKit.
- 2364dd5: Apply memory edits to the latest saved record so that saving a draft preserves newer notes, inferences and related links that the user did not edit.
- fbc6d36: Fix sign-in restore, assistant requests, and the Chat, Tasks and Briefing views on older iOS and macOS system webviews. Preserve the interface theme, confirmation prompts and focus restoration on iOS 15.0–15.3.
- 406ed26: Update the Rust crates `zbus` (5.19.1 to 5.19.2, and 6.9.0 to 6.10.0) and `zvariant` (5.15.1 to 5.15.2) in DeliDev and Lino for Linux (RUSTSEC-2026-0740, RUSTSEC-2026-0741).
- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
- Updated dependencies [afed486]
- Updated dependencies [21ebf72]
- Updated dependencies [f1bf2ce]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9
  - @delino/sandcrew-protos@0.0.7
  - @delino/sandrun-protos@0.3.0

## 0.1.12

### Patch Changes

- b43c1dd: Keep Windows Android build failures from masking the original Tauri CLI diagnostic.
- 5c70e2d: Clear the saved OwnSand enrollment token when My computer or the tray detects a completed enrollment, or when Lino confirms removal. Unfinished enrollment can still retry with the saved token, even if an earlier status response arrives late.
- 7b41aa7: Keep the Lino desktop window on the bundled app origin. Debug development builds also allow the configured development server origin.
- 7c8ba15: Reword unclear text in Lino, DeliDev and the marketing site, and call an organization an organization in Lino.
- dafcf67: Select third-party Rust notices from all supported Tauri target option forms.
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
- Updated dependencies [f4f0bcf]
- Updated dependencies [c6f6154]
  - delino-ui@0.0.8
  - delino-i18n@0.1.9
  - @delino/sandcrew-protos@0.0.6
  - @delino/ownsand-protos@0.4.4

## 0.1.11

### Patch Changes

- 8082fae: Build an Android App Bundle for each Lino release and support signing and uploading it to the Google Play internal testing track when enabled.
- a632d19: Run Lino on Linux with desktop notifications and a native save dialog. Use Chat, Memories, Tasks and Briefing without setting up a computer.
  The AppImage build now checks the licenses for the binaries of each app separately.
- 71ee2d6: Use the product name and the polite form of address in the iPhone share sheet text in Korean, Spanish and German, and correct the computer setup text in several languages.
- 850f54e: Explain when Lino is receiving too many requests and how to retry while keeping pending drafts.
- 40e83a6: Restore the computer setup screen automatically when a background status check succeeds after a temporary failure.
- 729337b: Update the Rust crate `zbus` in Lino for Linux from 6.8.0 to 6.9.0 (RUSTSEC-2026-0724).
- c735beb: Sign in to DeliDev and Lino in your browser without a device code. The browser returns the result to the app.
- c01ee82: Update the Rust crate `zbus` in DeliDev and Lino for Linux from 5.19.0 to 5.19.1 (RUSTSEC-2026-0724).
- 8ceb6db: Include the WebView2 Rust bindings' MIT license in Windows packages.
- Updated dependencies [97e732f]
- Updated dependencies [e01e178]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [f61d39e]
- Updated dependencies [273cbba]
- Updated dependencies [4d1c0fb]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [369c1ae]
- Updated dependencies [ce14318]
- Updated dependencies [ac26e4d]
- Updated dependencies [921956e]
- Updated dependencies [4e149ff]
- Updated dependencies [268535e]
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - @delino/lino-protos@0.0.2
  - @delino/ownsand-protos@0.4.3
  - @delino/sandcrew-protos@0.0.5
  - @delino/sandrun-protos@0.2.3

## 0.1.10

### Patch Changes

- a69a328: Keep users signed in when DeliDev or Lino restarts on iOS and Android. DeliDev hides the workspace immediately on sign-out and lets users retry if the device cannot clear the saved session.

## 0.1.9

### Patch Changes

- 86c42c6: Fix TestFlight uploads and macOS release preparation when the deployment record wraps the Lino tag in backticks.

## 0.1.8

### Patch Changes

- Updated dependencies [a1601d9]
- Updated dependencies [4b0908c]
- Updated dependencies [b5c8378]
- Updated dependencies [605bf9a]
- Updated dependencies [6a23d44]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-i18n@0.1.7
  - delino-ui@0.0.6

## 0.1.7

### Patch Changes

- ddba003: Correct the computer setup and attachment text, point a too-long message to "Save only", and reword the phone share instructions.
- 160f087: Share links, text, photos and files from other iPhone apps to Lino. Open Lino to review the items and save them to Memories.

## 0.1.6

### Patch Changes

- 66329aa: Replace the old speech bubble on iOS and Android with the Lino logo used on desktop.

## 0.1.5

### Patch Changes

- fd9fdef: Fix automatic TestFlight uploads that stopped before signing the iOS build.

## 0.1.4

### Patch Changes

- d06b64b: Upload new iOS builds to TestFlight automatically when deployment tags a Lino release.

## 0.1.3

### Patch Changes

- 2dfa037: Choose the organization for OwnSand, SandRun and SandCrew when setting up execution, even when only one team is available. Keep existing execution settings and their linked device pools. Lino no longer creates separate organizations or shares an OwnSand API key.
- 7bf8a78: Name the app "Lino" in the sign-in message that the mobile builds also show,
  quote the chat-only mode by its button label in the Spanish, French, German
  and Portuguese notices, and use the app's Korean word for a memory on the
  phone share page.

## 0.1.2

### Patch Changes

- f208a36: Use one word each for memories, workspaces and computers in the Korean and Chinese text.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- 8bc7bb5: Redesign all Lino Desktop screens using `delino-ui` components and tokens, including Welcome and sign-in, the workspace shell, Chat, Master-Detail Memories, Tasks, Briefing, My computer setup and management, and Settings.
- 82cee5b: Use Lino on iOS and Android for chat, memories, tasks and briefings. OwnSand installation and computer setup remain available only on macOS and Windows.
- 1add82a: Replace all service logos with a unified Delino folded-ribbon vector logo system grounded in the finalized Delino brand mark across web favicons, desktop and mobile Tauri icons, Lino share PWA icons, Gateway console, and shared `delino-ui` brand and app-switcher components.
- Updated dependencies [db3ea64]
- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
  - @delino/ownsand-protos@0.4.2
  - @delino/sandrun-protos@0.2.2
  - delino-i18n@0.1.6
  - delino-ui@0.0.5

## 0.1.1

### Patch Changes

- 5ac486e: Prepare a signed and notarized Lino disk image for Apple silicon.
- 10f4320: Add the Lino Desktop assistant and device setup. Share the native license generator with DeliDev.
- Updated dependencies [d230657]
- Updated dependencies [81eca3a]
- Updated dependencies [acbbff1]
- Updated dependencies [c80ead8]
  - @delino/sandcrew-protos@0.0.4
  - @delino/lino-protos@0.0.1
  - delino-ui@0.0.4
  - @delino/ownsand-protos@0.4.1
