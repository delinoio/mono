# Browser sign-in

## Scope

`packages/delino-auth/` shares the browser auth context, coordinates initial sign-in and the return from shared sign-out in Delino web apps, reads the pending sign-in session on the callback route, checks that the stored session can be read, classifies failed access token refreshes, attaches the access token to Connect requests, and validates the configured API and Logto origins.

## Runtime and Language

React and TypeScript in the browser. Each app compiles the source with Rsbuild.

## Users and Operators

People who open a hosted web app with a Logto registration.

## Interfaces and Contracts

`createAuthContext` creates one browser auth context for an app's `Auth` value. The returned `AuthContextProvider` supplies the value to its children, and the returned `useAuth` returns it; a component outside the provider throws `useAuth needs an auth provider`. An app calls the factory once at module level, so a context of one app is not visible to another. [Accounts](apps-accounts-foundation.md), [OwnSand](apps-ownsand-console-foundation.md), [SandRun](apps-sandrun-console-foundation.md), [SandCrew](apps-sandcrew-console-foundation.md) and [Gateway Cloud](apps-delino-gateway-cloud-foundation.md) use it.

Call `useSignInOnEntry` in the app's persistent route component. The app selects eligible routes. The hook waits for session restoration and starts the app's sign-in action once if the user is signed out. It reports a pending attempt so the app can show its localized loading status. The action resolves on failure and exposes its existing manual retry. An excluded initial route, a restored session or an unavailable session store ends the check for that page load. Navigation, sign-out and later API errors do not start another automatic attempt.

`signOutToOrigin` uses the existing post-logout origin. The next load consumes the sign-out marker and skips automatic sign-in on the return to the root path. A failed sign-out removes the marker.

`logtoSignInSessionState` tells a callback page, before it mounts the SDK hook, whether the stored Logto sign-in session in `sessionStorage` names this address (`Pending`), does not (`None`) or cannot be read (`Invalid`). It applies the rules of `@logto/client` 3.2.x: the current key `logto:<appId>:<session key name>`, else the legacy key `logto:<appId>`; a missing or empty value is `None`; a value that is not an object with string `redirectUri`, `codeVerifier` and `state` fields, a denied or missing `sessionStorage` and a throwing read are `Invalid`. The app passes the session key name (`PersistKey.SignInSession` of the SDK). [OwnSand](apps-ownsand-console-foundation.md), [SandRun](apps-sandrun-console-foundation.md), [SandCrew](apps-sandcrew-console-foundation.md), [Gateway Cloud](apps-delino-gateway-cloud-foundation.md) and [SandFlow](apps-sandflow-console.md) use it. [Accounts](apps-accounts-foundation.md) treats an empty stored value as unreadable, so it keeps its own reader.

`canReadLogtoSession` tells an app, before it mounts the SDK provider, whether the browser allows the read of the SDK's ID token (`logto:<appId>:<ID token key name>` in `localStorage`). `@logto/react` 4.1.3 leaves its provider loading when that read rejects, so the app reports that sign-in is unavailable instead. The read changes nothing, and the app passes the key name (`PersistKey.IdToken` of the SDK). Accounts, OwnSand, SandRun, SandCrew, Gateway Cloud and SandFlow use it. Remove the check when the SDK handles denied storage.

An app's `getAccessToken` rejects with `TokenRefreshError` when a refresh failed for a transient reason, so the app can keep the session and retry. `isTransientTokenError` decides this from the Logto SDK error of the refresh. A network failure (`TypeError`), a request abort or timeout, a rate limit (HTTP 429) and a server error (HTTP 500–599) are transient. Anything else, including a missing refresh token and an OAuth rejection such as `invalid_grant`, is not. For a `LogtoRequestError` or `LogtoError`, the HTTP status of the response in `cause` decides whatever the body says; the pinned `@logto/client` patch keeps that response in a `LogtoError`. Without a status in `cause`, only the codes `rate_limited` and `http_error_500`–`http_error_599` are transient. `responseStatus` reads that status.

[OwnSand](apps-ownsand-console-foundation.md), [SandRun](apps-sandrun-console-foundation.md), [SandCrew](apps-sandcrew-console-foundation.md) and [Gateway Cloud](apps-delino-gateway-cloud-foundation.md) use `isTransientTokenError`. [Accounts](apps-accounts-foundation.md) also treats a request timeout (HTTP 408) as transient, so it keeps its own classifier and uses only `TokenRefreshError` and `responseStatus`.

`createAccessTokenInterceptor` from `delino-auth/connect` is the Connect interceptor that sends the access token to one API origin. It rejects a request for another origin with `PermissionDenied` before it asks for a token. A `TokenRefreshError` becomes `Unavailable` with that error as its cause, another error of the token source passes unchanged, and a missing token becomes `Unauthenticated`. A request that fails in these ways is not sent. An app can pass a check that runs after the token is in the request header, with no `await` before the send; the check throws to stop the request. [Accounts](apps-accounts-foundation.md), [OwnSand](apps-ownsand-console-foundation.md), [SandRun](apps-sandrun-console-foundation.md) and [SandCrew](apps-sandcrew-console-foundation.md) use it. [Gateway Cloud](apps-delino-gateway-cloud-foundation.md) reports an ended session from its own interceptor, so it does not use it.

`resolveOrigin` from `delino-auth/origin` validates a build-time origin setting of a console and returns the normalized origin. It trims surrounding whitespace and uses the given default for an unset or blank value. It accepts an HTTP or HTTPS origin written as `scheme://host[:port][/]`. It rejects credentials, a path, a query, a fragment, a backslash, another count of slashes after the scheme, an `@` or ASCII control character in the authority, and a colon with no port. An error names the setting and omits its value. [OwnSand](apps-ownsand-console-foundation.md), [SandRun](apps-sandrun-console-foundation.md), [SandCrew](apps-sandcrew-console-foundation.md) and [Gateway Cloud](apps-delino-gateway-cloud-foundation.md) use it. The module imports nothing, so the Rsbuild configuration of an app can load it.

`secureOrigin` from `delino-auth/origin` validates an API or Logto origin that must use HTTPS outside a loopback address and returns the normalized origin. It accepts an origin written as `http://host[:port][/]` or `https://host[:port][/]` whose scheme is HTTPS or whose host is `127.0.0.1`, `localhost` or `[::1]`. It rejects surrounding whitespace, user information, a path, a query, a fragment, a backslash and another count of slashes after the scheme. Unlike `resolveOrigin`, it applies no default, accepts a colon with no port and does not name the setting in its error; a value that is not a URL fails with the error of the URL parser. The [Console](apps-console-foundation.md) and its [SandFlow](apps-sandflow-console.md) module use it.

## Storage

For the automatic sign-in check, the tab's `sessionStorage` holds only a flag named `delino.sign-out-return`. The callback reader only reads the SDK's session record and writes nothing. The session read check reads the SDK's ID token key in `localStorage` and writes nothing. If the browser denies access, leave sign-in to the user. The marker never blocks sign-out.

## Security

The flag can only suppress an automatic redirect. Logto and the API retain all authentication and authorization checks. The callback reader compares the recorded redirect URI with the current address and returns only the classification. The package stores no URLs, identifiers or credentials.

## Logging

The package emits no logs. Apps keep their existing error reporting and never log callback parameters.

## Build and Test

Run `pnpm exec turbo run typecheck test --filter=delino-auth`. Test session restoration, repeated renders, excluded routes, storage failures, sign-out returns, each stored sign-in session shape, a denied session read, the provider value and outside-provider error of the auth context, each token refresh error shape, each outcome of the access token interceptor and each accepted and rejected origin form of both origin checks.

## Dependencies and Integrations

React is a peer dependency. `@connectrpc/connect` is a peer dependency of the `delino-auth/connect` export only; the root export does not import it. The apps supply their own Logto actions. The package does not import the Logto SDK; it matches the SDK errors by their documented names, and the app passes the SDK's session key name to the callback reader and its ID token key name to the session read check.

## Change Triggers

Update the project index when ownership changes and the consuming app contracts when route, callback or token refresh behavior changes. Check the callback reader against `@logto/client` when the SDK version changes.

## References

- [Project index](project-delino-auth.md)
- [Repository defaults](repository-defaults.md)
- [Browser sign-in sessions](repository-auth-contract.md#browser-sign-in-sessions)
