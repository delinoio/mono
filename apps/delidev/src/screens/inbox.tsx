// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { Product as AccountsProduct } from "@delino/accounts-protos/v1/organization_pb";
import { SessionState } from "@delino/sandcrew-protos/v1/common_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import {
  Action as WorkflowAction,
  Kind as StepKind,
  Status as WorkflowStatus,
  WorkflowService,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useEffect, useMemo, useState } from "react";
import { pages } from "../api.ts";
import { useI18n } from "../i18n.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { LoadingList } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";
import { sessionStateTone, vendors } from "./session-labels.ts";

enum InboxFilter {
  All = "all",
  Permissions = "permissions",
  Approvals = "approvals",
  Invites = "invites",
  Alerts = "alerts",
}

type InboxItem =
  | {
      id: string;
      category: InboxFilter.Permissions;
      title: string;
      subtitle: string;
      product: "SandCrew";
      sessionId: string;
      state: SessionState;
    }
  | {
      id: string;
      category: InboxFilter.Approvals;
      title: string;
      subtitle: string;
      product: "SandFlow";
      workflowId: string;
      runId: string;
      stepId: string;
      prompt: string;
    }
  | {
      id: string;
      category: InboxFilter.Alerts;
      title: string;
      subtitle: string;
      product: "SandRun";
      requestId: string;
      state: RequestState;
      startAttempts: number;
    };

export function Inbox({
  organizationId,
  organizationName,
}: {
  organizationId: string;
  organizationName: string;
}) {
  const { t } = useI18n();
  const workspace = useWorkspace();
  const transport = useTransport();
  const orgTransport = workspace.orgTransport ?? transport;
  const queryClient = useQueryClient();

  const [filter, setFilter] = useState<InboxFilter>(InboxFilter.All);
  const [selectedId, setSelectedId] = useState<string>("");
  const [inviteCode, setInviteCode] = useState("");

  const sessionService = useMemo(
    () => createClient(SessionService, transport),
    [transport],
  );
  const workService = useMemo(
    () => createClient(WorkService, transport),
    [transport],
  );
  const workflowService = useMemo(
    () => createClient(WorkflowService, orgTransport),
    [orgTransport],
  );

  const hasSandCrew = workspace.hasProductAccess(AccountsProduct.SANDCREW);
  const hasSandFlow = workspace.hasProductAccess(AccountsProduct.SANDFLOW);
  const hasSandRun = workspace.hasProductAccess(AccountsProduct.SANDRUN);

  // 1. SandCrew sessions awaiting input or paused
  const waitingSessions = useQuery({
    queryKey: ["sessions", organizationId, true],
    enabled: hasSandCrew,
    refetchInterval: 10000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sessions: items, nextPageToken } =
          await sessionService.listSessions(
            {
              organizationId,
              pageToken,
              owner: { case: "ownedByCaller", value: true },
              states: [
                SessionState.WAITING_FOR_INPUT,
                SessionState.PAUSING,
                SessionState.PAUSED,
              ],
            },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  // 2. SandFlow runs awaiting human approval (best-effort)
  const pendingApprovals = useQuery({
    queryKey: ["inbox-sandflow-approvals", organizationId],
    enabled: hasSandFlow,
    refetchInterval: 15000,
    queryFn: async ({ signal }) => {
      try {
        const workflows = await pages(signal, async (pageToken) => {
          const { workflows: items, nextPageToken } =
            await workflowService.listWorkflows({ pageToken }, { signal });
          return { items, nextPageToken };
        });
        const found: Extract<InboxItem, { category: InboxFilter.Approvals }>[] =
          [];
        for (const wf of workflows) {
          let runs;
          try {
            runs = await pages(signal, async (pageToken) => {
              const { runs: items, nextPageToken } =
                await workflowService.listRuns(
                  { workflowId: wf.workflowId, pageToken },
                  { signal },
                );
              return { items, nextPageToken };
            });
          } catch (error) {
            if (signal.aborted) throw error;
            continue;
          }
          for (const run of runs) {
            if (
              run.status !== WorkflowStatus.WAITING &&
              run.status !== WorkflowStatus.PAUSED
            ) {
              continue;
            }
            let detail;
            try {
              detail = (
                await workflowService.getRun({ runId: run.runId }, { signal })
              ).run;
            } catch (error) {
              if (signal.aborted) throw error;
              continue;
            }
            const step = (detail?.steps ?? []).find(
              (s) =>
                s.kind === StepKind.APPROVAL &&
                (s.status === WorkflowStatus.WAITING ||
                  s.status === WorkflowStatus.PAUSED),
            );
            if (!step) continue;
            found.push({
              id: `approval:${run.runId}:${step.stepId}`,
              category: InboxFilter.Approvals,
              title: step.name || wf.name,
              subtitle: `SandFlow · ${wf.name}`,
              product: "SandFlow",
              workflowId: wf.workflowId,
              runId: run.runId,
              stepId: step.stepId,
              prompt: step.payloadJson || step.name,
            });
          }
        }
        return found;
      } catch (error) {
        if (signal.aborted) throw error;
        return [];
      }
    },
  });

  // 3. SandRun failed/expired/queued requests (best-effort)
  const runAlerts = useQuery({
    queryKey: ["inbox-sandrun-alerts", organizationId],
    enabled: hasSandRun,
    refetchInterval: 20000,
    queryFn: async ({ signal }) => {
      try {
        const { requests } = await workService.listRequests(
          {
            organizationId,
            pageToken: "",
            states: [RequestState.FAILED, RequestState.EXPIRED],
            includeEnded: true,
          },
          { signal },
        );
        return requests
          .filter(
            (r) =>
              r.state === RequestState.FAILED ||
              r.state === RequestState.EXPIRED,
          )
          .slice(0, 10)
          .map<Extract<InboxItem, { category: InboxFilter.Alerts }>>((r) => ({
            id: `alert:${r.requestId}`,
            category: InboxFilter.Alerts,
            title: r.githubJob
              ? `${r.githubJob.repositoryFullName} / ${r.githubJob.jobName}`
              : r.sourceKey || r.requestId,
            subtitle: `SandRun · ${r.requestId}`,
            product: "SandRun",
            requestId: r.requestId,
            state: r.state,
            startAttempts: r.startAttempts,
          }));
      } catch {
        return [];
      }
    },
  });

  const allItems = useMemo<InboxItem[]>(() => {
    const permissions: InboxItem[] = (waitingSessions.data ?? []).map((s) => ({
      id: `session:${s.sessionId}`,
      category: InboxFilter.Permissions,
      title: s.label || t("session.untitled"),
      subtitle: `SandCrew · ${vendors[s.vendor] ?? t("enum.unknown")}`,
      product: "SandCrew",
      sessionId: s.sessionId,
      state: s.state,
    }));
    return [
      ...permissions,
      ...(pendingApprovals.data ?? []),
      ...(runAlerts.data ?? []),
    ];
  }, [waitingSessions.data, pendingApprovals.data, runAlerts.data, t]);

  const counts = useMemo(
    () => ({
      all: allItems.length,
      permissions: allItems.filter(
        (i) => i.category === InboxFilter.Permissions,
      ).length,
      approvals: allItems.filter((i) => i.category === InboxFilter.Approvals)
        .length,
      alerts: allItems.filter((i) => i.category === InboxFilter.Alerts).length,
    }),
    [allItems],
  );

  const visibleItems = useMemo(() => {
    if (filter === InboxFilter.All) return allItems;
    return allItems.filter((i) => i.category === filter);
  }, [allItems, filter]);

  const selected =
    visibleItems.find((item) => item.id === selectedId) ?? visibleItems[0];

  const resumeSession = useMutation({
    mutationFn: (sessionId: string) =>
      sessionService.resumeSession({ organizationId, sessionId }),
    onSuccess: () => {
      toast.success(t("inbox.resumed"));
      void waitingSessions.refetch();
      void queryClient.invalidateQueries({ queryKey: ["inbox-badge"] });
    },
    onError: (error) => {
      toast.error(
        t(
          error instanceof ConnectError && error.code === Code.PermissionDenied
            ? "errors.permissionDenied"
            : "error.internal",
        ),
      );
    },
  });

  const intervene = useMutation({
    mutationFn: ({
      runId,
      stepId,
      approve,
    }: {
      runId: string;
      stepId: string;
      approve: boolean;
    }) =>
      workflowService.intervene({
        runId,
        stepId,
        action: approve ? WorkflowAction.APPROVE : WorkflowAction.REJECT,
      }),
    onSuccess: () => {
      toast.success(t("workflows.interventionSaved"));
      void pendingApprovals.refetch();
    },
    onError: (error) => {
      toast.error(
        t(
          error instanceof ConnectError && error.code === Code.PermissionDenied
            ? "errors.permissionDenied"
            : "error.internal",
        ),
      );
    },
  });

  const resetResume = resumeSession.reset;
  const resetIntervene = intervene.reset;
  const currentSelectedId = selected?.id;
  useEffect(() => {
    resetResume();
    resetIntervene();
  }, [currentSelectedId, resetResume, resetIntervene]);

  // Keyboard triage: J/K navigate, A approve, D deny, Enter open.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey
      ) {
        return;
      }
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable ||
          target.closest("[role='dialog'], [role='alertdialog']"))
      ) {
        return;
      }
      if (!visibleItems.length || !selected) return;
      const idx = visibleItems.findIndex((i) => i.id === selected.id);
      if (event.key === "j") {
        const next = visibleItems[(idx + 1) % visibleItems.length];
        if (next) setSelectedId(next.id);
      } else if (event.key === "k") {
        const prev =
          visibleItems[(idx - 1 + visibleItems.length) % visibleItems.length];
        if (prev) setSelectedId(prev.id);
      } else if (event.key === "Enter") {
        if (
          target?.closest(
            "button, a[href], summary, [role='button'], [role='link'], [role='menuitem'], [role='option'], [role='radio'], [role='tab'], [role='combobox']",
          )
        ) {
          return;
        }
        if (selected.category === InboxFilter.Permissions) {
          navigate(hrefOf("sessions", organizationId, selected.sessionId));
        } else if (selected.category === InboxFilter.Approvals) {
          navigate(hrefOf("workflows", selected.workflowId));
        } else {
          navigate(hrefOf("compute"));
        }
      } else if (
        event.key === "a" &&
        selected.category === InboxFilter.Approvals &&
        !intervene.isPending
      ) {
        intervene.mutate({
          runId: selected.runId,
          stepId: selected.stepId,
          approve: true,
        });
      } else if (
        event.key === "d" &&
        selected.category === InboxFilter.Approvals &&
        !intervene.isPending
      ) {
        intervene.mutate({
          runId: selected.runId,
          stepId: selected.stepId,
          approve: false,
        });
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [visibleItems, selected, organizationId, intervene]);

  const permissionsError =
    hasSandCrew && waitingSessions.isError ? waitingSessions.error : undefined;

  const isLoading =
    filter === InboxFilter.Permissions
      ? hasSandCrew && waitingSessions.isLoading
      : filter === InboxFilter.Approvals
        ? hasSandFlow && pendingApprovals.isLoading
        : filter === InboxFilter.Alerts
          ? hasSandRun && runAlerts.isLoading
          : visibleItems.length === 0 &&
            ((hasSandCrew && waitingSessions.isLoading) ||
              (hasSandFlow && pendingApprovals.isLoading) ||
              (hasSandRun && runAlerts.isLoading));

  const showPermissionsFailure =
    permissionsError !== undefined &&
    (filter === InboxFilter.Permissions || filter === InboxFilter.All);

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>DeliDev</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.inbox")}
        description={t("inbox.intro")}
        meta={
          counts.all > 0 ? (
            <Badge variant={BadgeVariant.Warning}>{counts.all}</Badge>
          ) : undefined
        }
      />

      <div className="tabs-toolbar">
        <SegmentedControl
          aria-label={t("inbox.filterLabel")}
          value={filter}
          onValueChange={(value) => {
            if (value) setFilter(value as InboxFilter);
          }}
        >
          <SegmentedControlItem value={InboxFilter.All}>
            {t("filter.all")} ({counts.all})
          </SegmentedControlItem>
          <SegmentedControlItem value={InboxFilter.Permissions}>
            {t("inbox.tab.permissions")} ({counts.permissions})
          </SegmentedControlItem>
          <SegmentedControlItem value={InboxFilter.Approvals}>
            {t("inbox.tab.approvals")} ({counts.approvals})
          </SegmentedControlItem>
          <SegmentedControlItem value={InboxFilter.Invites}>
            {t("inbox.tab.invites")}
          </SegmentedControlItem>
          <SegmentedControlItem value={InboxFilter.Alerts}>
            {t("inbox.tab.alerts")} ({counts.alerts})
          </SegmentedControlItem>
        </SegmentedControl>
      </div>

      {filter === InboxFilter.Invites ? (
        <section className="section">
          <h2 className="section-title">{t("inbox.acceptInviteTitle")}</h2>
          <p className="muted section-lead">{t("inbox.acceptInviteHelp")}</p>
          <form
            className="inline-form"
            onSubmit={(event) => {
              event.preventDefault();
              const raw = inviteCode.trim();
              if (!raw) return;
              const extracted = raw.includes("/invite/")
                ? raw.split("/invite/").at(-1)!.split(/[?#]/)[0]!
                : raw;
              void workspace
                .acceptInvitation(extracted)
                .then(() => {
                  setInviteCode("");
                  toast.success(t("inbox.inviteAccepted"));
                })
                .catch(() => toast.error(t("error.internal")));
            }}
          >
            <TextField
              label={t("inbox.inviteCodeLabel")}
              placeholder={t("inbox.inviteCodePlaceholder")}
              value={inviteCode}
              onValueChange={setInviteCode}
            />
            <Button
              type="submit"
              disabled={workspace.acceptingInvitation || !inviteCode.trim()}
            >
              {t("inbox.acceptInvite")}
            </Button>
          </form>
        </section>
      ) : filter === InboxFilter.Permissions && showPermissionsFailure ? (
        <Failure error={permissionsError} retry={waitingSessions.refetch} />
      ) : isLoading ? (
        <LoadingList rows={4} />
      ) : visibleItems.length === 0 ? (
        showPermissionsFailure ? (
          <Failure error={permissionsError} retry={waitingSessions.refetch} />
        ) : (
          <EmptyState title={t("inbox.empty")} />
        )
      ) : (
        <>
          {showPermissionsFailure ? (
            <Failure error={permissionsError} retry={waitingSessions.refetch} />
          ) : null}
          <div className="inbox-split">
            <ul className="inbox-queue" aria-label={t("nav.inbox")}>
              {visibleItems.map((item) => {
                const isSelected = selected?.id === item.id;
                return (
                  <li key={item.id}>
                    <button
                      type="button"
                      className={
                        isSelected
                          ? "inbox-card inbox-card-selected"
                          : "inbox-card"
                      }
                      aria-pressed={isSelected}
                      onClick={() => setSelectedId(item.id)}
                    >
                      <span className="inbox-card-head">
                        <span
                          className={
                            item.category === InboxFilter.Alerts
                              ? "inbox-dot inbox-dot-danger"
                              : "inbox-dot inbox-dot-warning"
                          }
                          aria-hidden="true"
                        />
                        <span className="inbox-card-title">{item.title}</span>
                      </span>
                      <span className="list-sub">{item.subtitle}</span>
                    </button>
                  </li>
                );
              })}
            </ul>

            {selected ? (
              <section className="inbox-detail section">
                <div className="inbox-detail-head">
                  <Badge
                    variant={
                      selected.category === InboxFilter.Alerts
                        ? BadgeVariant.DangerSubtle
                        : BadgeVariant.Warning
                    }
                  >
                    {selected.product}
                  </Badge>
                  <h2 className="section-title">{selected.title}</h2>
                  <p className="muted">{selected.subtitle}</p>
                </div>

                {selected.category === InboxFilter.Permissions ? (
                  <div className="inbox-detail-actions">
                    <Badge variant={sessionStateTone(selected.state)}>
                      {t(
                        selected.state === SessionState.PAUSED
                          ? "enum.sessionState.paused"
                          : "enum.sessionState.waitingForInput",
                      )}
                    </Badge>
                    {resumeSession.isError ? (
                      <Failure error={resumeSession.error} />
                    ) : null}
                    <div className="form-actions">
                      {selected.state === SessionState.PAUSED ? (
                        <Button
                          disabled={resumeSession.isPending}
                          onClick={() =>
                            resumeSession.mutate(selected.sessionId)
                          }
                        >
                          {t("sandbox.resume")}
                        </Button>
                      ) : null}
                      <Link
                        to={hrefOf(
                          "sessions",
                          organizationId,
                          selected.sessionId,
                        )}
                        className="dui-button"
                        data-variant="primary"
                        data-size="medium"
                      >
                        {t("inbox.openSession")} →
                      </Link>
                    </div>
                  </div>
                ) : selected.category === InboxFilter.Approvals ? (
                  <div className="inbox-detail-actions">
                    <pre className="code-block">{selected.prompt}</pre>
                    {intervene.isError ? (
                      <Failure error={intervene.error} />
                    ) : null}
                    <div className="form-actions">
                      <Button
                        disabled={intervene.isPending}
                        onClick={() =>
                          intervene.mutate({
                            runId: selected.runId,
                            stepId: selected.stepId,
                            approve: true,
                          })
                        }
                      >
                        {t("workflows.approve")} (A)
                      </Button>
                      <Button
                        variant={ButtonVariant.Danger}
                        disabled={intervene.isPending}
                        onClick={() =>
                          intervene.mutate({
                            runId: selected.runId,
                            stepId: selected.stepId,
                            approve: false,
                          })
                        }
                      >
                        {t("workflows.reject")} (D)
                      </Button>
                      <Link
                        to={hrefOf("workflows", selected.workflowId)}
                        className="dui-button"
                        data-variant="secondary"
                        data-size="medium"
                      >
                        {t("common.open")}
                      </Link>
                    </div>
                  </div>
                ) : (
                  <div className="inbox-detail-actions">
                    <Link
                      to={hrefOf("compute")}
                      className="dui-button"
                      data-variant="primary"
                      data-size="medium"
                    >
                      {t("inbox.inspectInCompute")} →
                    </Link>
                  </div>
                )}

                <div className="inbox-shortcuts muted">
                  <span>J / K {t("inbox.shortcut.navigate")}</span>
                  <span>·</span>
                  <span>A {t("workflows.approve")}</span>
                  <span>·</span>
                  <span>D {t("workflows.reject")}</span>
                  <span>·</span>
                  <span>Enter {t("common.open")}</span>
                </div>
              </section>
            ) : null}
          </div>
        </>
      )}
    </div>
  );
}
