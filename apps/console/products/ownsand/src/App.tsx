// SPDX-License-Identifier: Apache-2.0
import { useSignInOnEntry } from "delino-auth";
import type { Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Button, ButtonVariant } from "delino-ui/button";
import { ToastRegion } from "delino-ui/toast";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useMemo,
  useState,
} from "react";
import {
  createApiTransport,
  createQueryClient,
  watchBillingErrors,
} from "./api.ts";
import {
  AuthContextProvider,
  LogtoAuthProvider,
  MockAuthProvider,
  NOT_CONFIGURED,
  SIGN_IN_NOT_CONFIGURED,
  useAuth,
} from "./auth.tsx";
import { LanguageSelectionProvider } from "./components/language-select.tsx";
import { OrgShell, PublicTopBar, TopBar } from "./components/shell.tsx";
import {
  Loading,
  PageHeader,
  SignInFailureNotice,
  SignInStorageNotice,
} from "./components/ui.tsx";
import { AuthMode, type ConsoleConfig } from "./config.ts";
import { useI18n } from "./i18n.ts";
import { pendingInvitation } from "./invitation.ts";
import {
  pageTitle,
  useDocumentTitle,
} from "../../../src/shared/document-title.tsx";
import { ApiKeysPage } from "./pages/api-keys.tsx";
import { LogtoCallbackPage, MockCallbackPage } from "./pages/callback.tsx";
import { DevicePage, DevicesPage } from "./pages/devices.tsx";
import { AddDevicePage, EnrollmentPage } from "./pages/enrollment.tsx";
import { EnrollmentTokensPage } from "./pages/enrollment-tokens.tsx";
import { InvitationPage } from "./pages/invitation.tsx";
import { MembersPage } from "./pages/members.tsx";
import { OrganizationsPage } from "./pages/organizations.tsx";
import { SandboxPage } from "./pages/sandbox.tsx";
import { SandboxesPage } from "./pages/sandboxes.tsx";
import { SettingsPage } from "./pages/settings.tsx";
import { SnapshotsPage } from "./pages/snapshots.tsx";
import {
  Link,
  type Mount,
  isInvitationFlowRoute,
  parseRoute,
  type Route,
  RouteId,
  RouterProvider,
  useRouter,
} from "./router.tsx";
import { CreateAttemptProvider } from "./sandbox-create-attempts.tsx";
import { SandboxFiltersProvider } from "./sandbox-filters.tsx";

/**
 * Clears a pending invitation secret when the route is outside the
 * invitation flow. The sign-in callback is part of the flow.
 */
export function clearInvitationOutsideFlow(route: Route): void {
  if (!isInvitationFlowRoute(route)) {
    pendingInvitation.clear();
  }
}

/**
 * Clears a pending invitation secret when the user navigates inside the
 * console away from the invitation flow.
 */
export function clearInvitationOnLeave(_from: Route, to: Route): void {
  clearInvitationOutsideFlow(to);
}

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
  mount,
  queryClient,
}: {
  config: ConsoleConfig;
  transport?: Transport;
  mount?: Mount;
  queryClient?: QueryClient;
}) {
  const client = useMemo(
    () => queryClient ?? createQueryClient(),
    [queryClient],
  );
  // A page load starts at its route without any in-console navigation, so
  // the navigation listener never sees it. A secret that an abandoned
  // sign-in redirect left behind must not survive a load outside the flow.
  // A reload of the invitation page and the sign-in return stay in the flow
  // and keep the secret.
  useEffect(() => {
    clearInvitationOutsideFlow(parseRoute(window.location.pathname));
  }, []);
  return (
    <ApiProviders config={config} transport={transport} queryClient={client}>
      <RouterProvider mount={mount} onNavigate={clearInvitationOnLeave}>
        <Toasts />
        <LanguageSelectionProvider>
          <CreateAttemptProvider>
            <SandboxFiltersProvider>
              <Routes config={config} />
            </SandboxFiltersProvider>
          </CreateAttemptProvider>
        </LanguageSelectionProvider>
      </RouterProvider>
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
  useEffect(() => watchBillingErrors(queryClient), [queryClient]);
  return (
    <TransportProvider transport={resolved}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </TransportProvider>
  );
}

function Routes({ config }: { config: ConsoleConfig }) {
  const auth = useAuth();
  const { route, visitId, mount } = useRouter();
  const { t } = useI18n();
  const configured =
    config.authMode === AuthMode.Mock || config.logto !== undefined;
  const signingIn = useSignInOnEntry(
    auth,
    config.authMode === AuthMode.Logto &&
      config.logto !== undefined &&
      !isInvitationFlowRoute(route),
  );
  const page = (() => {
    switch (route.id) {
      case RouteId.Organizations:
        return t("organizations.title");
      case RouteId.Invitation:
        return t("invitation.title");
      case RouteId.Callback:
        return t("callback.signingIn");
      case RouteId.Sandboxes:
        return t("nav.sandboxes");
      case RouteId.Sandbox:
        return t("sandbox.title");
      case RouteId.Devices:
        return t("nav.devices");
      case RouteId.Device:
        return t("device.title");
      case RouteId.Members:
        return t("nav.members");
      case RouteId.Enrollment:
        return t("enroll.title");
      case RouteId.EnrollmentTokens:
        return t("nav.enrollmentTokens");
      case RouteId.ApiKeys:
        return t("nav.apiKeys");
      case RouteId.Snapshots:
        return t("nav.snapshots");
      case RouteId.Settings:
        return t("nav.settings");
      case RouteId.NotFound:
        return t("notFound.title");
    }
  })();
  useDocumentTitle(pageTitle(page, "OwnSand"));
  if (signingIn) return <Loading label={t("callback.signingIn")} />;
  if (mount && !("organizationId" in route) && route.id !== RouteId.NotFound)
    return <p role="alert">{t("notFound.title")}</p>;
  if (route.id === RouteId.Callback) {
    if (auth.storageUnavailable) return <SignIn configured={false} />;
    if (config.authMode === AuthMode.Mock) {
      return <MockCallbackPage />;
    }
    // Without a Logto registration there is no provider for the Logto
    // callback hook, which would render nothing. Show the notice instead.
    if (config.logto === undefined) {
      return <SignIn configured={false} />;
    }
    return (
      <>
        <PublicTopBar />
        <LogtoCallbackPage appId={config.logto.appId} />
      </>
    );
  }
  if (auth.isLoading) {
    return null;
  }
  if (route.id === RouteId.Invitation) {
    return <InvitationPage key={visitId} configured={configured} />;
  }
  if (!auth.isAuthenticated) {
    return <SignIn configured={configured} />;
  }
  switch (route.id) {
    case RouteId.Organizations:
      return <OrganizationsPage />;
    case RouteId.NotFound:
      if (mount !== undefined) {
        return (
          <OrgShell organizationId={mount.organizationId}>
            <div className="content content-narrow">
              <PageHeader title={t("notFound.title")} />
              <Link to={`/orgs/${mount.organizationId}`}>
                {t("nav.sandboxes")}
              </Link>
            </div>
          </OrgShell>
        );
      }
      return (
        <>
          <TopBar />
          <main className="content content-narrow">
            <PageHeader title={t("notFound.title")} />
            <Link to="/">{t("common.goToOrganizations")}</Link>
          </main>
        </>
      );
    default:
      return (
        <OrgShell
          mockBilling={config.authMode === AuthMode.Mock && !mount}
          organizationId={route.organizationId}
          key={route.organizationId}
        >
          <OrgPage route={route} />
        </OrgShell>
      );
  }
}

function OrgPage({ route }: { route: Route }) {
  switch (route.id) {
    case RouteId.Sandboxes:
      return <SandboxesPage />;
    case RouteId.Sandbox:
      return <SandboxPage sandboxId={route.sandboxId} key={route.sandboxId} />;
    case RouteId.Devices:
      return <DevicesPage />;
    case RouteId.Device:
      return <DevicePage deviceId={route.deviceId} key={route.deviceId} />;
    case RouteId.Members:
      return <MembersPage />;
    case RouteId.Enrollment:
      return route.linkCode ? (
        <EnrollmentPage linkCode={route.linkCode} key={route.linkCode} />
      ) : (
        <AddDevicePage />
      );
    case RouteId.EnrollmentTokens:
      return <EnrollmentTokensPage />;
    case RouteId.ApiKeys:
      return <ApiKeysPage />;
    case RouteId.Snapshots:
      return <SnapshotsPage />;
    case RouteId.Settings:
      return <SettingsPage />;
    default:
      return null;
  }
}

function SignIn({ configured }: { configured: boolean }) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <>
      {/* The heading below already names the product. */}
      <PublicTopBar brand={false} />
      <main className="sign-in">
        <DelinoLogoMark product="OwnSand" />
        {/* tabindex="-1" makes the heading a focus target, like PageHeader's,
            so a navigation to this page can focus it; it is not a Tab stop. */}
        <h1 tabIndex={-1}>OwnSand</h1>
        <p className="muted">{t("signIn.tagline")}</p>
        {/* The SDK clears the local session before it contacts the provider,
            so a failed shared sign-out lands here, where the user has no
            sign-out control. Keep the failure and its retry visible. */}
        {auth.signOutFailed ? (
          <div className="notice notice-error" role="alert">
            <p>{t("auth.sharedSignOutFailed")}</p>
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              pendingAnnouncement={t("common.loading")}
              onClick={() => auth.signOut()}
            >
              {t("auth.retrySignOut")}
            </Button>
          </div>
        ) : null}
        {auth.storageUnavailable ? (
          <SignInStorageNotice />
        ) : configured ? (
          <>
            <Button
              pendingAnnouncement={t("common.loading")}
              onClick={() => auth.signIn()}
            >
              {t("common.signInWithDelino")}
            </Button>
            <SignInFailureNotice />
          </>
        ) : (
          <p role="alert">{t(SIGN_IN_NOT_CONFIGURED)}</p>
        )}
      </main>
    </>
  );
}
