// SPDX-License-Identifier: Apache-2.0
import { useSignInOnEntry } from "delino-auth";
import type { Transport } from "@connectrpc/connect";
import type { QueryClient } from "@tanstack/react-query";
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Button, ButtonVariant } from "delino-ui/button";
import { ToastRegion } from "delino-ui/toast";
import { useLayoutEffect, useMemo, useState } from "react";
import { ApiProviders } from "../../../src/shared/api-providers.tsx";
import { createQueryClient } from "./api.ts";
import {
  AuthContextProvider,
  LogtoAuthProvider,
  MockAuthProvider,
  NOT_CONFIGURED,
  useAuth,
} from "./auth.tsx";
import { OrgShell, SignedOutTopBar, TopBar } from "./components/shell.tsx";
import { Loading, PageHeader, SignInAction } from "./components/ui.tsx";
import { AuthMode, type ConsoleConfig } from "./config.ts";
import {
  type EntryInput,
  type InitialEntry,
  takeEntryInputFromAddress,
} from "./entry.ts";
import { type MessageKey, useI18n } from "./i18n.ts";
import {
  pageTitle,
  useDocumentTitle,
} from "../../../src/shared/document-title.tsx";
import {
  secretFromFragment,
  takeSecretFromAddress,
} from "../../../src/shared/invitation-secret.ts";
import { ApiKeysPage } from "./pages/api-keys.tsx";
import { AuditPage } from "./pages/audit.tsx";
import { LogtoCallbackPage, MockCallbackPage } from "./pages/callback.tsx";
import { DevSessionsPage } from "./pages/dev-sessions.tsx";
import { GitHubSetupPage } from "./pages/github-setup.tsx";
import { IntegrationsPage } from "./pages/integrations.tsx";
import { InvitationPage } from "./pages/invitation.tsx";
import { MembersPage } from "./pages/members.tsx";
import { OrganizationsPage } from "./pages/organizations.tsx";
import { OverviewPage } from "./pages/overview.tsx";
import { ProfilesPage } from "./pages/profiles.tsx";
import { RequestsPage } from "./pages/requests.tsx";
import { RunnersPage } from "./pages/runners.tsx";
import { SettingsPage } from "./pages/settings.tsx";
import {
  Link,
  type Mount,
  type OrgRouteId,
  parseRoute,
  RouteId,
  RouterProvider,
  useRouter,
} from "./router.tsx";

/** The whole console with the auth provider of its configuration. */
export function App({
  config,
  mockTransport,
  mockQueryClient,
  initialEntry,
}: {
  config: ConsoleConfig;
  /** The mock API transport; only a mock build passes it. */
  mockTransport?: Transport;
  /** The mock build's query client; only a mock build passes it. */
  mockQueryClient?: QueryClient;
  /** The entry address that bootstrap already read and cleaned. */
  initialEntry?: InitialEntry;
}) {
  const body = (
    <Console
      config={config}
      transport={mockTransport}
      queryClient={mockQueryClient}
      initialEntry={initialEntry}
    />
  );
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
  initialEntry,
}: {
  config: ConsoleConfig;
  transport?: Transport;
  mount?: Mount;
  queryClient?: QueryClient;
  initialEntry?: InitialEntry;
}) {
  const client = useMemo(
    () => queryClient ?? createQueryClient(),
    [queryClient],
  );
  const auth = useAuth();
  return (
    <ApiProviders
      apiOrigin={config.apiOrigin}
      getToken={auth.getAccessToken}
      transport={transport}
      queryClient={client}
    >
      <RouterProvider mount={mount}>
        <Toasts />
        <Routes config={config} initialEntry={initialEntry} />
      </RouterProvider>
    </ApiProviders>
  );
}

function Toasts() {
  const { t } = useI18n();
  return <ToastRegion aria-label={t("common.notifications")} />;
}

function Routes({
  config,
  initialEntry,
}: {
  config: ConsoleConfig;
  initialEntry: InitialEntry | undefined;
}) {
  const auth = useAuth();
  const { t } = useI18n();
  const { route, visitId, mount } = useRouter();
  const configured =
    config.authMode === AuthMode.Mock || config.logto !== undefined;
  const signingIn = useSignInOnEntry(
    auth,
    config.authMode === AuthMode.Logto &&
      config.logto !== undefined &&
      route.id !== RouteId.Callback &&
      route.id !== RouteId.Invitation &&
      route.id !== RouteId.GitHubSetup,
  );
  const page = (() => {
    switch (route.id) {
      case RouteId.Organizations:
        return t("organizations.title");
      case RouteId.Invitation:
        return t("invitation.title");
      case RouteId.Callback:
        return t("signIn.signingIn");
      case RouteId.GitHubSetup:
        return t("githubSetup.title");
      case RouteId.NotFound:
        return t("notFound.title");
      case RouteId.Overview:
        return t("overview.title");
      case RouteId.Requests:
        return t("requests.title");
      case RouteId.Runners:
        return t("runners.title");
      case RouteId.DevSessions:
        return t("nav.devSessions");
      case RouteId.Profiles:
        return t("nav.profiles");
      case RouteId.Integrations:
        return t("integrations.title");
      case RouteId.Members:
        return t("members.title");
      case RouteId.ApiKeys:
        return t("nav.apiKeys");
      case RouteId.Audit:
        return t("audit.title");
      case RouteId.Settings:
        return t("settings.title");
    }
  })();
  useDocumentTitle(pageTitle(page, "SandRun"));
  if (signingIn) return <Loading label={t("signIn.signingIn")} />;
  if (
    mount &&
    !("organizationId" in route) &&
    route.id !== RouteId.GitHubSetup &&
    route.id !== RouteId.NotFound
  )
    return <p role="alert">{t("notFound.title")}</p>;
  if (route.id === RouteId.Callback) {
    if (auth.storageUnavailable) return <SignIn configured={false} />;
    if (config.authMode === AuthMode.Mock) return <MockCallbackPage />;
    if (config.logto !== undefined) {
      return <LogtoCallbackPage appId={config.logto.appId} />;
    }
    return <SignIn configured={false} />;
  }
  if (route.id === RouteId.Invitation || route.id === RouteId.GitHubSetup) {
    return (
      <EntryRoute
        key={visitId}
        id={route.id}
        configured={configured}
        initialEntry={visitId === 0 ? initialEntry : undefined}
      />
    );
  }
  if (auth.isLoading) {
    return <Loading label={t("common.loading")} />;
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
                {t("overview.title")}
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
          organizationId={route.organizationId}
          key={route.organizationId}
        >
          <OrgPage id={route.id} />
        </OrgShell>
      );
  }
}

function EntryRoute({
  id,
  configured,
  initialEntry,
}: {
  id: RouteId.Invitation | RouteId.GitHubSetup;
  configured: boolean;
  /** Set only for the first visit of the page load. */
  initialEntry: InitialEntry | undefined;
}) {
  const { isLoading, isAuthenticated } = useAuth();
  const { t } = useI18n();
  const signedOut = !isLoading && !isAuthenticated;
  // Bootstrap can already have captured the first address before it waited
  // for the language catalog. Use that capture only until an entry route
  // has mounted once; a later mount reads the address again, which no
  // longer carries the values.
  const [input, setInput] = useState<EntryInput | undefined>(() => {
    if (
      initialEntry === undefined ||
      initialEntry.claimed ||
      initialEntry.id !== id
    ) {
      return undefined;
    }
    // A newer invitation link can reach the address during that wait, so it
    // wins over the capture. Only read it here; the effect below removes it,
    // and the invitation page takes its first value from this state.
    if (id === RouteId.Invitation) {
      const newerSecret = secretFromFragment(window.location.hash);
      if (newerSecret !== undefined) return { invitationSecret: newerSecret };
    }
    return initialEntry.input;
  });

  useLayoutEffect(() => {
    if (initialEntry !== undefined) initialEntry.claimed = true;
    // Strict Mode runs this effect again after the address is clean. Keep
    // the values from the first capture for the rest of this visit.
    const captured = takeEntryInputFromAddress(
      id,
      window.location,
      window.history,
    );
    setInput((current) => current ?? captured);
  }, [id, initialEntry]);

  useLayoutEffect(() => {
    if (!signedOut) return;
    setInput({});
    if (id !== RouteId.Invitation) return;

    const discardInvitation = () => {
      const { location, history } = window;
      if (parseRoute(location.pathname).id === RouteId.Invitation) {
        takeSecretFromAddress(location, history);
      }
    };
    window.addEventListener("hashchange", discardInvitation);
    discardInvitation();
    return () => window.removeEventListener("hashchange", discardInvitation);
  }, [id, signedOut]);

  // Show the status while the SDK restores the session. The layout effects
  // above have already captured and scrubbed the address by now.
  if (isLoading) return <Loading label={t("common.loading")} />;
  if (input === undefined) return null;
  if (signedOut) {
    return (
      <SignIn
        configured={configured}
        notice={
          id === RouteId.Invitation
            ? "signIn.invitationNotice"
            : "signIn.gitHubSetupNotice"
        }
      />
    );
  }
  return id === RouteId.Invitation ? (
    <InvitationPage initialSecret={input.invitationSecret} />
  ) : (
    <GitHubSetupPage callback={input.githubCallback} />
  );
}

function OrgPage({ id }: { id: OrgRouteId }) {
  switch (id) {
    case RouteId.Overview:
      return <OverviewPage />;
    case RouteId.Requests:
      return <RequestsPage />;
    case RouteId.Runners:
      return <RunnersPage />;
    case RouteId.Profiles:
      return <ProfilesPage />;
    case RouteId.Integrations:
      return <IntegrationsPage />;
    case RouteId.Members:
      return <MembersPage />;
    case RouteId.DevSessions:
      return <DevSessionsPage />;
    case RouteId.ApiKeys:
      return <ApiKeysPage />;
    case RouteId.Audit:
      return <AuditPage />;
    case RouteId.Settings:
      return <SettingsPage />;
  }
}

function SignIn({
  configured,
  notice,
}: {
  configured: boolean;
  notice?: MessageKey;
}) {
  const { storageUnavailable, signOut, signOutFailed } = useAuth();
  const { t } = useI18n();
  return (
    <>
      <SignedOutTopBar />
      <main className="sign-in">
        <div className="sign-in-brand">
          <DelinoLogoMark product="SandRun" className="sign-in-logo" />
          <h1>SandRun</h1>
        </div>
        <p className="muted">{t("signIn.tagline")}</p>
        {/* The SDK clears the local session before it contacts the provider,
            so a failed shared sign-out lands here, where the user has no
            sign-out control. Keep the failure and its retry visible. */}
        {signOutFailed ? (
          <div className="notice notice-error" role="alert">
            <p>{t("auth.sharedSignOutFailed")}</p>
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              pendingAnnouncement={t("common.loading")}
              onClick={() => signOut()}
            >
              {t("auth.retrySignOut")}
            </Button>
          </div>
        ) : null}
        {notice !== undefined && configured && !storageUnavailable ? (
          <p>{t(notice)}</p>
        ) : null}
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
          <p role="alert">{t("signIn.notConfigured")}</p>
        )}
      </main>
    </>
  );
}
