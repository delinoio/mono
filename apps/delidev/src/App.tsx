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
import { ConsentScreen } from "./screens/consent.tsx";
import { Sand, tabs, Tab } from "./sand.tsx";
import { SettingsScreen } from "./screens/settings.tsx";
import { record, useTelemetry } from "./telemetry.ts";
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
  const { t } = useI18n();
  const [section = Tab.Sessions, ...parts] = route;
  const tab = tabs.find((item) => item.id === section);
  return (
    <div className="app">
      <nav className="sidebar" aria-label={t("app.navigation")}>
        <p className="sidebar-name">DeliDev</p>
        {tabs.map((item) => (
          <Link
            key={item.id}
            to={hrefOf(item.id)}
            aria-current={tab === item ? "page" : undefined}
          >
            {t(item.title)}
          </Link>
        ))}
        <Link
          to={hrefOf(SETTINGS_ROUTE)}
          className="sidebar-last"
          aria-current={section === SETTINGS_ROUTE ? "page" : undefined}
        >
          {t("settings.title")}
        </Link>
      </nav>
      <main className="app-main">
        <ErrorBoundary route={route.join("/")}>
          {section === SETTINGS_ROUTE && !parts.length ? (
            <SettingsScreen />
          ) : tab &&
            (parts.length <= 1 ||
              (tab.id === Tab.Sessions && parts.length === 2)) ? (
            <Sand tab={tab} parts={parts} />
          ) : (
            <Screen title={t("common.notFound")} back={{ to: "#/" }}>
              <p>{t("common.notFoundText")}</p>
            </Screen>
          )}
        </ErrorBoundary>
      </main>
    </div>
  );
}
