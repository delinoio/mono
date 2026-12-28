// SPDX-License-Identifier: Apache-2.0
import { useSignInOnEntry } from "delino-auth";
import type { Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Button } from "delino-ui/button";
import { ToastRegion } from "delino-ui/toast";
import { type ReactNode, useCallback, useMemo, useState } from "react";
import { AnswerRetryProvider } from "./answer-retry.tsx";
import { createApiTransport, createQueryClient } from "./api.ts";
import {
  AuthContextProvider,
  LogtoAuthProvider,
  MockAuthProvider,
  NOT_CONFIGURED,
  useAuth,
} from "./auth.tsx";
import { OrgShell, SignedOutTopBar, TopBar } from "./components/shell.tsx";
import {
  Loading,
  PageHeader,
  SignInAction,
  SignOutFailureNotice,
} from "./components/ui.tsx";
import { AuthMode, type ConsoleConfig } from "./config.ts";
import { useI18n } from "./i18n.ts";
import { NewSessionDraftProvider } from "./new-session-draft.tsx";
import { LogtoCallbackPage, MockCallbackPage } from "./pages/callback.tsx";
import { OrganizationsPage } from "./pages/organizations.tsx";
import { SessionChatPage } from "./pages/session-chat.tsx";
import { SessionListPage } from "./pages/session-list.tsx";
import { SessionNewPage } from "./pages/session-new.tsx";
import { OrganizationSettingsPage } from "./pages/settings-organization.tsx";
import { UserSettingsPage } from "./pages/settings-user.tsx";
import {
  Link,
  type Route,
  RouteId,
  RouterProvider,
  useRouter,
} from "./router.tsx";

/** The whole console with the auth provider of its configuration. */
export function App({
  config,
  mockTransport,
}: {
  config: ConsoleConfig;
  /** The mock API transport; only a mock build passes it. */
  mockTransport?: Transport;
}) {
  const body = <Console config={config} transport={mockTransport} />;
  if (config.authMode === AuthMode.Mock) {
    return <MockAuthProvider>{body}</MockAuthProvider>;
  }
  if (config.logto === undefined) {
    return (
      <AuthContextProvider value={NOT_CONFIGURED}>{body}</AuthContextProvider>
    );
  }
  return <LogtoAuthProvider settings={config.logto}>{body}</LogtoAuthProvider>;
}

/**
 * The console below the auth provider: API transport, React Query, router
 * and pages. Tests render it with their own auth and transport.
 */
export function Console({
  config,
  transport,
  queryClient,
}: {
  config: ConsoleConfig;
  transport?: Transport;
  queryClient?: QueryClient;
}) {
  const client = useMemo(
    () => queryClient ?? createQueryClient(),
    [queryClient],
  );
  return (
    <ApiProviders config={config} transport={transport} queryClient={client}>
      <AnswerRetryProvider>
        <NewSessionDraftProvider>
          <RouterProvider>
            <Toasts />
            <Routes config={config} />
          </RouterProvider>
        </NewSessionDraftProvider>
      </AnswerRetryProvider>
    </ApiProviders>
  );
}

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
  config: ConsoleConfig;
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

function Routes({ config }: { config: ConsoleConfig }) {
  const auth = useAuth();
  const { t } = useI18n();
  const { route } = useRouter();
  const configured =
    config.authMode === AuthMode.Mock || config.logto !== undefined;
  const signingIn = useSignInOnEntry(
    auth,
    config.authMode === AuthMode.Logto &&
      config.logto !== undefined &&
      route.id !== RouteId.SignInCallback,
  );
  if (signingIn) return <Loading label={t("auth.signingIn")} />;
  if (route.id === RouteId.SignInCallback) {
    if (auth.storageUnavailable) return <SignIn configured={false} />;
    if (config.authMode === AuthMode.Mock) return <MockCallbackPage />;
    if (config.logto !== undefined) {
      return <LogtoCallbackPage appId={config.logto.appId} />;
    }
    return <SignIn configured={false} />;
  }
  if (auth.isLoading) {
    return <Loading label={t("common.loading")} />;
  }
  if (!auth.isAuthenticated) {
    return <SignIn configured={configured} />;
  }
  switch (route.id) {
    case RouteId.OrganizationPick:
      return <OrganizationsPage />;
    case RouteId.NotFound:
      return (
        <>
          <TopBar />
          <main className="content content-narrow">
            <PageHeader title={t("notFound.title")} />
            <Link to="/">{t("notFound.goToOrganizations")}</Link>
          </main>
        </>
      );
    default:
      return (
        <OrgShell
          organizationId={route.organizationId}
          key={route.organizationId}
        >
          <OrgPage route={route} />
        </OrgShell>
      );
  }
}

export function OrgPage({
  route,
}: {
  route: Extract<Route, { organizationId: string }>;
}) {
  switch (route.id) {
    case RouteId.SessionList:
      return <SessionListPage />;
    case RouteId.SessionNew:
      return <SessionNewPage />;
    case RouteId.SessionChat:
      return (
        <SessionChatPage key={route.sessionId} sessionId={route.sessionId} />
      );
    case RouteId.SettingsUser:
      return <UserSettingsPage />;
    case RouteId.SettingsOrg:
      return <OrganizationSettingsPage />;
  }
}

function SignIn({ configured }: { configured: boolean }) {
  const { storageUnavailable } = useAuth();
  const { t } = useI18n();
  return (
    <>
      <SignedOutTopBar />
      <main className="sign-in">
        <div className="sign-in-brand">
          <DelinoLogoMark product="SandCrew" className="sign-in-logo" />
          <h1>SandCrew</h1>
        </div>
        <p className="muted">{t("auth.intro")}</p>
        <SignOutFailureNotice />
        {storageUnavailable ? (
          <>
            <p role="alert">{t("auth.storageUnavailable")}</p>
            <Button onClick={() => window.location.reload()}>
              {t("common.tryAgain")}
            </Button>
          </>
        ) : configured ? (
          <SignInAction />
        ) : (
          <p role="alert">{t("auth.notConfigured")}</p>
        )}
      </main>
    </>
  );
}
