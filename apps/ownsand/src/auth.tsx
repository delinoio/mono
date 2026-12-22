// SPDX-License-Identifier: Apache-2.0
import { signOutToOrigin } from "delino-auth";
import { LogtoProvider, PersistKey, useLogto } from "@logto/react";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { API_RESOURCE, type LogtoSettings } from "./config.ts";
import { pendingInvitation } from "./invitation.ts";
import type { MessageKey } from "./text.ts";

/** The signed-in state that the console needs, independent of the provider. */
export interface Auth {
  isLoading: boolean;
  isAuthenticated: boolean;
  /** Browser policy prevented the initial Logto session read. */
  storageUnavailable?: true;
  /** The Logto user ID (`sub`) of the signed-in user. */
  userId: string | undefined;
  /**
   * Starts the sign-in redirect. The bridge reports a failure before the
   * redirect through `signInFailed` and resolves this call.
   */
  signIn(): Promise<void>;
  /**
   * Whether the latest `signIn` call failed before the redirect started. The
   * next `signIn` call clears it, and an error of another SDK request (a
   * token request or the callback) never sets it.
   */
  signInFailed: boolean;
  /** Starts shared sign-out, or returns the active attempt. It resolves on failure. */
  signOut(): Promise<void>;
  /**
   * Whether the latest shared sign-out failed before the redirect started.
   * The SDK clears the local session first, so the console can already show
   * the signed-out screen while this is true. The next `signOut` call clears
   * it.
   */
  signOutFailed: boolean;
  /**
   * A current access token for the control plane API resource. It resolves
   * to `undefined` when there is no usable session and rejects with
   * `TokenRefreshError` when a refresh failed for a transient reason.
   */
  getAccessToken(): Promise<string | undefined>;
}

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
function responseStatus(cause: unknown): number | undefined {
  if (typeof cause !== "object" || cause === null) return undefined;
  const { status } = cause as { status?: unknown };
  return typeof status === "number" ? status : undefined;
}

/** Throttling (429) and server errors (5xx) can succeed on a later request. */
function isTransientHttpStatus(status: number | undefined): boolean {
  return (
    status !== undefined && (status === 429 || (status >= 500 && status <= 599))
  );
}

/**
 * Tells a transient token refresh failure from an ended session. The SDK
 * rejects with a `TypeError` when `fetch` cannot reach the provider and with an
 * `AbortError` or `TimeoutError` when the request times out. For a response
 * that is not OK it rejects with a `LogtoRequestError`, or with a `LogtoError`
 * when the body is JSON without a string `code` and `message`, such as an
 * OAuth `{error}` body. Both keep the response in `cause` (the pinned SDK patch
 * adds it to `LogtoError`), so the HTTP status decides: a rate limit (429) and
 * a server error (5xx) are transient, whatever the body says. A plain-text
 * answer also has the code `rate_limited` or `http_error_<status>`. A missing
 * refresh token (`LogtoClientError`) and an OAuth rejection such as
 * `invalid_grant` (HTTP 400 or 401) mean that the session ended.
 */
export function isTransientTokenError(error: unknown): boolean {
  if (!(error instanceof Error)) return false;
  // `@logto/react` does not export the SDK's error guard, so match the
  // documented error names. Replace this with the guard when it is exported.
  if (error.name === "LogtoRequestError" || error.name === "LogtoError") {
    const { code } = error as Error & { code?: unknown };
    return (
      code === "rate_limited" ||
      (typeof code === "string" && /^http_error_5\d\d$/.test(code)) ||
      isTransientHttpStatus(responseStatus(error.cause))
    );
  }
  return (
    error instanceof TypeError ||
    error.name === "AbortError" ||
    error.name === "TimeoutError"
  );
}

const AuthContext = createContext<Auth | undefined>(undefined);

export function useAuth(): Auth {
  const auth = useContext(AuthContext);
  if (auth === undefined) {
    throw new Error("useAuth needs an auth provider");
  }
  return auth;
}

export function AuthContextProvider({
  value,
  children,
}: {
  value: Auth;
  children: ReactNode;
}) {
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

/** The message key of the notice of a build without a sign-in configuration. */
export const SIGN_IN_NOT_CONFIGURED =
  "signIn.notConfigured" satisfies MessageKey;

/** Path of the sign-in callback route. */
export const CALLBACK_PATH = "/callback";

/** What the SDK's stored sign-in session says about this address. */
export enum SignInSessionState {
  /** No redirect is pending: there is no stored session, or it is for another address. */
  None = "none",
  /** A readable session names this address, so the SDK completes a redirect. */
  Pending = "pending",
  /**
   * The stored session cannot be read, so the SDK hook would reject. This
   * includes a `sessionStorage` that the browser blocks.
   */
  Invalid = "invalid",
}

/**
 * The state of the SDK's stored sign-in session at this address.
 *
 * `useHandleSignInCallback` reports nothing when no redirect is pending: no
 * loading state, no error and no callback. Its `isLoading` is also `false`
 * for a render while a real redirect starts, so the hook state cannot tell
 * the two cases apart, and `@logto/react` exposes neither the client nor its
 * `isSignInRedirected` method. The console therefore applies the same rules
 * as `getSignInSession` and `isSignInRedirected` (`@logto/client` 3.2.x) to
 * the SDK's stored sign-in session: `sessionStorage` holds the session of
 * the application under the key `logto:<appId>:signInSession`, or under the
 * legacy key `logto:<appId>`. A missing or empty value is `None`. A value that
 * is not JSON, or not an object whose `redirectUri`, `codeVerifier` and
 * `state` are all strings, is `Invalid`: the client throws on it, and the hook
 * of `@logto/react` awaits `isSignInRedirected` outside its error handling, so
 * the failure would be an unhandled rejection and the page would stay blank
 * instead of showing the sign-in error. A valid session is `Pending` when its
 * `redirectUri` equals the origin and path of this address, and `None`
 * otherwise. A `sessionStorage` that throws, on access or on read, is
 * `Invalid`: the SDK reads the same storage and cannot tell whether a
 * redirect is pending, so the page shows the sign-in error and keeps the
 * address instead of leaving for the post-sign-in target. A readable storage
 * with no record is still `None`. Remove this check when `@logto/react`
 * exposes the client or the pending state, or handles an invalid session
 * itself.
 */
export function logtoSignInSessionState(
  appId: string,
  location: Pick<Location, "origin" | "pathname">,
  storage?: Pick<Storage, "getItem">,
): SignInSessionState {
  let stored: string | null;
  try {
    // Resolve the browser storage inside the guard: the `sessionStorage`
    // getter itself throws when the browser blocks storage access.
    const source = storage ?? window.sessionStorage;
    const key = `logto:${appId}`;
    stored =
      source.getItem(`${key}:${PersistKey.SignInSession}`) ??
      source.getItem(key) ??
      null;
  } catch {
    return SignInSessionState.Invalid;
  }
  if (stored === null || stored === "") return SignInSessionState.None;
  let session: unknown;
  try {
    session = JSON.parse(stored);
  } catch {
    return SignInSessionState.Invalid;
  }
  if (typeof session !== "object" || session === null) {
    return SignInSessionState.Invalid;
  }
  const { redirectUri, codeVerifier, state } = session as Record<
    string,
    unknown
  >;
  if (
    typeof redirectUri !== "string" ||
    typeof codeVerifier !== "string" ||
    typeof state !== "string"
  ) {
    return SignInSessionState.Invalid;
  }
  return redirectUri === `${location.origin}${location.pathname}`
    ? SignInSessionState.Pending
    : SignInSessionState.None;
}

/** The auth state of a build without a Logto registration. */
export const NOT_CONFIGURED: Auth = {
  isLoading: false,
  isAuthenticated: false,
  userId: undefined,
  signIn: async () => {},
  signInFailed: false,
  signOut: async () => {},
  signOutFailed: false,
  getAccessToken: async () => undefined,
};

const STORAGE_UNAVAILABLE: Auth = {
  ...NOT_CONFIGURED,
  storageUnavailable: true,
};

function canReadLogtoSession(appId: string): boolean {
  try {
    // Logto 4.1.3 stays loading if its initial ID-token read rejects.
    // Probe the same key before mounting. Remove this guard when the SDK
    // handles denied storage.
    window.localStorage.getItem(`logto:${appId}:${PersistKey.IdToken}`);
    return true;
  } catch {
    return false;
  }
}

/**
 * Logto single-page application sign-in. The SDK requests access tokens for
 * the control plane API resource; the console never stores tokens itself.
 */
export function LogtoAuthProvider({
  settings,
  children,
}: {
  settings: LogtoSettings;
  children: ReactNode;
}) {
  const canRestoreSession = useMemo(
    () => canReadLogtoSession(settings.appId),
    [settings.appId],
  );
  const config = useMemo(
    () => ({
      endpoint: settings.endpoint,
      appId: settings.appId,
      resources: [API_RESOURCE],
      scopes: settings.scopes,
    }),
    [settings],
  );
  if (!canRestoreSession) {
    return (
      <AuthContextProvider value={STORAGE_UNAVAILABLE}>
        {children}
      </AuthContextProvider>
    );
  }
  return (
    <LogtoProvider config={config}>
      <LogtoBridge>{children}</LogtoBridge>
    </LogtoProvider>
  );
}

/**
 * Adapts the Logto SDK state to `Auth`. Exported for tests, which render it
 * inside a `LogtoProvider` with a fake client.
 */
export function LogtoBridge({ children }: { children: ReactNode }) {
  const [userId, setUserId] = useState<string | undefined>();
  const [initialized, setInitialized] = useState(false);
  const {
    isAuthenticated,
    isLoading: sdkLoading,
    getIdTokenClaims,
    getAccessTokenOrThrow,
    signInOrThrow,
    signOutOrThrow,
  } = useLogto();
  const activeSignIn = useRef<Promise<void> | undefined>(undefined);
  const [signInFailed, setSignInFailed] = useState(false);
  const startSignIn = useCallback(() => {
    // Keep sign-in attempts from overlapping. Several recovery controls can
    // be on screen at once, and each would otherwise start its own redirect
    // flow. A call during an attempt joins it, so every caller sees the
    // outcome of the one attempt.
    if (activeSignIn.current) return activeSignIn.current;
    setSignInFailed(false);
    // The pinned SDK patch gives sign-in its own rejection. Remove the patch
    // use when the SDK exposes an operation-specific sign-in result.
    const attempt = (async () =>
      signInOrThrow(window.location.origin + CALLBACK_PATH))()
      .catch(() => setSignInFailed(true))
      .finally(() => {
        activeSignIn.current = undefined;
      });
    activeSignIn.current = attempt;
    return attempt;
  }, [signInOrThrow]);
  const activeSignOut = useRef<Promise<void> | undefined>(undefined);
  const [signOutFailed, setSignOutFailed] = useState(false);
  const startSignOut = useCallback(() => {
    // Keep sign-out attempts from overlapping.
    if (activeSignOut.current) return activeSignOut.current;
    // A pending invitation secret must not outlive the session.
    pendingInvitation.clear();
    setSignOutFailed(false);
    // The pinned React SDK patch gives sign-out its own rejection. The plain
    // `signOut` swallows the error after it cleared the local session, which
    // leaves the user on the signed-out screen with no sign of the failure.
    // Remove the patch use when the SDK exposes an operation-specific
    // sign-out result.
    const attempt = signOutToOrigin(signOutOrThrow)
      .catch(() => setSignOutFailed(true))
      .finally(() => {
        activeSignOut.current = undefined;
      });
    activeSignOut.current = attempt;
    return attempt;
  }, [signOutOrThrow]);
  // The SDK sets `isLoading` for every token request, not only while it
  // restores the session. The console unmounts its pages while `isLoading`
  // is true, so each page that requested a token unmounted itself, mounted
  // again and requested the token again without end. Report loading only
  // until the SDK has restored the session for the first time.
  useEffect(() => {
    if (!sdkLoading) {
      setInitialized(true);
    }
  }, [sdkLoading]);
  useEffect(() => {
    if (!isAuthenticated) {
      setUserId(undefined);
      return;
    }
    void getIdTokenClaims().then((claims) => setUserId(claims?.sub));
  }, [isAuthenticated, getIdTokenClaims]);
  const value: Auth = useMemo(
    () => ({
      isLoading: sdkLoading && !initialized,
      isAuthenticated,
      userId,
      signIn: startSignIn,
      signInFailed,
      signOut: startSignOut,
      signOutFailed,
      getAccessToken: async () => {
        try {
          // The pinned SDK patch exposes the refresh rejection. The plain
          // `getAccessToken` hides it and returns `undefined`, which the API
          // transport reads as an ended session even while the SDK still
          // reports the user as signed in. Remove the patch use when the SDK
          // exposes an operation-specific token result.
          return (await getAccessTokenOrThrow(API_RESOURCE)) ?? undefined;
        } catch (error) {
          if (isTransientTokenError(error)) {
            throw new TokenRefreshError(error);
          }
          return undefined;
        }
      },
    }),
    [
      sdkLoading,
      initialized,
      isAuthenticated,
      userId,
      signInFailed,
      startSignIn,
      startSignOut,
      signOutFailed,
      getAccessTokenOrThrow,
    ],
  );
  return <AuthContextProvider value={value}>{children}</AuthContextProvider>;
}

/** The fake user of the mock API. */
export const MOCK_USER_ID = "mock-user-owner";

/**
 * The sign-in of the mock API (development server and end-to-end suite
 * only). Sign-in behaves like the Logto redirect: it moves to the callback
 * route with a full page load, which keeps `sessionStorage`. The fake
 * session itself lives in `sessionStorage`, like a provider session.
 */
export function MockAuthProvider({ children }: { children: ReactNode }) {
  const key = "ownsand.mock-session";
  const [signedIn, setSignedIn] = useState(() => {
    try {
      return window.sessionStorage.getItem(key) === "signed-in";
    } catch {
      return false;
    }
  });
  const signIn = useCallback(async () => {
    try {
      window.sessionStorage.setItem(key, "signed-in");
    } catch {
      setSignedIn(true);
      return;
    }
    window.location.assign(CALLBACK_PATH);
  }, []);
  const signOut = useCallback(async () => {
    pendingInvitation.clear();
    try {
      window.sessionStorage.removeItem(key);
    } catch {
      // Nothing stored.
    }
    setSignedIn(false);
    window.location.assign("/");
  }, []);
  const value: Auth = useMemo(
    () => ({
      isLoading: false,
      isAuthenticated: signedIn,
      userId: signedIn ? MOCK_USER_ID : undefined,
      signIn,
      signInFailed: false,
      signOut,
      signOutFailed: false,
      getAccessToken: async () => (signedIn ? "mock-access-token" : undefined),
    }),
    [signedIn, signIn, signOut],
  );
  return <AuthContextProvider value={value}>{children}</AuthContextProvider>;
}
