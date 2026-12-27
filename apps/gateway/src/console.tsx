// SPDX-License-Identifier: Apache-2.0
import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  type SubmitEvent,
} from "react";
import { flushSync } from "react-dom";
import { t, useLanguage } from "./i18n";
import {
  execute,
  friendly,
  onSessionExpired,
  rememberSession,
  rememberWorkspace,
  restoreSession,
  type Session,
} from "./operations";
import { SignInCapabilities, SignInTopBar } from "./welcome";
import { Workspace } from "./workspace";

const exampleEmail = "owner@example.org";

// The gateway accepts a new password of 12 to 1024 UTF-8 bytes. The
// `minlength` attribute counts UTF-16 code units, so it cannot state this rule.
function fitsPasswordBytes(password: string) {
  const bytes = new TextEncoder().encode(password).length;
  return bytes >= 12 && bytes <= 1024;
}

const modes = {
  login: [
    "signIn.signInTitle",
    "signIn.signInHint",
    "signIn.signInField",
    exampleEmail,
  ],
  "oidc.login": [
    "signIn.oidcTitle",
    "signIn.oidcHint",
    "signIn.oidcField",
    "signIn.oidcPlaceholder",
  ],
  accept: [
    "signIn.acceptTitle",
    "signIn.acceptHint",
    "signIn.acceptField",
    "signIn.acceptPlaceholder",
  ],
  reset: [
    "signIn.resetTitle",
    "signIn.resetHint",
    "signIn.resetField",
    "signIn.resetPlaceholder",
  ],
} as const;
type Mode = keyof typeof modes;

function SignIn({
  message,
  onEnter,
}: {
  message: string;
  onEnter: (session: Session) => void;
}) {
  const [mode, setMode] = useState<Mode>("login");
  const [showPassword, setShowPassword] = useState(false);
  const [notice, setNotice] = useState(message);
  const [pending, setPending] = useState(false);
  const request = useRef<AbortController | null>(null);
  const user = useRef<HTMLInputElement>(null);
  const password = useRef<HTMLInputElement>(null);
  const [label, hint, field, placeholder] = modes[mode];
  const login = mode === "login";
  const primaryFlow = mode === "login" || mode === "oidc.login";

  const lang = useLanguage()?.lang;
  useEffect(() => {
    document.title = t("signIn.delinoGatewayConsole");
  }, [lang]);

  useEffect(() => () => request.current?.abort(), []);

  function switchMode(next: Mode) {
    setMode(next);
    setShowPassword(false);
    setNotice("");
  }

  async function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const fields = Object.fromEntries(new FormData(event.currentTarget));
    const newPassword = mode === "accept" || mode === "reset";
    if (newPassword && !fitsPasswordBytes(String(fields.Password))) {
      setNotice(t("signIn.passwordLength"));
      password.current?.focus();
      return;
    }
    const controller = new AbortController();
    request.current = controller;
    setPending(true);
    setNotice("");
    try {
      const { data } = await execute<Session>(
        {},
        mode,
        fields,
        controller.signal,
      );
      if (controller.signal.aborted) return;
      if (!data?.ID || (!data.Token && !login)) throw Error();
      rememberSession(window, data);
      onEnter(data);
    } catch (error) {
      if (controller.signal.aborted) return;
      setPending(false);
      setNotice(friendly(error));
      if (password.current) password.current.value = "";
      user.current?.focus();
    }
  }

  return (
    <div className="entry-shell">
      <SignInTopBar />
      <main id="entry" className="entry-main">
        <section className="access-card" aria-labelledby="entry-title">
          <div className="access">
            {!primaryFlow && !pending && (
              <button
                type="button"
                className="text-link back-link"
                onClick={() => switchMode("login")}
              >
                {t("signIn.backToSignIn")}
              </button>
            )}
            <div className="access-header">
              <h1 id="entry-title">
                {primaryFlow ? t("signIn.signInToDelinoGateway") : t(label)}
              </h1>
              <p id="hint">{t(hint)}</p>
            </div>
            {primaryFlow && (
              <div
                id="access-modes"
                role="group"
                aria-label={t("signIn.authenticationMode")}
                hidden={pending}
              >
                <button
                  type="button"
                  className={login ? "mode-tab mode-tab-active" : "mode-tab"}
                  aria-pressed={login}
                  onClick={() => switchMode("login")}
                >
                  {t("signIn.password")}
                </button>
                <button
                  type="button"
                  className={!login ? "mode-tab mode-tab-active" : "mode-tab"}
                  aria-pressed={!login}
                  onClick={() => switchMode("oidc.login")}
                >
                  OIDC
                </button>
              </div>
            )}
            <form key={mode} id="signin" method="post" onSubmit={submit}>
              <label>
                <span>{t(field)}</span>
                <input
                  ref={user}
                  name={login ? "Email" : "Token"}
                  type={login ? "email" : "password"}
                  placeholder={
                    placeholder === exampleEmail ? placeholder : t(placeholder)
                  }
                  autoComplete={login ? "username" : "off"}
                  required
                  autoFocus
                />
              </label>
              {mode !== "oidc.login" && (
                <div className="field-group">
                  <label htmlFor="signin-password">
                    {t("signIn.password")}
                  </label>
                  <div className="password-wrap">
                    <input
                      id="signin-password"
                      ref={password}
                      name="Password"
                      type={showPassword ? "text" : "password"}
                      placeholder={
                        login
                          ? t("signIn.enterYourPassword")
                          : t("signIn.12To1024Bytes")
                      }
                      autoComplete={login ? "current-password" : "new-password"}
                      required
                    />
                    <button
                      type="button"
                      className="password-toggle"
                      aria-label={t("signIn.showPassword")}
                      aria-pressed={showPassword}
                      onClick={() => setShowPassword((value) => !value)}
                    >
                      <svg
                        className="icon"
                        viewBox="0 0 24 24"
                        aria-hidden="true"
                      >
                        {showPassword ? (
                          <path d="M3 3l18 18M10.6 10.6a2 2 0 0 0 2.8 2.8M9.9 5.1A10.7 10.7 0 0 1 12 5c5 0 9.3 3.1 11 7-1 2.2-2.6 4.1-4.6 5.3M6.6 6.6C4.4 8 2.7 9.9 1 12c1.7 3.9 6 7 11 7 1.5 0 2.9-.3 4.2-.8" />
                        ) : (
                          <path d="M1 12s4-7 11-7 11 7 11 7-4 7-11 7S1 12 1 12Zm11 3a3 3 0 1 0 0-6 3 3 0 0 0 0 6Z" />
                        )}
                      </svg>
                    </button>
                  </div>
                </div>
              )}
              {pending && (
                <p className="notice notice-info" role="status">
                  {t("signIn.signingIn")}
                </p>
              )}
              {!pending && notice && (
                <p className="notice" role="alert">
                  {notice}
                </p>
              )}
              <button className="primary full" disabled={pending}>
                {pending ? t("signIn.signingIn") : t(label)}
              </button>
            </form>
            {primaryFlow && !pending && (
              <div className="access-secondary">
                <button
                  type="button"
                  className="text-link"
                  onClick={() => switchMode("accept")}
                >
                  {t("signIn.acceptAnInvitationToken")}
                </button>
                <button
                  type="button"
                  className="text-link"
                  onClick={() => switchMode("reset")}
                >
                  {t("signIn.resetPasswordWithRecoveryToken")}
                </button>
              </div>
            )}
          </div>
        </section>
        {primaryFlow && <SignInCapabilities />}
      </main>
    </div>
  );
}

export function Console() {
  useLanguage();
  const [session, setSession] = useState(() => restoreSession(window));
  const [notice, setNotice] = useState("");
  const [hidden, setHidden] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  // The session that the page shows now, and the ID of a local password session
  // that pagehide set aside. Tab storage can be unavailable, and then the ID
  // exists only in memory. The page keeps its JavaScript state when history
  // restores it, so the ID outlives pagehide in this ref and never leaves memory.
  const shown = useRef(session);
  const kept = useRef<Session | null>(null);
  useEffect(() => {
    shown.current = session;
  });

  useEffect(() => {
    // Clear sensitive DOM and unmount pending requests before history freezes the page.
    function hide() {
      // A bearer token stays out of every copy. A sign-out or an authentication
      // failure has already set the session to null, so nothing is kept for it.
      const live = shown.current;
      kept.current = live?.ID && !live.Token ? { ID: live.ID } : null;
      flushSync(() => {
        setHidden(true);
        setSession(null);
        setNotice("");
      });
    }
    function show(event: PageTransitionEvent) {
      if (!event.persisted) return;
      setSession(restoreSession(window) ?? kept.current);
      kept.current = null;
      setHidden(false);
    }
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", show);
    return () => {
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", show);
    };
  }, []);

  // A request outside the page loader can learn that the session ended, for
  // example a Health sub-tab or a dialog. Only the request of the current
  // session ends it, so a late answer cannot sign out a newer session.
  const current = session;
  const expire = useEffectEvent(
    (expired: Partial<Session>, message: string) => {
      if (current && expired.ID === current.ID) reset(message);
    },
  );
  useEffect(() => onSessionExpired(expire), []);

  function reset(message = "") {
    rememberSession(window, null);
    setSession(null);
    setNotice(message);
  }

  async function signOut() {
    if (!session) return;
    // The next person on this tab starts without the selection of this one.
    rememberWorkspace(window, "");
    reset();
    setSigningOut(true);
    try {
      await execute(session, "session.revoke", { ID: session.ID });
    } catch (error) {
      setNotice(t("signIn.revocationFailed", { reason: friendly(error) }));
    } finally {
      setSigningOut(false);
    }
  }

  if (hidden) return null;
  if (signingOut)
    return (
      <main className="signing-out-screen">
        <p className="signing-out-card" role="status">
          {t("signIn.signingOut")}
        </p>
      </main>
    );
  return session ? (
    <Workspace session={session} onReset={reset} onSignOut={signOut} />
  ) : (
    <SignIn message={notice} onEnter={setSession} />
  );
}
