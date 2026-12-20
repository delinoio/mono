# Browser sign-in

## Scope

`packages/delino-auth/` coordinates initial sign-in and the return from shared sign-out in Delino web apps.

## Runtime and Language

React and TypeScript in the browser. Each app compiles the source with Rsbuild.

## Users and Operators

People who open a hosted web app with a Logto registration.

## Interfaces and Contracts

Call `useSignInOnEntry` in the app's persistent route component. The app selects eligible routes. The hook waits for session restoration and starts the app's sign-in action once if the user is signed out. It reports a pending attempt so the app can show its localized loading status. The action resolves on failure and exposes its existing manual retry. An excluded initial route, a restored session or an unavailable session store ends the check for that page load. Navigation, sign-out and later API errors do not start another automatic attempt.

`signOutToOrigin` uses the existing post-logout origin. The next load consumes the sign-out marker and skips automatic sign-in on the return to the root path. A failed sign-out removes the marker.

## Storage

The tab's `sessionStorage` holds only a flag named `delino.sign-out-return` for this check. If the browser denies access, leave sign-in to the user. The marker never blocks sign-out.

## Security

The flag can only suppress an automatic redirect. Logto and the API retain all authentication and authorization checks. The package stores no URLs, identifiers or credentials.

## Logging

The package emits no logs. Apps keep their existing error reporting and never log callback parameters.

## Build and Test

Run `pnpm exec turbo run typecheck test --filter=delino-auth`. Test session restoration, repeated renders, excluded routes, storage failures and sign-out returns.

## Dependencies and Integrations

React is a peer dependency. The apps supply their own Logto actions.

## Change Triggers

Update the project index when ownership changes and the consuming app contracts when route behavior changes.

## References

- [Project index](project-delino-auth.md)
- [Repository defaults](repository-defaults.md)
- [Browser sign-in sessions](repository-auth-contract.md#browser-sign-in-sessions)
