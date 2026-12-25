// SPDX-License-Identifier: Apache-2.0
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
import { AnyDash, useAnyDashBackground } from "./screens/anydash.tsx";
import { ConsentScreen } from "./screens/consent.tsx";
import { HomeScreen } from "./screens/home.tsx";
import { SettingsScreen } from "./screens/settings.tsx";
import { record, useTelemetry } from "./telemetry.ts";
import { ToolId, tools } from "./tools.ts";
import { ErrorBoundary } from "./ui/error-boundary.tsx";
import { Screen } from "./ui/screen.tsx";

const SETTINGS_ROUTE = "settings";

export function App() {
  const { t } = useI18n();
  const hash = useHash();
  const route = parseRoute(hash);
  useScreenFocus(hash);

  if (!hasBackend()) {
    return (
      <main className="app-main">
        <Screen title="DeliDev">
          <p>{t("app.browser")}</p>
        </Screen>
      </main>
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
      <main className="app-main">
        <ConsentScreen />
      </main>
    );
  }
  return children;
}

function Shell({ route }: { route: string[] }) {
  useAnyDashBackground();
  return (
    <div className="app">
      <Sidebar route={route} />
      <main className="app-main">
        <ErrorBoundary route={route.join("/")}>
          <Content route={route} />
        </ErrorBoundary>
      </main>
    </div>
  );
}

function Content({ route }: { route: string[] }) {
  const { t } = useI18n();
  switch (route[0]) {
    case undefined:
      return <HomeScreen />;
    case ToolId.AnyDash:
      return <AnyDash route={route.slice(1)} />;
    case SETTINGS_ROUTE:
      return <SettingsScreen />;
    default:
      return (
        <Screen title={t("common.notFound")} back={{ to: "#/" }}>
          <p>{t("common.notFoundText")}</p>
        </Screen>
      );
  }
}

/** Wide windows only. A narrow window uses the home screen instead. */
function Sidebar({ route }: { route: string[] }) {
  const { t } = useI18n();
  const current = (selected: boolean) => (selected ? "page" : undefined);
  return (
    <nav className="sidebar" aria-label={t("app.navigation")}>
      <p className="sidebar-name">DeliDev</p>
      <Link to="#/" aria-current={current(route.length === 0)}>
        {t("home.title")}
      </Link>
      {tools.map(({ id, name }) => (
        <Link key={id} to={hrefOf(id)} aria-current={current(route[0] === id)}>
          {name}
        </Link>
      ))}
      <Link
        to={hrefOf(SETTINGS_ROUTE)}
        className="sidebar-last"
        aria-current={current(route[0] === SETTINGS_ROUTE)}
      >
        {t("settings.title")}
      </Link>
    </nav>
  );
}
