// SPDX-License-Identifier: Apache-2.0

/**
 * The access token could not be refreshed because of a transient failure,
 * such as a network error or an unavailable identity provider. The session
 * itself may still be valid, so a later request can succeed.
 */
export class TokenRefreshError extends Error {
  constructor(cause: unknown) {
    super("access token refresh failed", { cause });
    this.name = "TokenRefreshError";
  }
}

/**
 * Reads the HTTP status of the response that the SDK error keeps in `cause`.
 * Read it defensively: the value must be an object with a numeric `status`.
 */
export function responseStatus(cause: unknown): number | undefined {
  if (typeof cause !== "object" || cause === null) return undefined;
  const { status } = cause as { status?: unknown };
  return typeof status === "number" ? status : undefined;
}

/** Throttling (429) and server errors (5xx) can succeed on a later request. */
function isTransientHttpStatus(status: number): boolean {
  return status === 429 || (status >= 500 && status <= 599);
}

/**
 * Tells a transient token refresh failure from an ended session. The SDK
 * rejects with a `TypeError` when `fetch` cannot reach the provider and with an
 * `AbortError` or `TimeoutError` when the request times out. For a response
 * that is not OK it rejects with a `LogtoRequestError`, or with a `LogtoError`
 * when the body is JSON without a string `code` and `message`, such as an
 * OAuth `{error}` body. Both keep the response in `cause` (the pinned SDK patch
 * adds it to `LogtoError`), so the HTTP status decides: a rate limit (429) and
 * a server error (5xx) are transient, and every other status is not, whatever
 * the body says. A plain-text answer also has the code `rate_limited` or
 * `http_error_<status>`, which decides only when `cause` has no status. A
 * missing refresh token (`LogtoClientError`) and an OAuth rejection such as
 * `invalid_grant` (HTTP 400 or 401) mean that the session ended.
 */
export function isTransientTokenError(error: unknown): boolean {
  if (!(error instanceof Error)) return false;
  // `@logto/react` does not export the SDK's error guard, so match the
  // documented error names. Replace this with the guard when it is exported.
  if (error.name === "LogtoRequestError" || error.name === "LogtoError") {
    const status = responseStatus(error.cause);
    // A JSON error body chooses its own code, so read it only without a status.
    if (status !== undefined) return isTransientHttpStatus(status);
    const { code } = error as Error & { code?: unknown };
    return (
      code === "rate_limited" ||
      (typeof code === "string" && /^http_error_5\d\d$/.test(code))
    );
  }
  return (
    error instanceof TypeError ||
    error.name === "AbortError" ||
    error.name === "TimeoutError"
  );
}
