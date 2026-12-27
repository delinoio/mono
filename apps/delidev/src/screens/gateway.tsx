// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import {
  CloudService,
  type InstallationCredentials,
} from "@delino/gateway-protos/v1/cloud_pb";
import { ManagementService } from "@delino/gateway-protos/v1/management_pb";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { EmptyState } from "delino-ui/empty-state";
import { NumberInput } from "delino-ui/number-input";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { Tabs, TabsList, TabsPanel, TabsTab } from "delino-ui/tabs";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useMemo, useState } from "react";
import { formatUsd } from "../api.ts";
import { useI18n } from "../i18n.ts";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";

enum GatewayTab {
  Overview = "overview",
  Routing = "routing",
  VirtualKeys = "virtual-keys",
  Providers = "providers",
  Observability = "observability",
  Hybrid = "hybrid",
}

interface GatewayWorkspaceRef {
  ID: string;
  Name: string;
}

interface GatewayDirectory {
  Actor?: string;
  Workspaces?: GatewayWorkspaceRef[];
}

interface GatewayVirtualKey {
  ID?: string;
  KeyID?: string;
  Name?: string;
  RevokedAt?: string;
  MicroUSD?: number | string;
  SpentMicroUSD?: number | string;
  Requests?: number;
  Models?: string[];
}

function isVirtualKeyRevoked(key: GatewayVirtualKey): boolean {
  const raw = key.RevokedAt?.trim();
  if (!raw) return false;
  const parsed = Date.parse(raw);
  if (!Number.isFinite(parsed)) return false;
  return new Date(parsed).getUTCFullYear() > 1;
}

enum ProviderHealthStatus {
  Healthy = "healthy",
  Unhealthy = "unhealthy",
  Stale = "stale",
  Unknown = "unknown",
}

interface GatewayModelHealth {
  Status?: string;
  Attempts?: number;
  Successes?: number;
  Errors?: number;
  Timeouts?: number;
}

interface GatewayProvider {
  Name?: string;
  BaseURL?: string;
  Local?: boolean;
  Models?: Record<string, GatewayModelHealth>;
}

function deriveProviderHealth(provider: GatewayProvider): {
  status: ProviderHealthStatus;
  variant: BadgeVariant;
  label: string;
} {
  const models =
    provider.Models && typeof provider.Models === "object"
      ? Object.values(provider.Models)
      : [];
  if (models.length === 0) {
    return {
      status: ProviderHealthStatus.Unknown,
      variant: BadgeVariant.Neutral,
      label: "Unknown",
    };
  }
  const statuses = models.map((m) => m.Status?.toLowerCase());
  if (statuses.includes(ProviderHealthStatus.Unhealthy)) {
    return {
      status: ProviderHealthStatus.Unhealthy,
      variant: BadgeVariant.Danger,
      label: "Unhealthy",
    };
  }
  if (statuses.includes(ProviderHealthStatus.Stale)) {
    return {
      status: ProviderHealthStatus.Stale,
      variant: BadgeVariant.Warning,
      label: "Stale",
    };
  }
  if (statuses.every((s) => s === ProviderHealthStatus.Healthy)) {
    return {
      status: ProviderHealthStatus.Healthy,
      variant: BadgeVariant.Success,
      label: "Healthy",
    };
  }
  return {
    status: ProviderHealthStatus.Unknown,
    variant: BadgeVariant.Neutral,
    label: "Unknown",
  };
}

interface GatewayCredential {
  Name?: string;
  Provider?: string;
  Account?: string;
}

interface GatewayAlias {
  Name?: string;
  Routes?: Array<{ Provider?: string; Model?: string }>;
}

enum GatewayTraceStatus {
  Completed = "completed",
  Reconciled = "reconciled",
  Failed = "failed",
  Denied = "denied",
  Uncertain = "uncertain",
  Cancelled = "cancelled",
  Running = "running",
  Queued = "queued",
}

interface GatewayRequestRecord {
  ID?: string;
  Alias?: string;
  Model?: string;
  Provider?: string;
  Status?: string;
  DurationMS?: number;
  MicroUSD?: number | string;
  At?: string;
}

function traceBadgeVariant(status: string | undefined): BadgeVariant {
  switch (status?.toLowerCase()) {
    case GatewayTraceStatus.Completed:
    case GatewayTraceStatus.Reconciled:
      return BadgeVariant.Success;
    case GatewayTraceStatus.Failed:
    case GatewayTraceStatus.Denied:
      return BadgeVariant.Danger;
    case GatewayTraceStatus.Uncertain:
    case GatewayTraceStatus.Cancelled:
      return BadgeVariant.Warning;
    default:
      return BadgeVariant.Neutral;
  }
}

interface GatewayUsageTotals {
  Requests?: number;
  MicroUSD?: number | string;
}

interface GatewayUsageReport extends GatewayUsageTotals {
  Groups?: Record<string, GatewayUsageTotals>;
}

interface GatewayUsageRecord {
  ID?: string;
  At?: string;
  MicroUSD?: number | string;
}

enum GatewayAlertKind {
  Threshold = "threshold",
  Overage = "overage",
  UnknownPrice = "unknown_price",
  Unverified = "unverified",
}

interface GatewayAlert {
  ID?: string;
  Workspace?: string;
  ScopeID?: string;
  At?: string;
  Kind?: string;
  Period?: string;
  Percent?: number;
  Used?: number | string;
  Amount?: number | string;
}

function describeGatewayAlert(
  alert: GatewayAlert,
  lang: string,
): {
  title: string;
  detail: string;
  badgeLabel: string;
  badgeVariant: BadgeVariant;
} {
  let badgeLabel = alert.Kind || "Alert";
  let badgeVariant = BadgeVariant.Neutral;
  switch (alert.Kind?.toLowerCase()) {
    case GatewayAlertKind.Overage:
      badgeLabel = "Overage";
      badgeVariant = BadgeVariant.Danger;
      break;
    case GatewayAlertKind.Threshold:
      badgeLabel = alert.Percent ? `${alert.Percent}% threshold` : "Threshold";
      badgeVariant = BadgeVariant.Warning;
      break;
    case GatewayAlertKind.UnknownPrice:
      badgeLabel = "Unknown price";
      badgeVariant = BadgeVariant.Warning;
      break;
    case GatewayAlertKind.Unverified:
      badgeLabel = "Unverified charge";
      badgeVariant = BadgeVariant.Warning;
      break;
  }

  const titleParts = [alert.ScopeID || alert.ID || "Budget"];
  if (alert.Period) titleParts.push(alert.Period);
  const title = titleParts.join(" · ");

  const detailParts: string[] = [];
  const usedMicros =
    alert.Used !== undefined ? toBigIntMicros(alert.Used) : null;
  const amountMicros =
    alert.Amount !== undefined ? toBigIntMicros(alert.Amount) : null;
  if (usedMicros !== null && amountMicros !== null && amountMicros > 0n) {
    detailParts.push(
      `${formatUsd(usedMicros, lang)} / ${formatUsd(amountMicros, lang)}`,
    );
  } else if (usedMicros !== null && usedMicros > 0n) {
    detailParts.push(formatUsd(usedMicros, lang));
  }
  if (
    alert.Percent &&
    alert.Kind?.toLowerCase() !== GatewayAlertKind.Threshold
  ) {
    detailParts.push(`${alert.Percent}%`);
  }
  if (alert.ScopeID && alert.ID) {
    detailParts.push(alert.ID);
  }

  return {
    title,
    detail: detailParts.join(" · "),
    badgeLabel,
    badgeVariant,
  };
}

function parseJson<T>(raw: string | undefined, fallback: T): T {
  if (!raw) return fallback;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

function asArray<T>(value: unknown, ...keys: string[]): T[] {
  if (Array.isArray(value)) return value as T[];
  if (value && typeof value === "object") {
    const obj = value as Record<string, unknown>;
    for (const k of keys) {
      if (Array.isArray(obj[k])) return obj[k] as T[];
    }
  }
  return [];
}

function toBigIntMicros(value: number | string | undefined): bigint {
  if (typeof value === "number" && Number.isFinite(value)) {
    return BigInt(Math.round(value));
  }
  if (typeof value === "string" && /^-?\d+$/.test(value.trim())) {
    return BigInt(value.trim());
  }
  return 0n;
}

function encodeBase64(bytes: Uint8Array): string {
  let out = "";
  for (const b of bytes) {
    out += String.fromCharCode(b);
  }
  return btoa(out);
}

export function GatewayWorkspace({
  organizationId,
  organizationName,
}: {
  organizationId: string;
  organizationName: string;
}) {
  const { t, lang } = useI18n();
  const workspace = useWorkspace();
  const transport = workspace.orgTransport;

  const [tab, setTab] = useState<GatewayTab>(GatewayTab.Overview);
  const [selectedWs, setSelectedWs] = useState("");
  const [issueKeyOpen, setIssueKeyOpen] = useState(false);
  const [issuedSecret, setIssuedSecret] = useState<string | null>(null);
  const [addProviderOpen, setAddProviderOpen] = useState(false);
  const [addCredOpen, setAddCredOpen] = useState(false);
  const [registerHybridOpen, setRegisterHybridOpen] = useState(false);
  const [hybridCreds, setHybridCreds] =
    useState<InstallationCredentials | null>(null);

  const mgmt = useMemo(
    () => (transport ? createClient(ManagementService, transport) : null),
    [transport],
  );
  const cloud = useMemo(
    () => (transport ? createClient(CloudService, transport) : null),
    [transport],
  );

  const directory = useQuery({
    queryKey: ["gateway-directory", organizationId],
    enabled: Boolean(mgmt),
    queryFn: async ({ signal }) => {
      const res = await mgmt!.execute(
        { action: "identity.list", workspace: "", inputJson: "{}" },
        { signal },
      );
      return parseJson<GatewayDirectory>(res.resultJson, {});
    },
  });

  const workspaces = directory.data?.Workspaces ?? [];
  const activeWs =
    selectedWs && workspaces.some((w) => w.ID === selectedWs)
      ? selectedWs
      : (workspaces[0]?.ID ?? "");

  const execQuery = async <T,>(
    action: string,
    input: Record<string, unknown>,
    fallback: T,
    signal?: AbortSignal,
  ): Promise<T> => {
    const res = await mgmt!.execute(
      {
        action,
        workspace: activeWs,
        inputJson: JSON.stringify(input),
      },
      { signal },
    );
    return parseJson<T>(res.resultJson, fallback);
  };

  const usage = useQuery({
    queryKey: ["gateway-usage", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs),
    queryFn: ({ signal }) =>
      execQuery<GatewayUsageReport>("usage.get", {}, {}, signal),
  });

  const usageRecords = useQuery({
    queryKey: ["gateway-usage-records", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs && tab === GatewayTab.Overview),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("usage.list", {}, [], signal);
      return asArray<GatewayUsageRecord>(data, "Records", "Items", "records");
    },
  });

  const keys = useQuery({
    queryKey: ["gateway-keys", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("key.list", {}, [], signal);
      return asArray<GatewayVirtualKey>(data, "Keys", "Items", "keys");
    },
  });

  const providers = useQuery({
    queryKey: ["gateway-providers", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("provider.list", {}, [], signal);
      return asArray<GatewayProvider>(data, "Providers", "Items", "providers");
    },
  });

  const credentials = useQuery({
    queryKey: ["gateway-credentials", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs && tab === GatewayTab.Providers),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("credential.list", {}, [], signal);
      return asArray<GatewayCredential>(
        data,
        "Credentials",
        "Items",
        "credentials",
      );
    },
  });

  const aliases = useQuery({
    queryKey: ["gateway-aliases", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs && tab === GatewayTab.Routing),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("alias.list", {}, [], signal);
      return asArray<GatewayAlias>(data, "Aliases", "Items", "aliases");
    },
  });

  const policy = useQuery({
    queryKey: ["gateway-policy", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs && tab === GatewayTab.Routing),
    queryFn: ({ signal }) =>
      execQuery<Record<string, unknown>>("policy.get", {}, {}, signal),
  });

  const requests = useQuery({
    queryKey: ["gateway-requests", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs && tab === GatewayTab.Observability),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("request.list", {}, [], signal);
      return asArray<GatewayRequestRecord>(
        data,
        "Requests",
        "Items",
        "requests",
      );
    },
  });

  const alerts = useQuery({
    queryKey: ["gateway-alerts", organizationId, activeWs],
    enabled: Boolean(mgmt && activeWs),
    queryFn: async ({ signal }) => {
      const data = await execQuery<unknown>("budget.alerts", {}, [], signal);
      return asArray<GatewayAlert>(data, "Alerts", "Items", "alerts");
    },
  });

  const installations = useQuery({
    queryKey: ["gateway-installations", organizationId],
    enabled: Boolean(cloud),
    queryFn: async ({ signal }) => {
      const res = await cloud!.listInstallations({}, { signal });
      return res.installations;
    },
  });

  const revokeKey = useMutation({
    mutationFn: (keyId: string) =>
      mgmt!.execute({
        action: "key.revoke",
        workspace: activeWs,
        inputJson: JSON.stringify({ KeyID: keyId }),
      }),
    onSuccess: () => {
      toast.success(t("gateway.keyRevoked"));
      void keys.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const deleteProvider = useMutation({
    mutationFn: (name: string) =>
      mgmt!.execute({
        action: "provider.delete",
        workspace: activeWs,
        inputJson: JSON.stringify({ Name: name }),
      }),
    onSuccess: () => {
      toast.success(t("gateway.providerDeleted"));
      void providers.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const revokeCredential = useMutation({
    mutationFn: (name: string) =>
      mgmt!.execute({
        action: "credential.revoke",
        workspace: activeWs,
        inputJson: JSON.stringify({ Name: name }),
      }),
    onSuccess: () => {
      toast.success(t("gateway.credentialRevoked"));
      void credentials.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const rotateHybrid = useMutation({
    mutationFn: (installationId: string) =>
      cloud!.rotateInstallation({ installationId }),
    onSuccess: (res) => {
      if (res.credentials) setHybridCreds(res.credentials);
      toast.success(t("gateway.hybridRotated"));
      void installations.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const revokeHybrid = useMutation({
    mutationFn: (installationId: string) =>
      cloud!.revokeInstallation({ installationId }),
    onSuccess: () => {
      toast.success(t("gateway.hybridRevoked"));
      void installations.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const usageBuckets = useMemo(() => {
    const raw = usage.data;
    const groupTotals =
      raw?.Groups &&
      typeof raw.Groups === "object" &&
      !Array.isArray(raw.Groups)
        ? Object.values(raw.Groups)
        : [];
    const records = usageRecords.data ?? [];
    const totalMicros =
      raw?.MicroUSD !== undefined
        ? toBigIntMicros(raw.MicroUSD)
        : groupTotals.length > 0
          ? groupTotals.reduce((acc, g) => acc + toBigIntMicros(g.MicroUSD), 0n)
          : records.reduce((acc, r) => acc + toBigIntMicros(r.MicroUSD), 0n);
    const totalRequests =
      raw?.Requests !== undefined
        ? Number(raw.Requests)
        : groupTotals.length > 0
          ? groupTotals.reduce((acc, g) => acc + Number(g.Requests ?? 0), 0)
          : records.length;
    const byDay = new Map<string, bigint>();
    for (const r of records) {
      if (!r.At) continue;
      const parsed = Date.parse(r.At);
      if (!Number.isFinite(parsed)) continue;
      const day = new Date(parsed).toISOString().slice(0, 10);
      byDay.set(day, (byDay.get(day) ?? 0n) + toBigIntMicros(r.MicroUSD));
    }
    const series = [...byDay.entries()]
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .slice(-7)
      .map(([day, micros]) => ({
        day,
        label: day.slice(-5),
        micros: Number(micros),
      }));
    const maxVal = Math.max(1, ...series.map((s) => s.micros));
    return { totalMicros, totalRequests, series, maxVal };
  }, [usage.data, usageRecords.data]);

  const activeKeysCount = (keys.data ?? []).filter(
    (k) => !isVirtualKeyRevoked(k),
  ).length;
  const activeHybridCount = (installations.data ?? []).filter(
    (i) => !i.revoked,
  ).length;

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>AI Gateway</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.gateway")}
        description={t("gateway.intro")}
        meta={<Badge variant={BadgeVariant.Neutral}>Gateway</Badge>}
        action={
          <div className="header-action-row">
            {workspaces.length > 1 ? (
              <Select
                label={t("gateway.workspace")}
                value={activeWs}
                onValueChange={(value) => {
                  if (value) setSelectedWs(value);
                }}
              >
                {workspaces.map((ws) => (
                  <SelectOption key={ws.ID} value={ws.ID}>
                    {ws.Name || ws.ID}
                  </SelectOption>
                ))}
              </Select>
            ) : null}
            <Button onClick={() => setIssueKeyOpen(true)} disabled={!activeWs}>
              + {t("gateway.issueKey")}
            </Button>
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => setRegisterHybridOpen(true)}
            >
              + {t("gateway.registerHybrid")}
            </Button>
          </div>
        }
      />

      {issuedSecret ? (
        <Banner
          variant={BannerVariant.Info}
          actions={
            <Button
              size={ButtonSize.Small}
              variant={ButtonVariant.Secondary}
              onClick={() => {
                void navigator.clipboard?.writeText(issuedSecret);
                toast.success(t("common.copied"));
              }}
            >
              {t("common.copy")}
            </Button>
          }
        >
          <strong>{t("gateway.keyIssued")}</strong>{" "}
          <code className="mono">{issuedSecret}</code>
        </Banner>
      ) : null}

      {hybridCreds ? (
        <Banner
          variant={BannerVariant.Info}
          actions={
            <Button
              size={ButtonSize.Small}
              variant={ButtonVariant.Secondary}
              onClick={() => {
                void navigator.clipboard?.writeText(
                  JSON.stringify(
                    {
                      installationId: hybridCreds.installationId,
                      token: hybridCreds.token,
                      signingKey: encodeBase64(hybridCreds.signingKey),
                    },
                    null,
                    2,
                  ),
                );
                toast.success(t("common.copied"));
              }}
            >
              {t("common.copy")}
            </Button>
          }
        >
          <strong>{t("gateway.hybridRegistered")}</strong>
          <div className="mono">
            ID: {hybridCreds.installationId} · Token: {hybridCreds.token}
          </div>
        </Banner>
      ) : null}

      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value) setTab(value as GatewayTab);
        }}
      >
        <TabsList aria-label={t("nav.gateway")}>
          <TabsTab value={GatewayTab.Overview}>
            {t("gateway.tab.overview")}
          </TabsTab>
          <TabsTab value={GatewayTab.Routing}>
            {t("gateway.tab.routing")}
          </TabsTab>
          <TabsTab value={GatewayTab.VirtualKeys}>
            {t("gateway.tab.virtualKeys")} ({(keys.data ?? []).length})
          </TabsTab>
          <TabsTab value={GatewayTab.Providers}>
            {t("gateway.tab.providers")} ({(providers.data ?? []).length})
          </TabsTab>
          <TabsTab value={GatewayTab.Observability}>
            {t("gateway.tab.observability")}
          </TabsTab>
          <TabsTab value={GatewayTab.Hybrid}>
            {t("gateway.tab.hybrid")} ({(installations.data ?? []).length})
          </TabsTab>
        </TabsList>

        <TabsPanel value={GatewayTab.Overview}>
          <div className="section-stack">
            {directory.isError ? (
              <Failure error={directory.error} retry={directory.refetch} />
            ) : null}
            {usage.isError ? (
              <Failure error={usage.error} retry={usage.refetch} />
            ) : null}
            <StatGrid className="kpi-grid">
              <StatCard
                label={t("gateway.kpi.spend")}
                value={formatUsd(usageBuckets.totalMicros, lang)}
              />
              <StatCard
                label={t("gateway.kpi.requests")}
                value={new Intl.NumberFormat(lang).format(
                  usageBuckets.totalRequests,
                )}
                tone={
                  usageBuckets.totalRequests > 0
                    ? StatTone.Accent
                    : StatTone.Default
                }
              />
              <StatCard
                label={t("gateway.kpi.virtualKeys")}
                value={String(activeKeysCount)}
              />
              <StatCard
                label={t("gateway.kpi.hybrid")}
                value={String(activeHybridCount)}
                tone={
                  activeHybridCount > 0 ? StatTone.Success : StatTone.Default
                }
              />
            </StatGrid>

            <div className="two-col-grid">
              <SectionCard title={t("gateway.spendChart")}>
                {usageRecords.isError ? (
                  <Failure
                    error={usageRecords.error}
                    retry={usageRecords.refetch}
                  />
                ) : !usageRecords.data ? (
                  <LoadingList rows={2} />
                ) : usageBuckets.series.length === 0 ? (
                  <EmptyState title={t("gateway.noUsage")} />
                ) : (
                  <div
                    className="bar-chart"
                    aria-label={t("gateway.spendChart")}
                  >
                    {usageBuckets.series.map((bar) => (
                      <div key={bar.day} className="bar-chart-col">
                        <div className="bar-chart-track">
                          <div
                            className="bar-chart-fill"
                            style={{
                              height: `${Math.max(8, Math.round((bar.micros / usageBuckets.maxVal) * 100))}%`,
                            }}
                          />
                        </div>
                        <span className="bar-chart-label">{bar.label}</span>
                      </div>
                    ))}
                  </div>
                )}
              </SectionCard>

              <SectionCard
                title={t("gateway.alerts")}
                count={alerts.data?.length}
              >
                {alerts.isError ? (
                  <Failure error={alerts.error} retry={alerts.refetch} />
                ) : !alerts.data ? (
                  <LoadingList rows={2} />
                ) : alerts.data.length === 0 ? (
                  <EmptyState title={t("gateway.noAlerts")} />
                ) : (
                  <ul className="list">
                    {alerts.data.map((alert, index) => {
                      const view = describeGatewayAlert(alert, lang);
                      return (
                        <li
                          key={alert.ID ?? String(index)}
                          className="list-row"
                        >
                          <div className="list-main">
                            <span className="list-title">{view.title}</span>
                            {view.detail ? (
                              <span className="list-sub">{view.detail}</span>
                            ) : null}
                          </div>
                          <Badge variant={view.badgeVariant}>
                            {view.badgeLabel}
                          </Badge>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </SectionCard>
            </div>
          </div>
        </TabsPanel>

        <TabsPanel value={GatewayTab.Routing}>
          <div className="two-col-grid">
            <SectionCard
              title={t("gateway.aliases")}
              count={aliases.data?.length}
            >
              {aliases.isError ? (
                <Failure error={aliases.error} retry={aliases.refetch} />
              ) : !aliases.data ? (
                <LoadingList rows={2} />
              ) : aliases.data.length === 0 ? (
                <EmptyState title={t("gateway.noAliases")} />
              ) : (
                <ul className="list">
                  {aliases.data.map((alias) => (
                    <li key={alias.Name ?? "alias"} className="list-row">
                      <div className="list-main">
                        <span className="list-title mono">{alias.Name}</span>
                        <span className="list-sub">
                          {(alias.Routes ?? [])
                            .map((r) => `${r.Provider ?? ""}/${r.Model ?? ""}`)
                            .join(" → ") || "—"}
                        </span>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>

            <SectionCard title={t("gateway.policy")}>
              {policy.isError ? (
                <Failure error={policy.error} retry={policy.refetch} />
              ) : !policy.data ? (
                <LoadingList rows={2} />
              ) : (
                <pre className="code-block">
                  {JSON.stringify(policy.data, null, 2)}
                </pre>
              )}
            </SectionCard>
          </div>
        </TabsPanel>

        <TabsPanel value={GatewayTab.VirtualKeys}>
          <SectionCard
            title={t("gateway.tab.virtualKeys")}
            count={keys.data?.length}
            action={
              <Button
                size={ButtonSize.Small}
                onClick={() => setIssueKeyOpen(true)}
                disabled={!activeWs}
              >
                + {t("gateway.issueKey")}
              </Button>
            }
          >
            {keys.isError ? (
              <Failure error={keys.error} retry={keys.refetch} />
            ) : !keys.data ? (
              <LoadingList rows={3} />
            ) : keys.data.length === 0 ? (
              <EmptyState title={t("gateway.noKeys")} />
            ) : (
              <ul className="list">
                {keys.data.map((k) => {
                  const id = k.ID ?? k.KeyID ?? k.Name ?? "";
                  const revoked = isVirtualKeyRevoked(k);
                  return (
                    <li key={id} className="list-row">
                      <div className="list-main">
                        <span className="list-title">{k.Name || id}</span>
                        <span className="list-sub mono">
                          {id}
                          {k.MicroUSD
                            ? ` · ${formatUsd(toBigIntMicros(k.MicroUSD), lang)}`
                            : ""}
                        </span>
                      </div>
                      <div className="list-end">
                        <Badge
                          variant={
                            revoked
                              ? BadgeVariant.Neutral
                              : BadgeVariant.Success
                          }
                        >
                          {revoked
                            ? t("common.revoke")
                            : t("compute.connected")}
                        </Badge>
                        {!revoked ? (
                          <Button
                            size={ButtonSize.Small}
                            variant={ButtonVariant.Danger}
                            disabled={revokeKey.isPending}
                            onClick={() => revokeKey.mutate(id)}
                          >
                            {t("common.revoke")}
                          </Button>
                        ) : null}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>

        <TabsPanel value={GatewayTab.Providers}>
          <div className="section-stack">
            <SectionCard
              title={t("gateway.tab.providers")}
              count={providers.data?.length}
              action={
                <div className="header-action-row">
                  <Button
                    size={ButtonSize.Small}
                    onClick={() => setAddProviderOpen(true)}
                    disabled={!activeWs}
                  >
                    + {t("gateway.addProvider")}
                  </Button>
                  <Button
                    size={ButtonSize.Small}
                    variant={ButtonVariant.Secondary}
                    onClick={() => setAddCredOpen(true)}
                    disabled={!activeWs}
                  >
                    + {t("gateway.addCredential")}
                  </Button>
                </div>
              }
            >
              {providers.isError ? (
                <Failure error={providers.error} retry={providers.refetch} />
              ) : !providers.data ? (
                <LoadingList rows={2} />
              ) : providers.data.length === 0 ? (
                <EmptyState title={t("gateway.noProviders")} />
              ) : (
                <ul className="list">
                  {providers.data.map((p) => {
                    const health = deriveProviderHealth(p);
                    return (
                      <li key={p.Name ?? "provider"} className="list-row">
                        <div className="list-main">
                          <span className="list-title">{p.Name}</span>
                          <span className="list-sub mono">
                            {p.BaseURL || "—"}
                          </span>
                        </div>
                        <div className="list-end">
                          <Badge variant={health.variant}>{health.label}</Badge>
                          {p.Name ? (
                            <Button
                              size={ButtonSize.Small}
                              variant={ButtonVariant.Danger}
                              onClick={() => deleteProvider.mutate(p.Name!)}
                            >
                              {t("common.delete")}
                            </Button>
                          ) : null}
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )}
            </SectionCard>

            <SectionCard
              title={t("gateway.credentials")}
              count={credentials.data?.length}
            >
              {!credentials.data ? (
                <LoadingList rows={2} />
              ) : credentials.data.length === 0 ? (
                <EmptyState title={t("gateway.noCredentials")} />
              ) : (
                <ul className="list">
                  {credentials.data.map((c) => (
                    <li key={c.Name ?? "cred"} className="list-row">
                      <div className="list-main">
                        <span className="list-title">{c.Name}</span>
                        <span className="list-sub">
                          {c.Provider}
                          {c.Account ? ` · ${c.Account}` : ""}
                        </span>
                      </div>
                      {c.Name ? (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          onClick={() => revokeCredential.mutate(c.Name!)}
                        >
                          {t("common.revoke")}
                        </Button>
                      ) : null}
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>
          </div>
        </TabsPanel>

        <TabsPanel value={GatewayTab.Observability}>
          <SectionCard
            title={t("gateway.recentRequests")}
            count={requests.data?.length}
          >
            {requests.isError ? (
              <Failure error={requests.error} retry={requests.refetch} />
            ) : !requests.data ? (
              <LoadingList rows={3} />
            ) : requests.data.length === 0 ? (
              <EmptyState title={t("gateway.noRequests")} />
            ) : (
              <ul className="list">
                {requests.data.map((r, index) => {
                  const statusLabel = r.Status?.trim() || "unknown";
                  const costMicros =
                    r.MicroUSD !== undefined
                      ? toBigIntMicros(r.MicroUSD)
                      : null;
                  const targetLabel =
                    [r.Provider, r.Model].filter(Boolean).join("/") ||
                    r.Alias ||
                    r.ID ||
                    "—";
                  return (
                    <li key={r.ID ?? String(index)} className="list-row">
                      <div className="list-main">
                        <span className="list-title mono">{targetLabel}</span>
                        <span className="list-sub">
                          {r.ID}
                          {typeof r.DurationMS === "number"
                            ? ` · ${r.DurationMS} ms`
                            : ""}
                          {costMicros !== null && costMicros > 0n
                            ? ` · ${formatUsd(costMicros, lang)}`
                            : ""}
                        </span>
                      </div>
                      <Badge variant={traceBadgeVariant(r.Status)}>
                        {statusLabel}
                      </Badge>
                    </li>
                  );
                })}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>

        <TabsPanel value={GatewayTab.Hybrid}>
          <SectionCard
            title={t("gateway.tab.hybrid")}
            count={installations.data?.length}
            action={
              <Button
                size={ButtonSize.Small}
                onClick={() => setRegisterHybridOpen(true)}
              >
                + {t("gateway.registerHybrid")}
              </Button>
            }
          >
            {installations.isError ? (
              <Failure
                error={installations.error}
                retry={installations.refetch}
              />
            ) : !installations.data ? (
              <LoadingList rows={2} />
            ) : installations.data.length === 0 ? (
              <EmptyState title={t("gateway.noHybrid")} />
            ) : (
              <ul className="list">
                {installations.data.map((inst) => (
                  <li key={inst.installationId} className="list-row">
                    <div className="list-main">
                      <span className="list-title">
                        {inst.name || inst.installationId}
                      </span>
                      <span className="list-sub mono">
                        {inst.installationId} · v{String(inst.version)}
                      </span>
                    </div>
                    <div className="list-end">
                      <Badge
                        variant={
                          inst.revoked
                            ? BadgeVariant.Neutral
                            : BadgeVariant.Success
                        }
                      >
                        {inst.revoked
                          ? t("common.revoke")
                          : t("compute.connected")}
                      </Badge>
                      {!inst.revoked ? (
                        <>
                          <Button
                            size={ButtonSize.Small}
                            variant={ButtonVariant.Secondary}
                            onClick={() =>
                              rotateHybrid.mutate(inst.installationId)
                            }
                          >
                            {t("gateway.rotate")}
                          </Button>
                          <Button
                            size={ButtonSize.Small}
                            variant={ButtonVariant.Danger}
                            onClick={() =>
                              revokeHybrid.mutate(inst.installationId)
                            }
                          >
                            {t("common.revoke")}
                          </Button>
                        </>
                      ) : null}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>
      </Tabs>

      {mgmt ? (
        <>
          <IssueVirtualKeyDialog
            open={issueKeyOpen}
            onOpenChange={setIssueKeyOpen}
            mgmt={mgmt}
            workspace={activeWs}
            onIssued={(secret) => {
              setIssuedSecret(secret);
              void keys.refetch();
            }}
          />
          <AddProviderDialog
            open={addProviderOpen}
            onOpenChange={setAddProviderOpen}
            mgmt={mgmt}
            workspace={activeWs}
            onSaved={() => void providers.refetch()}
          />
          <AddCredentialDialog
            open={addCredOpen}
            onOpenChange={setAddCredOpen}
            mgmt={mgmt}
            workspace={activeWs}
            onSaved={() => void credentials.refetch()}
          />
        </>
      ) : null}

      {cloud ? (
        <RegisterHybridDialog
          open={registerHybridOpen}
          onOpenChange={setRegisterHybridOpen}
          cloud={cloud}
          onRegistered={(creds) => {
            setHybridCreds(creds);
            void installations.refetch();
          }}
        />
      ) : null}
    </div>
  );
}

function IssueVirtualKeyDialog({
  open,
  onOpenChange,
  mgmt,
  workspace,
  onIssued,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mgmt: ReturnType<typeof createClient<typeof ManagementService>>;
  workspace: string;
  onIssued: (secret: string) => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");
  const [budgetUsd, setBudgetUsd] = useState<number | null>(50);
  const [models, setModels] = useState("");

  const issue = useMutation({
    mutationFn: async () => {
      const payload: Record<string, unknown> = { Name: name.trim() };
      if (budgetUsd && budgetUsd > 0) {
        payload.MicroUSD = Math.round(budgetUsd * 1_000_000);
      }
      if (models.trim()) {
        payload.Models = models
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean);
      }
      const res = await mgmt.execute({
        action: "key.issue",
        workspace,
        inputJson: JSON.stringify(payload),
      });
      return parseJson<Record<string, unknown>>(res.resultJson, {});
    },
    onSuccess: (data) => {
      const secret = String(data.Token ?? data.Key ?? data.KeyID ?? "");
      setName("");
      setModels("");
      onOpenChange(false);
      if (secret) onIssued(secret);
      toast.success(t("gateway.keyIssued"));
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("gateway.issueKey")}</DialogTitle>
        <DialogDescription>{t("gateway.issueKeyHelp")}</DialogDescription>
        <div className="form">
          <TextField
            label={t("apiKeys.name")}
            value={name}
            onValueChange={setName}
            placeholder="ci-staging"
          />
          <NumberInput
            label={t("gateway.budgetUsd")}
            value={budgetUsd}
            onValueChange={setBudgetUsd}
            min={0}
          />
          <TextField
            label={t("gateway.modelsList")}
            value={models}
            onValueChange={setModels}
            placeholder="claude-sonnet-4, gpt-5"
          />
        </div>
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!name.trim() || issue.isPending}
            onClick={() => issue.mutate()}
          >
            {t("common.create")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

function AddProviderDialog({
  open,
  onOpenChange,
  mgmt,
  workspace,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mgmt: ReturnType<typeof createClient<typeof ManagementService>>;
  workspace: string;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");
  const [baseUrl, setBaseUrl] = useState("");

  const save = useMutation({
    mutationFn: () =>
      mgmt.execute({
        action: "provider.set",
        workspace,
        inputJson: JSON.stringify({
          Name: name.trim(),
          BaseURL: baseUrl.trim(),
          Local: false,
          RequiresKey: true,
          CreateOnly: true,
        }),
      }),
    onSuccess: () => {
      setName("");
      setBaseUrl("");
      onOpenChange(false);
      toast.success(t("gateway.providerSaved"));
      onSaved();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("gateway.addProvider")}</DialogTitle>
        <DialogDescription>{t("gateway.addProviderHelp")}</DialogDescription>
        <div className="form">
          <TextField
            label={t("gateway.providerName")}
            value={name}
            onValueChange={setName}
            placeholder="anthropic"
          />
          <TextField
            label={t("gateway.baseUrl")}
            value={baseUrl}
            onValueChange={setBaseUrl}
            placeholder="https://api.anthropic.com"
          />
        </div>
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!name.trim() || !baseUrl.trim() || save.isPending}
            onClick={() => save.mutate()}
          >
            {t("common.save")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

function AddCredentialDialog({
  open,
  onOpenChange,
  mgmt,
  workspace,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mgmt: ReturnType<typeof createClient<typeof ManagementService>>;
  workspace: string;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [provider, setProvider] = useState("");
  const [name, setName] = useState("");
  const [secret, setSecret] = useState("");

  const save = useMutation({
    mutationFn: () =>
      mgmt.execute({
        action: "credential.set",
        workspace,
        inputJson: JSON.stringify({
          Provider: provider.trim(),
          Name: name.trim(),
          Secret: secret,
        }),
      }),
    onSuccess: () => {
      setProvider("");
      setName("");
      setSecret("");
      onOpenChange(false);
      toast.success(t("gateway.credentialSaved"));
      onSaved();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("gateway.addCredential")}</DialogTitle>
        <DialogDescription>{t("gateway.addCredentialHelp")}</DialogDescription>
        <div className="form">
          <TextField
            label={t("gateway.providerName")}
            value={provider}
            onValueChange={setProvider}
            placeholder="anthropic"
          />
          <TextField
            label={t("apiKeys.name")}
            value={name}
            onValueChange={setName}
            placeholder="prod-key"
          />
          <TextField
            label={t("admin.secretValue")}
            type="password"
            value={secret}
            onValueChange={setSecret}
          />
        </div>
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={
              !provider.trim() || !name.trim() || !secret || save.isPending
            }
            onClick={() => save.mutate()}
          >
            {t("common.save")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

function RegisterHybridDialog({
  open,
  onOpenChange,
  cloud,
  onRegistered,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  cloud: ReturnType<typeof createClient<typeof CloudService>>;
  onRegistered: (creds: InstallationCredentials) => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");

  const register = useMutation({
    mutationFn: () => cloud.registerInstallation({ name: name.trim() }),
    onSuccess: (res) => {
      setName("");
      onOpenChange(false);
      if (res.credentials) onRegistered(res.credentials);
      toast.success(t("gateway.hybridRegistered"));
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("gateway.registerHybrid")}</DialogTitle>
        <DialogDescription>{t("gateway.registerHybridHelp")}</DialogDescription>
        <TextField
          label={t("gateway.hybridName")}
          value={name}
          onValueChange={setName}
          placeholder="eu-central-cluster"
        />
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!name.trim() || register.isPending}
            onClick={() => register.mutate()}
          >
            {t("common.create")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}
