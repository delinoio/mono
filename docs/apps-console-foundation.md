# Delino Console foundation

## Scope

`apps/console/` is the browser application of [Delino Console](project-console.md). Product contracts continue to own their pages and operations. The directory layer shows access and activation at each product root. Until a product switches its API and pages, users still manage its resources at its original console.

## Runtime and Language

Use React, TypeScript, Rsbuild, Connect Query, Delino UI, Delino Auth and Delino i18n. Deploy static assets to Cloudflare Pages. Load only the selected product's module.

## Users and Operators

Users sign in once. Operators register one Logto SPA with the callback at `/callback` and allow the console origin on each API. Keep personal account and billing account management at `https://accounts.delino.io`.

Set `PUBLIC_LOGTO_ENDPOINT` and `PUBLIC_LOGTO_APP_ID` from `LOGTO_ENDPOINT` and `CONSOLE_LOGTO_APP_ID` for the `console` Pages project. For local development use `/apps/console` in Infisical and `pnpm --filter @apps/console dev`. Override `PUBLIC_API_ORIGIN` only with a trusted Accounts API origin. The audience stays `https://accounts.api.delino.io` with scope `accounts:organizations`. Missing configuration disables sign-in. The callback consumes a same-origin path from session storage once, never a query or fragment.

On sign-in ensure the personal organization, then list all pages of current memberships. Select the personal organization at `/`. Load a fresh document on organization change. Owners can create invitations, change roles, manage grants, rename and delete teams, and transfer ownership. Administrators can invite and remove ordinary members. Non-owners can leave. Share the invitation link with the intended recipient. Opening `/invite/{id}` requires explicit acceptance. Billing settings link to Accounts and do not create a billing link.

## Interfaces and Contracts

`/` selects an accessible organization. `/{slug}/` shows its product catalog. Product roots are `/{slug}/ownsand`, `/{slug}/sandrun`, `/{slug}/sandcrew`, `/{slug}/sandflow` and `/{slug}/gateway`. Each has its own overview, navigation, settings and resource routes. Organization settings use `/{slug}/settings/{members,permissions,billing}`. Preserve the selected organization on product switches. Resolve an incoming route against current membership before showing resource data. Do not redirect an inaccessible deep link to the same resource in a different organization.

The catalog supplies route builders, navigation and lazy entry points. Product modules use these interfaces, not another product's internals. A link from a run to a session uses the organization recorded for that attempt. Keep invitation handoffs, GitHub installation callbacks and push notification targets distinct from sign-in.

Listing products does not provision resources. Use the first successful device registration, runner configuration, agent setup, workflow save or hosted workspace creation to record use. A failed operation, a page view and a delegated operation for a different product do not activate a product. A product retries an unacknowledged activation after its local commit. A repeated notification does not change the original activation.

## Storage

Scope query keys and subscriptions by subject, organization ID and product. Cancel subscriptions and discard old forms, secrets and cached results on identity or organization change. A saved route or product preference does not prove access.

## Security

Request an access token for the receiving API only. A product rechecks current membership and product access server-side and enforces its own ownership policy. Do not use a catalog entry, organization role alone or product activation as authorization. On a failed access check do not serve cached private data.

## Logging

Record the product and operation for failures. Never log tokens, invitation links, credentials or user content.

## Build and Test

Validate the application with workspace type checks, builds, unit tests and browser tests. Cover direct links, identity and organization changes during a pending request, revoked roles, first use, retries and cross-product navigation. Test delegated work separately from direct API access.

## Dependencies and Integrations

The shell calls Accounts for organization state. Each module connects directly to its own API. Hosted Gateway may reuse embedded Gateway pages without changing the self-hosted identity model.

The SandFlow route loads `@apps/sandflow/embed` with a separate query cache. It requests `sandflow:use` for `https://sandflow.api.delino.io`, sends the verified directory ID in `Delino-Organization-Id` and never sends the Accounts token to SandFlow. `PUBLIC_SANDFLOW_API_ORIGIN` can override the trusted API origin, not the audience. Use this route with the [shared-directory configuration](servers-sandflow-api-foundation.md#shared-directory). A denied check or an unavailable directory removes the workflow view.

Gateway Cloud loads the hosted workspace and Hybrid installation pages at `/{slug}/gateway`. Request `gateway:manage` for `https://gateway.api.delino.io`. `PUBLIC_GATEWAY_API_ORIGIN` can change the trusted API origin, not the audience. Use [shared directory mode](servers-gateway-api-contract.md#shared-directory) on the receiving API. The Access page lets a Gateway administrator create the first team and workspace.

SandCrew loads `@apps/sandcrew/embed` at `/{slug}/sandcrew`, using `sandcrew:use` for `https://sandcrew.api.delino.io`. Override the trusted origin with `PUBLIC_SANDCREW_API_ORIGIN`. Enable [shared directory mode](servers-sandcrew-api-foundation.md#shared-directory). The web push worker sends an organization ID and session ID to the shell, which resolves the current slug only after sign-in and an access check.

## Change Triggers

Update this contract when routes, module boundaries or shared session behavior change.

## References

- [Organization API](protos-accounts-api-contract.md#shared-organizations)
- [Browser sign-in](repository-auth-contract.md#browser-sign-in-sessions)
