// SPDX-License-Identifier: Apache-2.0
import { signOutToOrigin } from "delino-auth";
import { LogtoProvider, PersistKey, useLogto } from "@logto/react";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { API_RESOURCE, type LogtoSettings } from "./config.ts";
import { useI18n } from "./i18n.ts";

/** The signed-in state that the pages need, independent of the provider. */
export interface Auth {
  isLoading: boolean;
  isAuthenticated: boolean;
  /** Browser policy prevented the initial Logto session read. */
  storageUnavailable?: true;
  /** The Logto user ID (`sub`) of the signed-in user. */
  userId: string | undefined;
  /** Optional display identity (email or name) from the ID token claims. */
  userLabel?: string;
  /**
   * Starts the sign-in redirect or returns the active attempt. It resolves
   * even when sign-in fails before the redirect, and reports the failure
   * through `signInFailed`.
   */
  signIn(): Promise<void>;
  signInPending: boolean;
  /**
   * Whether the latest `signIn` call failed before the redirect started. The
   * next `signIn` call clears it, and an error of another SDK request (a
   * token request or the callback) never sets it.
   */
  signInFailed: boolean;
  /** Starts shared sign-out, or returns the active attempt. It resolves on failure. */
  signOut(): Promise<void>;
  /** Whether the latest shared sign-out failed before the redirect started. */
  signOutFailed: boolean;
  /**
   * A current access token for the accounts-api resource. It resolves to
   * `undefined` when there is no usable session and rejects with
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

/**
 * A request timeout (408), throttling (429) and server errors (5xx) can succeed
 * on a later request.
 */
function isTransientHttpStatus(status: number | undefined): boolean {
  return (
    status !== undefined &&
    (status === 408 || status === 429 || (status >= 500 && status <= 599))
  );
}

/**
 * Tells a transient token refresh failure from an ended session. The SDK
 * rejects with a `TypeError` when `fetch` cannot reach the provider and with an
 * `AbortError` or `TimeoutError` when the request times out. For a response
 * that is not OK it rejects with a `LogtoRequestError`, or with a `LogtoError`
 * when the body is JSON without a string `code` and `message`, such as an
 * OAuth `{error}` body. Both keep the response in `cause` (the pinned SDK patch
 * adds it to `LogtoError`), so the HTTP status decides: a request timeout
 * (408), a rate limit (429) and a server error (5xx) are transient, whatever
 * the body says. A plain-text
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
      (typeof code === "string" && /^http_error_(408|5\d\d)$/.test(code)) ||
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

/** What the stored Logto sign-in session says about the visit of the callback. */
export enum LogtoSignInRedirect {
  /**
   * No sign-in redirect for this address: nothing for the SDK to complete.
   * Only a readable store without a session for this address is `None`.
   */
  None = "none",
  /** A readable session names this address: the SDK completes the redirect. */
  Pending = "pending",
  /**
   * The stored session cannot be read: the storage accessor or a read throws,
   * or the session is malformed JSON or has an invalid shape.
   */
  Unreadable = "unreadable",
}

/**
 * Classifies the sign-in redirect that the Logto SDK has to complete at this
 * address.
 *
 * `useHandleSignInCallback` reports nothing when no redirect is pending: no
 * loading state, no error and no callback. Its `isLoading` is also `false`
 * for a render while a real redirect starts, so the hook state cannot tell
 * the two cases apart, and `@logto/react` exposes neither the client nor its
 * `isSignInRedirected` method. The app therefore applies the same rule as
 * `isSignInRedirected` (`@logto/client` 3.2.x) to the SDK's stored sign-in
 * session: a redirect is pending when `sessionStorage` holds the session of
 * the application (key `logto:<appId>:signInSession`, or the legacy key
 * `logto:<appId>`) and its `redirectUri` equals the origin and path of this
 * address.
 *
 * A stored session that is not valid JSON (an empty string included: the
 * SDK reads it as no session, but a key that exists with no content shows a
 * damaged store, so the app offers recovery for it), or whose `redirectUri`,
 * `codeVerifier` or `state` is not a string, is `Unreadable`. So is a session
 * storage that cannot be read: the SDK reads the same store and throws for
 * it, and a failed read does not show that no redirect is pending. The SDK
 * throws before the hook starts its error handling, so the rejection never
 * reaches the hook's `error` and the page would render nothing; the caller
 * must show the failure itself and must not mount the hook. Only a readable
 * store without a session for this address is `None`. Remove this check when
 * `@logto/react` exposes the client or the pending state, or reports this
 * failure through the hook.
 *
 * `storage` is `null` when the browser denies the `sessionStorage` accessor.
 */
export function readLogtoSignInRedirect(
  appId: string,
  location: Pick<Location, "origin" | "pathname">,
  storage: Pick<Storage, "getItem"> | null = browserSessionStorage(),
): LogtoSignInRedirect {
  if (storage === null) return LogtoSignInRedirect.Unreadable;
  let stored: string | null;
  try {
    const key = `logto:${appId}`;
    stored =
      storage.getItem(`${key}:${PersistKey.SignInSession}`) ??
      storage.getItem(key) ??
      null;
  } catch {
    return LogtoSignInRedirect.Unreadable;
  }
  if (stored === null) return LogtoSignInRedirect.None;
  let session: unknown;
  try {
    session = JSON.parse(stored);
  } catch {
    return LogtoSignInRedirect.Unreadable;
  }
  if (!isSignInSession(session)) return LogtoSignInRedirect.Unreadable;
  return session.redirectUri === `${location.origin}${location.pathname}`
    ? LogtoSignInRedirect.Pending
    : LogtoSignInRedirect.None;
}

/** The shape check of `isLogtoSignInSessionItem` in `@logto/client` 3.2.x. */
function isSignInSession(
  value: unknown,
): value is { redirectUri: string; codeVerifier: string; state: string } {
  if (typeof value !== "object" || value === null) return false;
  const { redirectUri, codeVerifier, state } = value as Record<string, unknown>;
  return (
    typeof redirectUri === "string" &&
    typeof codeVerifier === "string" &&
    typeof state === "string"
  );
}

/** The session storage of the page, or `null` when the browser denies it. */
function browserSessionStorage(): Storage | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

/** The auth state of a build without a Logto registration. */
export const NOT_CONFIGURED: Auth = {
  isLoading: false,
  isAuthenticated: false,
  userId: undefined,
  signIn: async () => {},
  signInPending: false,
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
    // Logto 4.1.3 leaves its provider loading if the initial ID-token read
    // rejects. Check the same key without changing storage before mounting
    // the provider. Remove this guard when the SDK handles denied storage.
    window.localStorage.getItem(`logto:${appId}:${PersistKey.IdToken}`);
    return true;
  } catch {
    return false;
  }
}

/**
 * Logto single-page application sign-in. The SDK requests access tokens for
 * the accounts-api resource with the scope `accounts:billing`; the app never
 * stores tokens itself.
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
  const {
    isAuthenticated,
    isLoading: sdkLoading,
    getIdTokenClaims,
    getAccessTokenOrThrow,
    signInOrThrow,
    signOutOrThrow,
  } = useLogto();
  // Logto shows its sign-in pages in the selected language when the tenant
  // enables it (OIDC `ui_locales`), otherwise in its own default.
  const { lang } = useI18n();
  const activeSignIn = useRef<Promise<void> | undefined>(undefined);
  const [signInPending, setSignInPending] = useState(false);
  const [signInFailed, setSignInFailed] = useState(false);
  const activeSignOut = useRef<Promise<void> | undefined>(undefined);
  const [signOutFailed, setSignOutFailed] = useState(false);
  const [userId, setUserId] = useState<string | undefined>();
  const [userLabel, setUserLabel] = useState<string | undefined>();
  const [initialized, setInitialized] = useState(false);
  // The SDK sets `isLoading` for every token request, not only while it
  // restores the session. The pages unmount while `isLoading` is true, so
  // report loading only until the SDK restored the session for the first
  // time; otherwise each token request would remount the page that made it.
  useEffect(() => {
    if (!sdkLoading) {
      setInitialized(true);
    }
  }, [sdkLoading]);
  useEffect(() => {
    if (!isAuthenticated) {
      setUserId(undefined);
      setUserLabel(undefined);
      return;
    }
    void getIdTokenClaims().then((claims) => {
      setUserId(claims?.sub);
      const label =
        claims?.email || claims?.name || claims?.username || undefined;
      setUserLabel(
        typeof label === "string" && label !== "" ? label : undefined,
      );
    });
  }, [isAuthenticated, getIdTokenClaims]);
  const value: Auth = useMemo(
    () => ({
      isLoading: sdkLoading && !initialized,
      isAuthenticated,
      userId,
      userLabel,
      signIn: () => {
        if (activeSignIn.current) return activeSignIn.current;
        setSignInFailed(false);
        setSignInPending(true);
        // The pinned SDK patch reports this operation's own failure.
        activeSignIn.current = signInOrThrow({
          redirectUri: window.location.origin + CALLBACK_PATH,
          extraParams: { ui_locales: lang },
        })
          .catch(() => setSignInFailed(true))
          .finally(() => {
            activeSignIn.current = undefined;
            setSignInPending(false);
          });
        return activeSignIn.current;
      },
      signInPending,
      signInFailed,
      signOut: () => {
        if (activeSignOut.current) return activeSignOut.current;
        // The pinned React SDK swallows sign-out errors. Use the patched method
        // until the SDK reports the operation's failure while preserving cleanup.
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
          // The pinned SDK patch exposes the refresh rejection of this call.
          // The plain `getAccessToken` hides it and returns `undefined`,
          // which the API transport reads as an ended session. Remove the
          // patch use when the SDK exposes an operation-specific token
          // result.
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
      userLabel,
      signInPending,
      signInFailed,
      lang,
      signInOrThrow,
      signOutFailed,
      signOutOrThrow,
      getAccessTokenOrThrow,
    ],
  );
  return <AuthContextProvider value={value}>{children}</AuthContextProvider>;
}
