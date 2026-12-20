# Delino Gateway Web console

## Scope

The web console lives in `apps/delino-gateway/`.

## Runtime and Language

Embed static HTML, CSS and browser JavaScript in Go. No separate Pages deployment or client build is needed.

## Users and Operators

Workspace operators using keyboard, screen reader, desktop or mobile.

## Interfaces and Contracts

Use same-origin Connect requests. Show effective grants, decisions, usage and permitted next actions. Preserve request IDs on failures. Distinguish empty, loading, stale, denied and failed states. Apply Toss guidance and WCAG 2.2 AA.

Keep Access available without a workspace. Use the signed-in account and current organization and team grants from `identity.list` for personal and scope actions.

Send `CreateOnly: true` on both provider creation forms. The gateway checks the name in the configuration transaction so a partial form cannot replace an existing provider.

Keep the navigation and forms in sync with every v1 management action. Offer Hybrid controls to the installation owner on Access. Require both workspace management and credential management for restore and rollback. Keep confirmations bound to the exact preview input. Show model comparisons and Playground results side by side.

## Storage

For local password login, store only the session ID in the tab's session storage. The browser sends the matching HttpOnly cookie to the management endpoint. On reload or history restoration, fetch the current directory and permissions with `identity.list`. Clear the ID on sign-out, self-revocation or authentication failure. If tab storage is unavailable, keep the ID in memory for the current page.

Keep bearer tokens and temporary secrets in memory only. Never cache authenticated responses.

## Security

Render untrusted fields as text. Mask credentials except at one-time issuance. Do not include credentials in URLs.

## Logging

Display sanitized errors. Omit request payloads and key material from telemetry.

## Build and Test

Run pnpm test in the app and at the root. Check focus, Escape, keyboard and screen reader behavior.

## Dependencies and Integrations

Go embed and the management protocol.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
