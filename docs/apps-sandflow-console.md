# SandFlow web console

## Scope

The `sandflow-console` component lives in `packages/console-sandflow/` (`@console/sandflow`). Workflow owners use https://console.delino.io/orgs/{slug}/sandflow to write a goal or a TypeScript workflow, follow live runs, and manage each workflow's memory.

## Runtime and Language

`@console/sandflow/embed` is the only entry point for `/orgs/{slug}/sandflow`. The [Console contract](apps-console-foundation.md) owns navigation, shared organization management, sign-in, language and deployment.

The React and TypeScript module loads through [Console](apps-console-foundation.md). Reads use Connect Query and React Query. The [localization contract](repository-localization-contract.md) applies to every page.

## Users and Operators

A workflow belongs to the signed-in user. Use the Console Logto registration and set `PUBLIC_SANDFLOW_API_ORIGIN` to select a local API.

## Interfaces and Contracts

Console runs the [in-app browser script](packages-delino-ui-foundation.md#in-app-browsers) before automatic sign-in. Sign-in callbacks stay in the original browser.

- The root shows the workflow list and editor. After a new workflow is saved, the list scrolls to its row. On compact viewports, choosing New or a workflow in the navigation drawer closes the drawer and shows the editor or that workflow. When the first read of the workflow list fails, the content area shows the error and a retry action, so that they stay visible while a compact viewport keeps the navigation drawer closed. While the editor of a new workflow is showing, the navigation sidebar keeps the error and the retry action, so that the owner can still retry the read. An unsaved draft typed into the editor of an empty library stays when a refresh finds a workflow, and only the owner replaces it by opening a workflow. While the editor of a new workflow is showing, New stays disabled, so that another New cannot keep the draft without a sign. Opening a workflow or saving the draft enables it again. Owners can set a goal and constraints or edit TypeScript, select the SandRun execution context, and configure schedule and event triggers. Switching the authoring mode keeps the delegation choice of the goal draft. A saved TypeScript workflow never allows delegation. A TypeScript workflow must start with an async default export, as the SandFlow worker requires. When the source lacks it, the editor says so beside the source field and keeps Save disabled, so that the workflow never appears runnable without it. Saving requires a Linux runner profile. While the draft has none, Save stays disabled and the editor says beside it that a profile is required. When every page of the runner profile list has loaded and the draft's profile is not in it, the editor shows no selection, says beside the profile field that the profile is no longer available and keeps Save disabled until the owner selects a listed profile. While the list is incomplete or its read failed, the saved profile ID stays selected. A workflow name holds up to 200 UTF-8 bytes. The console reports a blank or longer name at the name field and does not send it. A goal or TypeScript source holds up to 128 KiB (131,072 UTF-8 bytes), and goal constraints hold up to 16 KiB (16,384 UTF-8 bytes). The console reports an oversized source or constraints value at its field and keeps Save disabled. An event name holds up to 200 UTF-8 bytes as well. The console trims surrounding whitespace from an event name before saving it and measures the 200-byte limit after trimming. It reports a longer event name at the event name field, moves focus there on a submission and does not send it. A submission that the name stops or that the server rejects moves focus to the name field or the error and scrolls it into view. A create that fails without a definite rejection, such as a lost response, may have stored the workflow. The console then warns about the unknown result, reads the workflows again and asks for confirmation before it sends another create. When a newer revision of the open workflow arrives while the editor holds an unsaved draft of an older one, the editor reports the conflict, disables Save and keeps the draft for copying until the owner leaves Edit. A save against an older workflow revision loads the current workflow. The editor keeps the rejected draft for copying and says that leaving Edit discards it, so that reopening Edit starts from the newer revision. Switching to another view during a pending save keeps the draft and any eventual rejection, even if a newer workflow revision arrives before the save finishes. On return, the owner can retry a failed save if the draft still matches the current revision. If the draft conflicts with a newer revision, the owner can copy it before leaving Edit again. The workflow list names the authoring mode and every configured trigger of each workflow, so a workflow with a schedule and an event trigger shows both. A workflow without either one is labelled as manual. The trigger selector of the run view names the event option as an event, so an event delivery stays distinct from a manual start even when the event name matches the manual label. When the workflow's event name changes or the event is removed, the selector returns to Manual, so a choice never applies to another event. Starting a run uses a UUID v7 request ID. The console retains the ID for another attempt after a failed response with unchanged input. Run input holds up to 65,536 UTF-8 bytes of JSON. The console reports longer input at the input field and does not start a run.
- The run view polls the selected run while active. It orders steps as the server recorded them, nests children and groups parallel work. Each step retains its own attempts, times, execution device, errors and results. A result with exactly the command fields (a safe integer `exitCode` and strings `stdout` and `stderr`) or exactly the two agent string fields (`sessionId`, `text`) keeps a compact view. A result with any other key shows its complete JSON, so no field stays hidden. The console prints stored JSON with its original number tokens, so an integer above 2^53 keeps every digit. Session links open SandCrew. Owners can retry a paused step, answer an approval, deliver event data, or cancel the run. The timeline shows the run that the server acknowledged for such an action even when the following read fails, so a cancelled run no longer offers actions. The console then reports the failed read. Event data holds up to 65,536 UTF-8 bytes of JSON. The console reports longer data at the input field and does not send it. When a retry could duplicate a side effect, owners can supply the result of a paused command or agent as JSON up to 64 KiB. The timeline marks that attempt as manual. SandCrew links use only the organization pinned at run start. If that ID is missing, the console shows the session ID without a link. Lists offer more pages when the server returns a continuation token.
- Workflow memory uses Markdown. Goal workflow managers read the document at the start of every run; TypeScript workflows do not receive it. Owners can inspect earlier revisions, search them, edit the current text or delete it. A save against an older revision loads the newer revision and keeps the draft, so the owner can copy it. Discarding a draft also clears the error of its rejected save and reads the saved document again. A deletion confirmation is bound to the revision that the owner reviewed. It sends that revision and closes for good when its document disappears or another client saves a newer revision, so a document that another client recreates never reopens it and the owner never deletes text that they did not review. While the editor holds a draft of an older revision than the saved document, Delete stays disabled until the owner discards the draft. A deletion also discards the cached results of every earlier search of that memory, so repeating a search never shows a deleted revision, even when its new read is slow or fails. A confirmed edit or deletion stays visible when the following history read fails. The console then reports the failed refresh, separately from a failed save, and offers a retry. A memory document holds up to 65,536 UTF-8 bytes. The editor reports a longer document and keeps Save disabled instead of sending a request that the server rejects. A search accepts up to 512 UTF-8 bytes. The console reports a longer query without sending it, and shows an empty history only after a successful read. The Edit, Memory and Runs views of one workflow keep their unsaved workflow text, run input, selected trigger, memory draft and selected run while the owner switches between them. An unchanged editor follows newer revisions. A hidden view does not poll, and reads its runs or memory, including the result of an active memory search, again when it returns. Changing the workflow resets the editor, the memory draft, the run input and the selected run.
- All requests use `WorkflowService` from `@delino/sandflow-protos`. The API origin defaults to `https://sandflow.api.delino.io`.

## Storage

When [Console](apps-console-foundation.md) loads `@console/sandflow/embed`, it supplies a dedicated transport, query cache, language and organization. The editor requires that organization for profile lookup, new workflows and links to SandRun and SandCrew. Only Console selects the organization.

React Query keeps per-session data in memory. The console keeps drafts in component state and saves the language under `delino.language.selection`. The server owns workflow revisions and durable execution. Closing a tab does not stop a run.

## Security

Logto uses resource `https://sandflow.api.delino.io` and scope `sandflow:use`. The Console shell uses [delino-auth](packages-delino-auth-foundation.md) for entry, shared sign-out and transient token errors. It sends tokens only to the configured origin and links to Delino Accounts for account settings. The browser displays user content, workflow code and agent output as text. It never executes a workflow. Server authorization applies to all reads and actions.

## Logging

Show request failures in the affected view. Never log tokens, prompts, workflow code, memory, event input or step output.

## Build and Test

Run `pnpm --filter @apps/console dev` to develop. Build `@apps/console` and run the module scripts `typecheck` and `test` to validate the bundle, generated API usage, catalogs, run rendering and owner actions. Deployment acceptance also needs a real Logto registration, the Pages project and the SandFlow API.

## Dependencies and Integrations

The console uses the shared UI, authentication and localization packages, and the generated SandFlow client. SandRun owns runner profiles. SandCrew owns the agent conversation.

## Change Triggers

Update this contract when routes, authentication, state retention, ownership, triggers or run controls change. Update the project index and API contract when a change affects the public API.

## References

- [SandFlow project](project-sandflow.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Configuration](repository-environment-contract.md)
