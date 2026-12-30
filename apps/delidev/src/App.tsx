// SPDX-License-Identifier: Apache-2.0
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { ToastRegion } from "delino-ui/toast";
import { type ReactNode, useEffect, useRef } from "react";
import { useI18n } from "./i18n.ts";
import { hasBackend } from "./ipc.ts";
import {
  hrefOf,
  Link,
  parseRoute,
  useHash,
  useScreenFocus,
} from "./router.tsx";
import { AdminTab, AdminWorkspace } from "./screens/admin.tsx";
import { BillingWorkspace } from "./screens/billing.tsx";
import { ComputeTab, ComputeWorkspace } from "./screens/compute.tsx";
import { ConsentScreen } from "./screens/consent.tsx";
import { EnvTab, EnvironmentsWorkspace } from "./screens/environments.tsx";
import { Inbox } from "./screens/inbox.tsx";
import { LocalAgentsWorkspace } from "./screens/local-agents.tsx";
import { NewSession, Sessions } from "./screens/sessions.tsx";
import { SettingsScreen } from "./screens/settings.tsx";
import { SignInCard } from "./screens/sign-in.tsx";
import { WorkflowsWorkspace } from "./screens/workflows.tsx";
import { record, useTelemetry } from "./telemetry.ts";
import { initTheme } from "./theme.ts";
import { ErrorBoundary } from "./ui/error-boundary.tsx";
import { Failure } from "./ui/failure.tsx";
import {
  LoadingList,
  NavSection,
  ShellFrame,
  StandaloneFrame,
} from "./ui/screen.tsx";
import { useWorkspace, WorkspaceProvider } from "./workspace-context.tsx";

export function App() {
  const { t } = useI18n();
  const hash = useHash();
  const route = parseRoute(hash);
  useScreenFocus(hash);

  useEffect(() => {
    initTheme();
  }, []);

  if (!hasBackend()) {
    return (
      <StandaloneFrame>
        <EmptyState title="DeliDev" description={t("app.browser")} />
      </StandaloneFrame>
    );
  }

  return (
    <>
      <FirstStart>
        <WorkspaceProvider>
          <Shell route={route} />
        </WorkspaceProvider>
      </FirstStart>
      <ToastRegion aria-label={t("app.messages")} />
    </>
  );
}

/** Asks for the permissions to send data before it shows the app. */
function FirstStart({ children }: { children: ReactNode }) {
  const telemetry = useTelemetry();
  const started = useRef(false);
  const answered = telemetry.data?.answered === true;
  useEffect(() => {
    // The first event follows the answer, and a render is not another start.
    if (!answered || started.current) return;
    started.current = true;
    record({ name: "app-started" });
  }, [answered]);
  if (telemetry.isLoading) return null;
  // Without an answer from the Rust shell, the app sends nothing.
  if (telemetry.data && !answered) {
    return (
      <StandaloneFrame>
        <ConsentScreen />
      </StandaloneFrame>
    );
  }
  return children;
}

function validDetail(section: NavSection, detail: string | undefined) {
  if (detail === undefined) return true;
  switch (section) {
    case NavSection.Sessions:
    case NavSection.Workflows:
      return true;
    case NavSection.Compute:
      return Object.values(ComputeTab).some((tab) => tab === detail);
    case NavSection.Environments:
      return Object.values(EnvTab).some((tab) => tab === detail);
    case NavSection.Admin:
      return detail === AdminTab.Credentials;
    default:
      return false;
  }
}

function Shell({ route }: { route: string[] }) {
  const { t } = useI18n();
  const workspace = useWorkspace();
  const [section = NavSection.Sessions, detail] = route;
  const routeKey = route.join("/");

  // Settings works offline and signed out.
  if (section === NavSection.Settings && route.length === 1) {
    return (
      <ShellFrame active={NavSection.Settings} narrow>
        <ErrorBoundary route={routeKey}>
          <SettingsScreen />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  // Desktop local BYOA agents work without signing in to Delino Cloud.
  if (
    section === NavSection.Sessions &&
    detail === "local" &&
    route.length === 2
  ) {
    return (
      <ShellFrame active={NavSection.Sessions}>
        <ErrorBoundary route={routeKey}>
          <LocalAgentsWorkspace />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  const sectionMeta: Record<
    string,
    {
      nav: NavSection;
      title: Parameters<typeof t>[0];
      product: string;
      intro: Parameters<typeof t>[0];
    }
  > = {
    [NavSection.Sessions]: {
      nav: NavSection.Sessions,
      title: "nav.sessions",
      product: "SandCrew",
      intro: "auth.intro",
    },
    [NavSection.Inbox]: {
      nav: NavSection.Inbox,
      title: "nav.inbox",
      product: "SandCrew",
      intro: "inbox.intro",
    },
    [NavSection.Workflows]: {
      nav: NavSection.Workflows,
      title: "nav.workflows",
      product: "SandFlow",
      intro: "workflows.intro",
    },
    [NavSection.Compute]: {
      nav: NavSection.Compute,
      title: "nav.compute",
      product: "SandRun",
      intro: "signIn.tagline",
    },
    [NavSection.Environments]: {
      nav: NavSection.Environments,
      title: "nav.environments",
      product: "OwnSand",
      intro: "environments.intro",
    },
    [NavSection.Admin]: {
      nav: NavSection.Admin,
      title: "nav.admin",
      product: "DeliDev",
      intro: "admin.intro",
    },
    [NavSection.Billing]: {
      nav: NavSection.Billing,
      title: "nav.billing",
      product: "Accounts",
      intro: "billing.intro",
    },
  };

  const meta = Object.hasOwn(sectionMeta, section)
    ? sectionMeta[section]
    : undefined;
  if (!meta || route.length > 2 || !validDetail(meta.nav, detail)) {
    return (
      <ShellFrame narrow>
        <ErrorBoundary route={routeKey}>
          <PageHeader title={t("common.notFound")} />
          <EmptyState
            title={t("common.notFound")}
            description={t("common.notFoundText")}
            action={
              <Link
                to={hrefOf()}
                className="dui-button"
                data-variant="primary"
                data-size="medium"
              >
                {t("home.title")}
              </Link>
            }
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (!workspace.session || !workspace.transport) {
    return (
      <ShellFrame active={meta.nav} narrow>
        <ErrorBoundary route={routeKey}>
          <SignInCard
            title={meta.title}
            product={meta.product}
            intro={meta.intro}
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (workspace.organizationsError) {
    return (
      <ShellFrame active={meta.nav} narrow>
        <ErrorBoundary route={routeKey}>
          <PageHeader title={t(meta.title)} />
          <Failure
            error={workspace.organizationsError}
            retry={workspace.retryOrganizations}
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (workspace.organizationsLoading) {
    return (
      <ShellFrame active={meta.nav}>
        <ErrorBoundary route={routeKey}>
          <PageHeader title={t(meta.title)} />
          <LoadingList rows={3} />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  const activeOrg = workspace.selectedOrg;
  if (!activeOrg) {
    return (
      <ShellFrame active={meta.nav} narrow>
        <ErrorBoundary route={routeKey}>
          <PageHeader title={t(meta.title)} />
          <EmptyState title={t("organizations.empty.title")} />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  const orgId = activeOrg.organizationId;
  const orgName = activeOrg.name;

  if (section === NavSection.Sessions) {
    if (detail === "new") {
      return (
        <ShellFrame active={NavSection.Sessions}>
          <ErrorBoundary route={routeKey}>
            <NewSession
              key={orgId}
              organizationId={orgId}
              organizationName={orgName}
              product="SandCrew"
            />
          </ErrorBoundary>
        </ShellFrame>
      );
    }

    return (
      <ShellFrame active={NavSection.Sessions} fullBleed={Boolean(detail)}>
        <ErrorBoundary route={routeKey}>
          <Sessions
            organizationId={orgId}
            organizationName={orgName}
            selectedSessionId={detail}
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (section === NavSection.Inbox) {
    return (
      <ShellFrame active={NavSection.Inbox}>
        <ErrorBoundary route={routeKey}>
          <Inbox organizationId={orgId} organizationName={orgName} />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (section === NavSection.Workflows) {
    return (
      <ShellFrame active={NavSection.Workflows}>
        <ErrorBoundary route={routeKey}>
          <WorkflowsWorkspace
            organizationId={orgId}
            organizationName={orgName}
            key={routeKey}
            initialWorkflowId={detail}
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (section === NavSection.Compute) {
    return (
      <ShellFrame active={NavSection.Compute}>
        <ErrorBoundary route={routeKey}>
          <ComputeWorkspace
            organizationId={orgId}
            organizationName={orgName}
            key={routeKey}
            initialTab={detail}
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (section === NavSection.Environments) {
    return (
      <ShellFrame active={NavSection.Environments}>
        <ErrorBoundary route={routeKey}>
          <EnvironmentsWorkspace
            organizationId={orgId}
            organizationName={orgName}
            key={routeKey}
            initialTab={detail}
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (section === NavSection.Admin) {
    return (
      <ShellFrame active={NavSection.Admin}>
        <ErrorBoundary route={routeKey}>
          <AdminWorkspace
            key={routeKey}
            organizationId={orgId}
            organizationName={orgName}
            initialTab={
              detail === AdminTab.Credentials ? AdminTab.Credentials : undefined
            }
          />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  return (
    <ShellFrame active={NavSection.Billing}>
      <ErrorBoundary route={routeKey}>
        <BillingWorkspace />
      </ErrorBoundary>
    </ShellFrame>
  );
}
