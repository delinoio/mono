// SPDX-License-Identifier: Apache-2.0
import { useSignInOnEntry } from "delino-auth";
import { TransportProvider, useTransport } from "@connectrpc/connect-query";
import type { Transport } from "@connectrpc/connect";
import { AccountAppearance } from "@delino/accounts-protos/v1/account_pb";
import {
  type QueryClient,
  QueryClientProvider,
  useQuery,
} from "@tanstack/react-query";
import { ToastRegion } from "delino-ui/toast";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  accountPreferencesQueryOptions,
  createApiTransport,
  createQueryClient,
} from "./api.ts";
import {
  AuthContextProvider,
  LogtoAuthProvider,
  NOT_CONFIGURED,
  useAuth,
} from "./auth.tsx";
import { LanguageSelectionProvider } from "./components/language-select.tsx";
import { Page } from "./components/shell.tsx";
import {
  Loading,
  PageHeader,
  SignInButton,
  SignInFailureNotice,
  SignInUnavailableNotice,
} from "./components/ui.tsx";
import type { AccountsConfig } from "./config.ts";
import { documentTitleKey } from "./document-title.ts";
import { useCurrentI18n, useI18n } from "./i18n.ts";
import { pendingInvitation } from "./invitation.ts";
import { type Checkout, CheckoutProvider } from "./checkout.tsx";
import { applyAppearance } from "./theme.ts";
import {
  type LogtoAccountClient,
  LogtoAccountProvider,
} from "./logto-account.tsx";
import { AccountPage } from "./pages/account.tsx";
import { BillingAccountPage } from "./pages/billing-account.tsx";
import { BillingAccountsPage } from "./pages/billing-accounts.tsx";
import { LogtoCallbackPage } from "./pages/callback.tsx";
import { HomePage } from "./pages/home.tsx";
import { InvitationPage } from "./pages/invitation.tsx";
import {
  Link,
  AccountSection,
  isInvitationFlowRoute,
  parseRoute,
  type Route,
  RouteId,
  routePath,
  RouterProvider,
  useRouter,
} from "./router.tsx";

/**
 * Deletes a pending invitation token when the user navigates inside the app
 * away from the invitation flow. The sign-in callback is part of the flow.
 */
function clearInvitationOnLeave(_from: Route, to: Route): void {
  if (!isInvitationFlowRoute(to)) {
    pendingInvitation.clear();
  }
}

/**
 * Deletes a pending invitation token when the app starts outside the
 * invitation flow. Router navigation listeners never see the initial route,
 * so an abandoned sign-in redirect, a sign-out reload or any other fresh load
 * of a non-invitation route would otherwise keep the token for the tab's
 * lifetime.
 */
function clearInvitationOnStart(route: Route): void {
  if (!isInvitationFlowRoute(route)) {
    pendingInvitation.clear();
  }
}

/** The whole app with the auth provider of its configuration. */
export function App({ config }: { config: AccountsConfig }) {
  const body = <Accounts config={config} />;
  if (config.logto === undefined) {
    return (
      <AuthContextProvider value={NOT_CONFIGURED}>{body}</AuthContextProvider>
    );
  }
  return <LogtoAuthProvider settings={config.logto}>{body}</LogtoAuthProvider>;
}

/**
 * The app below the auth provider: API transport, React Query, the
 * checkout, the router and the pages. Tests render it with their own auth,
 * transport and checkout.
 */
export function Accounts({
  config,
  transport,
  queryClient,
  checkout,
  logtoAccount,
}: {
  config: AccountsConfig;
  transport?: Transport;
  queryClient?: QueryClient;
  /** The hosted checkout when undefined. */
  checkout?: Checkout;
  /** Optional Logto Account API test client. */
  logtoAccount?: LogtoAccountClient;
}) {
  const client = useMemo(
    () => queryClient ?? createQueryClient(),
    [queryClient],
  );
  // Run once before the first render. The clear is idempotent, so a repeated
  // initializer call under StrictMode is harmless.
  useState(() => clearInvitationOnStart(parseRoute(window.location.pathname)));
  return (
    <ApiProviders config={config} transport={transport} queryClient={client}>
      <LogtoAccountProvider
        client={logtoAccount}
        logtoEndpoint={config.logto?.endpoint}
      >
        <CheckoutProvider checkout={checkout}>
          <RouterProvider onNavigate={clearInvitationOnLeave}>
            <Toasts />
            <LanguageSelectionProvider>
              <Routes config={config} />
            </LanguageSelectionProvider>
          </RouterProvider>
        </CheckoutProvider>
      </LogtoAccountProvider>
    </ApiProviders>
  );
}

/** The toast region, named in the selected language. */
function Toasts() {
  const { t } = useI18n();
  return <ToastRegion aria-label={t("common.notifications")} />;
}

function ApiProviders({
  config,
  transport,
  queryClient,
  children,
}: {
  config: AccountsConfig;
  transport: Transport | undefined;
  queryClient: QueryClient;
  children: ReactNode;
}) {
  const auth = useAuth();
  const getToken = auth.getAccessToken;
  // Keep the transport stable while the token source changes identity.
  const [tokenRef] = useState(() => ({ current: getToken }));
  tokenRef.current = getToken;
  const getAccessToken = useCallback(() => tokenRef.current(), [tokenRef]);
  const resolved = useMemo(
    () => transport ?? createApiTransport(config.apiOrigin, getAccessToken),
    [transport, config.apiOrigin, getAccessToken],
  );
  return (
    <TransportProvider transport={resolved}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </TransportProvider>
  );
}

function Routes({ config }: { config: AccountsConfig }) {
  const auth = useAuth();
  const { route } = useRouter();
  const { lang, t } = useI18n();
  const configured = config.logto !== undefined;
  const signingIn = useSignInOnEntry(
    auth,
    configured &&
      !isInvitationFlowRoute(route) &&
      route.id !== RouteId.NotFound,
  );
  useEffect(() => {
    document.title = t("documentTitle.page", {
      section: t(documentTitleKey(route)),
    });
  }, [lang, route, t]);
  if (signingIn) return <Loading label={t("auth.signingIn")} />;
  if (route.id === RouteId.Callback) {
    if (auth.storageUnavailable) {
      return <StorageUnavailableCallback />;
    }
    // Without a Logto registration there is no provider for the Logto
    // callback hook. Show the notice instead.
    return config.logto !== undefined ? (
      <LogtoCallbackPage appId={config.logto.appId} />
    ) : (
      <SignIn configured={false} />
    );
  }
  if (auth.isLoading) {
    return null;
  }
  switch (route.id) {
    case RouteId.Home:
      return auth.isAuthenticated ? (
        <AuthenticatedRoutes route={route} configured={configured} />
      ) : (
        <HomePage configured={configured} />
      );
    case RouteId.BillingInvitation:
      return <InvitationPage configured={configured} />;
    case RouteId.NotFound:
      return (
        <Page narrow>
          <PageHeader title={t("notFound.title")} />
          <Link to={routePath({ id: RouteId.Home })}>
            {t("notFound.goHome")}
          </Link>
        </Page>
      );
    default:
      break;
  }
  if (!auth.isAuthenticated) {
    return <SignIn configured={configured} />;
  }
  return <AuthenticatedRoutes route={route} configured={configured} />;
}

function AuthenticatedRoutes({
  route,
  configured,
}: {
  route: Route;
  configured: boolean;
}) {
  const preferencesPage =
    route.id === RouteId.Account &&
    route.section === AccountSection.Preferences;
  return (
    <>
      <SavedAccountPreferencesSync preferencesPage={preferencesPage} />
      {renderAuthenticatedRoute(route, configured)}
    </>
  );
}

function SavedAccountPreferencesSync({
  preferencesPage,
}: {
  preferencesPage: boolean;
}) {
  const transport = useTransport();
  const query = useQuery(accountPreferencesQueryOptions(transport));
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const lastSyncedRef = useRef<string | undefined>(undefined);
  const initialSnapshotHandledRef = useRef(false);
  const selectedWhileInitialReadRef = useRef(false);
  useLayoutEffect(() => {
    if (i18n.pendingLanguage !== null) {
      selectedWhileInitialReadRef.current = true;
    }
  }, [i18n.pendingLanguage]);
  useEffect(() => {
    const saved = query.data?.preferences;
    if (!saved) return;
    const syncKey = `${saved.language ?? ""}|${saved.appearance}|${saved.updateTime?.seconds ?? ""}:${saved.updateTime?.nanos ?? ""}`;
    const initialSnapshot = !initialSnapshotHandledRef.current;
    initialSnapshotHandledRef.current = true;
    if (preferencesPage) {
      // PreferencesSection owns synchronization while its draft and preview
      // are active. Remember each snapshot there so leaving the page does not
      // apply the same saved language over a later top-bar selection.
      lastSyncedRef.current = syncKey;
      return;
    }
    if (lastSyncedRef.current === syncKey) return;
    lastSyncedRef.current = syncKey;

    if (
      saved.appearance !== undefined &&
      saved.appearance !== AccountAppearance.UNSPECIFIED
    ) {
      applyAppearance(saved.appearance);
    }
    if (
      saved.language &&
      !(initialSnapshot && selectedWhileInitialReadRef.current) &&
      saved.language !== currentI18n.current.lang &&
      currentI18n.current.locales.some((item) => item.lang === saved.language)
    ) {
      void currentI18n.current.setLanguage(saved.language).catch(() => {
        // Keep the active catalog if the saved language chunk cannot be loaded.
      });
    }
  }, [currentI18n, preferencesPage, query.data]);
  return null;
}

function renderAuthenticatedRoute(route: Route, configured: boolean) {
  switch (route.id) {
    case RouteId.Home:
      return <HomePage configured={configured} />;
    case RouteId.Account:
      return <AccountPage section={route.section} />;
    case RouteId.Billing:
      return <BillingAccountsPage />;
    case RouteId.BillingAccount:
      return (
        <BillingAccountPage
          billingAccountId={route.billingAccountId}
          section={route.section}
          key={route.billingAccountId}
        />
      );
  }
}

function StorageUnavailableCallback() {
  useEffect(() => {
    pendingInvitation.clear();
  }, []);
  return <SignIn configured={false} />;
}

function SignIn({ configured }: { configured: boolean }) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <Page narrow>
      <section className="section sign-in-card">
        <PageHeader
          title={t("signIn.title")}
          description={t("signIn.description")}
        />
        {configured && !auth.storageUnavailable ? (
          <>
            <SignInButton pendingAnnouncement={t("common.loading")} />
            <SignInFailureNotice />
          </>
        ) : (
          <SignInUnavailableNotice />
        )}
      </section>
    </Page>
  );
}
