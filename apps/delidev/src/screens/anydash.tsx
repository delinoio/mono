// SPDX-License-Identifier: Apache-2.0
import { useQuery } from "@tanstack/react-query";
import { useI18n } from "../i18n.ts";
import { call, failureOf } from "../ipc.ts";
import { useCheckTexts } from "../notifications/model.ts";
import { useConnections, useCredentialChanges } from "../queries.ts";
import { anyDashHref } from "../tools.ts";
import { type Connection, VaultState } from "../types.ts";
import { FailureNotice, Loading } from "../ui/data.tsx";
import { Screen } from "../ui/screen.tsx";
import { AnyDashHomeScreen } from "./anydash-home.tsx";
import { AddConnectionScreen, ConnectScreen } from "./connection-form.tsx";
import { ConnectionScreen } from "./connection.tsx";
import { useSyncedChanges } from "./sync-settings.tsx";
import { VaultScreen } from "./vault.tsx";

/** The first route segment of each screen in AnyDash. */
enum AnyDashRoute {
  Add = "add",
  Connection = "c",
}

const homeBack = { to: "#/", narrowOnly: true };

function useVaultStatus() {
  return useQuery({
    queryKey: ["vault"],
    queryFn: () => call<string>("vault_status"),
  });
}

/**
 * The work of AnyDash that continues while another screen is open: checks and
 * the settings sync also run then. It sends no request to a service.
 */
export function useAnyDashBackground(): void {
  const vault = useVaultStatus();
  const connections = useConnections();
  useCheckTexts(vault.data === VaultState.Ready);
  useSyncedChanges();
  useCredentialChanges(connections.data);
}

export function AnyDash({ route }: { route: string[] }) {
  const vault = useVaultStatus();
  const ready = vault.data === VaultState.Ready;
  const connections = useConnections();

  if (vault.isLoading || (ready && connections.isLoading)) {
    return (
      <Screen title="AnyDash" back={homeBack}>
        <Loading />
      </Screen>
    );
  }
  if (!ready) {
    return (
      <VaultScreen
        state={vault.data ?? VaultState.StorageFailed}
        back={homeBack}
      />
    );
  }
  if (!connections.data) {
    return (
      <Screen title="AnyDash" back={homeBack}>
        <FailureNotice
          failure={failureOf(connections.error)}
          service="DeliDev"
          onRetry={() => void connections.refetch()}
        />
      </Screen>
    );
  }
  return <Content route={route} connections={connections.data} />;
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
  if (root === undefined) {
    return <AnyDashHomeScreen connections={connections} back={homeBack} />;
  }
  if (root === AnyDashRoute.Add) {
    return id === undefined ? (
      <AddConnectionScreen />
    ) : (
      <ConnectScreen key={id} serviceId={id} />
    );
  }
  const connection =
    root === AnyDashRoute.Connection
      ? connections.find((candidate) => candidate.id === id)
      : undefined;
  return connection ? (
    <ConnectionScreen
      key={connection.id}
      connection={connection}
      route={route.slice(2)}
    />
  ) : (
    <Screen title={t("common.notFound")} back={{ to: anyDashHref() }}>
      <p>{t("common.notFoundText")}</p>
    </Screen>
  );
}
