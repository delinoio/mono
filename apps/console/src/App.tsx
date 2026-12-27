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
  canReadLogtoSession,
  isTransientTokenError,
  signOutToOrigin,
  useSignInOnEntry,
  logtoSignInSessionState,
  SignInSessionState,
} from "delino-auth";
import { AppTopBar, DelinoBrand } from "delino-ui/app-shell";
import { Button, ButtonVariant } from "delino-ui/button";
import {
  lazy,
  Suspense,
  type ReactNode,
  useEffect,
  useRef,
  useState,
} from "react";
import { flushSync } from "react-dom";
import {
  type Config,
  resource,
  sandcrewResource,
  sandflowResource,
  gatewayResource,
  origin as apiOrigin,
} from "./config.ts";
import { useI18n } from "./i18n.ts";
import { Directory } from "./Directory.tsx";
import { callbackTarget } from "./catalog.ts";

const SandFlow = lazy(() => import("@apps/sandflow/embed"));
const SandCrew = lazy(() => import("@apps/sandcrew/embed"));
const Gateway = lazy(() => import("@apps/gateway-cloud/embed"));

function Header({ children }: { children?: ReactNode }) {
  const { t, lang, locales, switching, setLanguage } = useI18n();
  const [failed, setFailed] = useState(false);
  return (
    <AppTopBar
      left={<DelinoBrand product="Console" />}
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
            {locales.map((locale) => (
              <option key={locale.lang} value={locale.lang} lang={locale.lang}>
                {locale.label}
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
  if (!canReadLogtoSession(config.logto.appId, PersistKey.IdToken))
    return (
      <>
        <Header />
        <Notice>
          <p role="alert">{t("storage")}</p>
        </Notice>
      </>
    );
  return (
    <LogtoProvider config={config.logto}>
      <Session settings={config.logto} apiOrigin={config.apiOrigin} />
    </LogtoProvider>
  );
}

function Callback({ retry }: { retry: ReactNode }) {
  const { t } = useI18n();
  const { error } = useHandleSignInCallback(() =>
    window.location.replace(callbackTarget()),
  );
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
  const [hidden, setHidden] = useState(false);
  useEffect(() => {
    const hide = () => flushSync(() => setHidden(true));
    const restore = (event: PageTransitionEvent) => {
      if (event.persisted) window.location.reload();
    };
    const changed = (event: StorageEvent) => {
      if (
        event.key === null ||
        event.key === `logto:${settings.appId}:${PersistKey.IdToken}`
      ) {
        hide();
        window.location.reload();
      }
    };
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", restore);
    window.addEventListener("storage", changed);
    return () => {
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", restore);
      window.removeEventListener("storage", changed);
    };
  }, [settings.appId]);
  const [callback] = useState(() =>
    window.location.pathname === "/callback"
      ? logtoSignInSessionState(
          settings.appId,
          PersistKey.SignInSession,
          window.location,
        )
      : undefined,
  );
  const busy = useRef(false);
  async function signIn() {
    if (busy.current) return;
    busy.current = true;
    setFailed(false);
    try {
      if (window.location.pathname !== "/callback")
        sessionStorage.setItem("console.return", window.location.pathname);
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
    if (callback === SignInSessionState.None) window.location.replace("/");
    // The SDK also marks every token refresh as loading. Keep the active
    // console mounted after the initial restoration.
    if (!isLoading) setInitialized(true);
  }, [callback, isLoading]);
  const starting = isLoading && !initialized;
  const pending = useSignInOnEntry(
    { isLoading: starting, isAuthenticated, signIn },
    callback === undefined && !hidden,
  );
  if (hidden) return null;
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
            <a href="https://accounts.delino.io">Delino Accounts</a>
            <Button variant={ButtonVariant.Secondary} onClick={signOut}>
              {t("signOut")}
            </Button>
          </>
        )}
      </Header>
      {logoutFailed && <p role="alert">{t("failed")}</p>}
      {active ? (
        <ApiProvider
          origin={apiOrigin}
          audience={resource}
          token={getAccessTokenOrThrow}
          expire={() => setExpired(true)}
        >
          <Directory
            modules={{
              sandcrew: (org) =>
                org.membership && (
                  <ProductPage
                    key={org.membership.membershipId}
                    organizationId={org.organizationId}
                    product="sandcrew"
                    identity={{ slug: org.slug, userId: org.membership.userId }}
                    signOut={signOut}
                    expire={() => setExpired(true)}
                  />
                ),
              gateway: (org) => (
                <ProductPage
                  key={org.membership?.membershipId}
                  organizationId={org.organizationId}
                  product="gateway"
                  signOut={signOut}
                  expire={() => setExpired(true)}
                />
              ),
              sandflow: (org) => (
                <ProductPage
                  product="sandflow"
                  signOut={signOut}
                  key={org.membership?.membershipId}
                  organizationId={org.organizationId}
                  expire={() => setExpired(true)}
                />
              ),
            }}
          />
        </ApiProvider>
      ) : (
        <Notice>
          {callback === SignInSessionState.Pending ? (
            <Callback retry={retry} />
          ) : starting || pending || callback === SignInSessionState.None ? (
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
function ApiProvider({
  origin,
  audience,
  organizationId,
  children,
  token,
  expire,
}: {
  origin: string;
  audience: string;
  organizationId?: string;
  children: ReactNode;
  token: ReturnType<typeof useLogto>["getAccessTokenOrThrow"];
  expire(): void;
}) {
  const source = useRef(token);
  const [denied, setDenied] = useState(false);
  const { t } = useI18n();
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
            access = await source.current(audience);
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
          if (organizationId)
            request.header.set("Delino-Organization-Id", organizationId);
          try {
            return await next(request);
          } catch (error) {
            if (
              organizationId &&
              error instanceof ConnectError &&
              (error.code === Code.PermissionDenied ||
                error.code === Code.Unavailable)
            )
              setDenied(true);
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
  if (denied)
    return (
      <main className="notice">
        <p role="alert">{t("failed")}</p>
        <Button onClick={() => window.location.reload()}>{t("retry")}</Button>
      </main>
    );
  return (
    <TransportProvider transport={transport}>
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    </TransportProvider>
  );
}

function ProductPage({
  product,
  identity,
  signOut,
  organizationId,
  expire,
}: {
  product: "sandflow" | "gateway" | "sandcrew";
  identity?: { slug: string; userId: string };
  signOut(): Promise<void>;
  organizationId: string;
  expire(): void;
}) {
  const { getAccessTokenOrThrow } = useLogto();
  const { lang, t } = useI18n();
  const endpoints = {
    gateway: [gatewayResource, import.meta.env.PUBLIC_GATEWAY_API_ORIGIN],
    sandflow: [sandflowResource, import.meta.env.PUBLIC_SANDFLOW_API_ORIGIN],
    sandcrew: [sandcrewResource, import.meta.env.PUBLIC_SANDCREW_API_ORIGIN],
  } as const satisfies Record<
    typeof product,
    readonly [string, string | undefined]
  >;
  const [audience, override] = endpoints[product];
  const origin = apiOrigin(override?.trim() || audience);
  return (
    <ApiProvider
      origin={origin}
      audience={audience}
      organizationId={organizationId}
      token={getAccessTokenOrThrow}
      expire={expire}
    >
      <Suspense fallback={<p role="status">{t("loading")}</p>}>
        {product === "sandcrew" && identity ? (
          <SandCrew
            {...identity}
            organizationId={organizationId}
            lang={lang}
            token={() => getAccessTokenOrThrow(audience)}
            onSignOut={signOut}
            onReset={expire}
          />
        ) : product === "gateway" ? (
          <Gateway
            organizationId={organizationId}
            origin={origin}
            lang={lang}
            token={() => getAccessTokenOrThrow(audience)}
            onSignOut={signOut}
            onReset={expire}
          />
        ) : (
          <SandFlow organizationId={organizationId} lang={lang} />
        )}
      </Suspense>
    </ApiProvider>
  );
}
