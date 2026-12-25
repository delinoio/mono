// SPDX-License-Identifier: Apache-2.0
import { useQuery } from "@tanstack/react-query";
import { ToastRegion } from "delino-ui/toast";
import { type ReactNode, useEffect, useRef } from "react";
import { useI18n } from "./i18n.ts";
import { call, failureOf, hasBackend } from "./ipc.ts";
import { useCheckTexts } from "./notifications/model.ts";
import { useConnections, useCredentialChanges } from "./queries.ts";
import {
  hrefOf,
  Link,
  parseRoute,
  useHash,
  useScreenFocus,
} from "./router.tsx";
import { ConnectionScreen } from "./screens/connection.tsx";
import {
  AddConnectionScreen,
  ConnectScreen,
} from "./screens/connection-form.tsx";
import { HomeScreen } from "./screens/home.tsx";
import { ConsentScreen } from "./screens/consent.tsx";
import { SettingsScreen } from "./screens/settings.tsx";
import { useSyncedChanges } from "./screens/sync-settings.tsx";
import { VaultScreen } from "./screens/vault.tsx";
import { useSummaries } from "./services/summaries.ts";
import { record, useTelemetry } from "./telemetry.ts";
import { type Connection, VaultState } from "./types.ts";
import { FailureNotice, Loading } from "./ui/data.tsx";
import { ErrorBoundary } from "./ui/error-boundary.tsx";
import { Screen, SettingsLink } from "./ui/screen.tsx";
import { useConnectionStatus } from "./ui/status.tsx";

/** The first route segment of each screen. */
enum RootRoute {
  Add = "add",
  Connection = "c",
  Settings = "settings",
}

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
  const vault = useQuery({
    queryKey: ["vault"],
    queryFn: () => call<string>("vault_status"),
  });
  const ready = vault.data === VaultState.Ready;
  const connections = useConnections();
  useCheckTexts(ready);
  useSyncedChanges();
  useCredentialChanges(connections.data);

  // The settings do not need the vault.
  const content =
    route[0] === RootRoute.Settings ? (
      <SettingsScreen />
    ) : vault.isLoading || (ready && connections.isLoading) ? (
      <Screen title="DeliDev">
        <Loading />
      </Screen>
    ) : !ready ? (
      <VaultScreen state={vault.data ?? VaultState.StorageFailed} />
    ) : connections.data ? (
      <Content route={route} connections={connections.data} />
    ) : (
      <Screen title="DeliDev" actions={<SettingsLink />}>
        <FailureNotice
          failure={failureOf(connections.error)}
          service="DeliDev"
          onRetry={() => void connections.refetch()}
        />
      </Screen>
    );

  return (
    <div className="app">
      <Sidebar route={route} connections={connections.data ?? []} />
      <main className="app-main">
        <ErrorBoundary route={route.join("/")}>{content}</ErrorBoundary>
      </main>
    </div>
  );
}

function Content({
  route,
  connections,
}: {
  route: string[];
  connections: Connection[];
}) {
  const { t } = useI18n();
  const [root, id] = route;
  if (root === undefined) return <HomeScreen connections={connections} />;
  if (root === RootRoute.Add) {
    return id === undefined ? (
      <AddConnectionScreen />
    ) : (
      <ConnectScreen key={id} serviceId={id} />
    );
  }
  const connection =
    root === RootRoute.Connection
      ? connections.find((candidate) => candidate.id === id)
      : undefined;
  return connection ? (
    <ConnectionScreen
      key={connection.id}
      connection={connection}
      route={route.slice(2)}
    />
  ) : (
    <Screen title={t("common.notFound")} back={{ to: "#/" }}>
      <p>{t("common.notFoundText")}</p>
    </Screen>
  );
}

/** Wide windows only. A narrow window uses the home screen instead. */
function Sidebar({
  route,
  connections,
}: {
  route: string[];
  connections: Connection[];
}) {
  const { t } = useI18n();
  const summaries = useSummaries(connections);
  const connectionStatus = useConnectionStatus();
  const current = (selected: boolean) => (selected ? "page" : undefined);
  return (
    <nav className="sidebar" aria-label={t("app.navigation")}>
      <p className="sidebar-name">DeliDev</p>
      <Link to="#/" aria-current={current(route.length === 0)}>
        {t("home.title")}
      </Link>
      {summaries.map((entry) => {
        const { connection } = entry;
        const status = connectionStatus(entry);
        return (
          <Link
            key={connection.id}
            to={hrefOf(RootRoute.Connection, connection.id)}
            aria-current={current(
              route[0] === RootRoute.Connection && route[1] === connection.id,
            )}
          >
            <span className="sidebar-connection">{connection.displayName}</span>
            {status.text ? (
              <span className="sidebar-status" data-tone={status.tone}>
                {status.text}
              </span>
            ) : null}
          </Link>
        );
      })}
      <Link
        to={hrefOf(RootRoute.Add)}
        aria-current={current(route[0] === RootRoute.Add)}
      >
        {t("add.title")}
      </Link>
      <Link
        to={hrefOf(RootRoute.Settings)}
        className="sidebar-last"
        aria-current={current(route[0] === RootRoute.Settings)}
      >
        {t("settings.title")}
      </Link>
    </nav>
  );
}
