// SPDX-License-Identifier: Apache-2.0
import { failureText, needsNewCredential } from "../errors.ts";
import { formatAgo } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { Link } from "../router.tsx";
import { serviceName } from "../services/catalog.ts";
import { useSummaries } from "../services/summaries.ts";
import type { AttentionItem } from "../services/summary.ts";
import { anyDashHref } from "../tools.ts";
import type { Connection } from "../types.ts";
import { Loading } from "../ui/data.tsx";
import {
  List,
  Row,
  Screen,
  type ScreenBack,
  Section,
  Tone,
} from "../ui/screen.tsx";
import { useConnectionStatus, useStatusText } from "../ui/status.tsx";

/** More problems than this are in the screens of the connections. */
const MAX_ATTENTION_ITEMS = 10;

export function AnyDashHomeScreen({
  connections,
  back,
}: {
  connections: Connection[];
  back: ScreenBack;
}) {
  const { lang, t } = useI18n();
  const summaries = useSummaries(connections);
  const connectionStatus = useConnectionStatus();
  const statusText = useStatusText();

  const actions = (
    <Link to={anyDashHref("add")} className="text-link">
      {t("home.add")}
    </Link>
  );

  if (connections.length === 0) {
    return (
      <Screen title="AnyDash" back={back} actions={actions}>
        <div className="welcome">
          <h2>{t("home.emptyTitle")}</h2>
          <p className="muted">{t("home.emptyText")}</p>
          <Link
            to={anyDashHref("add")}
            className="dui-button"
            data-variant="primary"
            data-size="medium"
          >
            {t("add.title")}
          </Link>
        </div>
      </Screen>
    );
  }

  const broken = summaries.filter(({ failure }) => needsNewCredential(failure));
  const problems: { connection: Connection; item: AttentionItem }[] = summaries
    .flatMap(({ connection, summary }) =>
      (summary?.attention ?? []).map((item) => ({ connection, item })),
    )
    .sort((left, right) => (right.item.atMs ?? 0) - (left.item.atMs ?? 0))
    .slice(0, MAX_ATTENTION_ITEMS);
  const loading = summaries.some((entry) => entry.loading);

  return (
    <Screen title="AnyDash" back={back} actions={actions}>
      <Section title={t("home.attention")}>
        {broken.length > 0 || problems.length > 0 ? (
          <List label={t("home.attention")}>
            {broken.map(({ connection, failure }) => (
              <Row
                key={connection.id}
                title={
                  failure
                    ? failureText(failure, t, serviceName(connection.serviceId))
                    : null
                }
                detail={connection.displayName}
                end={t("status.fix")}
                tone={Tone.Bad}
                to={anyDashHref("c", connection.id, "edit")}
              />
            ))}
            {problems.map(({ connection, item }) => (
              <Row
                key={`${connection.id}/${item.id}`}
                title={item.title}
                detail={`${connection.displayName}, ${statusText(item.status)}`}
                end={item.atMs === null ? null : formatAgo(item.atMs, lang)}
                to={anyDashHref("c", connection.id, ...item.route)}
              />
            ))}
          </List>
        ) : loading ? (
          <Loading />
        ) : (
          <p className="muted">{t("home.nothing")}</p>
        )}
      </Section>
      <Section title={t("home.connections")}>
        <List label={t("home.connections")}>
          {summaries.map((entry) => {
            const { connection } = entry;
            const status = connectionStatus(entry);
            return (
              <Row
                key={connection.id}
                title={connection.displayName}
                detail={serviceName(connection.serviceId)}
                end={status.text}
                tone={status.tone}
                to={anyDashHref("c", connection.id)}
              />
            );
          })}
        </List>
      </Section>
    </Screen>
  );
}
