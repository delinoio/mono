// SPDX-License-Identifier: Apache-2.0
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonVariant } from "delino-ui/button";
import { Switch } from "delino-ui/switch";
import { toast } from "delino-ui/toast";
import { useState } from "react";
import { errorText, failureText } from "../errors.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call, failureOf } from "../ipc.ts";
import {
  type ConnectionNotifications,
  type DeletedNotifications,
  EventSource,
  notificationText,
  NotificationState,
  useNotifications,
  useNotificationsChanged,
  useRelay,
} from "../notifications/model.ts";
import { AutomaticSetup } from "../notifications/setup.tsx";
import { Link, navigate } from "../router.tsx";
import { serviceName } from "../services/catalog.ts";
import { record } from "../telemetry.ts";
import { anyDashHref } from "../tools.ts";
import type { Connection } from "../types.ts";
import { ConfirmButton, OpenLink } from "../ui/actions.tsx";
import { FailureNotice, Loading } from "../ui/data.tsx";
import { List, Row, Screen, Section } from "../ui/screen.tsx";

/** The route segment after `notifications`. */
enum SetupRoute {
  Automatic = "automatic",
  Manual = "manual",
}

const stateTexts: Partial<Record<string, MessageKey>> = {
  [NotificationState.Pending]: "notify.state.pending",
  [NotificationState.Missing]: "notify.state.missing",
  [NotificationState.OtherRelay]: "notify.state.otherRelay",
};

export function NotificationsScreen({
  connection,
  route,
}: {
  connection: Connection;
  route: string | undefined;
}) {
  const { t } = useI18n();
  const list = useNotifications();
  const [deleted, setDeleted] = useState<DeletedNotifications | null>(null);
  const existing = list.data?.find(
    ({ connectionId }) => connectionId === connection.id,
  );
  const href = anyDashHref("c", connection.id, "notifications");
  const inSetup = route === SetupRoute.Automatic || route === SetupRoute.Manual;
  return (
    <Screen
      title={t("notify.title")}
      back={{ to: inSetup ? href : anyDashHref("c", connection.id) }}
    >
      {list.isLoading ? (
        <Loading />
      ) : list.error ? (
        <FailureNotice
          failure={failureOf(list.error)}
          service="DeliDev"
          onRetry={() => void list.refetch()}
        />
      ) : route === SetupRoute.Automatic ? (
        <Automatic connection={connection} />
      ) : route === SetupRoute.Manual ? (
        <Manual connection={connection} />
      ) : (
        <>
          {deleted && deleted.remaining.length > 0 ? (
            <Remaining connection={connection} deleted={deleted} />
          ) : null}
          {existing ? (
            <Existing
              connection={connection}
              notifications={existing}
              onDeleted={setDeleted}
            />
          ) : (
            <Choices connection={connection} />
          )}
        </>
      )}
    </Screen>
  );
}

/** Creates the endpoint, or turns it on for this device. */
function enable(connection: Connection, eventSource: EventSource) {
  return call<ConnectionNotifications>("notifications_enable", {
    connectionId: connection.id,
    eventSource,
  });
}

function Choices({ connection }: { connection: Connection }) {
  const { rich, t } = useI18n();
  const relay = useRelay();
  const changed = useNotificationsChanged();
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const text = notificationText(connection.serviceId);
  const service = serviceName(connection.serviceId);
  if (!text) return <p>{t("connection.unsupported")}</p>;

  const start = async (source: EventSource, setup?: SetupRoute) => {
    if (pending) return;
    setError(null);
    setPending(true);
    try {
      // The setup needs the endpoint.
      await enable(connection, source);
      record({
        name: "notifications-enabled",
        serviceId: connection.serviceId,
      });
      if (setup) {
        navigate(anyDashHref("c", connection.id, "notifications", setup));
      }
      await changed();
    } catch (failure) {
      setError(failure);
    } finally {
      setPending(false);
    }
  };

  return (
    <>
      <p>
        {rich(text.intro, {
          name: <strong>{connection.displayName}</strong>,
        })}
      </p>
      <ul className="list">
        {text.automatic ? (
          <ChoiceRow
            title={t("notify.automatic")}
            detail={t(text.automatic, { service })}
            disabled={pending}
            onSelect={() =>
              void start(EventSource.Webhook, SetupRoute.Automatic)
            }
          />
        ) : null}
        {text.steps ? (
          <ChoiceRow
            title={t("notify.manual")}
            detail={t("notify.manualText")}
            disabled={pending}
            onSelect={() => void start(EventSource.Webhook, SetupRoute.Manual)}
          />
        ) : (
          <ChoiceRow
            title={t("notify.checks")}
            detail={t("notify.checksText", { service })}
            disabled={pending}
            onSelect={() => void start(EventSource.CheckRequest)}
          />
        )}
      </ul>
      {error ? (
        <p className="form-error" role="alert">
          {errorText(error, t, service)}
        </p>
      ) : null}
      {text.steps ? null : <p className="muted">{t("notify.checkLimits")}</p>}
      <p className="muted">
        {relay.data
          ? rich(text.steps ? "notify.relayText" : "notify.relayCheckText", {
              service,
              relay: <code>{new URL(relay.data.url).host}</code>,
            })
          : null}
      </p>
    </>
  );
}

function ChoiceRow({
  title,
  detail,
  disabled,
  onSelect,
}: {
  title: string;
  detail: string;
  disabled: boolean;
  onSelect: () => void;
}) {
  return (
    <li>
      <button
        type="button"
        className="row row-button"
        disabled={disabled}
        onClick={onSelect}
      >
        <span className="row-text">
          <span className="row-title">{title}</span>
          <span className="row-detail">{detail}</span>
        </span>
      </button>
    </li>
  );
}

function Existing({
  connection,
  notifications,
  onDeleted,
}: {
  connection: Connection;
  notifications: ConnectionNotifications;
  onDeleted: (deleted: DeletedNotifications) => void;
}) {
  const { t } = useI18n();
  const changed = useNotificationsChanged();
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const { state, eventSource, registrations } = notifications;
  const text = notificationText(connection.serviceId);
  const service = serviceName(connection.serviceId);
  const stateText = stateTexts[state];
  // The endpoint does not exist at the relay, so no event can arrive.
  const lost =
    state === NotificationState.Missing ||
    state === NotificationState.OtherRelay;
  const setupHref = (route: SetupRoute) =>
    anyDashHref("c", connection.id, "notifications", route);

  const toggle = async (on: boolean) => {
    setError(null);
    setPending(true);
    try {
      if (on) await enable(connection, eventSource);
      else await call("notifications_disable", { connectionId: connection.id });
    } catch (failure) {
      setError(failure);
    } finally {
      await changed();
      setPending(false);
    }
  };

  return (
    <>
      {lost ? null : (
        <div className="card">
          <Switch
            label={t("notify.thisDevice")}
            description={t("notify.thisDeviceText")}
            checked={state !== NotificationState.Off}
            disabled={pending}
            onCheckedChange={(on) => void toggle(on)}
          />
        </div>
      )}
      {stateText ? (
        <Banner variant={BannerVariant.Warning}>{t(stateText)}</Banner>
      ) : null}
      {error ? (
        <p className="form-error" role="alert">
          {errorText(error, t, service)}
        </p>
      ) : null}
      {eventSource === EventSource.CheckRequest ? (
        <p className="muted">{t("notify.checkLimits")}</p>
      ) : (
        <Section
          title={t("notify.webhooks")}
          action={
            lost ? null : (
              <span>
                {text?.automatic ? (
                  <Link
                    className="text-link"
                    to={setupHref(SetupRoute.Automatic)}
                  >
                    {t("notify.add")}
                  </Link>
                ) : null}{" "}
                <Link className="text-link" to={setupHref(SetupRoute.Manual)}>
                  {t("notify.showUrl")}
                </Link>
              </span>
            )
          }
        >
          {registrations.length === 0 ? (
            <p className="muted">{t("notify.noWebhooks", { service })}</p>
          ) : (
            <List label={t("notify.webhooks")}>
              {registrations.map((registration) => (
                <Row key={registration.id} title={registration.name}>
                  <ConfirmButton
                    label={t("notify.removeWebhook")}
                    title={t("notify.removeWebhookTitle", {
                      name: registration.name,
                    })}
                    description={t("notify.removeWebhookText", { service })}
                    confirmLabel={t("notify.removeWebhook")}
                    danger
                    service={service}
                    onConfirm={async () => {
                      await call("notification_unregister", {
                        connectionId: connection.id,
                        registrationId: registration.id,
                        registrationName: registration.name,
                      });
                      await changed();
                    }}
                  />
                </Row>
              ))}
            </List>
          )}
        </Section>
      )}
      <div className="buttons">
        <ConfirmButton
          label={lost ? t("notify.startAgain") : t("notify.delete")}
          title={t("notify.deleteTitle", { name: connection.displayName })}
          description={
            registrations.length > 0
              ? t("notify.deleteWebhooksText", { service })
              : t("notify.deleteText")
          }
          confirmLabel={t("common.delete")}
          danger
          service={service}
          onConfirm={async () => {
            onDeleted(
              await call<DeletedNotifications>("notifications_delete", {
                connectionId: connection.id,
                connectionName: connection.displayName,
              }),
            );
            await changed();
          }}
        />
      </div>
    </>
  );
}

/** The app forgets these registrations, so only this text still names them. */
function Remaining({
  connection,
  deleted,
}: {
  connection: Connection;
  deleted: DeletedNotifications;
}) {
  const { t } = useI18n();
  const service = serviceName(connection.serviceId);
  return (
    <Banner
      variant={BannerVariant.Warning}
      role="alert"
      title={t("notify.remainingTitle", { service })}
    >
      <p>{t("notify.remainingText", { service })}</p>
      <ul className="plain-list">
        {deleted.remaining.map(({ id, name, failure }) => (
          <li key={id}>
            <strong>{name}</strong>: {failureText(failure, t, service)}
          </li>
        ))}
      </ul>
    </Banner>
  );
}

function Automatic({ connection }: { connection: Connection }) {
  const { t } = useI18n();
  const changed = useNotificationsChanged();
  const text = notificationText(connection.serviceId);
  const service = serviceName(connection.serviceId);
  return (
    <div className="card form">
      <h2>{t("notify.automatic")}</h2>
      {text?.automatic ? <p>{t(text.automatic, { service })}</p> : null}
      <AutomaticSetup
        connection={connection}
        onDone={(notifications) => {
          toast.success(
            notifications.eventSource === EventSource.CheckRequest
              ? t("notify.checksInstead")
              : t("notify.webhookAdded", { service }),
          );
          navigate(anyDashHref("c", connection.id, "notifications"));
          void changed();
        }}
      />
      <Link
        className="text-link"
        to={anyDashHref("c", connection.id, "notifications", SetupRoute.Manual)}
      >
        {t("notify.manual")}
      </Link>
    </div>
  );
}

function Manual({ connection }: { connection: Connection }) {
  const { t } = useI18n();
  const text = notificationText(connection.serviceId);
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const service = serviceName(connection.serviceId);
  return (
    <div className="card form">
      <h2>{t("notify.manual")}</h2>
      <ol className="plain-list">
        <li>{t("notify.steps.copy")}</li>
        {text?.steps?.map((step) => (
          <li key={step}>{t(step)}</li>
        ))}
      </ol>
      <OpenLink url={text?.guide}>{t("notify.openGuide")}</OpenLink>
      {url === null ? (
        <Button
          variant={ButtonVariant.Secondary}
          pendingAnnouncement={t("common.loading")}
          onClick={async () => {
            setError(null);
            try {
              const result = await call<{ url: string }>(
                "notification_url_read",
                { connectionId: connection.id },
              );
              setUrl(result.url);
            } catch (failure) {
              setError(failure);
            }
          }}
        >
          {t("notify.showUrl")}
        </Button>
      ) : (
        <>
          <p className="secret-url" translate="no">
            <code>{url}</code>
          </p>
          <Button
            variant={ButtonVariant.Secondary}
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(url);
                toast.success(t("notify.copied"));
              } catch {
                toast.error(t("notify.copyFailed"));
              }
            }}
          >
            {t("notify.copy")}
          </Button>
        </>
      )}
      <p className="muted">{t("notify.urlSecret")}</p>
      {error ? (
        <p className="form-error" role="alert">
          {errorText(error, t, service)}
        </p>
      ) : null}
    </div>
  );
}
