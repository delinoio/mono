# delino-auth

## 0.0.6

### Patch Changes

- 0dcb2f3: Share the browser auth context helper between Accounts, OwnSand, SandRun, SandCrew and Gateway Cloud without changing behavior.

## 0.0.5

### Patch Changes

- 02ed7ee: Reject an API or sign-in origin setting that has a control character in its authority, as the SandRun console already does. Before, a trailing control character could hide an empty port.
- 3ba80e8: End the session when a token refresh fails with an HTTP status other than 429 or 5xx, even if the error body names a rate limit or a server error.

## 0.0.4

### Patch Changes

- 0ec5868: Share the Connect interceptor that sends the access token to the API in `delino-auth`. The web apps behave as before.
- 9cf58c2: The web apps now share the check for a denied Logto session store.

## 0.0.3

### Patch Changes

- d94298e: Share the pending sign-in session check of the web consoles' sign-in callback through `delino-auth`. No behavior changes.

## 0.0.2

### Patch Changes

- c2a81b3: Share the access token refresh failure handling of the web consoles through `delino-auth`. No behavior changes.
