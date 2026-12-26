// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { createConnectTransport } from "@connectrpc/connect-web";
import {
  LogtoProvider,
  PersistKey,
  useHandleSignInCallback,
  useLogto,
} from "@logto/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  isTransientTokenError,
  signOutToOrigin,
  useSignInOnEntry,
} from "delino-auth";
import { AppTopBar, DelinoBrand } from "delino-ui/app-shell";
import { Button, ButtonVariant } from "delino-ui/button";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { type Config, resource, suiteLink } from "./config.ts";
import { useI18n } from "./i18n.ts";
import { Workflows } from "./Workflows.tsx";

function Header({ children }: { children?: ReactNode }) {
  const { t, lang, locales, switching, setLanguage } = useI18n();
  const [failed, setFailed] = useState(false);
  return (
    <AppTopBar
      left={<DelinoBrand product="SandFlow" />}
      right={
        <>
          <select
            aria-label={t("language")}
            value={lang}
            disabled={switching}
            onChange={(event) => {
              setFailed(false);
              void setLanguage(event.target.value).catch(() => setFailed(true));
            }}
          >
            {locales.map((l) => (
              <option key={l.lang} value={l.lang} lang={l.lang}>
                {l.label}
              </option>
            ))}
          </select>
          {failed && <span role="alert">{t("failed")}</span>}
          {children}
        </>
      }
    />
  );
}

function Notice({ children }: { children: ReactNode }) {
  return <main className="notice">{children}</main>;
}

type Settings = NonNullable<Config["logto"]>;

export function App({ config }: { config: Config }) {
  const { t } = useI18n();
  if (!config.logto)
    return (
      <>
        <Header />
        <Notice>
          <p role="alert">{t("config")}</p>
        </Notice>
      </>
    );
  try {
    // The pinned SDK never settles startup if local storage throws. Remove
    // this preflight when it reports a rejected initial ID-token read.
    window.localStorage.getItem(
      `logto:${config.logto.appId}:${PersistKey.IdToken}`,
    );
  } catch {
    return (
      <>
        <Header />
        <Notice>
          <p role="alert">{t("storage")}</p>
        </Notice>
      </>
    );
  }
  return (
    <LogtoProvider config={config.logto}>
      <Session settings={config.logto} apiOrigin={config.apiOrigin} />
    </LogtoProvider>
  );
}

enum CallbackState {
  Idle,
  Pending,
  Invalid,
}

// The SDK reads the redirect outside its error handler. Guard that read
// until Logto can distinguish unreadable and idle callback sessions.
function callbackState(appId: string) {
  try {
    const prefix = "logto:" + appId;
    const raw =
      sessionStorage.getItem(prefix + ":" + PersistKey.SignInSession) ??
      sessionStorage.getItem(prefix);
    if (!raw) return CallbackState.Idle;
    const session = JSON.parse(raw);
    if (
      typeof session?.redirectUri !== "string" ||
      typeof session.codeVerifier !== "string" ||
      typeof session.state !== "string"
    )
      return CallbackState.Invalid;
    return session.redirectUri === window.location.origin + "/callback"
      ? CallbackState.Pending
      : CallbackState.Idle;
  } catch {
    return CallbackState.Invalid;
  }
}

function Callback({ retry }: { retry: ReactNode }) {
  const { t } = useI18n();
  const { error } = useHandleSignInCallback(() => window.location.replace("/"));
  return error ? retry : <p role="status">{t("loading")}</p>;
}

function Session({
  settings,
  apiOrigin,
}: {
  settings: Settings;
  apiOrigin: string;
}) {
  const { t } = useI18n();
  const {
    isAuthenticated,
    isLoading,
    signInOrThrow,
    signOutOrThrow,
    getAccessTokenOrThrow,
  } = useLogto();
  const [initialized, setInitialized] = useState(false);
  const [failed, setFailed] = useState(false);
  const [logoutFailed, setLogoutFailed] = useState(false);
  const [expired, setExpired] = useState(false);
  const [callback] = useState(() =>
    window.location.pathname === "/callback"
      ? callbackState(settings.appId)
      : undefined,
  );
  const busy = useRef(false);
  async function signIn() {
    if (busy.current) return;
    busy.current = true;
    setFailed(false);
    try {
      await signInOrThrow(window.location.origin + "/callback");
    } catch {
      setFailed(true);
    } finally {
      busy.current = false;
    }
  }
  async function signOut() {
    if (busy.current) return;
    busy.current = true;
    try {
      await signOutToOrigin(signOutOrThrow);
    } catch {
      setLogoutFailed(true);
    } finally {
      busy.current = false;
    }
  }
  useEffect(() => {
    if (callback === CallbackState.Idle) window.location.replace("/");
    // The SDK also marks every token refresh as loading. Keep the active
    // console mounted after the initial restoration.
    if (!isLoading) setInitialized(true);
  }, [callback, isLoading]);
  const starting = isLoading && !initialized;
  const pending = useSignInOnEntry(
    { isLoading: starting, isAuthenticated, signIn },
    callback === undefined,
  );
  const retry = (
    <>
      {(failed || callback !== undefined || expired) && (
        <p role="alert">{t("signInFailed")}</p>
      )}
      <Button onClick={signIn}>{t("signIn")}</Button>
    </>
  );
  const active =
    callback === undefined &&
    !starting &&
    !pending &&
    isAuthenticated &&
    !expired;
  return (
    <>
      <Header>
        {(active || logoutFailed) && (
          <>
            <a href={suiteLink("accounts")}>Delino Accounts</a>
            <Button variant={ButtonVariant.Secondary} onClick={signOut}>
              {t("signOut")}
            </Button>
          </>
        )}
      </Header>
      {logoutFailed && <p role="alert">{t("failed")}</p>}
      {active ? (
        <SignedIn
          origin={apiOrigin}
          token={getAccessTokenOrThrow}
          expire={() => setExpired(true)}
        />
      ) : (
        <Notice>
          {callback === CallbackState.Pending ? (
            <Callback retry={retry} />
          ) : starting || pending || callback === CallbackState.Idle ? (
            <p role="status">{t("loading")}</p>
          ) : (
            retry
          )}
        </Notice>
      )}
    </>
  );
}

// The transport and query cache last for exactly one signed-in session.
function SignedIn({
  origin,
  token,
  expire,
}: {
  origin: string;
  token: ReturnType<typeof useLogto>["getAccessTokenOrThrow"];
  expire(): void;
}) {
  const source = useRef(token);
  source.current = token;
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: {
            retry: (count, error) =>
              count < 2 &&
              error instanceof ConnectError &&
              error.code === Code.Unavailable,
          },
          mutations: { retry: false },
        },
      }),
  );
  const [transport] = useState(() =>
    createConnectTransport({
      baseUrl: origin,
      useBinaryFormat: true,
      interceptors: [
        (next) => async (request) => {
          if (new URL(request.url).origin !== origin)
            throw new ConnectError(
              "Unexpected API origin",
              Code.PermissionDenied,
            );
          let access;
          try {
            access = await source.current(resource);
          } catch (error) {
            if (isTransientTokenError(error))
              throw new ConnectError(
                "Token refresh unavailable",
                Code.Unavailable,
              );
          }
          if (!access) {
            expire();
            throw new ConnectError("Sign in required", Code.Unauthenticated);
          }
          request.header.set("Authorization", "Bearer " + access);
          try {
            return await next(request);
          } catch (error) {
            if (
              error instanceof ConnectError &&
              error.code === Code.Unauthenticated
            )
              expire();
            throw error;
          }
        },
      ],
    }),
  );
  return (
    <TransportProvider transport={transport}>
      <QueryClientProvider client={client}>
        <Workflows />
      </QueryClientProvider>
    </TransportProvider>
  );
}
