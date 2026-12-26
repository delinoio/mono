# Browser sign-in

## Scope

`packages/delino-auth/` coordinates initial sign-in and the return from shared sign-out in Delino web apps, and classifies failed access token refreshes.

## Runtime and Language

React and TypeScript in the browser. Each app compiles the source with Rsbuild.

## Users and Operators

People who open a hosted web app with a Logto registration.

## Interfaces and Contracts

Call `useSignInOnEntry` in the app's persistent route component. The app selects eligible routes. The hook waits for session restoration and starts the app's sign-in action once if the user is signed out. It reports a pending attempt so the app can show its localized loading status. The action resolves on failure and exposes its existing manual retry. An excluded initial route, a restored session or an unavailable session store ends the check for that page load. Navigation, sign-out and later API errors do not start another automatic attempt.

`signOutToOrigin` uses the existing post-logout origin. The next load consumes the sign-out marker and skips automatic sign-in on the return to the root path. A failed sign-out removes the marker.

An app's `getAccessToken` rejects with `TokenRefreshError` when a refresh failed for a transient reason, so the app can keep the session and retry. `isTransientTokenError` decides this from the Logto SDK error of the refresh. A network failure (`TypeError`), a request abort or timeout, a rate limit (HTTP 429) and a server error (HTTP 500–599) are transient. Anything else, including a missing refresh token and an OAuth rejection such as `invalid_grant`, is not. For a `LogtoRequestError` or `LogtoError`, the HTTP status of the response in `cause` decides whatever the body says; the pinned `@logto/client` patch keeps that response in a `LogtoError`. `responseStatus` reads that status.

[OwnSand](apps-ownsand-console-foundation.md), [SandRun](apps-sandrun-console-foundation.md), [SandCrew](apps-sandcrew-console-foundation.md) and [Gateway Cloud](apps-delino-gateway-cloud-foundation.md) use `isTransientTokenError`. [Accounts](apps-accounts-foundation.md) also treats a request timeout (HTTP 408) as transient, so it keeps its own classifier and uses only `TokenRefreshError` and `responseStatus`.

## Storage

The tab's `sessionStorage` holds only a flag named `delino.sign-out-return` for this check. If the browser denies access, leave sign-in to the user. The marker never blocks sign-out.

## Security

The flag can only suppress an automatic redirect. Logto and the API retain all authentication and authorization checks. The package stores no URLs, identifiers or credentials.

## Logging

The package emits no logs. Apps keep their existing error reporting and never log callback parameters.

## Build and Test

Run `pnpm exec turbo run typecheck test --filter=delino-auth`. Test session restoration, repeated renders, excluded routes, storage failures, sign-out returns and each token refresh error shape.

## Dependencies and Integrations

React is a peer dependency. The apps supply their own Logto actions. The package does not import the Logto SDK; it matches the SDK errors by their documented names.

## Change Triggers

Update the project index when ownership changes and the consuming app contracts when route or token refresh behavior changes.

## References

- [Project index](project-delino-auth.md)
- [Repository defaults](repository-defaults.md)
- [Browser sign-in sessions](repository-auth-contract.md#browser-sign-in-sessions)
