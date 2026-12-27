# SandFlow web console

## Scope

The `sandflow-console` component lives in `apps/sandflow/` (`@apps/sandflow`). Workflow owners use https://sandflow.delino.io to write a goal or a TypeScript workflow, follow live runs, and manage each workflow's memory.

## Runtime and Language

The console is a React and TypeScript single-page application. Rsbuild produces static assets for the Cloudflare Pages project `sandflow-console`. Reads use Connect Query and React Query. The [localization contract](repository-localization-contract.md) applies to every page. Development uses `https://sandflow.delino.localhost` through Portless, with `127.0.0.1:14000` for direct development.

## Users and Operators

A workflow belongs to the signed-in user. Operators configure the Logto single-page application and the callback at `/callback`. The production build maps `LOGTO_ENDPOINT` and `SANDFLOW_CONSOLE_LOGTO_APP_ID` to `PUBLIC_LOGTO_ENDPOINT` and `PUBLIC_LOGTO_APP_ID`. Development uses the Infisical folder `/apps/sandflow`. Set `PUBLIC_API_ORIGIN` to use the local API.

## Interfaces and Contracts

Before automatic sign-in, run the [in-app browser script](packages-delino-ui-foundation.md#in-app-browsers). Sign-in callbacks stay in the original browser.

- The root shows the workflow list and editor. Owners can set a goal and constraints or edit TypeScript, select the SandRun execution context, and configure schedule and event triggers. Starting a run uses a UUID v7 request ID. The console retains the ID for another attempt after a failed response with unchanged input.
- The run view polls the selected run while active. It orders steps as the server recorded them, nests children and groups parallel work. Each step retains its own attempts, times, execution device, errors and results. Session links open SandCrew. Owners can retry a paused step, answer an approval, deliver event data, or cancel the run. When a retry could duplicate a side effect, owners can supply the result of a paused command or agent as JSON up to 64 KiB. The timeline marks that attempt as manual. Historical SandCrew links use the organization pinned at run start. Lists offer more pages when the server returns a continuation token.
- Workflow memory uses Markdown. Owners can inspect earlier revisions, search them, edit the current text or delete it. Changing the workflow resets the editor and the selected run.
- All requests use `WorkflowService` from `@delino/sandflow-protos`. The API origin defaults to `https://sandflow.api.delino.io`.

## Storage

When [Console](apps-console-foundation.md) loads `@apps/sandflow/embed`, it supplies a dedicated transport, query cache, language and organization. The editor uses that organization for profile lookup and new workflows. It does not show a second organization selector. The standalone app keeps its selector until the service switches directories.

React Query keeps per-session data in memory. The console keeps drafts in component state and saves the language under `delino.language`. The server owns workflow revisions and durable execution. Closing a tab does not stop a run.

## Security

Logto uses resource `https://sandflow.api.delino.io` and scope `sandflow:use`. The console uses [delino-auth](packages-delino-auth-foundation.md) for entry, shared sign-out and transient token errors. It sends tokens only to the configured origin and links to Delino Accounts for account settings. The browser displays user content, workflow code and agent output as text. It never executes a workflow. Server authorization applies to all reads and actions.

## Logging

Show request failures in the affected view. Never log tokens, prompts, workflow code, memory, event input or step output.

## Build and Test

Run `pnpm --filter @apps/sandflow dev` to develop. Run the package scripts `build`, `typecheck` and `test` to validate the bundle, generated API usage, catalogs, run rendering and owner actions. Deployment acceptance also needs a real Logto registration, the Pages project and the SandFlow API.

## Dependencies and Integrations

The console uses the shared UI, authentication and localization packages, and the generated SandFlow client. SandRun owns runner profiles. SandCrew owns the agent conversation.

## Change Triggers

Update this contract when routes, authentication, state retention, ownership, triggers or run controls change. Update the project index and API contract when a change affects the public API.

## References

- [SandFlow project](project-sandflow.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Configuration](repository-environment-contract.md)
