// SPDX-License-Identifier: Apache-2.0
import { useIsFetching } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "delino-ui/menu";
import { useEffect, useState } from "react";
import { useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import {
  serviceKey,
  useConnectionsChanged,
  useServiceChanged,
} from "../queries.ts";
import { useNotifications } from "../notifications/model.ts";
import { Link, navigate } from "../router.tsx";
import { serviceName } from "../services/catalog.ts";
import { serviceScreens } from "../services/screens.ts";
import { record } from "../telemetry.ts";
import { anyDashHref } from "../tools.ts";
import type { Connection } from "../types.ts";
import { ConfirmDialog } from "../ui/actions.tsx";
import { forgetChoices } from "../ui/choice.ts";
import { FailureNotice } from "../ui/data.tsx";
import { Screen } from "../ui/screen.tsx";
import { EditConnectionScreen } from "./connection-form.tsx";
import { NotificationsScreen } from "./notifications.tsx";

enum MenuAction {
  Refresh = "refresh",
  Notifications = "notifications",
  Edit = "edit",
  Delete = "delete",
}

/** Screens of one connection that do not depend on its service. */
enum ConnectionRoute {
  Edit = "edit",
  Notifications = "notifications",
}

export function ConnectionScreen({
  connection,
  route,
}: {
  connection: Connection;
  route: string[];
}) {
  if (route[0] === ConnectionRoute.Edit) {
    return <EditConnectionScreen connection={connection} />;
  }
  if (route[0] === ConnectionRoute.Notifications) {
    return <NotificationsScreen connection={connection} route={route[1]} />;
  }
  return <ServiceScreen connection={connection} route={route} />;
}

function ServiceScreen({
  connection,
  route,
}: {
  connection: Connection;
  route: string[];
}) {
  const { t } = useI18n();
  const refresh = useServiceChanged(connection.id);
  const refreshing = useIsFetching({ queryKey: serviceKey(connection.id) }) > 0;
  const changed = useConnectionsChanged();
  const [deleting, setDeleting] = useState(false);
  const { serviceId } = connection;
  useEffect(() => {
    record({ name: "connection-opened", serviceId });
  }, [serviceId]);
  const service = serviceScreens[connection.serviceId];
  const Content = service?.content;
  const list = service?.listOf(route) ?? null;
  const editHref = anyDashHref("c", connection.id, ConnectionRoute.Edit);
  const notifyHref = anyDashHref(
    "c",
    connection.id,
    ConnectionRoute.Notifications,
  );
  // Without the connection, the app cannot remove its webhooks any more.
  const registered = useNotifications().data?.some(
    ({ connectionId, registrations }) =>
      connectionId === connection.id && registrations.length > 0,
  );

  return (
    <Screen
      title={connection.displayName}
      // An open item is below its list, and the list is below the home screen
      // of AnyDash. A wide window shows the item next to its list.
      back={{
        to: list ? anyDashHref("c", connection.id, ...list) : anyDashHref(),
        wideTo: anyDashHref(),
      }}
      actions={
        <>
          <Button
            data-wide-only=""
            variant={ButtonVariant.Secondary}
            disabled={refreshing}
            onClick={() => void refresh()}
          >
            {t("common.refresh")}
          </Button>
          <Menu
            onAction={(value) => {
              if (value === MenuAction.Refresh) void refresh();
              if (value === MenuAction.Notifications) navigate(notifyHref);
              if (value === MenuAction.Edit) navigate(editHref);
              if (value === MenuAction.Delete) setDeleting(true);
            }}
          >
            <MenuTrigger>{t("common.more")}</MenuTrigger>
            <MenuContent>
              {/* A phone has no room for the button. */}
              <MenuItem
                value={MenuAction.Refresh}
                disabled={refreshing}
                data-narrow-only=""
              >
                {t("common.refresh")}
              </MenuItem>
              <MenuItem value={MenuAction.Notifications}>
                {t("notify.title")}
              </MenuItem>
              <MenuItem value={MenuAction.Edit}>
                {t("connection.edit")}
              </MenuItem>
              <MenuItem value={MenuAction.Delete}>
                {t("connection.delete")}
              </MenuItem>
            </MenuContent>
          </Menu>
        </>
      }
    >
      {connection.credentialState === "missing" ? (
        <FailureNotice
          failure={{ code: "credential-missing" }}
          service={serviceName(connection.serviceId)}
          editHref={editHref}
        />
      ) : Content ? (
        <Content connection={connection} route={route} />
      ) : (
        <p>{t("connection.unsupported")}</p>
      )}
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={t("connection.deleteTitle", { name: connection.displayName })}
        description={
          <>
            <p>{t("connection.deleteText")}</p>
            {registered ? (
              <p>
                {t("connection.deleteWebhooks", {
                  service: serviceName(connection.serviceId),
                })}{" "}
                <Link className="text-link" to={notifyHref}>
                  {t("connection.openNotifications")}
                </Link>
              </p>
            ) : null}
          </>
        }
        confirmLabel={t("common.delete")}
        danger
        service="DeliDev"
        onConfirm={async () => {
          await call("connection_delete", { connectionId: connection.id });
          forgetChoices(connection.id);
          navigate(anyDashHref(), { replace: true });
          await changed(connection.id);
        }}
      />
    </Screen>
  );
}
