// SPDX-License-Identifier: Apache-2.0
import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { ApiKeyService } from "@delino/sandrun-protos/v1/api_key_pb";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  ApiKeyState,
  GitHubInstallationState,
  GuestOs,
  NetworkMode,
  OwnSandLinkState,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type DevSession,
  DevSessionService,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { type Request, WorkService } from "@delino/sandrun-protos/v1/work_pb";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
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
import { PasswordInput } from "delino-ui/password-input";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { Tabs, TabsList, TabsPanel, TabsTab } from "delino-ui/tabs";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useMemo, useState } from "react";
import { formatTimestamp, openExternalUrl, pages } from "../api.ts";
import { auditActionMessageKey } from "../audit-action.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";

export enum ComputeTab {
  Requests = "requests",
  Runners = "runners",
  DevSessions = "dev-sessions",
  Profiles = "profiles",
  Integrations = "integrations",
  ApiKeys = "api-keys",
  Audit = "audit",
}

const requestStates: MessageKey[] = [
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

const workloadKinds: MessageKey[] = [
  "enum.unknown",
  "enum.workloadKind.githubJob",
  "enum.workloadKind.agentSession",
  "enum.workloadKind.devSession",
];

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

function runnerStateTone(state: RunnerState): BadgeVariant {
  if (state === RunnerState.BUSY) return BadgeVariant.Success;
  if (state === RunnerState.WAITING_FOR_WORK || state === RunnerState.WARM) {
    return BadgeVariant.AccentSubtle;
  }
  return BadgeVariant.Neutral;
}

function isTransitionalDevSessionState(state: RequestState): boolean {
  return (
    state === RequestState.QUEUED ||
    state === RequestState.STARTING ||
    state === RequestState.PAUSING ||
    state === RequestState.RESUME_QUEUED ||
    state === RequestState.RESUMING
  );
}

export function ComputeWorkspace({
  organizationId,
  organizationName,
  initialTab,
}: {
  organizationId: string;
  organizationName: string;
  initialTab?: string;
}) {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const queryClient = useQueryClient();

  const validTab = Object.values(ComputeTab).includes(initialTab as ComputeTab)
    ? (initialTab as ComputeTab)
    : ComputeTab.Requests;
  const [tab, setTab] = useState<ComputeTab>(validTab);
  const [kindFilter, setKindFilter] = useState<WorkloadKind | 0>(0);
  const [confirmCancel, setConfirmCancel] = useState<Request>();
  const [createProfileOpen, setCreateProfileOpen] = useState(false);
  const [createDevOpen, setCreateDevOpen] = useState(false);

  const workService = useMemo(
    () => createClient(WorkService, transport),
    [transport],
  );
  const profileService = useMemo(
    () => createClient(RunnerProfileService, transport),
    [transport],
  );
  const devService = useMemo(
    () => createClient(DevSessionService, transport),
    [transport],
  );
  const githubService = useMemo(
    () => createClient(GitHubService, transport),
    [transport],
  );
  const linkService = useMemo(
    () => createClient(OwnSandLinkService, transport),
    [transport],
  );
  const keyService = useMemo(
    () => createClient(ApiKeyService, transport),
    [transport],
  );
  const auditService = useMemo(
    () => createClient(AuditService, transport),
    [transport],
  );

  const requests = useInfiniteQuery({
    queryKey: ["runs", organizationId],
    refetchInterval: 15000,
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const { requests: items, nextPageToken } = await workService.listRequests(
        {
          organizationId,
          pageToken: pageParam,
          pageSize: 200,
          includeEnded: true,
        },
        { signal },
      );
      return { items, nextPageToken };
    },
    getNextPageParam: (page) => page.nextPageToken || undefined,
  });

  const runners = useQuery({
    queryKey: ["compute-runners", organizationId],
    queryFn: async ({ signal }) => {
      try {
        return await pages(signal, async (pageToken) => {
          const { runners: items, nextPageToken } =
            await workService.listRunners(
              { organizationId, pageToken },
              { signal },
            );
          return { items, nextPageToken };
        });
      } catch {
        return [];
      }
    },
  });

  const profiles = useQuery({
    queryKey: ["compute-profiles", organizationId],
    queryFn: async ({ signal }) => {
      try {
        return await pages(signal, async (pageToken) => {
          const { profiles: items, nextPageToken } =
            await profileService.listRunnerProfiles(
              { organizationId, pageToken },
              { signal },
            );
          return { items, nextPageToken };
        });
      } catch {
        return [];
      }
    },
  });

  const devSessions = useQuery<DevSession[]>({
    queryKey: ["compute-dev-sessions", organizationId],
    enabled: tab === ComputeTab.DevSessions,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { devSessions: items, nextPageToken } =
          await devService.listDevSessions(
            { organizationId, pageToken, includeEnded: false },
            { signal },
          );
        return { items, nextPageToken };
      }),
    refetchInterval: (query) =>
      (query.state.data ?? []).some((ds) =>
        isTransitionalDevSessionState(ds.state),
      )
        ? 3000
        : 15000,
  });

  const githubInstallations = useQuery({
    queryKey: ["compute-github", organizationId],
    queryFn: async ({ signal }) => {
      try {
        const { installations } = await githubService.listGitHubInstallations(
          { organizationId, pageSize: 50 },
          { signal },
        );
        return installations;
      } catch {
        return [];
      }
    },
  });

  const ownsandLink = useQuery({
    queryKey: ["compute-ownsand-link", organizationId],
    queryFn: async ({ signal }) => {
      try {
        const { link } = await linkService.getOwnSandLink(
          { organizationId },
          { signal },
        );
        return link ?? null;
      } catch {
        return null;
      }
    },
  });

  const apiKeys = useQuery({
    queryKey: ["compute-api-keys", organizationId],
    enabled: tab === ComputeTab.ApiKeys,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { apiKeys: items, nextPageToken } = await keyService.listApiKeys(
          { organizationId, pageToken },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });

  const auditEvents = useQuery({
    queryKey: ["compute-audit", organizationId],
    enabled: tab === ComputeTab.Audit,
    queryFn: async ({ signal }) => {
      const { events } = await auditService.listAuditEvents(
        { organizationId, pageSize: 50 },
        { signal },
      );
      return events;
    },
  });

  const cancelRequest = useMutation({
    mutationFn: (request: Request) =>
      workService.cancelRequest({
        organizationId,
        requestId: request.requestId,
        expectedStartAttempts: request.startAttempts,
      }),
    onSettled: () => {
      setConfirmCancel(undefined);
      void requests.refetch();
    },
  });

  const deleteRunner = useMutation({
    mutationFn: (runnerId: string) =>
      workService.deleteRunner({ organizationId, runnerId }),
    onSuccess: () => void runners.refetch(),
  });

  const deleteProfile = useMutation({
    mutationFn: (runnerProfileId: string) =>
      profileService.deleteRunnerProfile({ organizationId, runnerProfileId }),
    onSuccess: () => {
      toast.success(t("compute.profileDeleted"));
      void profiles.refetch();
    },
  });

  const devSessionAction = useMutation({
    mutationFn: async ({
      devSessionId,
      kind,
    }: {
      devSessionId: string;
      kind: "pause" | "resume" | "delete";
    }) => {
      if (kind === "pause") {
        await devService.pauseDevSession({ organizationId, devSessionId });
      } else if (kind === "resume") {
        await devService.resumeDevSession({ organizationId, devSessionId });
      } else {
        await devService.deleteDevSession({ organizationId, devSessionId });
      }
    },
    onSuccess: () => void devSessions.refetch(),
  });

  const connectGitHub = useMutation({
    mutationFn: async () => {
      const { url } = await githubService.createGitHubInstallUrl({
        organizationId,
      });
      if (url) await openExternalUrl(url);
    },
    onError: () => toast.error(t("error.internal")),
  });

  const unlinkGitHub = useMutation({
    mutationFn: (installationId: string) =>
      githubService.unlinkGitHubInstallation({
        organizationId,
        installationId,
      }),
    onSuccess: () => void githubInstallations.refetch(),
  });

  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );

  const requestItems = useMemo(() => {
    const byId = new Map<string, Request>();
    for (const page of requests.data?.pages ?? []) {
      for (const request of page.items) byId.set(request.requestId, request);
    }
    return [...byId.values()];
  }, [requests.data]);

  const summary = useMemo(() => {
    let queued = 0;
    let running = 0;
    let failed = 0;
    for (const r of requestItems) {
      if (
        r.state === RequestState.QUEUED ||
        r.state === RequestState.RESUME_QUEUED
      )
        queued++;
      else if (
        r.state === RequestState.RUNNING ||
        r.state === RequestState.STARTING ||
        r.state === RequestState.PAUSING ||
        r.state === RequestState.RESUMING
      )
        running++;
      else if (
        r.state === RequestState.FAILED ||
        r.state === RequestState.EXPIRED
      )
        failed++;
    }
    return { queued, running, failed, runners: (runners.data ?? []).length };
  }, [requestItems, runners.data]);
  const partialRequests = requests.hasNextPage || requests.isFetchNextPageError;

  const filteredRequests = useMemo(() => {
    const list = requestItems;
    if (kindFilter === 0) return list;
    return list.filter((r) => r.kind === kindFilter);
  }, [requestItems, kindFilter]);

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>SandRun</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.compute")}
        description={t("signIn.tagline")}
        meta={<Badge variant={BadgeVariant.Neutral}>SandRun</Badge>}
        action={
          <div className="header-action-row">
            <Button onClick={() => setCreateDevOpen(true)}>
              + {t("compute.newDevSession")}
            </Button>
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => setCreateProfileOpen(true)}
            >
              + {t("compute.newProfile")}
            </Button>
          </div>
        }
      />

      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value) setTab(value as ComputeTab);
        }}
      >
        <TabsList aria-label={t("nav.compute")}>
          <TabsTab value={ComputeTab.Requests}>
            {t("compute.tab.requests")}
          </TabsTab>
          <TabsTab value={ComputeTab.Runners}>
            {t("compute.tab.runners")} ({(runners.data ?? []).length})
          </TabsTab>
          <TabsTab value={ComputeTab.DevSessions}>
            {t("compute.tab.devSessions")}
          </TabsTab>
          <TabsTab value={ComputeTab.Profiles}>
            {t("compute.tab.profiles")} ({(profiles.data ?? []).length})
          </TabsTab>
          <TabsTab value={ComputeTab.Integrations}>
            {t("compute.tab.integrations")}
          </TabsTab>
          <TabsTab value={ComputeTab.ApiKeys}>
            {t("compute.tab.apiKeys")}
          </TabsTab>
          <TabsTab value={ComputeTab.Audit}>{t("compute.tab.audit")}</TabsTab>
        </TabsList>

        <TabsPanel value={ComputeTab.Requests}>
          <div className="section-stack">
            <StatGrid className="kpi-grid">
              <StatCard
                label={t("requests.kpi.queued")}
                value={`${formatNumber(summary.queued)}${partialRequests ? "+" : ""}`}
                tone={summary.queued > 0 ? StatTone.Warning : StatTone.Default}
              />
              <StatCard
                label={t("requests.kpi.running")}
                value={`${formatNumber(summary.running)}${partialRequests ? "+" : ""}`}
                tone={summary.running > 0 ? StatTone.Success : StatTone.Default}
              />
              <StatCard
                label={t("compute.tab.runners")}
                value={formatNumber(summary.runners)}
                tone={summary.runners > 0 ? StatTone.Accent : StatTone.Default}
              />
              <StatCard
                label={t("requests.kpi.failed")}
                value={`${formatNumber(summary.failed)}${partialRequests ? "+" : ""}`}
                tone={summary.failed > 0 ? StatTone.Danger : StatTone.Default}
              />
            </StatGrid>

            <div className="split-60-40">
              <SectionCard
                title={t("compute.workRequests")}
                count={`${formatNumber(filteredRequests.length)}${partialRequests ? "+" : ""}`}
                action={
                  <div className="filter-chip-row">
                    {(
                      [
                        [0, t("filter.all")],
                        [
                          WorkloadKind.GITHUB_JOB,
                          t("enum.workloadKind.githubJob"),
                        ],
                        [
                          WorkloadKind.AGENT_SESSION,
                          t("enum.workloadKind.agentSession"),
                        ],
                        [
                          WorkloadKind.DEV_SESSION,
                          t("enum.workloadKind.devSession"),
                        ],
                      ] as const
                    ).map(([kind, label]) => (
                      <button
                        key={kind}
                        type="button"
                        className={
                          kindFilter === kind
                            ? "filter-chip filter-chip-active"
                            : "filter-chip"
                        }
                        onClick={() => setKindFilter(kind)}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                }
              >
                {requests.isError && !requests.data ? (
                  <Failure error={requests.error} retry={requests.refetch} />
                ) : !requests.data ? (
                  <LoadingList rows={4} />
                ) : (
                  <>
                    {filteredRequests.length === 0 ? (
                      <EmptyState title={t("requests.empty.title")} />
                    ) : (
                      <ul className="list" aria-label={t("nav.runs")}>
                        {filteredRequests.map((run) => (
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
                                {t(workloadKinds[run.kind] ?? "enum.unknown")}
                              </span>
                            </div>
                            <div className="list-end">
                              <Badge variant={requestStateTone(run.state)}>
                                {t(requestStates[run.state] ?? "enum.unknown")}
                              </Badge>
                              {run.state === RequestState.QUEUED ? (
                                <Button
                                  variant={ButtonVariant.Secondary}
                                  size={ButtonSize.Small}
                                  disabled={cancelRequest.isPending}
                                  onClick={() => setConfirmCancel(run)}
                                >
                                  {t("requests.cancelDialog.confirm")}
                                </Button>
                              ) : null}
                            </div>
                          </li>
                        ))}
                      </ul>
                    )}
                    {requests.isFetchNextPageError ? (
                      <Failure
                        error={requests.error}
                        retry={() => void requests.fetchNextPage()}
                      />
                    ) : null}
                    {requests.hasNextPage ? (
                      <Button
                        variant={ButtonVariant.Secondary}
                        disabled={requests.isFetchingNextPage}
                        onClick={() => void requests.fetchNextPage()}
                      >
                        {requests.isFetchingNextPage
                          ? t("common.loading")
                          : t("common.loadMore")}
                      </Button>
                    ) : null}
                  </>
                )}
              </SectionCard>

              <div className="section-stack">
                <SectionCard
                  title={t("compute.integrationsHealth")}
                  action={
                    <Button
                      size={ButtonSize.Small}
                      variant={ButtonVariant.Secondary}
                      onClick={() => setTab(ComputeTab.Integrations)}
                    >
                      {t("common.manage")}
                    </Button>
                  }
                >
                  <ul className="list">
                    <li className="list-row">
                      <div className="list-main">
                        <span className="list-title">GitHub App</span>
                        <span className="list-sub">
                          {(githubInstallations.data ?? []).length > 0
                            ? (githubInstallations.data ?? [])
                                .map((i) => i.githubAccountLogin)
                                .join(", ")
                            : t("compute.notConnected")}
                        </span>
                      </div>
                      <Badge
                        variant={
                          (githubInstallations.data ?? []).length > 0
                            ? BadgeVariant.Success
                            : BadgeVariant.Neutral
                        }
                      >
                        {(githubInstallations.data ?? []).length > 0
                          ? t("compute.connected")
                          : t("compute.notConnected")}
                      </Badge>
                    </li>
                    <li className="list-row">
                      <div className="list-main">
                        <span className="list-title">OwnSand Link</span>
                        <span className="list-sub">
                          {ownsandLink.data?.ownsandOrganizationId ||
                            t("compute.notConnected")}
                        </span>
                      </div>
                      <Badge
                        variant={
                          ownsandLink.data?.state === OwnSandLinkState.ACTIVE
                            ? BadgeVariant.Success
                            : BadgeVariant.Neutral
                        }
                      >
                        {ownsandLink.data?.state === OwnSandLinkState.ACTIVE
                          ? t("compute.connected")
                          : t("compute.notConnected")}
                      </Badge>
                    </li>
                  </ul>
                </SectionCard>

                <SectionCard
                  title={t("compute.tab.profiles")}
                  count={(profiles.data ?? []).length}
                >
                  {(profiles.data ?? []).length === 0 ? (
                    <EmptyState title={t("newSession.noProfile.title")} />
                  ) : (
                    <ul className="list">
                      {(profiles.data ?? []).slice(0, 5).map((p) => (
                        <li key={p.runnerProfileId} className="list-row">
                          <div className="list-main">
                            <span className="list-title">{p.name}</span>
                            <span className="list-sub">
                              {guestOsNames[p.guestOs] ?? t("enum.unknown")} ·{" "}
                              {p.resources?.vcpuCount ?? 0} vCPU ·{" "}
                              {Math.round(
                                Number(p.resources?.memoryMib ?? 0n) / 1024,
                              )}{" "}
                              GiB
                            </span>
                          </div>
                          <Badge variant={BadgeVariant.Neutral}>
                            {t(workloadKinds[p.workloadKind] ?? "enum.unknown")}
                          </Badge>
                        </li>
                      ))}
                    </ul>
                  )}
                </SectionCard>
              </div>
            </div>
          </div>
        </TabsPanel>

        <TabsPanel value={ComputeTab.Runners}>
          <SectionCard
            title={t("compute.tab.runners")}
            count={(runners.data ?? []).length}
          >
            {(runners.data ?? []).length === 0 ? (
              <EmptyState title={t("compute.noRunners")} />
            ) : (
              <ul className="list">
                {(runners.data ?? []).map((runner) => (
                  <li key={runner.runnerId} className="list-row">
                    <div className="list-main">
                      <span className="list-title mono">{runner.runnerId}</span>
                      <span className="list-sub">
                        {runner.ownsandDeviceId || runner.runnerProfileId}
                      </span>
                    </div>
                    <div className="list-end">
                      <Badge variant={runnerStateTone(runner.state)}>
                        {RunnerState[runner.state] ?? t("enum.unknown")}
                      </Badge>
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        disabled={deleteRunner.isPending}
                        onClick={() => deleteRunner.mutate(runner.runnerId)}
                      >
                        {t("common.delete")}
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>

        <TabsPanel value={ComputeTab.DevSessions}>
          <SectionCard
            title={t("compute.tab.devSessions")}
            count={devSessions.data?.length}
            action={
              <Button
                size={ButtonSize.Small}
                onClick={() => setCreateDevOpen(true)}
              >
                + {t("compute.newDevSession")}
              </Button>
            }
          >
            {devSessions.isError ? (
              <Failure error={devSessions.error} retry={devSessions.refetch} />
            ) : !devSessions.data ? (
              <LoadingList rows={3} />
            ) : devSessions.data.length === 0 ? (
              <EmptyState title={t("compute.noDevSessions")} />
            ) : (
              <ul className="list">
                {devSessions.data.map((ds) => (
                  <li key={ds.devSessionId} className="list-row">
                    <div className="list-main">
                      <span className="list-title">
                        {ds.label || ds.devSessionId}
                      </span>
                      <span className="list-sub">
                        {ds.runnerProfileName || ds.runnerProfileId} ·{" "}
                        {guestOsNames[ds.guestOs] ?? t("enum.unknown")} ·{" "}
                        <code className="mono">{ds.workspacePath}</code>
                      </span>
                    </div>
                    <div className="list-end">
                      <Badge variant={requestStateTone(ds.state)}>
                        {t(requestStates[ds.state] ?? "enum.unknown")}
                      </Badge>
                      {ds.state === RequestState.RUNNING ? (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Secondary}
                          onClick={() =>
                            devSessionAction.mutate({
                              devSessionId: ds.devSessionId,
                              kind: "pause",
                            })
                          }
                        >
                          {t("sandbox.pause")}
                        </Button>
                      ) : ds.state === RequestState.PAUSED ? (
                        <Button
                          size={ButtonSize.Small}
                          onClick={() =>
                            devSessionAction.mutate({
                              devSessionId: ds.devSessionId,
                              kind: "resume",
                            })
                          }
                        >
                          {t("sandbox.resume")}
                        </Button>
                      ) : null}
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        onClick={() =>
                          devSessionAction.mutate({
                            devSessionId: ds.devSessionId,
                            kind: "delete",
                          })
                        }
                      >
                        {t("common.delete")}
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>

        <TabsPanel value={ComputeTab.Profiles}>
          <SectionCard
            title={t("compute.tab.profiles")}
            count={(profiles.data ?? []).length}
            action={
              <Button
                size={ButtonSize.Small}
                onClick={() => setCreateProfileOpen(true)}
              >
                + {t("compute.newProfile")}
              </Button>
            }
          >
            {(profiles.data ?? []).length === 0 ? (
              <EmptyState title={t("newSession.noProfile.title")} />
            ) : (
              <ul className="list">
                {(profiles.data ?? []).map((p) => (
                  <li key={p.runnerProfileId} className="list-row">
                    <div className="list-main">
                      <span className="list-title">{p.name}</span>
                      <span className="list-sub">
                        {t(workloadKinds[p.workloadKind] ?? "enum.unknown")} ·{" "}
                        {guestOsNames[p.guestOs] ?? t("enum.unknown")} ·{" "}
                        {p.resources?.vcpuCount ?? 0} vCPU ·{" "}
                        {Math.round(
                          Number(p.resources?.memoryMib ?? 0n) / 1024,
                        )}{" "}
                        GiB RAM · {p.resources?.diskGib ?? 0} GiB
                      </span>
                    </div>
                    <div className="list-end">
                      {p.githubLabel ? (
                        <Badge variant={BadgeVariant.AccentSubtle}>
                          {p.githubLabel}
                        </Badge>
                      ) : null}
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        disabled={deleteProfile.isPending}
                        onClick={() => deleteProfile.mutate(p.runnerProfileId)}
                      >
                        {t("common.delete")}
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>

        <TabsPanel value={ComputeTab.Integrations}>
          <div className="two-col-grid">
            <SectionCard
              title="GitHub App"
              count={(githubInstallations.data ?? []).length}
              action={
                <Button
                  size={ButtonSize.Small}
                  disabled={connectGitHub.isPending}
                  onClick={() => connectGitHub.mutate()}
                >
                  + {t("compute.installGitHub")}
                </Button>
              }
            >
              {(githubInstallations.data ?? []).length === 0 ? (
                <EmptyState title={t("compute.noGitHub")} />
              ) : (
                <ul className="list">
                  {(githubInstallations.data ?? []).map((inst) => (
                    <li key={inst.installationId} className="list-row">
                      <div className="list-main">
                        <span className="list-title">
                          {inst.githubAccountLogin}
                        </span>
                        <span className="list-sub">
                          {inst.runnerGroupName ||
                            String(inst.githubInstallationId)}
                        </span>
                      </div>
                      <div className="list-end">
                        <Badge
                          variant={
                            inst.state === GitHubInstallationState.ACTIVE
                              ? BadgeVariant.Success
                              : BadgeVariant.Warning
                          }
                        >
                          {GitHubInstallationState[inst.state] ??
                            t("enum.unknown")}
                        </Badge>
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          onClick={() =>
                            unlinkGitHub.mutate(inst.installationId)
                          }
                        >
                          {t("common.remove")}
                        </Button>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>

            <OwnSandLinkCard
              key={organizationId}
              organizationId={organizationId}
              currentLink={ownsandLink.data ?? null}
              isLoading={ownsandLink.isPending}
              onChanged={() =>
                void queryClient.invalidateQueries({
                  queryKey: ["compute-ownsand-link", organizationId],
                })
              }
            />
          </div>
        </TabsPanel>

        <TabsPanel value={ComputeTab.ApiKeys}>
          <SandRunApiKeysSection
            key={organizationId}
            organizationId={organizationId}
            keys={apiKeys.data}
            isError={apiKeys.isError}
            error={apiKeys.error}
            refetch={apiKeys.refetch}
            keyService={keyService}
          />
        </TabsPanel>

        <TabsPanel value={ComputeTab.Audit}>
          <SectionCard
            title={t("compute.tab.audit")}
            count={auditEvents.data?.length}
          >
            {auditEvents.isError ? (
              <Failure error={auditEvents.error} retry={auditEvents.refetch} />
            ) : !auditEvents.data ? (
              <LoadingList rows={4} />
            ) : auditEvents.data.length === 0 ? (
              <EmptyState title={t("compute.noAudit")} />
            ) : (
              <ul className="list">
                {auditEvents.data.map((ev) => (
                  <li key={ev.auditEventId} className="list-row">
                    <div className="list-main">
                      <span className="list-title mono">
                        {t(auditActionMessageKey(ev.action))}
                      </span>
                      <span className="list-sub">
                        {ev.actorUserId || "system"} · {ev.targetId}
                      </span>
                    </div>
                    <span className="muted">
                      {formatTimestamp(ev.createTime, lang)}
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>
      </Tabs>

      <AlertDialog
        open={confirmCancel !== undefined}
        onOpenChange={(open) => {
          if (!open && !cancelRequest.isPending) setConfirmCancel(undefined);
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
              disabled={cancelRequest.isPending}
            >
              {t("common.back")}
            </AlertDialogClose>
            <Button
              variant={ButtonVariant.Danger}
              disabled={cancelRequest.isPending}
              onClick={() => {
                if (confirmCancel) cancelRequest.mutate(confirmCancel);
              }}
            >
              {t("requests.cancelDialog.confirm")}
            </Button>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>

      <CreateProfileDialog
        open={createProfileOpen}
        onOpenChange={setCreateProfileOpen}
        organizationId={organizationId}
        profileService={profileService}
        onCreated={() => void profiles.refetch()}
      />

      <CreateDevSessionDialog
        open={createDevOpen}
        onOpenChange={setCreateDevOpen}
        organizationId={organizationId}
        profiles={(profiles.data ?? []).filter(
          (p) => p.workloadKind === WorkloadKind.DEV_SESSION,
        )}
        devService={devService}
        onCreated={() => {
          setTab(ComputeTab.DevSessions);
          void devSessions.refetch();
        }}
      />
    </div>
  );
}

function OwnSandLinkCard({
  organizationId,
  currentLink,
  isLoading,
  onChanged,
}: {
  organizationId: string;
  currentLink: {
    ownsandLinkId: string;
    ownsandOrganizationId: string;
    state: OwnSandLinkState;
    credentialSet: boolean;
  } | null;
  isLoading: boolean;
  onChanged: () => void;
}) {
  const { t } = useI18n();
  const transport = useTransport();
  const linkService = useMemo(
    () => createClient(OwnSandLinkService, transport),
    [transport],
  );
  // In shared-directory mode, SandRun provisions the same-organization link
  // automatically without a stored API key (credentialSet === false) and
  // rejects manual SetOwnSandLink / RemoveOwnSandLink calls.
  const isManaged = currentLink !== null && !currentLink.credentialSet;
  const [ownsandOrgId, setOwnsandOrgId] = useState(
    currentLink?.ownsandOrganizationId ?? organizationId,
  );
  const [apiKey, setApiKey] = useState("");

  const save = useMutation({
    mutationFn: () =>
      linkService.setOwnSandLink({
        organizationId,
        ownsandOrganizationId: ownsandOrgId.trim(),
        ownsandApiKey: apiKey.trim(),
      }),
    onSuccess: () => {
      setApiKey("");
      toast.success(t("compute.linkSaved"));
      onChanged();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const remove = useMutation({
    mutationFn: () =>
      linkService.removeOwnSandLink({
        organizationId,
        expectedOwnsandLinkId: currentLink?.ownsandLinkId,
      }),
    onSuccess: () => {
      toast.success(t("compute.linkRemoved"));
      onChanged();
    },
  });

  if (isLoading) {
    return (
      <SectionCard title="OwnSand Link">
        <LoadingList rows={2} />
      </SectionCard>
    );
  }

  if (isManaged) {
    return (
      <SectionCard
        title="OwnSand Link"
        action={
          <Badge
            variant={
              currentLink.state === OwnSandLinkState.ACTIVE
                ? BadgeVariant.Success
                : BadgeVariant.Warning
            }
          >
            {currentLink.state === OwnSandLinkState.ACTIVE
              ? t("compute.connected")
              : t("compute.notConnected")}
          </Badge>
        }
      >
        <div className="section-stack">
          <div className="inspector-kv">
            <span className="muted">{t("compute.ownsandOrgId")}</span>
            <span className="mono">{currentLink.ownsandOrganizationId}</span>
          </div>
          <p className="muted">{t("compute.ownsandManaged")}</p>
        </div>
      </SectionCard>
    );
  }

  return (
    <SectionCard title="OwnSand Link">
      <form
        className="form"
        onSubmit={(event) => {
          event.preventDefault();
          if (ownsandOrgId.trim() && apiKey.trim()) save.mutate();
        }}
      >
        <TextField
          label={t("compute.ownsandOrgId")}
          value={ownsandOrgId}
          onValueChange={setOwnsandOrgId}
          required
        />
        <PasswordInput
          label={t("compute.ownsandApiKey")}
          value={apiKey}
          onValueChange={setApiKey}
          placeholder="osk_..."
          required
        />
        <div className="form-actions">
          {currentLink ? (
            <Button
              type="button"
              variant={ButtonVariant.Danger}
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
            >
              {t("common.remove")}
            </Button>
          ) : null}
          <Button
            type="submit"
            disabled={save.isPending || !ownsandOrgId.trim() || !apiKey.trim()}
          >
            {t("common.save")}
          </Button>
        </div>
      </form>
    </SectionCard>
  );
}

function SandRunApiKeysSection({
  organizationId,
  keys,
  isError,
  error,
  refetch,
  keyService,
}: {
  organizationId: string;
  keys:
    | {
        apiKeyId: string;
        name: string;
        displayPrefix: string;
        state: ApiKeyState;
      }[]
    | undefined;
  isError: boolean;
  error: unknown;
  refetch: () => unknown;
  keyService: ReturnType<typeof createClient<typeof ApiKeyService>>;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");
  const [createdSecret, setCreatedSecret] = useState<{
    organizationId: string;
    value: string;
  }>();
  const secret =
    createdSecret?.organizationId === organizationId ? createdSecret.value : "";

  const create = useMutation({
    mutationFn: async () => {
      const targetOrgId = organizationId;
      const res = await keyService.createApiKey({
        organizationId: targetOrgId,
        name: name.trim(),
      });
      return { organizationId: targetOrgId, secret: res.secret };
    },
    onSuccess: (res) => {
      setName("");
      setCreatedSecret({
        organizationId: res.organizationId,
        value: res.secret,
      });
      void refetch();
    },
  });

  const revoke = useMutation({
    mutationFn: (apiKeyId: string) =>
      keyService.revokeApiKey({ organizationId, apiKeyId }),
    onSuccess: () => void refetch(),
  });

  return (
    <SectionCard title={t("compute.tab.apiKeys")} count={keys?.length}>
      <form
        className="inline-form"
        onSubmit={(event) => {
          event.preventDefault();
          if (name.trim()) create.mutate();
        }}
      >
        <TextField
          label={t("apiKeys.name")}
          value={name}
          onValueChange={setName}
        />
        <Button type="submit" disabled={create.isPending || !name.trim()}>
          + {t("common.create")}
        </Button>
      </form>
      {secret ? (
        <div className="callout">
          <code className="mono">{secret}</code>
          <Button
            size={ButtonSize.Small}
            variant={ButtonVariant.Secondary}
            onClick={() => {
              void navigator.clipboard?.writeText(secret);
              toast.success(t("common.copied"));
            }}
          >
            {t("common.copy")}
          </Button>
        </div>
      ) : null}
      {isError ? (
        <Failure error={error} retry={refetch} />
      ) : !keys ? (
        <LoadingList rows={2} />
      ) : keys.length === 0 ? (
        <EmptyState title={t("apiKeys.empty")} />
      ) : (
        <ul className="list">
          {keys.map((key) => (
            <li key={key.apiKeyId} className="list-row">
              <div className="list-main">
                <span className="list-title">{key.name}</span>
                <span className="list-sub mono">{key.displayPrefix}…</span>
              </div>
              <div className="list-end">
                <Badge
                  variant={
                    key.state === ApiKeyState.ACTIVE
                      ? BadgeVariant.Success
                      : BadgeVariant.Neutral
                  }
                >
                  {ApiKeyState[key.state] ?? t("enum.unknown")}
                </Badge>
                {key.state === ApiKeyState.ACTIVE ? (
                  <Button
                    size={ButtonSize.Small}
                    variant={ButtonVariant.Danger}
                    onClick={() => revoke.mutate(key.apiKeyId)}
                  >
                    {t("common.revoke")}
                  </Button>
                ) : null}
              </div>
            </li>
          ))}
        </ul>
      )}
    </SectionCard>
  );
}

function CreateProfileDialog({
  open,
  onOpenChange,
  organizationId,
  profileService,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  organizationId: string;
  profileService: ReturnType<typeof createClient<typeof RunnerProfileService>>;
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");
  const [kind, setKind] = useState(WorkloadKind.DEV_SESSION);
  const [guestOs, setGuestOs] = useState(GuestOs.LINUX);
  const [vcpu, setVcpu] = useState<number | null>(4);
  const [memoryGib, setMemoryGib] = useState<number | null>(8);
  const [diskGib, setDiskGib] = useState<number | null>(40);
  const [workspacePath, setWorkspacePath] = useState("/workspace");
  const [maxTtlHours, setMaxTtlHours] = useState<number | null>(6);
  const validMaxTtl =
    kind !== WorkloadKind.GITHUB_JOB ||
    (maxTtlHours !== null &&
      Number.isInteger(maxTtlHours) &&
      maxTtlHours >= 1 &&
      maxTtlHours <= 168);

  const create = useMutation({
    mutationFn: () =>
      profileService.createRunnerProfile({
        organizationId,
        profile: {
          name: name.trim(),
          workloadKind: kind,
          guestOs,
          source: { case: "baseImage", value: guestOs },
          workspacePath:
            kind === WorkloadKind.DEV_SESSION ? workspacePath.trim() : "",
          resources: {
            vcpuCount: vcpu ?? 4,
            memoryMib: BigInt((memoryGib ?? 8) * 1024),
            diskGib: BigInt(diskGib ?? 40),
          },
          networkMode: NetworkMode.OUTBOUND,
          idleTtl: durationFromMs(30 * 60_000),
          maxTtl:
            kind === WorkloadKind.GITHUB_JOB
              ? durationFromMs((maxTtlHours ?? 6) * 3600_000)
              : undefined,
          maxQueueWait: durationFromMs(15 * 60_000),
        },
      }),
    onSuccess: () => {
      setName("");
      onOpenChange(false);
      toast.success(t("compute.profileCreated"));
      onCreated();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("compute.newProfile")}</DialogTitle>
        <DialogDescription>{t("compute.newProfileHelp")}</DialogDescription>
        <form
          className="form"
          onSubmit={(event) => {
            event.preventDefault();
            if (name.trim() && validMaxTtl) create.mutate();
          }}
        >
          <TextField
            label={t("compute.profileName")}
            value={name}
            onValueChange={setName}
            placeholder="linux-arm64-dev"
            required
            autoFocus
          />
          <div className="field-row">
            <Select
              label={t("compute.workloadKind")}
              value={String(kind)}
              onValueChange={(v) => {
                if (v) setKind(Number(v));
              }}
            >
              <SelectOption value={String(WorkloadKind.DEV_SESSION)}>
                {t("enum.workloadKind.devSession")}
              </SelectOption>
              <SelectOption value={String(WorkloadKind.GITHUB_JOB)}>
                {t("enum.workloadKind.githubJob")}
              </SelectOption>
            </Select>
            {/* Workaround: sandrun-api rejects WINDOWS runner profiles because
                OwnSand Windows guests require NONE networking while SandRun
                requires OUTBOUND. Scope: runner profile creation in Compute.
                Remove once OwnSand supports OUTBOUND on Windows and
                sandrun-api enables Windows runner profiles. */}
            <Select
              label={t("environments.guestOs")}
              value={String(guestOs)}
              onValueChange={(v) => {
                if (v) setGuestOs(Number(v));
              }}
            >
              <SelectOption value={String(GuestOs.LINUX)}>Linux</SelectOption>
              <SelectOption value={String(GuestOs.MACOS)}>macOS</SelectOption>
            </Select>
          </div>
          {kind === WorkloadKind.DEV_SESSION ? (
            <TextField
              label={t("compute.workspacePath")}
              value={workspacePath}
              onValueChange={setWorkspacePath}
              required
            />
          ) : (
            <NumberInput
              label="Max TTL (h)"
              value={maxTtlHours}
              onValueChange={setMaxTtlHours}
              min={1}
              max={168}
            />
          )}
          <div className="field-row">
            <NumberInput
              label="vCPU"
              value={vcpu}
              onValueChange={setVcpu}
              min={1}
              max={64}
            />
            <NumberInput
              label="RAM (GiB)"
              value={memoryGib}
              onValueChange={setMemoryGib}
              min={1}
              max={256}
            />
            <NumberInput
              label="Disk (GiB)"
              value={diskGib}
              onValueChange={setDiskGib}
              min={10}
              max={1000}
            />
          </div>
          <DialogActions>
            <DialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </DialogClose>
            <Button
              type="submit"
              disabled={create.isPending || !name.trim() || !validMaxTtl}
            >
              {t("common.create")}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function CreateDevSessionDialog({
  open,
  onOpenChange,
  organizationId,
  profiles,
  devService,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  organizationId: string;
  profiles: { runnerProfileId: string; name: string }[];
  devService: ReturnType<typeof createClient<typeof DevSessionService>>;
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const [profileId, setProfileId] = useState("");
  const [label, setLabel] = useState("");
  const selectedProfile = profileId || profiles[0]?.runnerProfileId || "";

  const create = useMutation({
    mutationFn: () =>
      devService.createDevSession({
        organizationId,
        runnerProfileId: selectedProfile,
        label: label.trim(),
      }),
    onSuccess: () => {
      setLabel("");
      onOpenChange(false);
      toast.success(t("compute.devSessionCreated"));
      onCreated();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("compute.newDevSession")}</DialogTitle>
        <DialogDescription>{t("compute.newDevSessionHelp")}</DialogDescription>
        <form
          className="form"
          onSubmit={(event) => {
            event.preventDefault();
            if (selectedProfile) create.mutate();
          }}
        >
          <Select
            label={t("newSession.runnerProfile")}
            value={selectedProfile}
            onValueChange={(v) => setProfileId(v ?? "")}
          >
            {profiles.map((p) => (
              <SelectOption
                key={p.runnerProfileId}
                value={p.runnerProfileId}
                label={p.name}
              >
                {p.name}
              </SelectOption>
            ))}
          </Select>
          <TextField
            label={t("compute.devSessionLabel")}
            value={label}
            onValueChange={setLabel}
            placeholder="dev-shell"
          />
          <DialogActions>
            <DialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </DialogClose>
            <Button
              type="submit"
              disabled={create.isPending || !selectedProfile}
            >
              {t("common.create")}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}
