// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { createClient } from "@connectrpc/connect";
import {
  Action as WorkflowAction,
  Kind as StepKind,
  Mode,
  Status,
  Vendor,
  type Workflow,
  WorkflowSchema,
  WorkflowService,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { EmptyState } from "delino-ui/empty-state";
import { NumberInput } from "delino-ui/number-input";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { Tabs, TabsList, TabsPanel, TabsTab } from "delino-ui/tabs";
import { TextField } from "delino-ui/text-field";
import { Textarea } from "delino-ui/textarea";
import { toast } from "delino-ui/toast";
import { useMemo, useState } from "react";
import { formatTimestamp, pages, useRequestIds } from "../api.ts";
import { useI18n } from "../i18n.ts";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";

enum WorkflowTab {
  Runs = "runs",
  Editor = "editor",
  Memory = "memory",
}

const SAMPLE_TS = `export default async function workflow(input: unknown) {
  const report = await command("Build & Test", ["pnpm", "check:changed"]);
  const approved = await approval("Deploy to staging", "Promote this build?");
  if (!approved) return report;
  return await agent("Summarize", "Write release notes for: " + JSON.stringify(report));
}`;

function statusTone(status: Status): BadgeVariant {
  if (status === Status.SUCCEEDED) return BadgeVariant.Success;
  if (status === Status.WAITING || status === Status.PAUSED) {
    return BadgeVariant.Warning;
  }
  if (status === Status.RUNNING) return BadgeVariant.AccentSubtle;
  return BadgeVariant.Neutral;
}

export function WorkflowsWorkspace({
  organizationId,
  organizationName,
  initialWorkflowId,
}: {
  organizationId: string;
  organizationName: string;
  initialWorkflowId?: string;
}) {
  const { t, lang } = useI18n();
  const workspace = useWorkspace();
  const transport = workspace.orgTransport ?? workspace.transport;

  const service = useMemo(
    () => (transport ? createClient(WorkflowService, transport) : null),
    [transport],
  );

  const [selectedId, setSelectedId] = useState(initialWorkflowId ?? "");
  const [creating, setCreating] = useState(false);
  const [tab, setTab] = useState<WorkflowTab>(WorkflowTab.Runs);
  const [memoryDraft, setMemoryDraft] = useState("");
  const runIds = useRequestIds();

  const workflows = useQuery({
    queryKey: ["sandflow-workflows", organizationId],
    enabled: Boolean(service),
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { workflows: items, nextPageToken } =
          await service!.listWorkflows({ pageToken }, { signal });
        return { items, nextPageToken };
      }),
  });

  const activeWorkflow = creating
    ? undefined
    : ((workflows.data ?? []).find((w) => w.workflowId === selectedId) ??
      workflows.data?.[0]);

  const runs = useQuery({
    queryKey: ["sandflow-runs", organizationId, activeWorkflow?.workflowId],
    enabled: Boolean(service && activeWorkflow),
    refetchInterval: 10000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { runs: items, nextPageToken } = await service!.listRuns(
          { workflowId: activeWorkflow!.workflowId, pageToken },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });

  const latestRunSummary = runs.data?.[0];

  const runDetail = useQuery({
    queryKey: ["sandflow-run", organizationId, latestRunSummary?.runId],
    enabled: Boolean(service && latestRunSummary),
    refetchInterval: 10000,
    queryFn: async ({ signal }) => {
      const { run } = await service!.getRun(
        { runId: latestRunSummary!.runId },
        { signal },
      );
      return run ?? null;
    },
  });

  const memories = useQuery({
    queryKey: ["sandflow-memory", organizationId, activeWorkflow?.workflowId],
    enabled: Boolean(service && activeWorkflow && tab === WorkflowTab.Memory),
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { memories: items, nextPageToken } = await service!.listMemory(
          { workflowId: activeWorkflow!.workflowId, pageToken },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });

  const startRun = useMutation({
    mutationFn: async () => {
      if (!service || !activeWorkflow) throw new Error("No workflow");
      const key = `start:${activeWorkflow.workflowId}:${activeWorkflow.revision}`;
      const res = await service.startRun({
        workflowId: activeWorkflow.workflowId,
        requestId: runIds.forInput(key),
      });
      runIds.done(key);
      return res;
    },
    onSuccess: () => {
      toast.success(t("workflows.runStarted"));
      void runs.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const intervene = useMutation({
    mutationFn: ({
      runId,
      stepId,
      action,
    }: {
      runId: string;
      stepId: string;
      action: WorkflowAction;
    }) => service!.intervene({ runId, stepId, action }),
    onSuccess: () => {
      toast.success(t("workflows.interventionSaved"));
      void runs.refetch();
      void runDetail.refetch();
    },
  });

  const saveMemory = useMutation({
    mutationFn: () =>
      service!.saveMemory({
        workflowId: activeWorkflow!.workflowId,
        markdown: memoryDraft,
        revision: memories.data?.[0]?.revision ?? 0,
      }),
    onSuccess: () => {
      setMemoryDraft("");
      toast.success(t("workflows.memorySaved"));
      void memories.refetch();
    },
  });

  const latestRun = runDetail.data ?? latestRunSummary;

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>SandFlow</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.workflows")}
        description={t("workflows.intro")}
        meta={<Badge variant={BadgeVariant.Neutral}>SandFlow</Badge>}
        action={
          <Button
            onClick={() => {
              setCreating(true);
              setTab(WorkflowTab.Editor);
            }}
          >
            + {t("workflows.new")}
          </Button>
        }
      />

      {workflows.isError ? (
        <Failure error={workflows.error} retry={workflows.refetch} />
      ) : !workflows.data ? (
        <LoadingList rows={3} />
      ) : (
        <div className="cockpit-layout">
          <aside className="cockpit-list-pane" aria-label={t("nav.workflows")}>
            <div className="cockpit-list-header">
              <h2 className="cockpit-list-title">{t("nav.workflows")}</h2>
              <Button
                size={ButtonSize.Small}
                variant={ButtonVariant.Secondary}
                onClick={() => {
                  setCreating(true);
                  setTab(WorkflowTab.Editor);
                }}
              >
                + {t("common.new")}
              </Button>
            </div>
            {workflows.data.length === 0 ? (
              <EmptyState title={t("workflows.empty")} />
            ) : (
              <ul className="cockpit-session-list">
                {workflows.data.map((wf) => {
                  const selected =
                    !creating && activeWorkflow?.workflowId === wf.workflowId;
                  return (
                    <li key={wf.workflowId}>
                      <button
                        type="button"
                        className={
                          selected
                            ? "cockpit-session-item cockpit-session-item-active text-select-row"
                            : "cockpit-session-item text-select-row"
                        }
                        onClick={() => {
                          setCreating(false);
                          setSelectedId(wf.workflowId);
                        }}
                      >
                        <span className="cockpit-session-name">{wf.name}</span>
                        <span className="cockpit-session-meta">
                          <span>
                            {wf.mode === Mode.TYPESCRIPT
                              ? "TypeScript"
                              : t("workflows.mode.goal")}
                          </span>
                          <span>
                            {wf.intervalSeconds
                              ? `${wf.intervalSeconds}s`
                              : wf.eventName || t("workflows.trigger.manual")}
                          </span>
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            )}
          </aside>

          <div className="section-stack">
            {creating || !activeWorkflow ? (
              <WorkflowEditor
                organizationId={organizationId}
                service={service!}
                onSaved={(saved) => {
                  setCreating(false);
                  setSelectedId(saved.workflowId);
                  setTab(WorkflowTab.Runs);
                  void workflows.refetch();
                }}
              />
            ) : (
              <>
                <SectionCard
                  title={activeWorkflow.name}
                  action={
                    <Button
                      disabled={startRun.isPending}
                      onClick={() => startRun.mutate()}
                    >
                      ▶ {t("workflows.runNow")}
                    </Button>
                  }
                >
                  <div className="header-action-row">
                    <Badge variant={BadgeVariant.AccentSubtle}>
                      {activeWorkflow.mode === Mode.TYPESCRIPT
                        ? "TypeScript"
                        : t("workflows.mode.goal")}
                    </Badge>
                    <Badge variant={BadgeVariant.Neutral}>
                      {activeWorkflow.vendor === Vendor.CLAUDE_CODE
                        ? "Claude Code"
                        : "OpenAI Codex"}
                    </Badge>
                  </div>
                </SectionCard>

                <Tabs
                  value={tab}
                  onValueChange={(value) => {
                    if (value) setTab(value as WorkflowTab);
                  }}
                >
                  <TabsList aria-label={activeWorkflow.name}>
                    <TabsTab value={WorkflowTab.Runs}>
                      {t("workflows.tab.runs")} ({runs.data?.length ?? 0})
                    </TabsTab>
                    <TabsTab value={WorkflowTab.Editor}>
                      {t("workflows.tab.editor")}
                    </TabsTab>
                    <TabsTab value={WorkflowTab.Memory}>
                      {t("workflows.tab.memory")}
                    </TabsTab>
                  </TabsList>

                  <TabsPanel value={WorkflowTab.Runs}>
                    <div className="two-col-grid">
                      <SectionCard title={t("workflows.stepTimeline")}>
                        {runs.isError ? (
                          <Failure error={runs.error} retry={runs.refetch} />
                        ) : !runs.data ? (
                          <LoadingList rows={3} />
                        ) : !latestRun ? (
                          <EmptyState title={t("workflows.noRuns")} />
                        ) : (
                          <div className="section-stack">
                            <div className="inspector-kv">
                              <code className="mono">{latestRun.runId}</code>
                              <Badge variant={statusTone(latestRun.status)}>
                                {Status[latestRun.status] ?? t("enum.unknown")}
                              </Badge>
                            </div>
                            {runDetail.isError ? (
                              <Failure
                                error={runDetail.error}
                                retry={runDetail.refetch}
                              />
                            ) : !runDetail.data ? (
                              <LoadingList rows={2} />
                            ) : (
                              <ul className="list">
                                {runDetail.data.steps.map((step) => {
                                  const awaiting =
                                    step.kind === StepKind.APPROVAL &&
                                    (step.status === Status.WAITING ||
                                      step.status === Status.PAUSED);
                                  return (
                                    <li key={step.stepId} className="list-row">
                                      <div className="list-main">
                                        <span className="list-title">
                                          {step.name || StepKind[step.kind]}
                                        </span>
                                        <span className="list-sub mono">
                                          {StepKind[step.kind]}
                                          {step.error ? ` · ${step.error}` : ""}
                                        </span>
                                      </div>
                                      <div className="list-end">
                                        <Badge
                                          variant={statusTone(step.status)}
                                        >
                                          {Status[step.status] ??
                                            t("enum.unknown")}
                                        </Badge>
                                        {awaiting ? (
                                          <>
                                            <Button
                                              size={ButtonSize.Small}
                                              disabled={intervene.isPending}
                                              onClick={() =>
                                                intervene.mutate({
                                                  runId: latestRun.runId,
                                                  stepId: step.stepId,
                                                  action:
                                                    WorkflowAction.APPROVE,
                                                })
                                              }
                                            >
                                              {t("workflows.approve")}
                                            </Button>
                                            <Button
                                              size={ButtonSize.Small}
                                              variant={ButtonVariant.Danger}
                                              disabled={intervene.isPending}
                                              onClick={() =>
                                                intervene.mutate({
                                                  runId: latestRun.runId,
                                                  stepId: step.stepId,
                                                  action: WorkflowAction.REJECT,
                                                })
                                              }
                                            >
                                              {t("workflows.reject")}
                                            </Button>
                                          </>
                                        ) : null}
                                      </div>
                                    </li>
                                  );
                                })}
                              </ul>
                            )}
                          </div>
                        )}
                      </SectionCard>

                      <SectionCard
                        title={t("workflows.sourcePreview")}
                        action={
                          <Button
                            size={ButtonSize.Small}
                            variant={ButtonVariant.Secondary}
                            onClick={() => setTab(WorkflowTab.Editor)}
                          >
                            {t("workflows.tab.editor")}
                          </Button>
                        }
                      >
                        <pre className="code-block">
                          {activeWorkflow.source}
                        </pre>
                      </SectionCard>
                    </div>
                  </TabsPanel>

                  <TabsPanel value={WorkflowTab.Editor}>
                    <WorkflowEditor
                      key={`${activeWorkflow.workflowId}:${activeWorkflow.revision}`}
                      initial={activeWorkflow}
                      organizationId={organizationId}
                      service={service!}
                      onSaved={(saved) => {
                        setSelectedId(saved.workflowId);
                        void workflows.refetch();
                      }}
                    />
                  </TabsPanel>

                  <TabsPanel value={WorkflowTab.Memory}>
                    <SectionCard title={t("workflows.tab.memory")}>
                      <form
                        className="form"
                        onSubmit={(event) => {
                          event.preventDefault();
                          if (memoryDraft.trim() && memories.data) {
                            saveMemory.mutate();
                          }
                        }}
                      >
                        <Textarea
                          label={t("workflows.memoryInput")}
                          value={memoryDraft}
                          onValueChange={setMemoryDraft}
                          rows={3}
                        />
                        <div className="form-actions">
                          <Button
                            type="submit"
                            disabled={
                              saveMemory.isPending ||
                              !memoryDraft.trim() ||
                              !memories.data
                            }
                          >
                            {t("common.save")}
                          </Button>
                        </div>
                      </form>
                      {!memories.data ? (
                        <LoadingList rows={2} />
                      ) : memories.data.length === 0 ? (
                        <EmptyState title={t("workflows.noMemory")} />
                      ) : (
                        <ul className="list">
                          {memories.data.map((entry) => (
                            <li key={entry.revision} className="list-row">
                              <div className="list-main">
                                <span className="list-title">
                                  Rev {entry.revision}
                                </span>
                                <span className="list-sub">
                                  {entry.markdown}
                                </span>
                              </div>
                              <span className="muted">
                                {formatTimestamp(entry.createdAt, lang)}
                              </span>
                            </li>
                          ))}
                        </ul>
                      )}
                    </SectionCard>
                  </TabsPanel>
                </Tabs>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

function WorkflowEditor({
  initial,
  organizationId,
  service,
  onSaved,
}: {
  initial?: Workflow;
  organizationId: string;
  service: ReturnType<typeof createClient<typeof WorkflowService>>;
  onSaved: (workflow: Workflow) => void;
}) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<Workflow>(
    () =>
      initial ??
      create(WorkflowSchema, {
        name: "",
        mode: Mode.TYPESCRIPT,
        source: SAMPLE_TS,
        vendor: Vendor.OPENAI_CODEX,
        organizationId,
      }),
  );

  const profiles = useQuery({
    queryKey: ["sandflow-profiles", organizationId],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { profiles: items, nextPageToken } =
          await service.listRunnerProfiles(
            { organizationId, pageToken },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  const runnerProfileId =
    draft.runnerProfileId || profiles.data?.[0]?.runnerProfileId || "";
  const isGoal = draft.mode === Mode.GOAL;

  const save = useMutation({
    mutationFn: () =>
      service.saveWorkflow({
        workflow: create(WorkflowSchema, { ...draft, runnerProfileId }),
      }),
    onSuccess: ({ workflow }) => {
      if (workflow) {
        toast.success(t("workflows.saved"));
        onSaved(workflow);
      }
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <SectionCard title={initial ? initial.name : t("workflows.new")}>
      <form
        className="form"
        onSubmit={(event) => {
          event.preventDefault();
          if (draft.name.trim() && draft.source.trim() && runnerProfileId) {
            save.mutate();
          }
        }}
      >
        <div className="field-row">
          <TextField
            label={t("workflows.name")}
            value={draft.name}
            onValueChange={(name) => setDraft({ ...draft, name })}
            required
          />
          <Select
            label={t("workflows.mode")}
            value={String(draft.mode)}
            onValueChange={(value) => {
              if (!value) return;
              const nextMode = Number(value) as Mode;
              setDraft({
                ...draft,
                mode: nextMode,
                source:
                  nextMode === Mode.TYPESCRIPT && !draft.source
                    ? SAMPLE_TS
                    : draft.source,
              });
            }}
          >
            <SelectOption value={String(Mode.TYPESCRIPT)}>
              TypeScript
            </SelectOption>
            <SelectOption value={String(Mode.GOAL)}>
              {t("workflows.mode.goal")}
            </SelectOption>
          </Select>
        </div>

        <Textarea
          label={isGoal ? t("workflows.mode.goal") : "TypeScript"}
          value={draft.source}
          onValueChange={(source) => setDraft({ ...draft, source })}
          rows={8}
          required
        />

        {isGoal ? (
          <>
            <Textarea
              label={t("workflows.constraints")}
              value={draft.constraints}
              onValueChange={(constraints) =>
                setDraft({ ...draft, constraints })
              }
              rows={2}
            />
            <Checkbox
              label={t("workflows.allowDelegation")}
              checked={draft.allowDelegation}
              onCheckedChange={(checked) =>
                setDraft({ ...draft, allowDelegation: checked === true })
              }
            />
          </>
        ) : null}

        <div className="field-row">
          <Select
            label={t("newSession.agent")}
            value={String(draft.vendor)}
            onValueChange={(v) => {
              if (v) setDraft({ ...draft, vendor: Number(v) as Vendor });
            }}
          >
            <SelectOption value={String(Vendor.OPENAI_CODEX)}>
              OpenAI Codex
            </SelectOption>
            <SelectOption value={String(Vendor.CLAUDE_CODE)}>
              Claude Code
            </SelectOption>
          </Select>
          <Select
            label={t("newSession.runnerProfile")}
            value={runnerProfileId}
            onValueChange={(v) =>
              setDraft({ ...draft, runnerProfileId: v ?? "" })
            }
          >
            {(profiles.data ?? []).map((p) => (
              <SelectOption
                key={p.runnerProfileId}
                value={p.runnerProfileId}
                label={p.name}
              >
                {p.name}
              </SelectOption>
            ))}
          </Select>
        </div>

        <div className="field-row">
          <NumberInput
            label={t("workflows.intervalSeconds")}
            value={draft.intervalSeconds || null}
            onValueChange={(v) =>
              setDraft({ ...draft, intervalSeconds: v ?? 0 })
            }
            min={60}
            max={31536000}
          />
          <TextField
            label={t("workflows.eventName")}
            value={draft.eventName}
            onValueChange={(eventName) => setDraft({ ...draft, eventName })}
            placeholder="pr.opened"
          />
        </div>

        <div className="form-actions">
          <Button
            type="submit"
            disabled={
              save.isPending ||
              !draft.name.trim() ||
              !draft.source.trim() ||
              !runnerProfileId
            }
          >
            {t("common.save")}
          </Button>
        </div>
      </form>
    </SectionCard>
  );
}
