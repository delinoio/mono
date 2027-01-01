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
  logtoSignInSessionState,
  SignInSessionState,
  signOutToOrigin,
  TokenRefreshError,
  useSignInOnEntry,
} from "delino-auth";
import { secureOrigin } from "delino-auth/origin";
import {
  AppShell,
  AppShellSkeleton,
  DelinoLogoMark,
  DelinoProduct,
} from "delino-ui/app-shell";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { Skeleton } from "delino-ui/skeleton";
import {
  lazy,
  type ReactNode,
  Suspense,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { flushSync } from "react-dom";
import type { Organization } from "@delino/accounts-protos/v1/organization_pb";
import { blocksProduct } from "./access.ts";
import {
  callbackTarget,
  organizationPath,
  type ProductPath,
} from "./catalog.ts";
import {
  type Config,
  gatewayResource,
  ownsandResource,
  resource,
  sandcrewResource,
  sandflowResource,
  sandrunResource,
} from "./config.ts";
import { Directory } from "./Directory.tsx";
import { useI18n } from "./i18n.ts";
import type { Installation } from "./installation.ts";
import { ProductBoundary } from "./ProductBoundary.tsx";
import {
  readStoredSessionIdentity,
  shouldReloadForStorageEvent,
} from "./session-storage.ts";
import { useDocumentTitle } from "./shared/document-title.tsx";
import { ACCOUNTS_ORIGIN, ConsoleTopBar, ExternalArrowIcon } from "./Shell.tsx";

const githubSetupPath = "/github/setup";

const OwnSand = lazy(() => import("../products/ownsand/src/embed.tsx"));
const SandRun = lazy(() => import("../products/sandrun/src/embed.tsx"));
const SandFlow = lazy(() => import("../products/sandflow/src/embed.tsx"));
const SandCrew = lazy(() => import("../products/sandcrew/src/embed.tsx"));
const Gateway = lazy(() => import("../products/gateway-cloud/src/embed.tsx"));

function StandaloneNotice({
  children,
  showAccountActions = false,
  onSignOut,
}: {
  children: ReactNode;
  showAccountActions?: boolean;
  onSignOut?: () => void;
}) {
  const { t } = useI18n();
  useDocumentTitle(t("signInTitle"));
  return (
    <AppShell
      narrow
      topBar={
        <ConsoleTopBar
          minimal
          showAccountActions={showAccountActions}
          onSignOut={onSignOut}
        />
      }
    >
      <div className="console-centered-stage">{children}</div>
    </AppShell>
  );
}

function AuthLogo({ size = 44 }: { size?: number }) {
  return (
    <div className="console-auth-logo">
      <DelinoLogoMark product={DelinoProduct.Console} size={size} />
    </div>
  );
}

function LoadingCard() {
  const { t } = useI18n();
  return (
    <Card
      className="console-auth-card"
      role="status"
      aria-busy="true"
      aria-label={t("loading")}
    >
      <AuthLogo size={40} />
      <div className="console-loading-stack">
        <Skeleton height="24px" width="60%" />
        <Skeleton height="16px" width="90%" />
        <Skeleton height="44px" width="100%" />
      </div>
      <p className="console-loading-label">{t("loading")}</p>
    </Card>
  );
}

function SignInCard({
  alertMessage,
  subtitle,
  onSignIn,
}: {
  alertMessage?: string;
  subtitle: string;
  onSignIn: () => void;
}) {
  const { t } = useI18n();
  return (
    <Card className="console-auth-card" aria-labelledby="console-signin-title">
      <AuthLogo />
      <h1 id="console-signin-title" className="console-auth-title">
        {t("signInTitle")}
      </h1>
      <p className="console-auth-subtitle">{subtitle}</p>
      {alertMessage ? (
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          className="console-auth-alert"
        >
          {alertMessage}
        </Banner>
      ) : null}
      <Button
        variant={ButtonVariant.Primary}
        size={ButtonSize.Large}
        fullWidth
        onClick={onSignIn}
      >
        {t("signIn")}
      </Button>
      <hr className="console-card-divider" />
      <p className="console-auth-footer">
        {t("manageAccountFooter")}{" "}
        <a href={ACCOUNTS_ORIGIN} className="console-inline-link">
          <span>Delino Accounts</span>
          <ExternalArrowIcon />
        </a>
      </p>
    </Card>
  );
}

type Settings = NonNullable<Config["logto"]>;

export function App({
  config,
  installation,
}: {
  config: Config;
  installation?: Installation;
}) {
  const { t } = useI18n();
  if (!config.logto)
    return (
      <StandaloneNotice>
        <Card className="console-auth-card">
          <AuthLogo />
          <h1 className="console-auth-title">{t("signInTitle")}</h1>
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("config")}
          </Banner>
        </Card>
      </StandaloneNotice>
    );
  if (!canReadLogtoSession(config.logto.appId, PersistKey.IdToken))
    return (
      <StandaloneNotice>
        <Card className="console-auth-card">
          <AuthLogo />
          <h1 className="console-auth-title">{t("signInTitle")}</h1>
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("storage")}
          </Banner>
        </Card>
      </StandaloneNotice>
    );
  return (
    <LogtoProvider config={config.logto}>
      <Session
        installation={installation}
        settings={config.logto}
        apiOrigin={config.apiOrigin}
      />
    </LogtoProvider>
  );
}

function Callback({ retry }: { retry: ReactNode }) {
  const { error } = useHandleSignInCallback(() =>
    window.location.replace(callbackTarget()),
  );
  return error ? retry : <LoadingCard />;
}

function Session({
  installation,
  settings,
  apiOrigin,
}: {
  installation?: Installation;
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
  const expire = useCallback(() => setExpired(true), []);
  useEffect(() => {
    const idTokenKey = `logto:${settings.appId}:${PersistKey.IdToken}`;
    const identity = isAuthenticated
      ? readStoredSessionIdentity(idTokenKey, settings.appId)
      : undefined;
    const hide = () => flushSync(() => setHidden(true));
    const restore = (event: PageTransitionEvent) => {
      if (event.persisted) window.location.reload();
    };
    const changed = (event: StorageEvent) => {
      if (
        shouldReloadForStorageEvent(event, idTokenKey, settings.appId, identity)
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
  }, [isAuthenticated, settings.appId]);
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
      const { pathname } = window.location;
      if (pathname === githubSetupPath) {
        sessionStorage.removeItem("console.return");
      } else if (pathname !== "/callback") {
        sessionStorage.setItem("console.return", pathname);
      }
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
    setLogoutFailed(false);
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
  const isGitHubSetup = window.location.pathname === githubSetupPath;
  const pending = useSignInOnEntry(
    { isLoading: starting, isAuthenticated, signIn },
    callback === undefined && !hidden && !isGitHubSetup,
  );
  if (hidden) return null;

  const signInAlert = expired
    ? t("sessionEnded")
    : failed || callback !== undefined
      ? t("signInFailed")
      : undefined;

  const retry = (
    <SignInCard
      alertMessage={signInAlert}
      subtitle={t(isGitHubSetup ? "gitHubSetupSignInNotice" : "signInSubtitle")}
      onSignIn={signIn}
    />
  );

  function renderPage(product: ProductPath) {
    return (organization: Organization) =>
      organization.membership && (
        <ProductPage
          key={product + ":" + organization.membership.membershipId}
          organizationId={organization.organizationId}
          organizationName={organization.name}
          organizationPath={organizationPath(organization.slug)}
          userId={organization.membership.userId}
          product={product}
          installation={installation}
          signOut={signOut}
          expire={expire}
        />
      );
  }
  const active =
    callback === undefined &&
    !starting &&
    !pending &&
    isAuthenticated &&
    !expired;

  if (active) {
    return (
      <ApiProvider
        origin={apiOrigin}
        audience={resource}
        token={getAccessTokenOrThrow}
        expire={expire}
      >
        <Directory
          installationOrganization={installation?.organizationId}
          onSignOut={signOut}
          logoutFailed={logoutFailed}
          modules={{
            ownsand: renderPage("ownsand"),
            sandrun: renderPage("sandrun"),
            sandcrew: renderPage("sandcrew"),
            gateway: renderPage("gateway"),
            sandflow: renderPage("sandflow"),
          }}
        />
      </ApiProvider>
    );
  }

  return (
    <StandaloneNotice showAccountActions={logoutFailed} onSignOut={signOut}>
      {logoutFailed ? (
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          className="console-standalone-banner"
        >
          {t("signOutFailed")}
        </Banner>
      ) : null}
      {callback === SignInSessionState.Pending ? (
        <Callback retry={retry} />
      ) : starting || pending || callback === SignInSessionState.None ? (
        <LoadingCard />
      ) : (
        retry
      )}
    </StandaloneNotice>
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
          let accessToken;
          try {
            accessToken = await source.current(audience);
          } catch (error) {
            if (isTransientTokenError(error))
              throw new ConnectError(
                "Token refresh unavailable",
                Code.Unavailable,
              );
          }
          if (!accessToken) {
            expire();
            throw new ConnectError("Sign in required", Code.Unauthenticated);
          }
          request.header.set("Authorization", "Bearer " + accessToken);
          if (organizationId)
            request.header.set("Delino-Organization-Id", organizationId);
          try {
            return await next(request);
          } catch (error) {
            if (organizationId && blocksProduct(error)) setDenied(true);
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
      <main className="console-product-denied">
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          title={t("accessDeniedTitle")}
          actions={
            <Button onClick={() => window.location.reload()}>
              {t("retry")}
            </Button>
          }
        >
          {t("failed")}
        </Banner>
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
  organizationName,
  organizationPath,
  userId,
  installation,
  signOut,
  organizationId,
  expire,
}: {
  product: ProductPath;
  organizationName: string;
  organizationPath: string;
  userId: string;
  installation: Installation;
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
    ownsand: [ownsandResource, import.meta.env.PUBLIC_OWNSAND_API_ORIGIN],
    sandrun: [sandrunResource, import.meta.env.PUBLIC_SANDRUN_API_ORIGIN],
  } as const satisfies Record<
    ProductPath,
    readonly [string, string | undefined]
  >;
  const [audience, override] = endpoints[product];
  const origin = secureOrigin(override?.trim() || audience);
  async function token() {
    try {
      return await getAccessTokenOrThrow(audience);
    } catch (error) {
      if (isTransientTokenError(error)) throw new TokenRefreshError(error);
      expire();
      return undefined;
    }
  }
  const props = {
    organizationName,
    organizationPath,
    userId,
    organizationId,
    lang,
    origin,
    token,
    onSignOut: signOut,
    onReset: expire,
  };
  function page() {
    switch (product) {
      case "ownsand":
        return <OwnSand {...props} />;
      case "sandrun":
        return <SandRun {...props} installation={installation?.callback} />;
      case "gateway":
      case "sandcrew":
      case "sandflow":
        return (
          <ApiProvider
            origin={origin}
            audience={audience}
            organizationId={organizationId}
            token={getAccessTokenOrThrow}
            expire={expire}
          >
            {product === "gateway" ? (
              <Gateway {...props} />
            ) : product === "sandcrew" ? (
              <SandCrew {...props} />
            ) : (
              <SandFlow
                organizationId={organizationId}
                organizationName={organizationName}
                organizationPath={organizationPath}
                lang={lang}
              />
            )}
          </ApiProvider>
        );
    }
  }
  return (
    <ProductBoundary product={product}>
      <Suspense fallback={<AppShellSkeleton label={t("loading")} />}>
        {page()}
      </Suspense>
    </ProductBoundary>
  );
}
