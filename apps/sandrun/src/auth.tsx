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

/** The signed-in state that the console needs, independent of the provider. */
export interface Auth {
  isLoading: boolean;
  isAuthenticated: boolean;
  /** Browser policy prevented the initial Logto session read. */
  storageUnavailable?: true;
  /** The Logto user ID (`sub`) of the signed-in user. */
  userId: string | undefined;
  signIn(): Promise<void>;
  /** The latest sign-in attempt failed before navigation. */
  signInFailed: boolean;
  /** Starts shared sign-out, or returns the active attempt. It resolves on failure. */
  signOut(): Promise<void>;
  /**
   * The latest shared sign-out failed before the redirect started. The SDK
   * clears the local session first, so the console can already show the
   * signed-out screen while this is true. A later `signOut` call clears it.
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

/** Path of the sign-in callback route. */
export const CALLBACK_PATH = "/callback";

/** What the SDK's stored sign-in session says about this address. */
export enum SignInSessionState {
  /** No redirect is pending: there is no stored session, or it is for another address. */
  None = "none",
  /** A readable session names this address, so the SDK completes a redirect. */
  Pending = "pending",
  /**
   * The stored session cannot be read, or the browser denies access to the
   * storage that holds it, so the SDK hook would reject or cannot complete.
   */
  Invalid = "invalid",
}

/**
 * The Logto callback hook is idle both before a redirect starts and when
 * there is no redirect to complete. Read the SDK's pending session using
 * the same keys, field checks and URI check as the client. The hook also
 * checks the session outside its error handler and rejects if it is unreadable.
 * Inaccessible session storage or a failed read of a supported key is also
 * `Invalid`, because it does not prove that no redirect is pending.
 * Replace this reader when `@logto/react` exposes enough callback state to
 * distinguish idle, pending and unreadable sessions. Remove the unreadable
 * session guard when the hook handles that error itself.
 */
export function logtoSignInSessionState(
  appId: string,
  location: Pick<Location, "origin" | "pathname">,
  storage?: Pick<Storage, "getItem">,
): SignInSessionState {
  let stored: string | null;
  try {
    // Without a window there is no browser session to read. With one, a denied
    // or missing storage object is a read failure, not an empty store.
    const source = storage ?? browserSessionStorage();
    const key = `logto:${appId}`;
    stored =
      source?.getItem(`${key}:${PersistKey.SignInSession}`) ??
      source?.getItem(key) ??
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

/** The window's session storage. Throws when the browser denies access. */
function browserSessionStorage(): Storage | undefined {
  if (typeof window === "undefined") return undefined;
  const storage = window.sessionStorage as Storage | null | undefined;
  if (storage === null || storage === undefined) {
    throw new Error("Session storage is not available");
  }
  return storage;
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
  const logto = useLogto();
  const [userId, setUserId] = useState<string | undefined>();
  const [initialized, setInitialized] = useState(false);
  const [signInFailed, setSignInFailed] = useState(false);
  const signingIn = useRef(false);
  const activeSignOut = useRef<Promise<void> | undefined>(undefined);
  const [signOutFailed, setSignOutFailed] = useState(false);
  const {
    isAuthenticated,
    isLoading: sdkLoading,
    getIdTokenClaims,
    getAccessTokenOrThrow,
    signInOrThrow,
    signOutOrThrow,
  } = logto;
  const startSignIn = useCallback(async () => {
    // Keep sign-in attempts from overlapping.
    if (signingIn.current) return;
    signingIn.current = true;
    setSignInFailed(false);
    try {
      // The pinned SDK patch gives sign-in its own rejection, so another
      // Logto request cannot set this failure. Remove the patch use when the
      // SDK exposes an operation-specific sign-in result.
      await signInOrThrow(window.location.origin + CALLBACK_PATH);
    } catch {
      setSignInFailed(true);
    } finally {
      signingIn.current = false;
    }
  }, [signInOrThrow]);
  const startSignOut = useCallback(() => {
    // Keep sign-out attempts from overlapping.
    if (activeSignOut.current) return activeSignOut.current;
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
          // transport reads as an ended session. Remove the patch use when
          // the SDK exposes an operation-specific token result.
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
      startSignIn,
      signInFailed,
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
  const key = "sandrun.mock-session";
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
