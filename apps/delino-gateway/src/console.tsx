// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState, type SubmitEvent } from "react";
import { flushSync } from "react-dom";
import {
  execute,
  friendly,
  rememberSession,
  restoreSession,
  type Session,
} from "./operations";
import { Welcome } from "./welcome";
import { Workspace } from "./workspace";

const modes = {
  login: [
    "Sign in",
    "Use your installation account to manage your workspaces.",
    "Email address",
    "owner@example.org",
  ],
  "oidc.login": [
    "Use OIDC",
    "Enter the ID token from your configured identity provider.",
    "ID token",
    "Paste your ID token",
  ],
  accept: [
    "Accept invitation",
    "Choose a password of at least 12 characters.",
    "Invitation token",
    "Paste your invitation token",
  ],
  reset: [
    "Reset password",
    "Use the recovery token from your installation owner. Choose at least 12 characters.",
    "Recovery token",
    "Paste your recovery token",
  ],
};
type Mode = keyof typeof modes;

function SignIn({
  message,
  onEnter,
}: {
  message: string;
  onEnter: (session: Session) => void;
}) {
  const [mode, setMode] = useState<Mode>("login");
  const [notice, setNotice] = useState(message);
  const [pending, setPending] = useState(false);
  const request = useRef<AbortController | null>(null);
  const user = useRef<HTMLInputElement>(null);
  const password = useRef<HTMLInputElement>(null);
  const [label, hint, field, placeholder] = modes[mode];
  const login = mode === "login";

  useEffect(() => {
    document.title = "Delino Gateway console";
    return () => request.current?.abort();
  }, []);

  async function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const fields = Object.fromEntries(new FormData(event.currentTarget));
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
    <main id="entry">
      <Welcome />
      <section className="access-pane" aria-labelledby="entry-title">
        <div className="access">
          <div className="access-header">
            <h1 id="entry-title">
              {login ? "Sign in to Delino Gateway" : label}
            </h1>
            <p id="hint">{hint}</p>
          </div>
          <div
            id="access-modes"
            role="group"
            aria-label="Authentication mode"
            hidden={pending}
          >
            {(Object.keys(modes) as Mode[]).map((key) =>
              key === mode ? (
                <span
                  key={key}
                  className="mode-tab mode-tab-active"
                  aria-current="true"
                >
                  {modes[key][0]}
                </span>
              ) : (
                <button
                  key={key}
                  type="button"
                  className="mode-tab"
                  onClick={() => {
                    setMode(key);
                    setNotice("");
                  }}
                >
                  {modes[key][0]}
                </button>
              ),
            )}
          </div>
          <form key={mode} id="signin" method="post" onSubmit={submit}>
            <label>
              {field}
              <input
                ref={user}
                name={login ? "Email" : "Token"}
                type={login ? "email" : "password"}
                placeholder={placeholder}
                autoComplete={login ? "username" : "off"}
                required
                autoFocus
              />
            </label>
            {mode !== "oidc.login" && (
              <label>
                Password
                <input
                  ref={password}
                  name="Password"
                  type="password"
                  placeholder={
                    login ? "Enter your password" : "At least 12 characters"
                  }
                  autoComplete={login ? "current-password" : "new-password"}
                  minLength={login ? 1 : 12}
                  required
                />
              </label>
            )}
            {pending && (
              <p className="notice notice-info" role="status">
                Signing in…
              </p>
            )}
            {!pending && notice && (
              <p className="notice" role="alert">
                {notice}
              </p>
            )}
            <button className="primary full" disabled={pending}>
              {pending ? "Signing in…" : label}
            </button>
          </form>
        </div>
      </section>
    </main>
  );
}

export function Console() {
  const [session, setSession] = useState(() => restoreSession(window));
  const [notice, setNotice] = useState("");
  const [hidden, setHidden] = useState(false);
  const [signingOut, setSigningOut] = useState(false);

  useEffect(() => {
    // Clear sensitive DOM and unmount pending requests before history freezes the page.
    function hide() {
      flushSync(() => {
        setHidden(true);
        setSession(null);
        setNotice("");
      });
    }
    function show(event: PageTransitionEvent) {
      if (!event.persisted) return;
      setSession(restoreSession(window));
      setHidden(false);
    }
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", show);
    return () => {
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", show);
    };
  }, []);

  function reset(message = "") {
    rememberSession(window, null);
    setSession(null);
    setNotice(message);
  }

  async function signOut() {
    if (!session) return;
    reset();
    setSigningOut(true);
    try {
      await execute(session, "session.revoke", { ID: session.ID });
    } catch (error) {
      setNotice(
        "Local session cleared. Server revocation failed. " + friendly(error),
      );
    } finally {
      setSigningOut(false);
    }
  }

  if (hidden) return null;
  if (signingOut)
    return (
      <main className="signing-out-screen">
        <p className="signing-out-card" role="status">
          Signing out…
        </p>
      </main>
    );
  return session ? (
    <Workspace session={session} onReset={reset} onSignOut={signOut} />
  ) : (
    <SignIn message={notice} onEnter={setSession} />
  );
}
