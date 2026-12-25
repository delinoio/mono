// SPDX-License-Identifier: Apache-2.0
import { anyDashHref } from "../tools.ts";
import { DataTable } from "../ui/table.tsx";
import { Select, SelectOption } from "delino-ui/select";
import { useState } from "react";
import { dateMs, formatAgo, formatNumber, formatPercent } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { readService, useServiceData } from "../queries.ts";
import { navigate } from "../router.tsx";
import type { Connection } from "../types.ts";
import { OpenLink, Segments } from "../ui/actions.tsx";
import { LineChart } from "../ui/chart.tsx";
import { Empty, Loading, ServiceContent } from "../ui/data.tsx";
import { Facts, List, ListDetail, Row, Tone } from "../ui/screen.tsx";
import type { ServiceScreenProps } from "./screens.ts";
import type { SummaryReader } from "./summary.ts";

interface Site {
  id: string;
  permission: string;
}

interface PerformanceRow {
  key: string | null;
  clicks: number;
  impressions: number;
  ctr: number;
  position: number;
}

interface Sitemap {
  url: string;
  webUrl: string | null;
  submittedAt: string | null;
  downloadedAt: string | null;
  pending: boolean;
  isIndex: boolean;
  errors: number | null;
  warnings: number | null;
}

enum SiteView {
  Performance = "performance",
  Sitemaps = "sitemaps",
}

const views = [
  [SiteView.Performance, "searchConsole.performance"],
  [SiteView.Sitemaps, "searchConsole.sitemaps"],
] as const;

/** A domain property has a prefix that is not part of the name. */
const siteName = (id: string) =>
  id.replace(/^sc-domain:/, "").replace(/^https?:\/\/([^/]+)\/$/, "$1");

/** Routes: the site list, and `<view>/<site ID>`. */
export function SearchConsoleScreen({ connection, route }: ServiceScreenProps) {
  const { t } = useI18n();
  const sites = useServiceData<Site[]>(
    connection.id,
    "search_console_sites_list",
  );
  const view =
    route[0] === SiteView.Sitemaps ? SiteView.Sitemaps : SiteView.Performance;
  const siteId = route[1];
  const site = sites.data?.find(({ id }) => id === siteId);
  return (
    <ListDetail
      detailLabel={t("searchConsole.site")}
      list={
        <ServiceContent view={sites} connection={connection}>
          {(items) =>
            items.length === 0 ? (
              <Empty>{t("searchConsole.noSites")}</Empty>
            ) : (
              <List label={t("searchConsole.sites")}>
                {items.map(({ id, permission }) => (
                  <Row
                    key={id}
                    title={siteName(id)}
                    detail={
                      id.startsWith("sc-domain:")
                        ? t("searchConsole.domain")
                        : id
                    }
                    end={
                      permission === "unverified"
                        ? t("searchConsole.unverified")
                        : null
                    }
                    selected={id === siteId}
                    to={anyDashHref("c", connection.id, view, id)}
                  />
                ))}
              </List>
            )
          }
        </ServiceContent>
      }
      detail={
        siteId === undefined ? null : (
          <div className="stack">
            <h2 className="pane-title">{siteName(siteId)}</h2>
            {sites.loading ? (
              <Loading />
            ) : site?.permission === "unverified" ? (
              <Empty>{t("searchConsole.unverifiedText")}</Empty>
            ) : (
              <>
                <Segments
                  label={t("common.view")}
                  value={view}
                  options={views}
                  onSelect={(value) =>
                    navigate(anyDashHref("c", connection.id, value, siteId))
                  }
                />
                {view === SiteView.Performance ? (
                  <Performance connection={connection} siteId={siteId} />
                ) : (
                  <Sitemaps connection={connection} siteId={siteId} />
                )}
              </>
            )}
          </div>
        )
      }
    />
  );
}

const DAY_MS = 86_400_000;
/** Google publishes the data of a day after two or three days. */
const DATA_DELAY_DAYS = 3;

const ranges: readonly (readonly [string, MessageKey])[] = [
  ["7", "searchConsole.days7"],
  ["28", "searchConsole.days28"],
  ["90", "searchConsole.days90"],
];

const dimensions: readonly (readonly [string, MessageKey])[] = [
  ["query", "searchConsole.queries"],
  ["page", "searchConsole.pages"],
  ["country", "searchConsole.countries"],
  ["device", "searchConsole.devices"],
];

/** Dates of the last complete days in the time zone that Google uses. */
export function dateRange(days: number, nowMs = Date.now()) {
  const today = new Intl.DateTimeFormat("en-CA", {
    timeZone: "America/Los_Angeles",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).format(nowMs);
  // Every day has 24 hours in UTC, also when the clocks change in California.
  const before = (count: number) =>
    new Date(Date.parse(today) - count * DAY_MS).toISOString().slice(0, 10);
  return {
    startDate: before(DATA_DELAY_DAYS + days - 1),
    endDate: before(DATA_DELAY_DAYS),
  };
}

function Performance({
  connection,
  siteId,
}: {
  connection: Connection;
  siteId: string;
}) {
  const { lang, t } = useI18n();
  const [days, setDays] = useState("28");
  const [dimension, setDimension] = useState("query");
  const range = dateRange(Number(days));
  const command = "search_console_performance_read";
  const totals = useServiceData<PerformanceRow[]>(connection.id, command, {
    siteId,
    input: range,
  });
  const daily = useServiceData<PerformanceRow[]>(connection.id, command, {
    siteId,
    input: { ...range, dimension: "date", limit: 100 },
  });
  const rows = useServiceData<PerformanceRow[]>(connection.id, command, {
    siteId,
    input: { ...range, dimension, limit: 25 },
  });
  const formatDay = (day: string) => {
    const ms = dateMs(day);
    return ms === null
      ? day
      : new Intl.DateTimeFormat(lang, {
          month: "short",
          day: "numeric",
          timeZone: "UTC",
        }).format(ms);
  };
  const country = new Intl.DisplayNames(lang, { type: "region" });
  const keyText = (key: string | null) => {
    if (key === null) return "–";
    if (dimension !== "country") return key;
    try {
      return country.of(key.toUpperCase()) ?? key;
    } catch {
      // Google uses codes with three letters, which not every engine knows.
      return key.toUpperCase();
    }
  };
  return (
    <div className="card">
      <Select
        label={t("searchConsole.range")}
        value={days}
        onValueChange={(value) => {
          if (value !== null) setDays(value);
        }}
      >
        {ranges.map(([value, text]) => (
          <SelectOption key={value} value={value} label={t(text)}>
            {t(text)}
          </SelectOption>
        ))}
      </Select>
      <ServiceContent view={totals} connection={connection}>
        {([total]) =>
          total ? (
            <Facts
              items={[
                [t("searchConsole.clicks"), formatNumber(total.clicks, lang)],
                [
                  t("searchConsole.impressions"),
                  formatNumber(total.impressions, lang),
                ],
                [t("searchConsole.ctr"), formatPercent(total.ctr, lang)],
                [
                  t("searchConsole.position"),
                  formatNumber(total.position, lang, 1),
                ],
              ]}
            />
          ) : (
            <Empty>{t("searchConsole.noData")}</Empty>
          )
        }
      </ServiceContent>
      <ServiceContent view={daily} connection={connection}>
        {(days) =>
          days.length > 1 ? (
            <LineChart
              title={t("searchConsole.clicksPerDay")}
              formatLabel={formatDay}
              series={[
                {
                  label: t("searchConsole.clicks"),
                  points: days.map(({ key, clicks }) => ({
                    label: key ?? "",
                    value: clicks,
                  })),
                },
              ]}
            />
          ) : null
        }
      </ServiceContent>
      <Select
        label={t("searchConsole.dimension")}
        value={dimension}
        onValueChange={(value) => {
          if (value !== null) setDimension(value);
        }}
      >
        {dimensions.map(([value, text]) => (
          <SelectOption key={value} value={value} label={t(text)}>
            {t(text)}
          </SelectOption>
        ))}
      </Select>
      <ServiceContent view={rows} connection={connection}>
        {(items) =>
          items.length === 0 ? (
            <Empty>{t("searchConsole.noData")}</Empty>
          ) : (
            <DataTable
              label={t("searchConsole.performance")}
              columns={[
                "",
                t("searchConsole.clicks"),
                t("searchConsole.impressions"),
                t("searchConsole.ctr"),
                t("searchConsole.position"),
              ]}
              rows={items.map((row) => [
                keyText(row.key),
                formatNumber(row.clicks, lang),
                formatNumber(row.impressions, lang),
                formatPercent(row.ctr, lang),
                formatNumber(row.position, lang, 1),
              ])}
            />
          )
        }
      </ServiceContent>
    </div>
  );
}

function Sitemaps({
  connection,
  siteId,
}: {
  connection: Connection;
  siteId: string;
}) {
  const { lang, plural, t } = useI18n();
  const view = useServiceData<Sitemap[]>(
    connection.id,
    "search_console_sitemaps_list",
    { siteId },
  );
  return (
    <ServiceContent view={view} connection={connection}>
      {(sitemaps) =>
        sitemaps.length === 0 ? (
          <Empty>{t("searchConsole.noSitemaps")}</Empty>
        ) : (
          <List label={t("searchConsole.sitemaps")}>
            {sitemaps.map((sitemap) => {
              const read = dateMs(sitemap.downloadedAt);
              const errors = sitemap.errors ?? 0;
              const warnings = sitemap.warnings ?? 0;
              return (
                <Row
                  key={sitemap.url}
                  title={sitemap.url}
                  detail={
                    sitemap.pending
                      ? t("searchConsole.pending")
                      : read === null
                        ? null
                        : t("searchConsole.lastRead", {
                            time: formatAgo(read, lang),
                          })
                  }
                  end={
                    errors > 0
                      ? plural("searchConsole.errors", errors)
                      : warnings > 0
                        ? plural("searchConsole.warnings", warnings)
                        : null
                  }
                  tone={errors > 0 ? Tone.Bad : Tone.Neutral}
                >
                  <OpenLink url={sitemap.webUrl}>
                    {t("common.openInBrowser")}
                  </OpenLink>
                </Row>
              );
            })}
          </List>
        )
      }
    </ServiceContent>
  );
}

export const readSearchConsoleSummary: SummaryReader = async ({
  id: connectionId,
}) => {
  const { data, failure, fetchedAtMs } = await readService<Site[]>(
    "search_console_sites_list",
    { connectionId },
  );
  return {
    status: {
      kind: "count",
      text: "status.sites",
      count: data.length,
      more: false,
    },
    tone: Tone.Neutral,
    attention: [],
    failure,
    fetchedAtMs,
  };
};
