# @apps/sandcrew

## 0.2.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 7611b3f: Open settings and switch products in the same organization without reloading Console or repeating the initial organization requests. Remove each product's styles when leaving it.
- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
- Updated dependencies [6b32813]
- Updated dependencies [832bdf5]
  - delino-i18n@0.2.0
  - @delino/sandcrew-protos@0.1.0

## 0.1.13

### Patch Changes

- 904a034: Move Console organization pages to `/orgs/{slug}/`. Update bookmarks and shared links to include `/orgs`. Top-level slug links no longer open an organization.
- 8d66ab4: Start a new session for any bridge older than protocol 1.3. Every permission mode now requires authenticated approval inputs. Use the unsigned exit status for agent exits and specify the type of each agent configuration option.
- eda127f: Require a tab to claim a SandCrew notification before it opens a chat. Ignore stored push languages without a generation.
- cc3e1b9: SandCrew excludes organization Codex sign-in files from credential lists and bridge starts. Save a personal sign-in file or set a shared API key before starting a new session.
- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
- Updated dependencies [afed486]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9
  - @delino/sandcrew-protos@0.0.7

## 0.1.12

### Patch Changes

- 955978f: Keep product navigation and recovery links available on unknown mounted routes.
- Updated dependencies [2453a60]
- Updated dependencies [1c6ef35]
- Updated dependencies [68b2ed1]
- Updated dependencies [ce62e4e]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
- Updated dependencies [f4f0bcf]
- Updated dependencies [d61a5d6]
  - delino-ui@0.0.8
  - @delino/byoa-react@0.1.6
  - delino-i18n@0.1.9
  - @delino/sandcrew-protos@0.0.6

## 0.1.11

### Patch Changes

- 97e732f: Close the mobile navigation menu when you use browser Back or Forward, so that you can see and use the restored page.
- e01e178: Keep the Console session and the open workspace when the translation of OwnSand, SandRun, SandCrew or Gateway Cloud fails to load. The product keeps its current language and shows a message with a retry action.
- 02ed7ee: Reject an API or sign-in origin setting that has a control character in its authority, as the SandRun console already does. Before, a trailing control character could hide an empty port.
- ae92256: Reject number field text with misplaced digit group separators, such as "1,2,3" or "12,5" in English, instead of reading it as 123 or 125. The field keeps the text and shows its error.
- f61d39e: Keep the language that you chose last. A product translation that finishes loading late no longer overwrites a newer language choice that you made in another tab.
- 84d497c: Keep the mobile navigation menu closed after you widen the window to the desktop layout and return to the compact width. Before, the menu opened again and took focus.
- 517888d: Keep the message ID of every SandCrew message whose send failed, so retrying an earlier message after another failed send does not deliver the same prompt to the agent twice.
- ff922a1: Keep a newer SandCrew session state when a retried message returns the stored first result, so a running chat no longer reverts to "Resume queued" and keeps its Stop button.
- 3a721e9: Remove unused SandCrew and SandRun style rules that changed the spacing of filters, actions and labels on pages of other products.
- f9393d5: Keep the keyboard focus on the restored SandCrew page after browser Back or Forward, so that Enter no longer leaves it again.
- 69ec971: Close the permission requests that a restarted bridge left open, so the transcript shows them as cancelled instead of offering buttons the API rejects.
- 69ec971: Scope tool call IDs to one bridge process, so a tool call that reuses an ID after a bridge restart no longer overwrites the earlier tool call or inherits its output.
- 3c3b996: Show the live update status and its retry action at the end of the chat transcript so a reader who follows new messages of a long chat sees when updates stop.
- 8ae6e6e: Say in the SandCrew vendor credential dialog title whether it changes your own credential or the organization credential.
- 8ae6e6e: Mark the SandCrew Codex `auth.json` file input as invalid and tie it to the displayed file error.
- ae92256: Read and format the pause delay and retention fields of the SandCrew organization settings in the selected language, also after a language switch. A German "1.200" is now 1200 minutes, not 1.
- 926999f: Move the keyboard focus to the destination page heading after an in-console navigation in SandCrew.
- 1625cd4: Keep the unsent chat message as the first message of the new session when the session ends, instead of discarding it.
- 53f011a: Keep your new SandCrew session draft, including the agent and other choices, when you leave the form to add a credential or a session secret and then return.
- a442591: Keep the restart panel of a long ended chat in view when the chat follows the end of the transcript, so that the focused first message stays visible.
- 8e10fdb: Lock the first message of a restart while the request is pending, so that an edit is not accepted and then discarded when the new session opens.
- 0ae33e4: Keep a runner profile that another admin allowed when you refresh Organization Settings with unsaved changes to the allowed runner profiles, so that saving no longer removes it.
- 98f6404: Read the session again when its live updates report that it no longer exists, so that the chat shows the not-found notice instead of permission, Stop and Send actions for a missing session.
- b57baef: Keep the browser history and scroll position when you click a SandCrew notification for the chat that the Console tab already shows.
- 6b4076f: Return to the organization picker from the SandCrew New session page when you lost access to the organization, also when no runner profile can be selected or the runner profiles do not load.
- 806ef52: Show only the permission choices that the SandCrew API can accept. Choices beyond the first 100, and choices with an empty or an over-500-byte ID, no longer appear as enabled buttons that always fail.
- 3c88231: The "Add one in your settings" link under Session secrets on the SandCrew New session page now opens the Session secrets category of Settings.
- fb7c298: Show the accepted answer of a permission request and offer no further choice for it until the agent continues, instead of enabling the other choices again after a queued answer, which the API rejects.
- 5ddec56: Guide SandCrew users to add a personal Codex sign-in file and let organization managers delete legacy files or replace them with an API key.
- 3463a8d: Translate the SandCrew settings, notification and paused-session option descriptions from their current English text in Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese.
- 8ac92f7: Show the selected settings category when a SandCrew settings link opens on a narrow screen.
- 926999f: Stop adding a history entry when a SandCrew link opens the URL that is already shown, so Back returns to the preceding page.
- c556fd6: Skip automatic text-field focus in SandCrew dialogs on compact viewports and coarse pointers, so opening the credential and session secret forms does not raise the soft keyboard.
- 69b4c69: Leave no stream idle timer behind when a hidden page or a closed chat ends a stream while the console waits to connect again.
- c2b0b23: Underline links in running text at rest so they do not rely on color alone.
- Updated dependencies [3ed46a9]
- Updated dependencies [df096ae]
- Updated dependencies [2b4711b]
- Updated dependencies [df096ae]
- Updated dependencies [600681b]
- Updated dependencies [97e732f]
- Updated dependencies [e01e178]
- Updated dependencies [02ed7ee]
- Updated dependencies [3ba80e8]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [f61d39e]
- Updated dependencies [273cbba]
- Updated dependencies [4d1c0fb]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [ce14318]
- Updated dependencies [4e149ff]
  - @delino/byoa-react@0.1.5
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - delino-auth@0.0.5
  - @delino/sandcrew-protos@0.0.5

## 0.1.10

### Patch Changes

- e512024: Improve the mobile layout and chat experience in SandCrew: isolate link styles from `.dui-button`, remove nested `100vh` shell height when embedded, wrap list rows up to 900 px, guard grid columns and settings tabs on narrow screens, collapse the mobile chat header into a single-line context bar with an actions menu, suppress mobile `autoFocus`, follow `visualViewport` height in transcripts, cap mobile code and diff block heights, and enlarge permission button touch targets.
- 6a23d44: Add `useLatestTranslate` to `delino-i18n/react` and use it in the OwnSand, SandCrew and SandRun console modules instead of three local copies. The pages behave as before.
- Updated dependencies [a1601d9]
- Updated dependencies [4b0908c]
- Updated dependencies [b5c8378]
- Updated dependencies [605bf9a]
- Updated dependencies [6a23d44]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-i18n@0.1.7
  - delino-ui@0.0.6

## 0.1.9

### Patch Changes

- Updated dependencies [81d6742]
  - @delino/byoa-react@0.1.4

## 0.1.8

### Patch Changes

- Updated dependencies [b08e728]
- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
  - @delino/byoa-react@0.1.3
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - delino-auth@0.0.4

## 0.1.7

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- c80ead8: Allow trusted services to start scoped sessions for one user and enforce read-only sessions from the first turn.
- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.
- Updated dependencies [d230657]
- Updated dependencies [81eca3a]
- Updated dependencies [f5aba16]
- Updated dependencies [c80ead8]
- Updated dependencies [d94298e]
  - @delino/sandcrew-protos@0.0.4
  - delino-ui@0.0.4
  - @delino/byoa-react@0.1.2
  - delino-auth@0.0.3

## 0.1.6

### Patch Changes

- b9e374e: Address users formally ("您") in the Simplified Chinese consoles and app.
- 570a6bb: Address users formally ("usted") in the Spanish consoles, app and website.
- c2a81b3: Share the access token refresh failure handling of the web consoles through `delino-auth`. No behavior changes.
- Updated dependencies [c2a81b3]
  - delino-auth@0.0.2

## 0.1.5

### Patch Changes

- 35aa4a0: Make the SandCrew console text easier to read in every language.
- 74e1e0e: Use BYOA React for permission choices, cancellation and tool diffs in SandCrew. Applications can now use these controls with a remote session.
- 2081a4f: Address users formally ("Sie") in the German console.
- 6d7abd0: Adding a session secret no longer replaces an existing secret with the same name when the settings page shows an older list. The console now reports that the name is in use.
- Updated dependencies [48be7d4]
- Updated dependencies [f146801]
- Updated dependencies [52f0aab]
- Updated dependencies [a5d347b]
- Updated dependencies [8b0d814]
- Updated dependencies [1743a24]
- Updated dependencies [20ff96b]
- Updated dependencies [0954341]
- Updated dependencies [e6885d5]
- Updated dependencies [f28f1a9]
- Updated dependencies [c27377f]
- Updated dependencies [74e1e0e]
- Updated dependencies [6d7abd0]
  - @delino/byoa-react@0.1.1
  - delino-i18n@0.1.5
  - @delino/sandcrew-protos@0.0.3

## 0.1.4

### Patch Changes

- 2c229e5: Keep a notification click from opening the chat in two console tabs, or in a tab and an extra window, when the first tab navigates but confirms late.

## 0.1.3

### Patch Changes

- 2177e97: Show only the guest OS restriction for the Windows runner profile in the mock API, because SandRun gives every dev session profile outbound networking.
- 17792a9: Keep the Web Push language preference following explicit language selections when the stored selection generation is at `Number.MAX_SAFE_INTEGER`. The shared `delino-i18n` runtime now keeps generations at that limit instead of storing an unsafe value that it reads back as `0`, which made the push worker skip every later selection.
- 0afdc9b: Keep the Stop button of a running turn when the bridge reports an agent activity that the console does not know, such as one that a newer protocol minor adds. The console now leaves the last known activity in effect and ignores only the unknown value.
- 0cfb8ab: Keep the retry identity of an unconfirmed permission answer when the user leaves and returns to the session chat, so a retry of the same choice replays the first result.
- Updated dependencies [0b61a62]
  - delino-i18n@0.1.4

## 0.1.2

### Patch Changes

- Updated dependencies [340de9e]
- Updated dependencies [a1e9348]
  - delino-i18n@0.1.3

## 0.1.1

### Patch Changes

- f185d1d: Clarify the paused-session retention notice in every language. It now says that SandCrew deletes the sandbox at the deadline unless the session resumes, and that the session then ends while its owner can still read the transcript.
- e7ecc41: Keep following the end of the chat transcript when a delayed Markdown image grows the content, and keep the position of a reader who scrolled away.
- b169996: Stop showing "Line endings changed" on a large tool diff only because a line moved. A line that stays in place and switches between LF and CRLF still shows the notice.
- 2c2cd4c: Keep the Show more retry of the session list when the tab regains focus or a resumed live stream reloads the list.
- 27e4519: Keep footnotes with look-alike labels from linking to each other in console messages.
- 3f99754: Keep the latest selected notification language when the preference writes of two tabs overlap, also when both selections get the same generation.
- 8b35530: Keep a message draft that is entered while an earlier send is pending, even when it repeats the sent text. A successful send now clears the message field only if it was not edited after sending.
- a21771a: After a notification click fails to open a chat in one console tab, try the tab that answered next.
- 530863f: Keep the Show more and refresh retry in the session list when a live update changes a loaded session.
- d70407b: Keep the session and offer a retry when the identity provider answers a token
  refresh with a JSON 429 or 5xx response. Before, the console asked the user to
  sign in again.
- 6ab08ef: Keep the focus and the scroll position of a user who reads the transcript when a live session ends. The restart form takes focus only when the session is opened already ended or when the composer that held the focus is removed.
- d57101f: Update the notification opt-in and blocked notice in User Settings when the user changes the browser notification permission while the page is open.
- 1b021b6: Reject a locale registry that omits its source language when Rsbuild builds or serves the push worker, so the worker cannot ship without its fallback notification catalog.
- 2845943: Reject an unspecified or unknown vendor in the mock `GetAgentOptions` with `invalid_argument`, like the control plane. A supported vendor still returns its advertised options, or empty lists when it advertised none.
- 20976c5: Show the line-ending notice in the tool diff of a large edit when a repeated block of lines shifts by one row and one of its matching lines switches between LF and CRLF.
- 4c203c4: Show a settings read error with a retry, instead of crashing, when an Organization Settings reply has no settings.
- 63a02f3: Send a `client_request_id` with a new session and with a restart from a transcript, and keep it when you retry the same request, so that the service can recognize the retry.
- 3b0dec7: In the mock API, finish a pause before the automatic resume for a message or permission answer that arrives while the session is pausing.
- 2f9f505: Show a load error with a retry when the stored transcript history cursor stops advancing, instead of treating the partial history as complete.
- 5dcec5c: Show a loading status instead of a blank page while the console restores the sign-in session.
- 9953f30: Keep the organization side navigation below the top bar when the bar wraps onto a second row.
- b3caf57: Show the localized unknown label for an input rejection reason that the console does not know or that is unspecified.
- 0b10858: Seed a session in each of the ten session states in the SandCrew mock owner organization.
- 99ca199: Seed the `agent_ready`, `input_rejected` and `agent_exited` events in the mock transcript of the active session, so that it holds every transcript event kind that the console supports.
- a61fcc8: Show the sign-in recovery page on the callback when the browser denies reading the Logto sign-in session from session storage, instead of replacing the callback address with the organization picker.
- e630c24: Show the unknown label for a permission response with an unspecified or unknown outcome.
- Updated dependencies [803b324]
- Updated dependencies [8104671]
- Updated dependencies [b966cba]
- Updated dependencies [0fc7b05]
- Updated dependencies [8fb89e6]
- Updated dependencies [4a0e3ee]
- Updated dependencies [ef9f7e9]
- Updated dependencies [bbac424]
- Updated dependencies [1dc9c1f]
- Updated dependencies [eebcd71]
- Updated dependencies [8e291da]
- Updated dependencies [7b666b0]
- Updated dependencies [81a5af6]
- Updated dependencies [eccaed2]
- Updated dependencies [ef53dc7]
- Updated dependencies [2840c38]
- Updated dependencies [7d8c30c]
- Updated dependencies [dc4ffe7]
- Updated dependencies [ae1a0a4]
- Updated dependencies [eebcd71]
- Updated dependencies [bf3a385]
- Updated dependencies [3f99754]
- Updated dependencies [33b9567]
- Updated dependencies [1196e1b]
- Updated dependencies [ab1741b]
- Updated dependencies [0869d1c]
- Updated dependencies [a825667]
- Updated dependencies [93a660a]
- Updated dependencies [cbd412f]
- Updated dependencies [cbd412f]
- Updated dependencies [49558bf]
- Updated dependencies [a171b4f]
- Updated dependencies [497093e]
- Updated dependencies [5acaaed]
- Updated dependencies [d353370]
- Updated dependencies [8ea7e99]
- Updated dependencies [de2fdf7]
- Updated dependencies [0d1e364]
- Updated dependencies [967ce1f]
- Updated dependencies [4985a07]
- Updated dependencies [5c24a31]
- Updated dependencies [5c24a31]
- Updated dependencies [ae1a0a4]
- Updated dependencies [ed0cdf7]
- Updated dependencies [b97298f]
- Updated dependencies [760806a]
- Updated dependencies [63a02f3]
- Updated dependencies [1f28367]
- Updated dependencies [9ccfe1f]
- Updated dependencies [8260c0c]
- Updated dependencies [fa4e462]
- Updated dependencies [fbefee0]
  - delino-i18n@0.1.2
  - delino-ui@0.0.3
  - @delino/sandcrew-protos@0.0.2

## 0.1.0

### Minor Changes

- 7639947: Redesign the SandCrew console with the unified Delino Suite shell, grouped navigation, session KPI cards, structured new-session form, and tabbed user settings.

### Patch Changes

- 1389c03: Start Logto sign-in automatically when someone opens the app without a session. Keep manual retry and stay signed out after explicit sign-out.

## 0.0.2

### Patch Changes

- 9498c14: Honor an empty mode snapshot from the agent in the session options dialog. The dialog now hides the mode picker after the agent clears its modes, and the session metadata supplies the modes only before the first mode event.
- 4f6f13a: Keep the persistence write of the applied language when a later language selection fails to load its catalog.
- d09790e: Keep the latest language selection of any tab in the push notification language when queued writes overlap.
- 49e486e: Keep a Markdown footnote or its return link below the sticky top bar when the browser scrolls it into view, at every width and language.
- aee2e97: Keep the signed-in session and loaded data during a transient access token refresh failure, and retry the request instead of showing the ended-session notice.
- d2602e4: Keep the pending sign-in destination when a notification click reaches a tab that shows the sign-in callback: that tab declines the open-chat offer so the service worker uses another tab or opens a new window.
- bec5671: Show the success toast of an organization settings save or a notification opt-in in the language selected at completion, also after the user left the settings page.
- 373f06f: Reconnect the session list and chat watches when no frame or keepalive arrives for 60 seconds.
- 2eb03c0: Reject a Codex `auth.json` upload that starts with a UTF-8 byte order mark. The file is now decoded without dropping the mark, so the console shows its not-valid-JSON error for the file.
- 304d277: Reload the session list after a session is created or restarted while its first load is still pending.
- 75df4cb: Tell users that they can send a message while a session is pausing. The pausing banner now says that the session resumes after the pause completes, in every language.
- 59df751: State the ASCII letter and digit ranges, the length and the first-character rule in the session secret name error in English, German, Spanish, French, Brazilian Portuguese and Simplified Chinese.
- f5e2b81: Show only the feedback of the latest mode or model change in the session options dialog, and clear it when the dialog closes.
- 5b46fb6: Give every Markdown footnote reference in a chat message its own element ID, so a return link no longer jumps to the wrong reference when one footnote label ends in a number that another label's repeated reference also produces.
- 493a4ba: Make the missing-credential warning on the New session page vendor-neutral: it now tells users to add a credential instead of an API key or a token, which misled for OpenAI Codex, and the warning is updated in every language.
- 2eb03c0: Disable Add secret until the first complete secret list exists, so the duplicate-name check always runs and a new secret can no longer replace an existing one with the same name.
- 165b3f8: Defer reading the locale registry until a build or development server needs it, so that preview serves an earlier build without it.
- 0481850: Report a changed line ending on repeated lines when a large tool call diff has a different number of old and new lines.
- 7acc772: Disable the fields of a dialog form while its save is pending, so an edit made after the submit is no longer cleared when the earlier save succeeds.
- baf6122: Keep the latest explicit language selection as the language of push notifications when tabs write it out of order.
- c9c8924: Keep the stored organization cleared when a cached `not_found` error returns the console to the organization picker on remount, instead of saving the lost organization again.
- 5cbd5c9: Keep the "Show more" page request of the session list when a change refreshes the list while the browser is offline.
- 3fa37dd: Keep the current mode, model and permission controls in the session options dialog while the transcript history is partial or failed to load.
- 6575bae: Show a failed chat action in the language selected when it fails, not the language that was active when the action started.
- afc5f64: Make a notification click find a responsive console tab within one shared 1.5-second budget instead of waiting for each silent tab in turn, and require the chosen tab to confirm that it navigated, so a tab that closes after it answered ready no longer leaves the click without a chat.
- ab78d0e: Remove the Plan card from the chat when the agent sends an empty plan to clear it.
- 9f8798c: Keep a newer session update when an older resume, mode or option reply arrives late, and stop a stale session lookup from overwriting a resume reply.
- 4bd4774: Settle sign-in from the attempt's own result, so a failed token request no longer marks a successful sign-in as failed and every failed sign-in shows the notice, even when the SDK reports the same error again.
- cd1ccc2: Wrap the top bar at every width, so German account controls no longer overflow the viewport between 761 px and wide desktops.
- 0120f70: Show the localized unknown label for an organization role, credential kind or stop reason that the console does not know, instead of an empty label or a normal turn end.
- 8e4da2a: Wrap a long word in an expanded agent thought inside the chat, so a thought no longer widens the page at 320 px.
- 9f9d4d7: Show an error and keep the draft when the reply to starting a session or restarting one from a transcript lacks the new session, instead of failing silently or opening an empty session path.
- Updated dependencies [7e04cad]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [9ed3d9e]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [ebd9b31]
- Updated dependencies [e46a358]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [6556ba0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [6556ba0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [2eb03c0]
- Updated dependencies [3ad4e24]
- Updated dependencies [2eb03c0]
- Updated dependencies [77523f3]
- Updated dependencies [53dcda2]
- Updated dependencies [2eb03c0]
- Updated dependencies [0249ea3]
- Updated dependencies [1c21145]
- Updated dependencies [29abac1]
- Updated dependencies [4f6f13a]
- Updated dependencies [7236339]
- Updated dependencies [d09790e]
- Updated dependencies [b534472]
- Updated dependencies [4440972]
- Updated dependencies [e2c5ebf]
- Updated dependencies [940be27]
- Updated dependencies [add9552]
- Updated dependencies [83b179b]
- Updated dependencies [19692d9]
- Updated dependencies [4e6a66f]
- Updated dependencies [5c00b1b]
- Updated dependencies [fa73456]
- Updated dependencies [66db4c1]
- Updated dependencies [4f6f13a]
- Updated dependencies [47aee38]
- Updated dependencies [baf6122]
- Updated dependencies [e436065]
- Updated dependencies [956d5f7]
- Updated dependencies [de96a39]
- Updated dependencies [3291d2f]
  - delino-i18n@0.1.1
  - delino-ui@0.0.2
  - @delino/sandcrew-protos@0.0.1

## 0.0.1

### Patch Changes

- 42e27ae: Clarify in the French catalog that code in a session sandbox can read the vendor authentication credential of its session, not the session identifier.
- 97bfcaf: The SandCrew notification settings text now says that SandCrew suppresses notifications only for a session that you are actively viewing in a visible browser tab. A chat that is open only in a background or hidden tab does not stop notifications. The text is updated in all eight languages.
- 199a696: Clear old sign-in session data after a successful Logto return so revisiting the callback takes users to the intended page.
- 635945a: The session options dialog no longer shows stale controls after the agent clears its config options. An empty update from the transcript now removes the controls even when the session metadata still lists older options. The metadata supplies the options only before the first update.
- 44cc353: Close the vendor credential delete confirmation when the credential list fails and cannot be shown. The user retries the list and confirms the delete again.
- e5b7a95: Navigate only the console tab that the notification click selects, and continue with the next tab or one new window when focusing a tab fails.
- 62dc982: Show a localized sign-in message and a retry button when the browser blocks local storage during startup.
- 6cf2774: Say that the device of an ended session was lost, not that a connection was lost, in the Spanish, French, Japanese, Korean and Simplified Chinese translations of the device-lost end reason.
- 9de8e8c: Add a retry identity (`client_message_id`) to permission answers. The console reuses it when a failed answer is retried, so a repeated answer returns the first result without applying twice. An answer under a new ID for an answered or settled permission request fails with `failed_precondition`.
- cb7aa19: Describe that sessions of other members show their metadata and only the owner reads the chat.
- 83e2586: The SandCrew settings introduction now says that notifications belong to the signed-in user and apply to this browser in every organization, while credentials and secrets stay scoped to the current organization. The text is updated in all eight languages.
- 4ad7a93: Emit the mock input rejection for a cancel request that arrives while no turn is active.
- 77473d3: Keep wide Markdown images within SandCrew chat messages while preserving their aspect ratio.
- ad5e57e: Keep the session secrets heading and Add secret button within the Settings panel on narrow screens.
- 20e507b: Move focus to the auth.json file input when the credential kind changes to Codex auth.json.
- 0c49df1: Focus the first eligible `autoFocus` field when an AlertDialog, Drawer or Popover opens. An inert marked field no longer hides a later eligible field, and a close button that comes first no longer takes focus from a marked field in a Popover.
- 93796e0: Name Chrome, Firefox and Edge on iOS in push subscription labels instead of Safari.
- ad07078: Label push subscriptions from Opera and Samsung Internet with their own browser names instead of "Chrome". Subscriptions that are already stored keep their label until the browser registers again.
- b69c66f: Tool call diffs that exceed the line comparison limit now show the line-ending change notice when a matching line changes between LF and CRLF, even when other lines have text edits. The lines shown stay the same.
- c8fcacd: Keep a pending "Show more" page when a live session update or a replacement change stream reloads the session list.
- 6d3ff75: Return to the organization picker when the session list watch reports lost access.
- e00e3db: Announce when an async button is still pending in the selected app language.
- ca4fdf5: Localize the toast landmark in OwnSand, SandRun, and SandCrew.
- f18fc96: Localize the Markdown footnote heading and return-link accessible names in the selected language.
- 87ff2ae: Format the pause delay limits in validation messages for the selected language.
- a50482d: Show SandCrew Web Push notifications in the console language, even when the console is closed.
- 0852ed2: A push notification for a session without a label now shows the untitled-session text of the receiving language. The push payload omits `label` for such a session, and a user label equal to `Untitled session` stays unchanged.
- dc0c7d9: Disable the other options of a permission request while one answer is in flight, so a request receives one answer at a time. The options are enabled again when the call fails.
- a8b765b: Open organization pages whose route UUID differs from the API id only in hex case, and use the API id for links, requests and the saved selection.
- 7ddaf4b: Exclude removed session secrets when starting a session and keep the remaining selections.
- 0e5bfd3: Open the chat of a clicked push notification in an existing console tab even after the tab navigated inside the console, and open a new window only when no tab confirms within a bounded time.
- 1995dfe: Keep a newer language selection of another tab when a slow startup persists the effective language for push notifications.
- a69e9d3: Keep the last-used organization first in the picker after opening an unavailable organization link if the last-used organization is still accessible.
- c00fd52: Preserve the original text and numeric values in raw transcript disclosures.
- 400b5b7: Keep newer session state and deletions when a refresh finishes during live updates.
- 998b815: Queue messages that the mock accepts while a turn runs or while a session starts or resumes, and run them one turn at a time in acceptance order without an idle state between turns.
- 043659e: Keep unsaved organization settings when the console refreshes. Update the saved values as soon as the server confirms a save.
- 08b78cc: Read the organization list again before leaving an organization route that a cached list lacks, so a newly joined member keeps a direct link. A failed read shows an error with a retry and keeps the route.
- 5da464e: Show eligible sessions created while the first list request is in progress.
- 26e9bf9: Refresh the selected session list after the watch connects, even when the first list request is still pending.
- 29ae182: Update the selected option label when its text changes while the Select list is closed.
- 84ed395: Read the page visibility again when the console subscribes to visibility changes, so a tab that changes visibility during mount no longer keeps a hidden watch open or leaves a visible one closed.
- fa6b64e: Reload the selected session list when a live update adds a session that only another filter's cached list contains.
- 9819b26: Reject Codex credential files that contain invalid UTF-8 and show the existing file validation error.
- 7bd72f7: Fail a complete-list read when the server repeats a nonempty continuation token. Before, the console treated the rows read so far as the whole list, which could send the user to the organization picker and clear the saved organization. The console now shows the error with a retry and keeps the route and the saved organization.
- f1ca4ed: Reject a repeated session list continuation token with an internal error before the page is committed, so a failed Show more keeps the loaded pages and a failed refresh keeps the previous list.
- 0f5be31: Reject reserved environment variable names when saving SandCrew session secrets.
- 7044ef8: Report a changed line ending on repeated lines in a large diff when both sides have the same line count, so the line ending notice no longer disappears when the first and last lines also change.
- 46cfe67: Keep the draft and require an available runner profile when an explicit choice becomes unavailable.
- 02093cc: Restore SandCrew browser notification opt-in after the VAPID public key changes.
- 9634f51: Restore footnote navigation within each chat message.
- d16a501: Show an inline error and retry when the new-session form cannot load agent options. Users can keep editing the draft and start a session with the agent defaults.
- 7a291b8: Return to the organization picker when an organization-scoped read on New session or Settings reports that the caller lost access. A missing session or a push subscription read keeps the organization selected.
- 86c62f7: Label new push subscriptions from Microsoft Edge on Android as "Edge on Android" in notification settings.
- acc61c6: Keep newer chat session updates when an action finishes late. Clear the sign-in notice after a successful retry and show action errors only on the visit that started the request.
- 37cfedc: Check the Codex auth file size before reading it, show read errors in the credential dialog, and clear the file-selection prompt when the selected file loads.
- d48d326: Open the session list after a confirmed delete succeeds even when a metadata read reported the session as not found and unmounted the chat meanwhile.
- 8525451: Keep followed transcript output visible above the composer, including when a multiline draft makes the composer taller.
- c89775a: Show raw output from initial tool calls in the SandCrew transcript.
- 5a92cdc: Translate the accessible names of the pause delay and retention stepper buttons in organization settings.
- e1f6554: Clear unavailable mode and model choices when the new-session form refreshes agent options. Keep the remaining choices and draft, and use agent defaults for cleared choices.
- e0d314e: The SandCrew console build and development server now reject a `PUBLIC_API_ORIGIN` or `PUBLIC_LOGTO_ENDPOINT` that has a colon with no port, such as `https://example.invalid:`. Before, the URL parser dropped the colon and the console silently used the default port of the scheme. Remove the colon or add the intended port.
- 45abcc3: Show a retryable notice when the shared Logto sign-out fails after the local session cleared, instead of reporting a silent sign-out.
- d4ae513: Focus the first-message field when the restart form opens for an ended session.
- a03b68a: Return to the session chat after signing in from a SandCrew notification.
- 2d2f16a: Reject an Add session secret name that a listed secret already uses, so Add no longer overwrites the stored value. Use Replace to change a value.
- 2860387: Keep a session snapshot that a reconnect refetched while a session action was waiting, instead of overwriting it with the late action reply.
- e008854: Show one recovery notice when an organization page cannot load or refresh the organization list.
- 9bf9ee1: Keep the sandcrew console side navigation sticky at fractional viewport widths between 760 and 761 CSS pixels.
- d979f8a: Show the notifications and organization settings success toasts in the language that is active when the request completes, not the language that was active when it started.
- 30f30c0: Show when a tool edit adds or removes the final newline in a file.
- 4a71a2e: Trim surrounding whitespace from the API origin before validating it. Use the default origin for a blank setting.
- 0140391: Wrap long session titles in the chat header so the full title fits on narrow screens.
- 96daa8c: Wrap long session labels and secret names so users can read them and use the adjacent controls.
- 4f1704c: Wrap long tool locations and plan entries on narrow screens so the full text stays readable.
- 063984b: Serve a built preview without reading the current push catalogs, so an unrelated catalog edit no longer stops `rsbuild preview`.
- 6f030b6: Show the stable Connect status code beside the message of a failed SandCrew query or action.
- 5c25f98: Show the full unsigned exit code of an agent that ended on Windows, such as 3221225477 for `0xC0000005`, instead of the wrapped negative number. The chat view falls back to the previous exit code for events that the bridge wrote without the new field.
- e5ee47f: The SandCrew console now shows the language menu when the sign-in callback fails, both for an unreadable saved sign-in session and for an error from the Logto SDK. Before, these error views had no top bar, so a signed-out user could not change the language.
- 6e15e23: Show when line endings switch between LF and CRLF in chat tool diffs.
- 3b11160: Show the sign-in action below the error notice when the sign-in callback fails or its saved session is unreadable, so users can start a new attempt.
- b7c7d75: Skip inert autofocus fields when a dialog opens so the first eligible marked field receives focus.
- c64aa03: Show a field error when an organization duration is fractional or outside its allowed range. Keep the entered value visible for correction.
- c659ddf: Wrap long unbroken filenames in tool diff captions inside the chat card on narrow screens.
- 71d96b6: Keep the localized language menu, account settings link, and sign-out button reachable at 320 pixels.
- f6e8ff1: Wrap long resource link labels inside the expanded tool details instead of clipping them.
- Updated dependencies [b6a690e]
- Updated dependencies [fcf4ad0]
- Updated dependencies [cd8c04d]
- Updated dependencies [abc65e1]
- Updated dependencies [db22787]
- Updated dependencies [37202d5]
- Updated dependencies [86e0e4d]
- Updated dependencies [d3ee340]
- Updated dependencies [848d701]
- Updated dependencies [75df024]
- Updated dependencies [d49a1b2]
- Updated dependencies [5d0a37d]
- Updated dependencies [17ccc0f]
- Updated dependencies [5c1bb3e]
- Updated dependencies [f044103]
- Updated dependencies [04632d9]
- Updated dependencies [037d54c]
- Updated dependencies [e2f9c30]
- Updated dependencies [afdc7d5]
- Updated dependencies [ce02d58]
- Updated dependencies [226eb29]
- Updated dependencies [8532015]
- Updated dependencies [63d1a0c]
- Updated dependencies [0c49df1]
- Updated dependencies [816fa92]
- Updated dependencies [b07cb6b]
- Updated dependencies [a4463aa]
- Updated dependencies [4b762f0]
- Updated dependencies [f07b249]
- Updated dependencies [1cba492]
- Updated dependencies [e4cab82]
- Updated dependencies [2b5afb0]
- Updated dependencies [cc28a9a]
- Updated dependencies [cc28a9a]
- Updated dependencies [0781d1f]
- Updated dependencies [7e05aea]
- Updated dependencies [a50482d]
- Updated dependencies [5d29abd]
- Updated dependencies [18cbeab]
- Updated dependencies [3150fa7]
- Updated dependencies [68d3d02]
- Updated dependencies [bb2fa89]
- Updated dependencies [c6d1bb6]
- Updated dependencies [1995dfe]
- Updated dependencies [c0e133b]
- Updated dependencies [e351466]
- Updated dependencies [37b154b]
- Updated dependencies [29ae182]
- Updated dependencies [d02ecd8]
- Updated dependencies [d559fd3]
- Updated dependencies [5403c60]
- Updated dependencies [2b92665]
- Updated dependencies [7df2911]
- Updated dependencies [190e47e]
- Updated dependencies [238bcb3]
- Updated dependencies [d340948]
- Updated dependencies [9c5d293]
- Updated dependencies [21efea9]
- Updated dependencies [767c9fb]
- Updated dependencies [bbe6397]
- Updated dependencies [507a5c6]
- Updated dependencies [5f88a90]
- Updated dependencies [d0a3339]
- Updated dependencies [9bbafe7]
- Updated dependencies [b7c7d75]
- Updated dependencies [0f44eeb]
- Updated dependencies [a21ee78]
- Updated dependencies [75027d4]
- Updated dependencies [d86d255]
- Updated dependencies [524e7bd]
- Updated dependencies [bd8c142]
- Updated dependencies [ce6371f]
- Updated dependencies [cfaa094]
- Updated dependencies [5bdb3d9]
  - delino-ui@0.0.1
  - delino-i18n@0.1.0
