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
import {
  API_RESOURCE,
  type LogtoSettings,
  REQUIRED_API_SCOPE,
} from "./config.ts";

/** The signed-in state that the console needs, independent of the provider. */
export interface Auth {
  isLoading: boolean;
  isAuthenticated: boolean;
  /** Browser policy prevented the initial Logto session read. */
  storageUnavailable?: true;
  signIn(): Promise<void>;
  /** The latest sign-in attempt failed before navigation. */
  signInFailed: boolean;
  signOut(): Promise<void>;
  /**
   * The latest sign-out attempt failed. The SDK may already have cleared the
   * local session, so the failure outlives `isAuthenticated`; calling
   * `signOut` again retries the shared sign-out.
   */
  signOutFailed: boolean;
  /**
   * A current access token for the Gateway Cloud API. It resolves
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
  /** The stored session cannot be read, so the SDK hook would reject. */
  Invalid = "invalid",
}

/**
 * The Logto callback hook is idle both before a redirect starts and when
 * there is no redirect to complete. Read the SDK's pending session using
 * the same keys, field checks and URI check as the client. The hook also
 * checks the session outside its error handler and rejects if it is unreadable.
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
    // A denied `window.sessionStorage` getter or key read throws. The SDK
    // hook would reject on it too, so classify it as unreadable, not idle.
    const store = storage ?? window.sessionStorage;
    const key = `logto:${appId}`;
    stored =
      store.getItem(`${key}:${PersistKey.SignInSession}`) ??
      store.getItem(key) ??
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

const SIGN_IN_DESTINATION_KEY = "delino-gateway.sign-in-destination";

/** Matches the console page and tab routes. They hold no record IDs. */
const PAGE_ROUTE = /^#!\/[a-z-]+(\/[a-z-]+)?$/;

/** A new attempt replaces any previous destination in this tab. */
export function saveSignInDestination(hash = ""): void {
  try {
    if (PAGE_ROUTE.test(hash)) {
      window.sessionStorage.setItem(SIGN_IN_DESTINATION_KEY, hash);
    } else {
      window.sessionStorage.removeItem(SIGN_IN_DESTINATION_KEY);
    }
  } catch {
    // Sign-in still works without session storage.
  }
}

/** Consume the saved page route once. */
export function takeSignInDestination(): string {
  try {
    const hash = window.sessionStorage.getItem(SIGN_IN_DESTINATION_KEY) ?? "";
    window.sessionStorage.removeItem(SIGN_IN_DESTINATION_KEY);
    return PAGE_ROUTE.test(hash) ? hash : "";
  } catch {
    return "";
  }
}

/** The auth state of a build without a Logto registration. */
export const NOT_CONFIGURED: Auth = {
  isLoading: false,
  isAuthenticated: false,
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
 * the Gateway Cloud API; the console never stores tokens itself.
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
      scopes: [REQUIRED_API_SCOPE],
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
  const [initialized, setInitialized] = useState(false);
  const [signInFailed, setSignInFailed] = useState(false);
  const signingIn = useRef(false);
  const activeSignOut = useRef<Promise<void> | undefined>(undefined);
  const [signOutFailed, setSignOutFailed] = useState(false);
  const {
    isAuthenticated,
    isLoading: sdkLoading,
    getAccessTokenOrThrow,
    signInOrThrow,
    signOutOrThrow,
  } = logto;
  const startSignIn = useCallback(async () => {
    // Keep attempts from overlapping. The guard is released when the attempt
    // settles, so a retry after a failure starts a new attempt.
    if (signingIn.current) return;
    signingIn.current = true;
    setSignInFailed(false);
    saveSignInDestination(window.location.hash);
    try {
      // The pinned SDK patch gives sign-in its own rejection. The plain
      // `signIn` records a failure in the provider's shared error field, which
      // a failed token request also sets and which keeps the same value when
      // an attempt fails with the same `Error` object again. Remove the patch
      // use when the SDK exposes an operation-specific sign-in result; see
      // patches/@logto__react@4.1.3.patch.
      await signInOrThrow(window.location.origin + CALLBACK_PATH);
    } catch {
      // Discard the destination of the attempt that did not start.
      saveSignInDestination();
      setSignInFailed(true);
    } finally {
      signingIn.current = false;
    }
  }, [signInOrThrow]);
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
  const value: Auth = useMemo(
    () => ({
      isLoading: sdkLoading && !initialized,
      isAuthenticated,
      signIn: startSignIn,
      signInFailed,
      signOut: () => {
        // Keep attempts from overlapping, also for a retry.
        if (activeSignOut.current) return activeSignOut.current;
        // The pinned React SDK swallows sign-out errors after it cleared the
        // local session. Use the patched method until the SDK reports the
        // operation's failure itself; see patches/@logto__react@4.1.3.patch.
        activeSignOut.current = signOutToOrigin(signOutOrThrow)
          .then(
            () => setSignOutFailed(false),
            () => setSignOutFailed(true),
          )
          .finally(() => {
            activeSignOut.current = undefined;
          });
        return activeSignOut.current;
      },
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
      startSignIn,
      signInFailed,
      signOutOrThrow,
      signOutFailed,
      getAccessTokenOrThrow,
    ],
  );
  return <AuthContextProvider value={value}>{children}</AuthContextProvider>;
}
