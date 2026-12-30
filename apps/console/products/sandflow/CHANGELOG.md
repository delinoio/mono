# @apps/sandflow

## 0.2.1

### Patch Changes

- 951bc28: Reject whitespace-only workflow names and goal text before saving.

## 0.2.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

### Patch Changes

- 7611b3f: Open settings and switch products in the same organization without reloading Console or repeating the initial organization requests. Remove each product's styles when leaving it.
- 55307f2: Show workflow source and constraints size limits before saving oversized drafts.
- Updated dependencies [6b32813]
  - delino-i18n@0.2.0

## 0.1.7

### Patch Changes

- ef82335: Use a lowercase UUID v7 for each SandFlow delivery. Update custom clients that send random UUIDs. Select the organization in Console to list its Linux profiles. Console shows the complete JSON for results that do not match the command or agent format.

  Finish active runs before you update the worker. The worker now sends manager evidence as an array and limits each result to 16 KiB. A command or agent attempt fails if the executor returns no result. The archive meter counts only verified archives with a stored organization ID.

- Updated dependencies [53d055a]
- Updated dependencies [fbc6d36]
- Updated dependencies [ef82335]
  - delino-i18n@0.1.10
  - delino-ui@0.0.9
  - @delino/sandflow-protos@0.0.2

## 0.1.6

### Patch Changes

- 0c89286: Explain that workflow memory is only provided to Goal workflow managers.
- 66696fa: Keep a pending workflow draft when the owner switches views after a newer revision arrives. Show a rejected save when the owner returns to Edit.
- Updated dependencies [2453a60]
- Updated dependencies [68b2ed1]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
  - delino-ui@0.0.8
  - delino-i18n@0.1.9

## 0.1.5

### Patch Changes

- 97e732f: Close the mobile navigation menu when you use browser Back or Forward, so that you can see and use the restored page.
- 84d497c: Keep the mobile navigation menu closed after you widen the window to the desktop layout and return to the compact width. Before, the menu opened again and took focus.
- 3463a8d: Say in the SandFlow workflow editor to allow the runner profile in SandCrew, which is the word that the SandCrew settings use.
- 1580708: Bind the memory deletion confirmation to the revision that the owner reviewed.
- ba8eacb: Discard the cached search results of a SandFlow memory document when the owner deletes it, so a repeated search no longer shows the deleted revisions.
- d30f80c: Close the compact navigation drawer when New opens the SandFlow workflow editor.
- ba8eacb: Cancel the SandFlow memory deletion prompt for good when its document disappears, so a recreated document no longer reopens it.
- 4783910: Keep long SandFlow workflow names inside their own selection buttons in the workflow list.
- 55eb02a: Disable New in SandFlow while the editor of a new workflow is showing, so that another New does not silently keep the unsaved draft.
- 5483903: Clear the error of a rejected SandFlow memory edit when you discard the draft.
- 4783910: Tell a SandFlow event delivery apart from a manual start in the run trigger selector, even when the event is named like the manual option.
- 066336f: Say in the SandFlow workflow editor that a Linux runner profile is required while Save is disabled without one.
- 5483903: Report a SandFlow memory search over 512 bytes, and do not show a failed search as an empty result.
- ee8e391: Flag a TypeScript workflow without an async default export in the editor and keep Save disabled until it has one.
- 55eb02a: Report a SandFlow editor draft that a newer workflow revision made stale and disable Save before a save that the server would reject.
- 55eb02a: Flag a SandFlow workflow whose saved runner profile is no longer listed, and keep Save disabled until the owner selects a listed profile.
- dffdcfa: Keep the run that the SandFlow service acknowledged for a cancel, approval or retry visible when the following read fails, so a cancelled run no longer offers approval or cancel actions.
- 5483903: Keep a confirmed SandFlow memory edit visible when the following history refresh fails, and offer to retry the refresh.
- fafef5e: Keep the SandFlow goal delegation choice when switching the authoring mode to TypeScript and back.
- 55eb02a: Keep an unsaved SandFlow draft typed into the editor of an empty workflow library when a refresh finds a workflow.
- 55eb02a: Keep the retry action of a failed SandFlow workflow list read in the sidebar while the editor of a new workflow is showing.
- dffdcfa: Show the numbers in SandFlow run payloads, results and outputs exactly as the service stored them, so an integer above 2^53 no longer rounds.
- 3ecb460: Keep unsaved SandFlow workflow edits, run input, selected trigger and memory draft while switching between Edit, Memory and Runs.
- dffdcfa: Report SandFlow event data over 65,536 UTF-8 bytes at the input field and keep Send disabled, instead of sending a request that the server rejects.
- 55eb02a: Limit a SandFlow event name to 200 UTF-8 bytes in the editor and report a longer one at the event name field instead of sending a request that the server rejects.
- ba8eacb: Report a SandFlow memory document over 65,536 UTF-8 bytes at the editor and keep Save disabled, instead of sending a request that the server rejects.
- 4783910: Translate the format and size hint in the label of the SandFlow manual result field.
- fafef5e: Explain the 200 UTF-8 byte limit of a SandFlow workflow name at the name field instead of failing the save with a generic error.
- 3ecb460: Load the current SandFlow workflow after a save conflict, so that reopening Edit starts from the newer revision.
- dffdcfa: Reset the SandFlow run trigger to Manual when the workflow changes or removes its event, so a chosen event no longer applies silently to a different event name.
- 5483903: Show the newer SandFlow memory revision after a conflicting edit, so discarding the draft restores the current document.
- c74b22b: Bring a newly saved SandFlow workflow into view in the workflow list.
- fafef5e: Report a blank SandFlow workflow name at the name field, and bring the invalid field or a failed save into view after submitting.
- c74b22b: Report SandFlow run input above 64 KiB and keep Start run disabled for it.
- 066336f: Show both the schedule and the event trigger in the SandFlow workflow list when a workflow has both.
- dffdcfa: Show every field of a SandFlow step result. A result with extra keys next to the command or agent fields now shows its complete JSON instead of only the compact view.
- 55eb02a: Show a failed first SandFlow workflow list read and its retry action in the content area, so that a compact viewport with the navigation drawer closed does not show a blank page.
- 3ecb460: Warn that a SandFlow workflow may already exist when a create gets no definite answer, and ask for confirmation before sending another one.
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
  - delino-ui@0.0.7
  - delino-i18n@0.1.8
  - delino-auth@0.0.5

## 0.1.4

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

## 0.1.3

### Patch Changes

- 568bac1: Scope SandFlow console CSS under `.sandflow-root`, move the workflow library into `AppSidebar` inside `AppShell`, replace mobile run carousels with a run selector `<select>` at `<= 900px`, replace native confirm dialogs with `AlertDialog`, suppress mobile/touch `autoFocus`, and improve code block horizontal scrolling, step summary alignment, and inline validation layouts.

## 0.1.2

### Patch Changes

- Updated dependencies [bd4edd2]
- Updated dependencies [2fca572]
- Updated dependencies [6e624e5]
- Updated dependencies [0ec5868]
- Updated dependencies [9cf58c2]
  - delino-i18n@0.1.6
  - delino-ui@0.0.5
  - delino-auth@0.0.4

## 0.1.1

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- d20cdd7: Author and monitor durable TypeScript and goal workflows, recover failed steps and manage workflow memory.
- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.
- Updated dependencies [81eca3a]
- Updated dependencies [d20cdd7]
- Updated dependencies [d94298e]
  - delino-ui@0.0.4
  - @delino/sandflow-protos@0.0.1
  - delino-auth@0.0.3
