// SPDX-License-Identifier: Apache-2.0
import { setHost, SignInTopBar, Workspace } from "@apps/gateway/embed";
import type { Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClientProvider } from "@tanstack/react-query";
import { useSignInOnEntry } from "delino-auth";
import { type ReactNode, useEffect, useState } from "react";
import { flushSync } from "react-dom";
import { HOSTED_ACTIONS } from "./actions.ts";
import { createApiTransport, createQueryClient } from "./api.ts";
import {
  AuthContextProvider,
  CALLBACK_PATH,
  LogtoAuthProvider,
  NOT_CONFIGURED,
  useAuth,
} from "./auth.tsx";
import { CallbackPage } from "./callback.tsx";
import { ACCOUNTS_URL, type ConsoleConfig } from "./config.ts";
import { type MessageKey, useI18n } from "./i18n.tsx";
import { InstallationsPage } from "./installations.tsx";

/** The console with the auth provider of its configuration. */
export function App({ config }: { config: ConsoleConfig }) {
  const body = <Console config={config} />;
  return config.logto === undefined ? (
    <AuthContextProvider value={NOT_CONFIGURED}>{body}</AuthContextProvider>
  ) : (
    <LogtoAuthProvider settings={config.logto}>{body}</LogtoAuthProvider>
  );
}

/**
 * Why the console closed: a key of this app, so that the text follows the
 * language menu, or the text of the embedded console.
 */
type EndNotice = MessageKey | { text: string };

// The access token identifies the user. The console needs this record only to
// keep its state, so one constant object serves every session.
const SESSION = { ID: "hosted" };

/** The console below the auth provider. */
export function Console({ config }: { config: ConsoleConfig }) {
  const auth = useAuth();
  // Keep the token source stable while the auth state changes identity.
  const [current] = useState(() => ({ auth }));
  current.auth = auth;
  // The notice of the sign-in screen after a session ended, or undefined.
  const [ended, setEnded] = useState<EndNotice>();
  const [services] = useState(() => {
    const token = () => current.auth.getAccessToken();
    const transport = createApiTransport(config.apiOrigin, token, () =>
      setEnded("form.sessionEnded"),
    );
    const queryClient = createQueryClient();
    setHost({
      origin: config.apiOrigin,
      token,
      actions: HOSTED_ACTIONS,
      accountUrl: ACCOUNTS_URL,
      installations: (refreshDirectory) => (
        <InstallationsPage
          apiOrigin={config.apiOrigin}
          refreshDirectory={refreshDirectory}
        />
      ),
    });
    return { transport, queryClient };
  });
  return (
    <Providers {...services}>
      <Routes config={config} ended={ended} onEnd={setEnded} />
    </Providers>
  );
}

function Providers({
  transport,
  queryClient,
  children,
}: {
  transport: Transport;
  queryClient: ReturnType<typeof createQueryClient>;
  children: ReactNode;
}) {
  return (
    <TransportProvider transport={transport}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </TransportProvider>
  );
}

/**
 * Removes the console before the browser freezes the page, so that the history
 * cache keeps no keys or tokens. A restored page loads its data again.
 */
function usePageHidden(): boolean {
  const [hidden, setHidden] = useState(false);
  useEffect(() => {
    const hide = () => flushSync(() => setHidden(true));
    const show = (event: PageTransitionEvent) => {
      if (event.persisted) setHidden(false);
    };
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", show);
    return () => {
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", show);
    };
  }, []);
  return hidden;
}

function Routes({
  config,
  ended,
  onEnd,
}: {
  config: ConsoleConfig;
  ended: EndNotice | undefined;
  onEnd: (notice: EndNotice) => void;
}) {
  const auth = useAuth();
  const { t } = useI18n();
  const hidden = usePageHidden();
  const [callback, setCallback] = useState(
    () => window.location.pathname === CALLBACK_PATH,
  );
  const [signingOut, setSigningOut] = useState(false);
  const signingIn = useSignInOnEntry(
    auth,
    config.logto !== undefined && !callback,
  );

  async function signOut() {
    setSigningOut(true);
    // Show the retry screen if this fails. The SDK clears the local session first.
    onEnd({ text: "" });
    await auth.signOut();
    // The browser leaves the page after a successful shared sign-out.
    setSigningOut(false);
  }

  if (hidden) return null;
  if (callback && config.logto !== undefined && !auth.storageUnavailable) {
    return (
      <CallbackPage
        appId={config.logto.appId}
        onDone={(hash) => {
          window.history.replaceState(null, "", "/" + hash);
          setCallback(false);
        }}
      />
    );
  }
  if (signingOut) return <Status>{t("signIn.signingOut")}</Status>;
  if (signingIn) return <Status>{t("signIn.signingIn")}</Status>;
  if (auth.isLoading) return <Status>{t("usage.loading")}</Status>;
  if (auth.isAuthenticated && ended === undefined) {
    return (
      <Workspace
        session={SESSION}
        onReset={(notice) => onEnd({ text: notice ?? "" })}
        onSignOut={() => void signOut()}
      />
    );
  }
  return (
    <SignIn
      configured={config.logto !== undefined}
      notice={typeof ended === "string" ? t(ended) : ended?.text}
      onSignOut={() => void signOut()}
    />
  );
}

export function Status({ children }: { children: ReactNode }) {
  return (
    <main className="signing-out-screen">
      <p className="signing-out-card" role="status">
        {children}
      </p>
    </main>
  );
}

/** The recovery screen. Ordinary visits go to Logto without it. */
export function SignIn({
  configured = true,
  notice,
  onSignOut,
}: {
  configured?: boolean;
  notice?: string;
  onSignOut?: () => void;
}) {
  const auth = useAuth();
  const { lang, t } = useI18n();
  const [pending, setPending] = useState(false);

  useEffect(() => {
    document.title = t("cloud.signInDocumentTitle");
  }, [lang]);

  async function signIn() {
    setPending(true);
    await auth.signIn();
    // A successful attempt leaves the page.
    setPending(false);
  }

  const problem = auth.storageUnavailable
    ? t("cloud.storageBlocked")
    : !configured
      ? t("cloud.signInNotConfigured")
      : auth.signInFailed
        ? t("cloud.signInNotStarted")
        : notice;

  return (
    <div className="entry-shell">
      <SignInTopBar />
      <main className="entry-main">
        <section className="access-card" aria-labelledby="entry-title">
          <div className="access">
            <div className="access-header">
              <h1 id="entry-title">{t("cloud.signInTitle")}</h1>
              <p id="hint">{t("cloud.signInHint")}</p>
            </div>
            {problem && (
              <p className="notice" role="alert">
                {problem}
              </p>
            )}
            {auth.signOutFailed && (
              <>
                <p className="notice" role="alert">
                  {t("cloud.signOutFailed")}
                </p>
                <button type="button" onClick={onSignOut}>
                  {t("cloud.signOutRetry")}
                </button>
              </>
            )}
            {auth.storageUnavailable ? (
              <button
                type="button"
                className="primary full"
                onClick={() => window.location.reload()}
              >
                {t("cloud.reload")}
              </button>
            ) : (
              configured && (
                <button
                  type="button"
                  className="primary full"
                  disabled={pending}
                  onClick={() => void signIn()}
                >
                  {pending
                    ? t("signIn.signingIn")
                    : t("cloud.signInWithDelino")}
                </button>
              )
            )}
          </div>
        </section>
      </main>
    </div>
  );
}
