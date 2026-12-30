# @apps/sandrun

## 0.5.1

### Patch Changes

- 67d134c: Target the current Console organization in SandRun dev session, profile lookup and MCP quick-start commands.

## 0.5.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 8851cc1: Make abbreviated work identifiers accessible without hover.
- 7611b3f: Open settings and switch products in the same organization without reloading Console or repeating the initial organization requests. Remove each product's styles when leaving it.
- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
- Updated dependencies [6b32813]
- Updated dependencies [832bdf5]
- Updated dependencies [82a5c82]
  - delino-i18n@0.2.0
  - @delino/sandrun-protos@0.4.0
  - sandrun-sdk@0.3.0

## 0.4.6

### Patch Changes

- 904a034: Move Console organization pages to `/orgs/{slug}/`. Update bookmarks and shared links to include `/orgs`. Top-level slug links no longer open an organization.
- 21ebf72: Use `base_image` or `ownsand_template_id` in runner profile update masks. SandRun rejects the oneof name `source`.
- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
- Updated dependencies [21ebf72]
- Updated dependencies [f1bf2ce]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9
  - @delino/sandrun-protos@0.3.0
  - sandrun-sdk@0.2.3

## 0.4.5

### Patch Changes

- cde39a9: Move focus to the page heading after client-side navigation and browser history traversal.
- 70d978a: Expose required runner profile fields to assistive technology.
- 955978f: Keep product navigation and recovery links available on unknown mounted routes.
- f32c032: Name the Go SDK on the SandRun Dev sessions page, because it is the only public SandRun SDK.
- 490c771: Underline inline links at rest so they remain distinguishable without color.
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
  - delino-ui@0.0.8
  - delino-i18n@0.1.9

## 0.4.4

### Patch Changes

- 97e732f: Close the mobile navigation menu when you use browser Back or Forward, so that you can see and use the restored page.
- e01e178: Keep the Console session and the open workspace when the translation of OwnSand, SandRun, SandCrew or Gateway Cloud fails to load. The product keeps its current language and shows a message with a retry action.
- 1ecd5e5: Add no browser history entry when you select the page that SandRun or OwnSand already shows, so one press of Back returns to the previous page.
- ae92256: Reject number field text with misplaced digit group separators, such as "1,2,3" or "12,5" in English, instead of reading it as 123 or 125. The field keeps the text and shows its error.
- f61d39e: Keep the language that you chose last. A product translation that finishes loading late no longer overwrites a newer language choice that you made in another tab.
- 84d497c: Keep the mobile navigation menu closed after you widen the window to the desktop layout and return to the compact width. Before, the menu opened again and took focus.
- 4382c28: Keep the updated runner profile in the list when the refresh after a save fails, so the Edit dialog does not reopen with the old values.
- 3a721e9: Remove unused SandCrew and SandRun style rules that changed the spacing of filters, actions and labels on pages of other products.
- 02d2657: Drop a personal API key from the Active filter and show it as expired when its expiry time passes while the page is open.
- 02d2657: Show the key ID for personal API keys whose names differ only by whitespace.
- ce5be06: Show the calling service next to the actor in SandRun Audit events when a service acted for the user, so a delegated action no longer looks like a direct user action.
- 1713937: Show the full target ID with a Copy button on SandRun audit events, so reading or copying it needs no hover.
- 33bac5f: Disable destructive confirmations while the browser is offline, so a dismissed cancellation never runs when the network returns.
- 2947150: Keep the Pause and Resume buttons of a dev session disabled while their request is pending, also after you leave the Dev sessions page and return, so that the console does not send a second request.
- 2947150: Read the dev session and request lists again after a successful pause, resume, delete or similar write when their first read was still loading, so that Requests shows the state after the write and not the state before it.
- 8718a62: Exclude paused sessions and sessions waiting to resume from the running request count on SandRun Overview.
- ee5fbd8: Use the Spanish word for device pool in the SandRun overview description.
- 3f35f45: Keep keyboard focus in the Runner profiles page after you delete a profile. Focus moves to the page heading when the deleted profile's button leaves the page.
- 68a9fdb: Honor Integrations category links in SandRun and let users switch between All, Device pool, and GitHub.
- 6eafd7e: Keep the Requests cancel confirmation disabled after it is reopened while the first cancellation is still in flight, so a duplicate request cannot be sent.
- 92e7900: Restore the Requests, Runners and Runner profiles filters on browser Back.
- ff7d111: Format and validate the SandRun per-user dev session limit in the selected language, including when the language changes while Settings stays open.
- ddaea0c: Reset the cached Requests, Runners and Dev Sessions lists when the live Overview changes, so that opening one of them no longer shows Cancel or Delete for work that has ended.
- a55334e: Show runner profile changes in the audit events as soon as you return to them.
- a55334e: Show the current runner profile name in the delete confirmation after the list refreshes.
- 9f522d8: Reject runner profile durations that are not numbers instead of creating dev sessions without a maximum lifetime, and read a decimal comma as a decimal separator in languages that use it.
- 92e7900: Remove the duplicate runner profile name error as soon as the name changes.
- 3ef5fae: Move to the first invalid field when a runner profile cannot be saved, so the error is visible on small screens.
- 3ef5fae: Remove the lifetime error of a GitHub job when a new runner profile switches to a dev session.
- ee5fbd8: Use the Brazilian Portuguese word for secret in the SandRun invitation messages.
- ae92984: Expose the CLI & MCP quick start's expanded state and controlled content to assistive technology on the SandRun Dev sessions page.
- ddaea0c: Show a canceled request as canceled and hide its Cancel button right after the cancellation succeeds, even when the next Requests refresh fails.
- b738630: Reset the expiry of the SandRun create API key form to its 90-day default when the form closes.
- ddaea0c: Show a deleted runner as deleting and hide its Delete button right after the deletion succeeds, even when the next Runners refresh fails.
- 6a8c6ef: Refresh the runner group list and clear the selection when the server rejects a runner group change because the group no longer exists.
- 6a8c6ef: Keep an untouched runner group picker on the installation's current group after a refresh, so Save does not overwrite another administrator's change.
- 6a8c6ef: Name the current GitHub organization login in the Unlink confirmation after a list refresh reports a rename.
- 2531dcd: Ask for a whole number when the warm count in a runner profile has a fraction, and show the allowed range for integers outside it.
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
- Updated dependencies [268535e]
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - delino-auth@0.0.5
  - @delino/sandrun-protos@0.2.3
  - sandrun-sdk@0.2.2

## 0.4.3

### Patch Changes

- b9d49e9: Improve mobile layout across the SandRun console: isolate link styles from button controls, fix narrow dialog/grid/filter/topbar layouts, add pagination spacing, wrap callback errors in a padded container, and render wide tables as mobile cards at 760 px and below.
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

## 0.4.2

### Patch Changes

- Updated dependencies [db3ea64]
- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
  - @delino/sandrun-protos@0.2.2
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - delino-auth@0.0.4
  - sandrun-sdk@0.2.1

## 0.4.1

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- c761a3e: Make the Japanese and German text of the console read naturally.
- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.
- Updated dependencies [81eca3a]
- Updated dependencies [d94298e]
  - delino-ui@0.0.4
  - delino-auth@0.0.3

## 0.4.0

### Minor Changes

- 356f10a: Remove vendor-initiated agent sessions from the console, CLI and SDKs. Use SandCrew for coding agents. GitHub Actions runners, dev sessions and the MCP server remain available.

### Patch Changes

- b9e374e: Address users formally ("您") in the Simplified Chinese consoles and app.
- 570a6bb: Address users formally ("usted") in the Spanish consoles, app and website.
- c2a81b3: Share the access token refresh failure handling of the web consoles through `delino-auth`. No behavior changes.
- 0ab710f: Show the `delino sandrun` commands in the quick start and the API key pages.
- Updated dependencies [633a42e]
- Updated dependencies [356f10a]
- Updated dependencies [c2a81b3]
  - @delino/sandrun-protos@0.2.1
  - sandrun-sdk@0.2.0
  - delino-auth@0.0.2

## 0.3.1

### Patch Changes

- df04f6d: Accept a Devin outpost name of only U+FEFF in the SandRun console mock and keep it unchanged, as the SandRun API does.
- 0a662c3: Close the member removal and Leave organization confirmations without a request when the caller's latest role no longer permits the action, also before the page shows the new role.
- 4f3180b: Count the runners that wait for work in the Overview warm runner number, as the Runners page does.
- 03594e9: Make the text of the SandRun console easier to read in all eight languages.
- 5dd49a8: Reject a request page token with a malformed request ID in the SandRun console mock, as the SandRun API does.
- 4bba830: Show a field error for a runner profile duration edit that contains a fraction of a millisecond, also when the number rounds to the saved duration.
- f264831: Show the not-found page for a SandRun console path with an empty organization ID segment, such as `/orgs//requests`, instead of loading the section name as an organization.
- 729539f: Confirm an invitation acceptance whose database commit reply was lost, and refresh the organization list in the console after a failed acceptance.
- 13c7279: State in Settings that the dev session limit per user also counts paused sessions.
- 992e3b6: Call runners "executores" in the Brazilian Portuguese warnings for organization deletion.
- Updated dependencies [f146801]
- Updated dependencies [52f0aab]
- Updated dependencies [a5d347b]
- Updated dependencies [8b0d814]
- Updated dependencies [1743a24]
- Updated dependencies [20ff96b]
- Updated dependencies [0954341]
- Updated dependencies [e6885d5]
- Updated dependencies [f28f1a9]
- Updated dependencies [888ac73]
  - delino-i18n@0.1.5
  - sandrun-sdk@0.1.1

## 0.3.0

### Minor Changes

- 41d6959: Create `DEV_SESSION` runner profiles without a maximum lifetime. Leave the maximum TTL empty in the console, or omit `--max-ttl` or pass `--max-ttl none` in the CLI. The dev sessions of such a profile continue until they are deleted or their idle TTL ends, and the idle TTL is at most 7 days. `ListDevSessionProfiles` then reports no `max_ttl`. `GITHUB_JOB` and `AGENT_SESSION` profiles still require a maximum TTL.
- 41d6959: Pause and resume a dev session. The session owner calls `PauseDevSession` and `ResumeDevSession`, runs `sandrun session pause` and `sandrun session resume`, or uses the console. A paused session keeps its files and its running commands, and a resume waits in the queue for free capacity on the device that holds the session. When the maximum queue wait of the resume ends, the session is paused again. `GetDevSession` and `ListDevSessions` report `paused_at`, `resume_queued_at` and the state of the device. Paused sessions count toward the per-user dev session limit. A session whose saved state a device cannot restore ends with `RESTORE_FAILED`.

### Patch Changes

- 708c049: Keep a public setting that the shell or Infisical supplies when the `.env` file declares the same name and the development server restarts after a file change.
- b86e03b: Show the sign-in error and stay on the callback when the console cannot read its saved sign-in session because browser session storage is denied or a read fails.
- Updated dependencies [41d6959]
  - @delino/sandrun-protos@0.2.0
  - sandrun-sdk@0.1.0

## 0.2.3

### Patch Changes

- Updated dependencies [0b61a62]
  - delino-i18n@0.1.4

## 0.2.2

### Patch Changes

- 53d9265: Inline the explicit public API origin and Logto settings into the console bundle when Rsbuild runs with `--no-env`, so validated settings no longer fall back to the defaults.
- 6e4a20a: Reject ASCII control characters in the authority of `PUBLIC_API_ORIGIN` and `PUBLIC_LOGTO_ENDPOINT`, so a trailing control character can no longer hide an empty explicit port.
- 69ff93d: Reject request page tokens whose timestamp seconds are outside the protobuf range with `invalid_argument` in the SandRun console development mock.
- 4deba8a: Finish a profile's already-deleting runners as deleted when the mock removes that runner profile.
- Updated dependencies [340de9e]
- Updated dependencies [a1e9348]
- Updated dependencies [01d5dd4]
  - delino-i18n@0.1.3
  - @delino/sandrun-protos@0.1.0
  - sandrun-sdk@0.0.4

## 0.2.1

### Patch Changes

- f8fc959: Let an admin change their own role in the SandRun console mock, as the control plane does.
- 1207951: Show an API key as revoked as soon as SandRun confirms the revocation, even while the key list refresh is pending or fails.
- 3269792: Show a deleted dev session as ended immediately after Delete succeeds, even when the list refresh is delayed or fails.
- a52078b: Clear the idle TTL error in the runner profile form as soon as you correct only the maximum TTL and the idle TTL is at most the maximum TTL. Before, the error stayed until the next save.
- 3225a36: Keep a failed access token refresh retryable when the identity provider answers with a structured HTTP 429 or 5xx response. The consoles no longer show the ended-session notice for a temporary outage. A rejected refresh token (`invalid_grant`, HTTP 400 or 401) and a missing refresh token still end the session.
- ff3cb33: Keep mock runner profile pagination stable after a returned profile is deleted by resuming after the last returned profile ID.
- 8e9d4bb: Keep the Dev Sessions error and timestamp of a filter that holds no matching active row after a work mutation, and keep the end reason unspecified when a deleted runner had already ended on its own.
- 2ef8707: Keep every request reachable when a request ends while you load more of a list that has open and ended requests.
- e5115c2: Keep the saved dev session limit when an organization read that started before the save is written to the cache after it.
- d70407b: Keep the session and offer a retry when the identity provider answers a token
  refresh with a JSON 429 or 5xx response. Before, the console asked the user to
  sign in again.
- 4d6adf6: Reject Cursor pool names of more than 200 Unicode code points in the SandRun console mock, as the SandRun API does.
- 07a4010: Show the dev session limit save and clear notice in the language that is active when the update completes, also after the user left the Settings page and changed the language while the update was pending.
- a3cbbfb: Name runner profiles "运行器配置" in the three Simplified Chinese messages that said "配置文件": the deleted-profile request end reason, the Windows guest OS form error and the Windows unsupported profile notice.
- a0c8848: Show the invalid OwnSand link banner on Runners as soon as its capacity request finds a rejected API key.
- 9dcc79c: Refresh the organization's cached audit events after an ownership transfer, so Audit shows the transfer at once.
- 701220f: The console mock now rejects a malformed active-runner page token with `invalid_argument` instead of returning a successful page.
- df9a2c9: The console mock now rejects a malformed `whsec_` Codex webhook secret with `invalid_argument` on integration creation and credential replacement, as the control plane does.
- dcfb803: Reject blank Cursor pool names and Cursor pool names with C0 or C1 control characters in the SandRun console mock, as the SandRun API does.
- cae2d9e: In the mock API, report the Windows guest OS rejection before every other runner profile error on create and update, as the control plane does.
- 6be68cb: Cap the workspace path of a macOS dev session profile at 959 UTF-8 bytes on create and update, so the sync files next to the workspace fit the 1,024-byte pathname limit of the macOS guest. The console form and mock report the same limit. Linux and Windows keep 1,024 bytes, and an administrator can replace a saved over-limit macOS path in one update.
- cb0be5a: Reset the cached Requests, Runners and Dev Sessions lists of the organization and API transport after a successful leave, also when the response arrives after the user opened another organization. Rejoining no longer shows the work that the leave canceled.
- d5eca7a: Return keyboard focus to the opener after the runner profile and agent integration forms close, or to the page heading when the opener is gone.
- eb290cc: Disable the fields of a dialog form while its request is pending, so an edit made after the submit is no longer dropped when the request succeeds and closes the form.
- c6a2679: Keep a newer invitation link that the user opens while the console is still starting.
- b6fd024: Keep the invitation list read of another organization in progress when a role change, member removal or leave finishes after the user opened that organization. The write now refreshes only the invitation list of its own organization.
- b127792: Keep the runner profile lists of other organizations loading when a profile create, edit or delete completes. Only the lists of the organization and API transport that submitted the change restart.
- 672b8b2: Show the new audit events after a request cancellation, a runner or dev session deletion, a member role change or removal, and an invitation creation or revocation. Audit could keep the events from before the write for the 10-second stale time.
- 5d72ab7: Show the localized unknown label for states, end reasons and other enum values from a newer API, instead of a blank label.
- e0cb986: Record the canonical organization ID as the target of organization settings audit events in the mock API, whichever UUID hex case the request used.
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
- Updated dependencies [c1896b7]
- Updated dependencies [8e291da]
- Updated dependencies [7b666b0]
- Updated dependencies [81a5af6]
- Updated dependencies [eccaed2]
- Updated dependencies [5b98856]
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
- Updated dependencies [d44fd2b]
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
- Updated dependencies [2c1cc1a]
- Updated dependencies [967ce1f]
- Updated dependencies [4985a07]
- Updated dependencies [5c24a31]
- Updated dependencies [5c24a31]
- Updated dependencies [ae1a0a4]
- Updated dependencies [98b1a94]
- Updated dependencies [ed0cdf7]
- Updated dependencies [b97298f]
- Updated dependencies [760806a]
- Updated dependencies [1f28367]
- Updated dependencies [9ccfe1f]
- Updated dependencies [8260c0c]
- Updated dependencies [27e1756]
- Updated dependencies [fa4e462]
- Updated dependencies [fbefee0]
- Updated dependencies [54f357d]
  - delino-i18n@0.1.2
  - delino-ui@0.0.3
  - @delino/sandrun-protos@0.0.3
  - sandrun-sdk@0.0.3

## 0.2.0

### Minor Changes

- 1a7b170: Redesign the SandRun console with the unified Delino Suite shell, grouped navigation, KPI summaries, resource meters, integration status cards, and runner profile cards.

### Patch Changes

- 1389c03: Start Logto sign-in automatically when someone opens the app without a session. Keep manual retry and stay signed out after explicit sign-out.

## 0.1.1

### Patch Changes

- 676906a: Align the mock API with the production API: end a queue watch at its rotation deadline without delivering buffered events, page dev sessions in request ID order, and follow every full audit page with an empty terminal page.
- 4b6e0eb: Cancel a pending first Dev Sessions read of the organization when a runner profile rename completes, so a delayed response from before the rename cannot show the old profile name.
- 79907ae: Tell Simplified Chinese users to set the API key into the SandRun API key variable, instead of setting it as the variable name.
- 19593a0: Compare the expiry of a mock invitation with the mock clock by seconds and nanoseconds, so an invitation that expires less than one millisecond after the clock stays eligible.
- 5079b45: End the dev sessions that fixtures seed without a paired request, and delete their open runners, when the mock removes their owner from an organization.
- 37a4622: Enforce the 5-minute queue wait ceiling of an OPENAI_CODEX runner profile and reject an agent integration ID on a GITHUB_JOB or DEV_SESSION runner profile in the mock API, as the control plane does.
- 9dab635: Keep a saved runner profile duration and the update mask unchanged when the edit dialog retypes the displayed minutes or hours text.
- 1993a80: Show four characters after `sandrun_` in the mock display prefix of a created API key and reject an invalid API key expiry timestamp in the mock before truncating it.
- 2c0e83b: Page the mock dev session list by the ID of the last returned session, as the production API does, so deleting the cursor session no longer skips a surviving one.
- c549508: Page the mock organization list by the ID of the last returned organization, as the production API does, so deleting the cursor organization no longer skips a surviving one.
- ca62623: Record the owner of a newly created mock organization with the organization's creation time as the join time, as the production API does.
- 15ab14b: Refresh the cached Audit events and restart an unfinished invitation list read after a successful member removal, leave or role change in the SandRun console.
- 7d755cf: Refresh the Audit page after a request cancel, runner delete or dev session delete, and reset the Requests and Runners lists after a member removal, so each page shows the new state when you return within 10 seconds.
- abd3063: Refetch the Dev Sessions list after the API rejects a request cancellation because the request left the queue, so returning to Dev Sessions within the stale time shows the new state of its dev session.
- 7b5098c: Reject a blank, whitespace-only or control-character Devin outpost name on agent integration create and update in the mock API, as the control plane does.
- dd783c7: Release the mock queue-watch registration of an organization when its last watch stream ends.
- 5701b1f: Clear the workspace path error of the runner profile form when the guest OS changes, and check the path against the new guest OS on the next save.
- 7a895c5: Explain when a link removal in progress blocks an OwnSand key replacement, and send the first OwnSand link request as create-only so a stale link form cannot replace the key of a link that another admin created, reporting that link as a conflict instead.
- ec33e01: Keep the confirmed dev session limit visible when an overlapping read answers with older settings, by ordering organization responses by their settings revision.
- 206d589: Send the single-use GitHub callback code and state through a direct transport call so they never enter the shared mutation cache, and keep a late link response from changing the navigation of a later visit.
- 15035d6: Keep the Requests retry and the Audit Start over action after a failed continuation when the tab regains focus, and disable Show more while a list refresh is in progress or waits for the network.
- 9c480ee: Format the resource maximums in the runner profile form errors for the selected language.
- 9623c82: Pass the request schema to the SDK `paginate` helper in the console list loaders.
- 3e3bacd: Show the maximum queue wait of a runner profile exactly, without rounding it to whole seconds or dropping the seconds from a wait of one minute or more.
- 8878ecd: Show a loading status instead of a blank page while the console restores the sign-in session.
- 5701b1f: Show the fallback message of a failed member or integration action in the language that is selected when the failure arrives.
- d63e13a: Name the Integrations page consistently in Korean, describe the one-time value neutrally in the German secret dialogs, label the elapsed queue time in the Spanish, French and Brazilian Portuguese Overview like the Requests page, and label the audit table column that holds the affected user in every language.
- ecd365a: Replace a first Audit read that is still pending when an API key is created or revoked, so the Audit page shows the new event on its first visit.
- 18081a0: Report a fractional millisecond in a runner profile duration draft with a very large or small exponent as an error instead of rounding it away.
- 372f28b: Hide the setup guidance for a lookup whose refresh fails with a terminal error, and keep it after a transient refresh error, so cached integrations, runner profiles and GitHub installations no longer keep a stale step visible.
- 5ae5cc1: Translate agent integration form errors when the selected language changes, so an open form keeps its draft and shows its errors in the new language.
- d2f7d6a: Show the Devin Outpost token and name labels with "Outpost" in Latin script in the Japanese and Korean SandRun console, matching the credential kind label.
- 718aa55: Reject a non-positive GitHub installation ID and a callback code over 512 UTF-8 bytes in the mock link call before it consumes an issued state.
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
- Updated dependencies [cb314a3]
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
- Updated dependencies [06e0e82]
- Updated dependencies [889c67b]
- Updated dependencies [00a4e38]
- Updated dependencies [9623c82]
- Updated dependencies [956d5f7]
- Updated dependencies [de96a39]
- Updated dependencies [3291d2f]
  - delino-i18n@0.1.1
  - delino-ui@0.0.2
  - @delino/sandrun-protos@0.0.2
  - sandrun-sdk@0.0.2

## 0.1.0

### Minor Changes

- 7e05aea: Show the apps in Korean, Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese in addition to English. Delino Site and Delino Docs serve each language under `/<lang>/` and keep English at the existing routes. Delino Accounts, the OwnSand console and the SandRun console select the stored language or the best match for the browser languages, and show a language menu on every page.

### Patch Changes

- 38f8b28: Bind OwnSand key replacement to the link selected when the form opens. If the link changes, ask the admin to reopen the form.
- 293ff22: Bind OwnSand unlink confirmation to the selected link. Deploy the API before the console.
- 1f7223a: Explain why OpenAI Codex runner profiles are unavailable and block saving them until SandRun verifies a guest OS.
- 5c41895: Store a valid OwnSand organization ID in lowercase in the mock API, so an uppercase ID selects the same devices and passes the link checks.
- abc65e1: Cap the Select popup at the viewport width minus 16px, even when the trigger is wider.
- 61f1ada: Remove the invitation secret and the GitHub setup parameters from the address bar before the console waits for the language catalog.
- 199a696: Clear old sign-in session data after a successful Logto return so revisiting the callback takes users to the intended page.
- 8e0ab0a: Clear the Members sign-in notice when a role change or invitation revocation succeeds after an earlier session error.
- 45a3d97: Clear unavailable GitHub runner group selections and require a current selection before saving.
- 97ae546: Close the agent integration edit and delete dialogs when a complete list refresh omits the selected integration, and send no update or delete request for an integration that a complete cached list omits. A partial list never closes the dialog or blocks the request.
- 43ba0a0: Keep the ownership-transfer confirmation closed after the selected member or roster becomes unavailable. Select **Transfer** again after the roster recovers.
- c0ffee9: Reject an empty port in the API origin or Logto endpoint during console startup and builds. The error names the variable to correct.
- 62dc982: Show a localized sign-in message and a retry button when the browser blocks local storage during startup.
- 5c1bb3e: Keep fractional number input drafts entered with an alternate decimal dot so forms can validate them after Enter or blur.
- 0c878aa: Describe in the dev session deletion confirmation that SandRun deletes the sandbox after the session ends and that the deletion can still be in progress.
- db648e8: Close the Leave organization confirmation when the caller loses permission to leave. Require a new confirmation if permission returns.
- 7291e3c: Hide a dev session in the cached Dev Sessions lists as soon as a request cancellation or runner deletion ends it, so a pending or failed refresh cannot show it as active or offer Delete.
- 41c976e: End a removed member's started dev sessions and delete their open runners in the mock API, in the same way as the control plane.
- 8532015: Focus the enabled autofocus field when a disabled field comes before it in a dialog. An autofocus field also receives focus when a form reveals it inside an open dialog.
- 977bd87: Fix the pt-BR API key dialog hint so the environment variable instruction applies to both the CLI and the MCP command.
- ecdaf4a: Use the Outpost term consistently in the Brazilian Portuguese agent credential labels.
- 0c49df1: Focus the first eligible `autoFocus` field when an AlertDialog, Drawer or Popover opens. An inert marked field no longer hides a later eligible field, and a close button that comes first no longer takes focus from a marked field in a Popover.
- 16353cb: Keep users on their current page when a GitHub installation request finishes after they leave Integrations or switch organizations.
- 36b1095: Hide the Edit action for agent integrations of an unrecognized vendor so the console no longer crashes opening their edit dialog; Delete stays available.
- 82d553f: Report a sign-in failure only when the sign-in attempt itself rejects. A token failure from another Logto request no longer shows the sign-in failure notice.
- 208027d: Keep a newer cached organization when a delayed dev session limit save reply arrives. The reply now fills the cache only if no newer organization data arrived since the save started.
- aac13fd: Keep the current page when a Logto sign-in code exchange finishes after the user has left the callback route.
- dc29080: Keep the signed-in session and loaded data during a transient access token refresh failure, and retry the request instead of showing the ended-session notice.
- 5dba95a: Show a field error when a Linux dev session workspace path has a parent component over 255 UTF-8 bytes. The form and the mock API now follow the control plane rule, so the save request is not sent. The message is translated in every supported language.
- a3631db: Show a field error when a macOS dev session workspace path has a parent component over 255 UTF-16 code units. The form and the mock API now follow the control plane rule, so the save request is not sent. The message is translated in every supported language.
- e00e3db: Announce when an async button is still pending in the selected app language.
- ca4fdf5: Localize the toast landmark in OwnSand, SandRun, and SandCrew.
- e5bcd31: Format the vCPU, memory, disk and warm counts in a runner profile summary with the selected language.
- 6dfb539: Show the success notice for saving or clearing a dev session limit in the language active when the update completes.
- 5d0b783: Show member role change and invitation revocation success notices in the language active when each action completes.
- 8c3a7de: Reject a double quote in a Cursor pool name in the mock API.
- 6d30f86: Mount a fresh invitation form for each visit to the invitation route, so a leave and return that React renders as one update no longer leaves **Join organization** disabled after the earlier acceptance settles.
- 808254d: Preserve repeated leading slashes when clearing invitation fragments and SandRun GitHub setup queries.
- 9e31681: Keep GitHub setup link results scoped to the visit that submitted the callback.
- c0e133b: Restore focus to the button that opened an alert dialog or drawer containing an autofocus field. Autofocus also works for fields beside a closed dialog.
- f7338ed: Preserve whole-millisecond runner profile durations when creating or editing a profile. Show a field error for durations with sub-millisecond precision.
- 55f3270: Disable a member's role selector while a role change for that member is in flight, so that repeated selections cannot send overlapping requests.
- c8379fd: Check the roster in the query cache again when the user confirms a member removal or an ownership transfer. The console now closes the confirmation and sends no request when the cached roster is unusable or no longer lists an eligible target.
- 527ef7e: Keep organization pages usable when an organization reply is incomplete. Open organization pages and their data from links with uppercase or mixed-case UUIDs.
- fe79cdf: Show the selected request state in Show ended requests. A specific state disables the checkbox and shows whether that state is ended. All states restores the saved setting.
- 9115bf4: Show newly created agent integrations even when the first integration list request is still pending.
- 29ae182: Update the selected option label when its text changes while the Select list is closed.
- 1b9a3a3: Refresh the cached Dev Sessions lists of an organization after a runner profile rename, so revisited lists show the new profile name.
- b757fcb: Refresh the OwnSand link when the device pool request fails because OwnSand rejected the API key. The Overview then shows the key replacement guidance and stops requesting capacity.
- 460d0ce: Show new personal API keys and invitation links as soon as creation succeeds. Refresh the API key list when a key is created during its first load.
- ccf17c4: Refresh the per-user dev session limit in SandRun Settings while keeping unsaved edits available.
- 28292d4: Refresh Requests and Runners after unlinking a GitHub installation so ended requests and retired runners appear in history immediately.
- a4ed898: Show the invalid-address message when a GitHub setup callback contains an installation ID greater than the signed 64-bit limit.
- 5ca226a: Reject a Windows base image in the runner profile form and in the mock API before submit, because the API requires a template for Windows.
- ccf17c4: Rename the tide project to SandRun. The server, console, CLI, SDKs and Connect RPC package (`delino.sandrun.v1`) use the `sandrun` name, the `SANDRUN_` environment variable prefix, the `sandrun_` API key prefix and the `sandrun.delino.io` and `sandrun.api.delino.io` origins.
- d4c17d7: Keep the OwnSand setup step incomplete when OwnSand rejects the saved API key. Guide users to Integrations to replace the key.
- 5b70223: Cancel a queued request only when its start-attempt count still matches the count that the user confirmed. A stale confirmation of an earlier attempt no longer cancels a request that returned to the queue.
- 3939658: Require each GitHub setup visit to load a fresh organization list before it links or offers a choice.
- fbc2e1f: Require credential re-entry before retrying a failed agent integration update.
- 9d77679: Wait for the signed-in user ID before offering Leave organization. If the ID is unavailable when the user confirms, close the dialog and let them open it again once the ID returns.
- d340948: Use the number field's locale fallback when validating drafts under a page language tag that Intl cannot use. Fractional text stays available for validation on Enter, blur, and form submission.
- 2f10fe9: Offer a "Start over" action in the Audit list when a continuation fails because its page token is invalid or expired, so the list reloads from the first page instead of retrying a token that can never succeed.
- d3259fb: Refresh Requests after the API rejects cancellation of a request that has left the queue, and hide the stale Cancel action.
- 55dbe83: Offer sign-in when a member role change, invitation revocation, or GitHub connection fails because the session ended. Keep the current page and its data visible.
- b2ea27d: Keep SandRun setup on the Integrations step when the organization has only inactive GitHub installations and no agent integration. Check all GitHub installation pages for an active installation.
- 098b08a: Load all agent integrations in Integrations and Runner profiles. If a later page fails with a transient error, keep the loaded integrations visible and let users retry that page.
- 850a3ea: Block OwnSand API key replacement when a refresh removes or changes the link.
- 69c6770: Hide the device management link and dismiss actions for cached rows when their lists require recovery. Keep eligible actions available after transient refresh errors.
- 0520a25: Clarify that the user deleted the runner in the Simplified Chinese end reason.
- 84105bb: Clear vendor-specific settings when the vendor changes in the create agent integration dialog. Cursor and Devin require a fresh pool or outpost name after a switch.
- ccf17c4: Remove invitation secrets and GitHub setup queries from the address bar while SandRun restores the session. If the visitor is signed out, ask them to reopen the invitation or restart the GitHub setup after signing in.
- e9ac763: Clear replacement invitation fragments from the address while signed out and show an empty invitation form after signing in without a new link.
- 7dca5fe: Close management dialogs when a role refresh removes permission to submit them. Keep dialogs and drafts when the user still has permission, including confirmations to delete their own dev sessions.
- be7325e: Close integration management dialogs and clear unsent credentials when a role refresh removes management access. Members can still read Integrations.
- 72cd1cc: Show a retry action when the server repeats a page token while loading organizations, runner profiles, or invitations.
- f4b6758: Keep the GitHub setup organization picker open for confirmation when a refresh leaves one eligible organization.
- 7985149: Keep confirmation results scoped to the dialog opening that sent the request. Disable the confirmation button while its request runs.
- ccf17c4: Show the SandRun queue as disconnected when its live stream stops with an error. Keep the last queue and runner counts visible until a retry completes a new snapshot.
- ccf17c4: Offer a sign-in button when a SandRun Console request fails because the Logto session has ended.
- 8d72697: Show every linked GitHub installation on the Integrations page. If a later page fails with a transient error, keep the loaded rows visible and let users retry that page. Owners and admins can manage installations on every loaded page.
- 095b84e: Offer only Linux and macOS as guest OS choices for runner profiles and explain that Windows is not available yet. A runner profile that an earlier release saved with a Windows guest stays in the list with a note, and an administrator can move it to Linux or macOS, or delete it.
- 0225fae: Correct console copy: the runner profile name rule, the runner deletion confirmation, the runner lost label in five languages, the API key hint in German and French, and the dev session limit range.
- ccf17c4: Return to the SandRun console home page when no Logto sign-in redirect is pending.
- ccf17c4: Deploy `sandrun-console` to Cloudflare Pages at `https://sandrun.delino.io` with the shared Logto tenant endpoint and the console's Logto application ID from the repository variables `LOGTO_ENDPOINT` and `SANDRUN_CONSOLE_LOGTO_APP_ID`, so the production console can sign in.
- 2e5e2af: Preserve newer changes to untouched vCPU, memory and disk values when saving a runner profile edit.
- 2b2fbda: Keep waiting requests in queue order when requests of the same priority enter the queue within one millisecond.
- ccf17c4: Reject SandRun API and Logto origins that hide a path during URL normalization.
- edcec0a: Validate the mock API flag against the resolved Rsbuild mode so production builds reject an enabled flag before compilation and development builds can use the mock.
- 4b51821: Show a notice with a retry action on the signed-out screen when shared sign-out fails after the local session cleared.
- 30f919c: Trim Unicode white space, including U+0085, from the edges of organization, personal API key and agent integration names before validation.
- b44ac0d: Count Unicode code points in personal API key, agent integration and organization names. Keep the full name visible when it exceeds the limit.
- 9912d3f: Show the sign-in error notice on `/callback` when the saved Logto sign-in session is unreadable. Keep the callback address and avoid an unhandled rejection.
- 201cc55: Wrap long dev-session workspace paths in the Runner profiles list so readers can see the full value on narrow screens.
- 86fd60f: Keep pending invitation submissions tied to their invitation, keep credentials out of the mutation cache, and refresh Audit events after API key changes.
- c131ee4: Describe how the Requests page orders active and ended requests.
- 33547f1: Show how to link OwnSand or replace its API key in the Overview device pool when the organization has no active link.
- 7eb84a9: Dismiss member removal confirmations when refreshed permissions or roster data make the selected member ineligible for removal.
- 04df428: Show the disconnected status and recovery action when the initial Overview queue stream fails.
- 3ec4a9e: Reopen a form and submit it while an earlier request is still running. An earlier request cannot change the new form, navigate, or show a one-time secret or link after dismissal. The affected lists still refresh when the request succeeds.
- dbe0e44: Keep the GitHub setup picker usable during organization refreshes, clear choices that lose eligibility, and preserve linking status and restart instructions after submission.
- 6b64db2: Explain what happens to starting and running requests and busy GitHub jobs before an administrator unlinks an installation.
- fecff99: Suppress late Connect GitHub errors after leaving the Integrations visit that started the request.
- 952858d: Clear the API key and disable replacement when a refresh shows that the OwnSand link changed. Close the dialog and start again from Integrations.
- 8425720: Hide stale OwnSand setup guidance when the link lookup returns a terminal error.
- 45a1687: Close the OwnSand removal confirmation when a refresh shows that the link was removed, replaced, or recreated.
- 684b839: Clear invitation errors when the user edits the invitation. The edited invitation can be submitted while a previous request is pending.
- 4759dd1: Keep the current page and invitation input when an earlier invitation accept finishes after the user leaves or edits the form. The organization switcher still refreshes to include the organization they joined.
- a5a1a21: Keep the pending invitation result when the same invitation link opens again. The page still ignores the result if the user edits the input, opens another link, or leaves the page.
- 612c42c: Keep the organization creation dialog open if the response lacks a valid organization ID. The dialog keeps the entered name and asks the user to check the refreshed list before trying again.
- 8e4fd10: Use Tab to focus the Audit events, Waiting requests and Devices tables. Use the left and right arrow keys to scroll them horizontally.
- e5559c8: Enable keyboard scrolling in the Requests, Runners and Dev sessions tables when rows have no actions.
- ccf17c4: Show SandRun setup actions when the data for the next step is available, even if unrelated requests are pending or fail.
- 4aec725: Load every organization on the home page, in the organization switcher, and during GitHub App setup. Wait for the complete list before linking an installation and let users retry a failed list request during setup.
- 218f8cd: Load pending invitations from every page so owners and admins can revoke any invitation from the Members page.
- 7a5c22e: Load all runner profiles in Profiles, Requests, Runners and the Overview queue. If profile loading fails, offer a retry and keep the work lists and queue usable.
- 5697c62: Hide invitation links and secrets as you enter them on the Organizations page. Use Show invitation to reveal the value when needed.
- 235bc70: Keep the member roster readable while the console checks your identity. Role and removal controls become available for eligible members once the console knows who you are.
- 2281130: Load every page of organization members on the Members page and in the ownership transfer picker. If a later page fails with a transient error, keep the loaded rows and ownership choices available and let users retry that page.
- 078e088: Show account IDs for members with matching names and identify the selected account in each removal confirmation.
- 7690657: Ask organization members to contact an admin when their organization is ready to create its first runner profile.
- 4896547: Keep organization pages within the viewport on narrow screens by scrolling the section list within its own row.
- bb1db98: Open newly created organizations immediately while the organization list refreshes in the background.
- 4bb8751: Show recovery actions when the organization switcher cannot load. Keep cached choices available after transient refresh failures and hide them after terminal errors.
- 59c5818: Show the active organization in the switcher when its URL contains an uppercase or mixed-case UUID.
- 43d5529: Format SandRun Overview capacity, allocation, runner counts, and queue positions in the selected language. Preserve every digit of large capacity values.
- 7ca4125: Show each eligible member’s full user ID when selecting and confirming an ownership transfer.
- f254def: Allow revocation of expired personal API keys. Identify the selected key by its name and display prefix, and show its key ID when the name and prefix match another listed key.
- bc1a129: Keep loaded pages, open dialogs and entered values visible when a refresh fails temporarily. Show a retry above the affected content and keep next-page retries next to their lists.
- 9873f88: Keep the current page and history when GitHub setup finishes after the user leaves the setup page. The linked installation appears in Integrations.
- 6340101: Explain why an agent-session runner profile cannot be saved when its saved integration is missing.
- a9d07ac: Skip source updates when a runner profile edit leaves the selected source unchanged.
- ccf17c4: Stop delivering buffered SandRun queue events and reconnecting after the watch is canceled.
- bbe6397: Disable Save when stepping the dev session limit back to its saved value.
- 87a21ff: Let users correct their SandRun organization choice during GitHub setup with the original callback. Deploy the API before the console so the console can recognize the mismatch.
- 661ccfc: Show a link to the refreshed organization list after an invitation succeeds without an organization ID. Open a new invitation link to accept another invitation.
- ead77e1: Refresh device capacity in Overview and Runners after changing the OwnSand link.
- 007275e: Refresh Dev Sessions after a request is canceled or a runner is deleted.
- 905ceb6: Refresh pending work-source lists after creating the first agent integration or linking the first GitHub installation so that setup shows the next step.
- ccf17c4: Use the new invitation when a user opens another link on the SandRun invitation page.
- c449afb: Restart the organization list after accepting an invitation so it includes the newly joined organization.
- b14e908: Refresh Dev Sessions after removing a member so canceled sessions disappear from the default list and appear in history without a Delete action.
- 673a8b4: Refresh pending invitations after a revoke is rejected because the invitation is no longer pending.
- 173fe4d: Refresh Requests, Runners and Dev Sessions after removing an OwnSand link so the console no longer offers actions for work that ended.
- 0cb3ca0: Refresh Requests, Runners, and Dev Sessions after deleting a runner profile so ended work no longer appears with active actions.
- c170818: Show a field error when a SandRun organization, personal API key or agent integration name contains control characters after trimming.
- 6c98b79: Reject malformed API origins and Logto endpoints during console builds and development server startup. The error identifies the configuration variable and omits its value.
- cc684c6: Keep queue wait current on the Requests page while requests are queued.
- fb7e7f5: Keep previously loaded rows when an agent integration page repeats a continuation token. Retry the rejected page so users can recover without reloading the earlier pages.
- 0b22af7: Return to the organization list after leaving or deleting an organization.
- 33513e1: Show display names from later organization roster pages in Audit and Dev Sessions. Keep loaded names visible if a roster page fails.
- 1bc88dd: Focus the runner group picker when it first appears in the Change runner group dialog.
- a8b11c8: Keep runner profile names and filters usable after temporary refresh failures. When profiles become unavailable, show their IDs and clear the applied filter until the profile list recovers.
- 504d452: Show field errors for invalid runner profile resources and for idle TTLs that exceed the maximum TTL.
- 2f09d1d: Show whether the selected runner state includes ended runners. Restore the previous Show ended runners setting when you select All states.
- ccf17c4: Show a retryable sign-in failure alert when the SandRun console cannot start sign-in after a session ends.
- cc685e1: Hide setup guidance based on an earlier GitHub result when the current scan fails. A known agent integration still advances setup to runner profiles.
- bda7d2e: Show the final state, end reason and queue wait when a later Requests page returns an ended copy of an open request. Keep the row in its original position and remove Cancel.
- fb1a936: Show each request once when pages overlap in the SandRun Requests table.
- 6bfd780: Show a retry message when Delino sign-in fails before the Logto redirect.
- b1ba757: Close the SandRun queue watch without starting another stream read when the caller resumes after cancellation.
- 99fc6ae: Stop reconnecting queue watches and reattaching dev-session exec streams after a terminal server status. Preserve the Connect code and keep credentials out of the error message.
- 9cedf4e: Show runner profile queue wait limits below one second in milliseconds.
- e0f0e44: Close agent integration edit and delete dialogs and runner deletion confirmations when a terminal list error makes their cached records unavailable.
- 3983024: Keep generated UUID v7 identifiers in order when the clock returns readings before the Unix epoch or when the generator recovers from a non-finite reading.
- 274b438: Validate the Logto endpoint in development and production even when the application ID is blank or missing.
- 5f3934d: Reject fractional runner profile resources even when the browser rounds them to a whole number.
- f1934fe: Show field errors for invalid vCPU, memory, and disk values when creating or editing a runner profile. Keep the entered values so you can correct them before saving.
- d23b0ee: Show a Workspace path error before saving a dev-session runner profile with a path that the selected guest OS does not accept.
- fcb72c5: Keep invalid Warm count entries visible and block runner profile saves until the count is a whole number from 0 to 10.
- 1b64dad: Close runner and dev session deletion confirmations when a refreshed list shows the selected work ended or removed. Close runner confirmations when deletion has already started.
- 4a6b34e: Limit the final component of a dev session workspace path to 191 UTF-8 bytes, so that the sync file names next to it fit the 255-byte file name limit of the guest. Sync and download of an older profile with a longer component now fail early with a clear error.
- 8ffffd7: Wrap long agent integration names so the full name and vendor stay readable on narrow screens.
- 2a9b6ea: Wrap long GitHub logins in installation rows so the login, state and both actions stay readable on narrow screens.
- b7083a9: Wrap long organization names on the Organizations page so the full name and role badge fit on narrow screens.
- a38d7f6: Wrap long personal API key names so the full name and state fit beside Revoke on narrow screens.
- c9b96a6: Refresh only the submitting organization's GitHub or agent integration data after a delayed setup completes. A pending Show more request in another organization now continues and appends its page.
- d0a3339: Show a nonempty `SelectOption` label in both the list and the selected trigger. When the label is omitted and the child text is blank, show the option value in both places.
- 02d1c70: Send the OwnSand link and key replacement request through the Connect transport directly. The OwnSand API key no longer stays in the shared mutation cache after the request settles.
- 4b6d5db: Show the key ID in an open API key revoke confirmation as soon as a refresh brings in a key with the same name and display prefix.
- b7c7d75: Skip inert autofocus fields when a dialog opens so the first eligible marked field receives focus.
- e1cab98: Skip runner profile updates when only the case or whitespace of the template ID changed.
- 9add567: Stop loading agent integration pages when a pagination token repeats. Show loaded integrations with an incomplete-list error and let users retry from the first page. Keep affected agent-session profile forms open with their edits until the integration list is available again.
- 6e97c5f: Stop member paging when a page repeats a continuation token. Keep the loaded members visible and let users retry the failed page.
- 8b17e41: Translate runner profile form errors when the selected language changes, so an open form keeps its draft and shows its errors in the new language.
- 18a682f: Trim whitespace around the configured API origin and use the default when the trimmed value is empty.
- 524e7bd: Use English plural rules when a translated plural group falls back to English.
- d0a17c5: Check the selected runner group against the latest group list in the query cache when saving. A group that a refresh has just removed is no longer sent to the server.
- c446aad: Validate the runner profile idle TTL, maximum TTL and maximum queue wait fields as exact decimals from the typed text. A draft such as `1.0010000000000001` minutes now shows the whole-millisecond error instead of rounding to 60060 ms.
- e99ac8e: Validate OwnSand template IDs before saving runner profiles. The mock API rejects malformed template IDs and stores valid IDs in lowercase.
- bd8c142: Keep invalid per-user dev session limits visible in Settings and show a validation error without saving them.
- b032c27: Warn in the OwnSand link removal confirmation that removal ends every queued, starting and running request, including requests that have no runner.
- 7d3391d: Wrap long agent integration names inside runner profile rows.
- 10d34a6: Wrap long runner profile names so the full title remains readable beside Edit and Delete on narrow screens.
- c24462e: Wrap long organization names in the navigation so the full name and role fit on mobile and desktop.
- 5bdb3d9: Keep toast messages and controls visible on narrow screens. Long labels wrap within the toast, and controls move to later rows when they need more room.
- Updated dependencies [b6a690e]
- Updated dependencies [fcf4ad0]
- Updated dependencies [293ff22]
- Updated dependencies [cd8c04d]
- Updated dependencies [abc65e1]
- Updated dependencies [0c3b942]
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
- Updated dependencies [496d159]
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
- Updated dependencies [9dc0c73]
- Updated dependencies [0781d1f]
- Updated dependencies [7e05aea]
- Updated dependencies [a50482d]
- Updated dependencies [c04e902]
- Updated dependencies [5d29abd]
- Updated dependencies [18cbeab]
- Updated dependencies [3150fa7]
- Updated dependencies [68d3d02]
- Updated dependencies [bb2fa89]
- Updated dependencies [c6d1bb6]
- Updated dependencies [65071e2]
- Updated dependencies [1995dfe]
- Updated dependencies [c0e133b]
- Updated dependencies [e351466]
- Updated dependencies [37b154b]
- Updated dependencies [d85bde6]
- Updated dependencies [3fddcfc]
- Updated dependencies [29ae182]
- Updated dependencies [d02ecd8]
- Updated dependencies [5831727]
- Updated dependencies [d559fd3]
- Updated dependencies [5403c60]
- Updated dependencies [2b92665]
- Updated dependencies [7df2911]
- Updated dependencies [190e47e]
- Updated dependencies [238bcb3]
- Updated dependencies [ccf17c4]
- Updated dependencies [5b70223]
- Updated dependencies [d340948]
- Updated dependencies [9c5d293]
- Updated dependencies [bd2a39b]
- Updated dependencies [21efea9]
- Updated dependencies [767c9fb]
- Updated dependencies [112c2ae]
- Updated dependencies [57398c2]
- Updated dependencies [ccf17c4]
- Updated dependencies [bbe6397]
- Updated dependencies [87a21ff]
- Updated dependencies [ccf17c4]
- Updated dependencies [b6d7148]
- Updated dependencies [97671fb]
- Updated dependencies [b6d7148]
- Updated dependencies [0fcaae8]
- Updated dependencies [b324c70]
- Updated dependencies [56de8b3]
- Updated dependencies [16b766d]
- Updated dependencies [a15b419]
- Updated dependencies [6e6e1c2]
- Updated dependencies [7cd831b]
- Updated dependencies [e823be3]
- Updated dependencies [a0a7f8d]
- Updated dependencies [e6db4fc]
- Updated dependencies [4ee7ee8]
- Updated dependencies [654231e]
- Updated dependencies [e7b01dc]
- Updated dependencies [c3c90e0]
- Updated dependencies [b1ba757]
- Updated dependencies [99fc6ae]
- Updated dependencies [3983024]
- Updated dependencies [507a5c6]
- Updated dependencies [5f88a90]
- Updated dependencies [d0a3339]
- Updated dependencies [f61aacc]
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
  - @delino/sandrun-protos@0.0.1
  - sandrun-sdk@0.0.1
  - delino-i18n@0.1.0
