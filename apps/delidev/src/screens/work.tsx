// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import {
  DeviceState,
  GuestOs,
  HostOs,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { type Request, WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { useMemo, useState } from "react";
import { pages } from "../api.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { hrefOf, Link } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";

const requests: MessageKey[] = [
  "enum.unknown",
  "enum.requestState.queued",
  "enum.requestState.starting",
  "enum.requestState.running",
  "enum.requestState.ended",
  "enum.requestState.canceled",
  "enum.requestState.expired",
  "enum.requestState.failed",
  "enum.requestState.pausing",
  "enum.requestState.paused",
  "enum.requestState.resumeQueued",
  "enum.requestState.resuming",
];

const kinds: MessageKey[] = [
  "enum.unknown",
  "enum.workloadKind.githubJob",
  "enum.workloadKind.agentSession",
  "enum.workloadKind.devSession",
];

const devices: MessageKey[] = [
  "enum.unknown",
  "labels.deviceState.online",
  "labels.deviceState.offline",
  "labels.deviceState.removed",
];

const sandboxes: MessageKey[] = [
  "enum.unknown",
  "labels.sandboxState.creating",
  "labels.sandboxState.running",
  "labels.sandboxState.paused",
  "labels.sandboxState.deleting",
  "labels.sandboxState.deleted",
  "labels.sandboxState.failed",
  "labels.sandboxState.unreachable",
];
// Product names, which are not translated.
const hostOsNames: Record<number, string> = {
  [HostOs.LINUX]: "Linux",
  [HostOs.MACOS]: "macOS",
  [HostOs.WINDOWS]: "Windows",
};
const guestOsNames: Record<number, string> = {
  [GuestOs.LINUX]: "Linux",
  [GuestOs.MACOS]: "macOS",
  [GuestOs.WINDOWS]: "Windows",
};

function requestStateTone(state: RequestState): BadgeVariant {
  if (state === RequestState.FAILED || state === RequestState.EXPIRED) {
    return BadgeVariant.DangerSubtle;
  }
  if (state === RequestState.RUNNING) return BadgeVariant.Success;
  if (
    state === RequestState.STARTING ||
    state === RequestState.PAUSING ||
    state === RequestState.RESUMING
  ) {
    return BadgeVariant.AccentSubtle;
  }
  if (state === RequestState.QUEUED || state === RequestState.RESUME_QUEUED) {
    return BadgeVariant.Warning;
  }
  return BadgeVariant.Neutral;
}

function deviceStateTone(state: DeviceState): BadgeVariant {
  if (state === DeviceState.ONLINE) return BadgeVariant.Success;
  return BadgeVariant.Neutral;
}

function sandboxStateTone(state: SandboxState): BadgeVariant {
  if (state === SandboxState.RUNNING) return BadgeVariant.Success;
  if (state === SandboxState.CREATING) return BadgeVariant.AccentSubtle;
  if (state === SandboxState.PAUSED) return BadgeVariant.Warning;
  if (state === SandboxState.FAILED || state === SandboxState.UNREACHABLE) {
    return BadgeVariant.DangerSubtle;
  }
  return BadgeVariant.Neutral;
}

export function Runs({
  organizationId,
  organizationName,
  product,
}: {
  organizationId: string;
  organizationName: string;
  product: string;
}) {
  const { t, lang } = useI18n();
  const service = createClient(WorkService, useTransport());
  const [confirm, setConfirm] = useState<Request>();
  const runs = useQuery({
    queryKey: ["runs", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { requests: items, nextPageToken } = await service.listRequests(
          { organizationId, pageToken, includeEnded: true },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });
  const cancel = useMutation({
    mutationFn: (request: Request) =>
      service.cancelRequest({
        organizationId,
        requestId: request.requestId,
        expectedStartAttempts: request.startAttempts,
      }),
    onSettled: () => {
      setConfirm(undefined);
      void runs.refetch();
    },
  });

  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const summary = useMemo(() => {
    let queued = 0;
    let running = 0;
    let failed = 0;
    let ended = 0;
    for (const r of runs.data ?? []) {
      if (
        r.state === RequestState.QUEUED ||
        r.state === RequestState.RESUME_QUEUED
      ) {
        queued++;
      } else if (
        r.state === RequestState.RUNNING ||
        r.state === RequestState.STARTING ||
        r.state === RequestState.PAUSING ||
        r.state === RequestState.RESUMING
      ) {
        running++;
      } else if (
        r.state === RequestState.FAILED ||
        r.state === RequestState.EXPIRED
      ) {
        failed++;
      } else if (
        r.state === RequestState.ENDED ||
        r.state === RequestState.CANCELED
      ) {
        ended++;
      }
    }
    return { queued, running, failed, ended };
  }, [runs.data]);

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <Link className="breadcrumb-link" to={hrefOf("runs")}>
              {product}
            </Link>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.runs")}
        description={t("signIn.tagline")}
      />
      {runs.isError ? (
        <Failure error={runs.error} retry={runs.refetch} />
      ) : null}
      {cancel.isError ? <Failure error={cancel.error} /> : null}
      {!runs.data ? (
        runs.isError ? null : (
          <LoadingList rows={4} />
        )
      ) : runs.data.length ? (
        <>
          <StatGrid className="kpi-grid">
            <StatCard
              label={t("requests.kpi.queued")}
              value={formatNumber(summary.queued)}
              tone={summary.queued > 0 ? StatTone.Warning : StatTone.Default}
            />
            <StatCard
              label={t("requests.kpi.running")}
              value={formatNumber(summary.running)}
              tone={summary.running > 0 ? StatTone.Success : StatTone.Default}
            />
            <StatCard
              label={t("requests.kpi.failed")}
              value={formatNumber(summary.failed)}
              tone={summary.failed > 0 ? StatTone.Danger : StatTone.Default}
            />
            <StatCard
              label={t("requests.kpi.ended")}
              value={formatNumber(summary.ended)}
            />
          </StatGrid>
          <ul className="list" aria-label={t("nav.runs")}>
            {runs.data.map((run) => (
              <li key={run.requestId} className="list-row">
                <div className="list-main">
                  <span className="list-title">
                    {run.githubJob
                      ? [
                          run.githubJob.repositoryFullName,
                          run.githubJob.jobName,
                        ].join(" / ")
                      : run.sourceKey || run.requestId}
                  </span>
                  <span className="list-sub">
                    {t(kinds[run.kind] ?? "enum.unknown")}
                  </span>
                </div>
                <div className="list-end">
                  <Badge variant={requestStateTone(run.state)}>
                    {t(requests[run.state] ?? "enum.unknown")}
                  </Badge>
                  {run.state === RequestState.QUEUED ? (
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      disabled={cancel.isPending}
                      onClick={() => setConfirm(run)}
                    >
                      {t("requests.cancelDialog.confirm")}
                    </Button>
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        </>
      ) : (
        <EmptyState title={t("requests.empty.title")} />
      )}
      <AlertDialog
        open={confirm !== undefined}
        onOpenChange={(open) => {
          if (!open && !cancel.isPending) setConfirm(undefined);
        }}
      >
        <AlertDialogContent>
          <AlertDialogTitle>
            {t("requests.cancelDialog.title")}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t("requests.cancelDialog.description")}
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose
              variant={ButtonVariant.Secondary}
              disabled={cancel.isPending}
            >
              {t("common.back")}
            </AlertDialogClose>
            <Button
              variant={ButtonVariant.Danger}
              disabled={cancel.isPending}
              onClick={() => {
                if (confirm) cancel.mutate(confirm);
              }}
            >
              {t("requests.cancelDialog.confirm")}
            </Button>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

export function Environments({
  organizationId,
  organizationName,
  product,
}: {
  organizationId: string;
  organizationName: string;
  product: string;
}) {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const service = createClient(SandboxService, transport);
  const hosts = useQuery({
    queryKey: ["devices", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { devices: items, nextPageToken } = await createClient(
          DeviceService,
          transport,
        ).listDevices({ organizationId, pageToken }, { signal });
        return { items, nextPageToken };
      }),
  });
  const guests = useQuery({
    queryKey: ["sandboxes", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sandboxes: items, nextPageToken } = await service.listSandboxes(
          { organizationId, pageToken },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });
  const change = useMutation({
    mutationFn: async ({
      sandboxId,
      pause,
    }: {
      sandboxId: string;
      pause: boolean;
    }) => {
      const input = { organizationId, sandboxId };
      if (pause) await service.pauseSandbox(input);
      else await service.resumeSandbox(input);
    },
    onSettled: () => guests.refetch(),
  });

  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const summary = useMemo(() => {
    const onlineDevices = (hosts.data ?? []).filter(
      (d) => d.state === DeviceState.ONLINE,
    ).length;
    const runningSandboxes = (guests.data ?? []).filter(
      (g) => g.state === SandboxState.RUNNING,
    ).length;
    const pausedSandboxes = (guests.data ?? []).filter(
      (g) => g.state === SandboxState.PAUSED,
    ).length;
    return { onlineDevices, runningSandboxes, pausedSandboxes };
  }, [hosts.data, guests.data]);

  const showStats =
    (hosts.data !== undefined && hosts.data.length > 0) ||
    (guests.data !== undefined && guests.data.length > 0);

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <Link className="breadcrumb-link" to={hrefOf("environments")}>
              {product}
            </Link>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.environments")}
        description={t("environments.intro")}
      />
      {showStats ? (
        <StatGrid className="kpi-grid">
          <StatCard
            label={t("devices.kpi.online")}
            value={formatNumber(summary.onlineDevices)}
            tone={
              summary.onlineDevices > 0 ? StatTone.Success : StatTone.Default
            }
          />
          <StatCard
            label={t("sandboxes.kpi.running")}
            value={formatNumber(summary.runningSandboxes)}
            tone={
              summary.runningSandboxes > 0 ? StatTone.Accent : StatTone.Default
            }
          />
          <StatCard
            label={t("sandboxes.kpi.paused")}
            value={formatNumber(summary.pausedSandboxes)}
            tone={
              summary.pausedSandboxes > 0 ? StatTone.Warning : StatTone.Default
            }
          />
        </StatGrid>
      ) : null}
      <SectionCard title={t("nav.devices")} count={hosts.data?.length}>
        {hosts.isError ? (
          <Failure error={hosts.error} retry={hosts.refetch} />
        ) : !hosts.data ? (
          <LoadingList rows={2} />
        ) : hosts.data.length ? (
          <ul className="list" aria-label={t("nav.devices")}>
            {hosts.data.map((d) => (
              <li key={d.deviceId} className="list-row">
                <div className="list-main">
                  <span className="list-title">{d.name || d.deviceId}</span>
                  <span className="list-sub">
                    {hostOsNames[d.hostOs] ?? t("enum.unknown")}
                  </span>
                </div>
                <div className="list-end">
                  <Badge variant={deviceStateTone(d.state)}>
                    {t(devices[d.state] ?? "enum.unknown")}
                  </Badge>
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <EmptyState title={t("devices.empty.title")} />
        )}
      </SectionCard>
      <SectionCard title={t("nav.sandboxes")} count={guests.data?.length}>
        {change.isError ? <Failure error={change.error} /> : null}
        {guests.isError ? (
          <Failure error={guests.error} retry={guests.refetch} />
        ) : !guests.data ? (
          <LoadingList rows={2} />
        ) : guests.data.length ? (
          <ul className="list" aria-label={t("nav.sandboxes")}>
            {guests.data.map((g) => (
              <li key={g.sandboxId} className="list-row">
                <div className="list-main">
                  <span className="list-title mono">{g.sandboxId}</span>
                  <span className="list-sub">
                    {[
                      guestOsNames[g.guestOs] ?? t("enum.unknown"),
                      hosts.data?.find((d) => d.deviceId === g.deviceId)
                        ?.name || g.deviceId,
                    ].join(" · ")}
                  </span>
                </div>
                <div className="list-end">
                  <Badge variant={sandboxStateTone(g.state)}>
                    {t(sandboxes[g.state] ?? "enum.unknown")}
                  </Badge>
                  {g.state === SandboxState.RUNNING ||
                  g.state === SandboxState.PAUSED ? (
                    <Button
                      variant={
                        g.state === SandboxState.RUNNING
                          ? ButtonVariant.Secondary
                          : ButtonVariant.Primary
                      }
                      size={ButtonSize.Small}
                      disabled={change.isPending}
                      onClick={() =>
                        change.mutate({
                          sandboxId: g.sandboxId,
                          pause: g.state === SandboxState.RUNNING,
                        })
                      }
                    >
                      {t(
                        g.state === SandboxState.RUNNING
                          ? "sandbox.pause"
                          : "sandbox.resume",
                      )}
                    </Button>
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <EmptyState title={t("sandboxes.empty.title")} />
        )}
      </SectionCard>
    </div>
  );
}
