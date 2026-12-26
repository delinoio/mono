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
import { Sand, Tab, tabs } from "./sand.tsx";
import { ConsentScreen } from "./screens/consent.tsx";
import { SettingsScreen } from "./screens/settings.tsx";
import { record, useTelemetry } from "./telemetry.ts";
import { ErrorBoundary } from "./ui/error-boundary.tsx";
import { NavSection, ShellFrame, StandaloneFrame } from "./ui/screen.tsx";

const SETTINGS_ROUTE = "settings";

export function App() {
  const { t } = useI18n();
  const hash = useHash();
  const route = parseRoute(hash);
  useScreenFocus(hash);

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
        <Shell route={route} />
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

function Shell({ route }: { route: string[] }) {
  const { t } = useI18n();
  const [section = Tab.Sessions, ...parts] = route;
  const tab = tabs.find((item) => item.id === section);
  const routeKey = route.join("/");

  if (section === SETTINGS_ROUTE && !parts.length) {
    return (
      <ShellFrame active={NavSection.Settings} narrow>
        <ErrorBoundary route={routeKey}>
          <SettingsScreen />
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  if (
    tab &&
    (parts.length <= 1 || (tab.id === Tab.Sessions && parts.length === 2))
  ) {
    return <Sand tab={tab} parts={parts} routeKey={routeKey} />;
  }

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
