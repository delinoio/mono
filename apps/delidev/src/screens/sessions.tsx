// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useQuery as useRpc, useTransport } from "@connectrpc/connect-query";
import {
  AgentActivity,
  PermissionOptionKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  PermissionMode,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import {
  type Session,
  SessionService,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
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
  Collapsible,
  CollapsiblePanel,
  CollapsibleTrigger,
} from "delino-ui/collapsible";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { Textarea } from "delino-ui/textarea";
import { toast } from "delino-ui/toast";
import {
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { pages, useRequestIds } from "../api.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { ChevronIcon, LoadingList } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";
import { useAllowedDirs } from "./local-agents.tsx";

const states: MessageKey[] = [
  "enum.unknown",
  "enum.sessionState.queued",
  "enum.sessionState.starting",
  "enum.sessionState.running",
  "enum.sessionState.waitingForInput",
  "enum.sessionState.pausing",
  "enum.sessionState.paused",
  "enum.sessionState.resumeQueued",
  "enum.sessionState.resuming",
  "enum.sessionState.disconnected",
  "enum.sessionState.ended",
];

/** The label of a session's permission policy. */
function permissionModeKey(mode: PermissionMode): MessageKey {
  switch (mode) {
    case PermissionMode.ASK:
      return "enum.permissionMode.ask";
    case PermissionMode.READ_ONLY:
      return "enum.permissionMode.readOnly";
    default:
      return "enum.permissionMode.autoApprove";
  }
}

export const vendors: Record<number, string> = {
  [AgentVendor.CLAUDE_CODE]: "Claude Code",
  [AgentVendor.OPENAI_CODEX]: "OpenAI Codex",
};

export function sessionStateTone(state: SessionState): BadgeVariant {
  if (state === SessionState.RUNNING) return BadgeVariant.Success;
  if (state === SessionState.WAITING_FOR_INPUT) return BadgeVariant.Warning;
  if (state === SessionState.DISCONNECTED) return BadgeVariant.DangerSubtle;
  if (
    state === SessionState.QUEUED ||
    state === SessionState.STARTING ||
    state === SessionState.RESUME_QUEUED ||
    state === SessionState.RESUMING
  ) {
    return BadgeVariant.AccentSubtle;
  }
  return BadgeVariant.Neutral;
}

enum SessionFilter {
  All = "all",
  Cloud = "cloud",
  Local = "local",
  NeedsInput = "needs-input",
}

export function Sessions({
  organizationId,
  organizationName,
  selectedSessionId,
}: {
  organizationId: string;
  organizationName: string;
  selectedSessionId?: string;
}) {
  const { t, lang } = useI18n();
  const workspace = useWorkspace();
  const transport = useTransport();
  const service = useMemo(
    () => createClient(SessionService, transport),
    [transport],
  );
  const [filter, setFilter] = useState<SessionFilter>(SessionFilter.All);
  const allowedDirs = useAllowedDirs();

  const sessions = useQuery({
    queryKey: ["sessions", organizationId, false],
    refetchInterval: 10000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sessions: items, nextPageToken } = await service.listSessions(
          {
            organizationId,
            pageToken,
            owner: { case: "ownedByCaller", value: true },
            states: [],
          },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });

  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );

  const summary = useMemo(() => {
    let active = 0;
    let needsInput = 0;
    let paused = 0;
    let ended = 0;
    for (const s of sessions.data ?? []) {
      if (s.state === SessionState.WAITING_FOR_INPUT) needsInput++;
      else if (
        s.state === SessionState.PAUSED ||
        s.state === SessionState.PAUSING
      )
        paused++;
      else if (s.state === SessionState.ENDED) ended++;
      else active++;
    }
    return { active, needsInput, paused, ended };
  }, [sessions.data]);

  const filteredSessions = useMemo(() => {
    const list = sessions.data ?? [];
    if (filter === SessionFilter.Local) return [];
    if (filter === SessionFilter.NeedsInput) {
      return list.filter(
        (s) =>
          s.state === SessionState.WAITING_FOR_INPUT ||
          s.state === SessionState.PAUSED ||
          s.state === SessionState.PAUSING,
      );
    }
    return list;
  }, [sessions.data, filter]);

  const showLocalSection =
    workspace.isDesktop &&
    (filter === SessionFilter.All || filter === SessionFilter.Local);

  // When a specific session is selected, show the 3-pane cockpit on desktop
  // (session list rail + active chat + collapsible context inspector).
  if (selectedSessionId) {
    return (
      <div className="cockpit-layout">
        <aside className="cockpit-list-pane" aria-label={t("nav.sessions")}>
          <div className="cockpit-list-header">
            <h2 className="cockpit-list-title">{t("nav.sessions")}</h2>
            <Button
              size={ButtonSize.Small}
              variant={ButtonVariant.Secondary}
              onClick={() =>
                navigate(hrefOf("sessions", organizationId, "new"))
              }
            >
              + {t("common.new")}
            </Button>
          </div>
          <SessionFilterBar
            filter={filter}
            setFilter={setFilter}
            isDesktop={workspace.isDesktop}
            needsInputCount={summary.needsInput}
          />
          {sessions.isError ? (
            <Failure error={sessions.error} retry={sessions.refetch} />
          ) : !sessions.data ? (
            <LoadingList rows={4} />
          ) : (
            <ul className="cockpit-session-list">
              {filteredSessions.map((s) => (
                <li key={s.sessionId}>
                  <Link
                    to={hrefOf("sessions", organizationId, s.sessionId)}
                    className={
                      s.sessionId === selectedSessionId
                        ? "cockpit-session-item cockpit-session-item-active"
                        : "cockpit-session-item"
                    }
                    aria-current={
                      s.sessionId === selectedSessionId ? "page" : undefined
                    }
                  >
                    <span className="cockpit-session-name">
                      {s.label || t("session.untitled")}
                    </span>
                    <span className="cockpit-session-meta">
                      <span>
                        Cloud · {vendors[s.vendor] ?? t("enum.unknown")}
                      </span>
                      <Badge variant={sessionStateTone(s.state)}>
                        {t(states[s.state] ?? "enum.unknown")}
                      </Badge>
                    </span>
                  </Link>
                </li>
              ))}
              {showLocalSection ? (
                <li>
                  <Link
                    to={hrefOf("sessions", "local")}
                    className="cockpit-session-item"
                  >
                    <span className="cockpit-session-name">
                      {t("sessions.localAgents")}
                    </span>
                    <span className="cockpit-session-meta">
                      <span>
                        Local · BYOA ({(allowedDirs.list.data ?? []).length})
                      </span>
                      <Badge variant={BadgeVariant.AccentSubtle}>BYOA</Badge>
                    </span>
                  </Link>
                </li>
              ) : null}
            </ul>
          )}
        </aside>
        <Chat
          key={`${organizationId}:${selectedSessionId}`}
          organizationId={organizationId}
          organizationName={organizationName}
          product="SandCrew"
          sessionId={selectedSessionId}
        />
      </div>
    );
  }

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>SandCrew</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.sessions")}
        description={t("auth.intro")}
        action={
          <div className="header-action-row">
            {workspace.isDesktop ? (
              <Button
                variant={ButtonVariant.Secondary}
                onClick={() => navigate(hrefOf("sessions", "local"))}
              >
                {t("sessions.localAgents")}
              </Button>
            ) : null}
            <Button
              onClick={() =>
                navigate(hrefOf("sessions", organizationId, "new"))
              }
            >
              {t("nav.newSession")}
            </Button>
          </div>
        }
      />

      <SessionFilterBar
        filter={filter}
        setFilter={setFilter}
        isDesktop={workspace.isDesktop}
        needsInputCount={summary.needsInput}
      />

      {sessions.isError ? (
        <Failure error={sessions.error} retry={sessions.refetch} />
      ) : !sessions.data ? (
        <LoadingList rows={4} />
      ) : (
        <>
          {sessions.data.length > 0 ? (
            <StatGrid className="kpi-grid">
              <StatCard
                label={t("sessions.kpi.active")}
                value={formatNumber(summary.active)}
                tone={summary.active > 0 ? StatTone.Success : StatTone.Default}
              />
              <StatCard
                label={t("sessions.kpi.needsInput")}
                value={formatNumber(summary.needsInput)}
                tone={
                  summary.needsInput > 0 ? StatTone.Warning : StatTone.Default
                }
              />
              <StatCard
                label={t("sessions.kpi.paused")}
                value={formatNumber(summary.paused)}
              />
              <StatCard
                label={t("sessions.kpi.ended")}
                value={formatNumber(summary.ended)}
              />
            </StatGrid>
          ) : null}

          {filteredSessions.length > 0 ? (
            <ul className="list" aria-label={t("nav.sessions")}>
              {filteredSessions.map((s) => (
                <li key={s.sessionId} className="list-row list-row-link">
                  <Link
                    className="list-link"
                    to={hrefOf("sessions", organizationId, s.sessionId)}
                  >
                    <span className="list-main">
                      <span className="list-title">
                        {s.state === SessionState.WAITING_FOR_INPUT ? (
                          <span className="attention-dot" aria-hidden="true" />
                        ) : null}
                        <span>{s.label || t("session.untitled")}</span>
                      </span>
                      <span className="list-sub">
                        Cloud · {vendors[s.vendor] ?? t("enum.unknown")}
                      </span>
                    </span>
                    <span className="list-end">
                      <Badge variant={sessionStateTone(s.state)}>
                        {t(states[s.state] ?? "enum.unknown")}
                      </Badge>
                      <ChevronIcon />
                    </span>
                  </Link>
                </li>
              ))}
            </ul>
          ) : filter !== SessionFilter.Local ? (
            <EmptyState
              title={t("sessions.empty.mine")}
              action={
                <Button
                  onClick={() =>
                    navigate(hrefOf("sessions", organizationId, "new"))
                  }
                >
                  {t("sessions.empty.start")}
                </Button>
              }
            />
          ) : null}

          {showLocalSection ? (
            <div className="section">
              <div className="section-header">
                <div className="section-title-group">
                  <h2 className="section-title">{t("sessions.localAgents")}</h2>
                  <Badge variant={BadgeVariant.AccentSubtle}>BYOA</Badge>
                </div>
                <Button
                  size={ButtonSize.Small}
                  variant={ButtonVariant.Secondary}
                  onClick={() => navigate(hrefOf("sessions", "local"))}
                >
                  {t("common.open")}
                </Button>
              </div>
              <p className="muted">
                {t("byoa.summary", {
                  count: formatNumber((allowedDirs.list.data ?? []).length),
                })}
              </p>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}

function SessionFilterBar({
  filter,
  setFilter,
  isDesktop,
  needsInputCount,
}: {
  filter: SessionFilter;
  setFilter: (next: SessionFilter) => void;
  isDesktop: boolean;
  needsInputCount: number;
}) {
  const { t } = useI18n();
  const chips: { id: SessionFilter; label: string }[] = [
    { id: SessionFilter.All, label: t("filter.all") },
    { id: SessionFilter.Cloud, label: t("sessions.filter.cloud") },
    ...(isDesktop
      ? [{ id: SessionFilter.Local, label: t("sessions.filter.local") }]
      : []),
    {
      id: SessionFilter.NeedsInput,
      label:
        needsInputCount > 0
          ? `${t("sessions.kpi.needsInput")} (${needsInputCount})`
          : t("sessions.kpi.needsInput"),
    },
  ];
  return (
    <div
      className="filter-chip-row"
      role="group"
      aria-label={t("filter.label")}
    >
      {chips.map((chip) => (
        <button
          key={chip.id}
          type="button"
          className={
            filter === chip.id
              ? "filter-chip filter-chip-active"
              : "filter-chip"
          }
          aria-pressed={filter === chip.id}
          onClick={() => setFilter(chip.id)}
        >
          {chip.label}
        </button>
      ))}
    </div>
  );
}

export function NewSession({
  organizationId,
  organizationName,
  product,
}: {
  organizationId: string;
  organizationName: string;
  product: string;
}) {
  const { t } = useI18n();
  const transport = useTransport();
  const [vendor, setVendor] = useState(AgentVendor.CLAUDE_CODE);
  const [profile, setProfile] = useState("");
  const [permissionMode, setPermissionMode] = useState(
    PermissionMode.AUTO_APPROVE,
  );
  const [message, setMessage] = useState("");
  const ids = useRequestIds();
  const profiles = useQuery({
    queryKey: ["profiles", organizationId],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { profiles: list, nextPageToken } = await createClient(
          OrganizationService,
          transport,
        ).listRunnerProfiles({ organizationId, pageToken }, { signal });
        return {
          items: list.filter((p) => p.allowed && p.selectable),
          nextPageToken,
        };
      }),
  });
  const runnerProfileId = profile || profiles.data?.[0]?.runnerProfileId;
  const start = useMutation({
    mutationFn: async () => {
      const input = {
        organizationId,
        runnerProfileId,
        vendor,
        permissionMode,
        firstMessage: message,
      };
      const { session } = await createClient(
        SessionService,
        transport,
      ).createSession({
        ...input,
        clientRequestId: ids.forInput(JSON.stringify(input)),
      });
      if (!session?.sessionId) throw new Error("Missing session");
      return session.sessionId;
    },
  });

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <Link
              className="breadcrumb-link"
              to={hrefOf("sessions", organizationId)}
            >
              ← {t("nav.sessions")}
            </Link>
            <span aria-hidden="true">/</span>
            <span>{product}</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.newSession")}
        description={t("auth.intro")}
      />
      {!profiles.data ? (
        profiles.isError ? (
          <Failure error={profiles.error} retry={profiles.refetch} />
        ) : (
          <LoadingList rows={2} />
        )
      ) : !profiles.data.length ? (
        <EmptyState
          title={t("newSession.noProfile.title")}
          action={
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => {
                // Native runner profile management lands in the Compute workspace
                // layer; open SandRun in the browser so users can configure
                // profiles directly until that screen is wired up.
                void call("sand_console", {
                  product: "sandrun",
                  organizationId,
                }).catch(() => toast.error(t("error.internal")));
              }}
            >
              {t("compute.manageProfiles")}
            </Button>
          }
        />
      ) : (
        <form
          className="form new-session-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (!start.isPending && message.trim() && runnerProfileId)
              start.mutate(undefined, {
                onSuccess: (id) =>
                  navigate(hrefOf("sessions", organizationId, id), {
                    replace: true,
                  }),
              });
          }}
        >
          <section className="section form-card">
            <Textarea
              label={t("newSession.firstMessage")}
              required
              autoFocus
              autoResize
              rows={4}
              value={message}
              disabled={start.isPending}
              onValueChange={setMessage}
            />
          </section>
          <section className="section form-card">
            <div className="field-row">
              <Select
                label={t("newSession.agent")}
                value={String(vendor)}
                onValueChange={(v) => {
                  if (v) setVendor(Number(v));
                }}
                disabled={start.isPending}
              >
                {Object.entries(vendors).map(([id, name]) => (
                  <SelectOption key={id} value={id} label={name}>
                    {name}
                  </SelectOption>
                ))}
              </Select>
              <Select
                label={t("newSession.runnerProfile")}
                value={runnerProfileId}
                onValueChange={(v) => setProfile(v ?? "")}
                disabled={start.isPending}
              >
                {profiles.data.map((p) => (
                  <SelectOption
                    key={p.runnerProfileId}
                    value={p.runnerProfileId}
                    label={p.name}
                  >
                    {p.name}
                  </SelectOption>
                ))}
              </Select>
              <Select
                label={t("chat.options.permissions")}
                value={String(permissionMode)}
                onValueChange={(v) => {
                  if (v) setPermissionMode(Number(v));
                }}
                disabled={start.isPending}
              >
                <SelectOption
                  value={String(PermissionMode.AUTO_APPROVE)}
                  label={t("enum.permissionMode.autoApprove")}
                >
                  {t("enum.permissionMode.autoApprove")}
                </SelectOption>
                <SelectOption
                  value={String(PermissionMode.ASK)}
                  label={t("enum.permissionMode.ask")}
                >
                  {t("enum.permissionMode.ask")}
                </SelectOption>
              </Select>
            </div>
          </section>
          {start.isError ? <Failure error={start.error} /> : null}
          <div className="form-actions">
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              disabled={start.isPending}
              onClick={() => navigate(hrefOf("sessions", organizationId))}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              disabled={
                start.isPending ||
                !message.trim() ||
                !profiles.data.some(
                  (p) => p.runnerProfileId === runnerProfileId,
                )
              }
            >
              {t("sessions.empty.start")}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}

// Waiting for input can mean either an idle agent or a suspended turn.
// Unknown activity values leave the last recognized bridge state in effect.
function hasRunningTurn(events: TranscriptEvent[]): boolean {
  for (let i = events.length - 1; i >= 0; i--) {
    const { event } = events[i];
    if (event.case !== "sessionState") continue;
    switch (event.value.state) {
      case AgentActivity.WORKING:
      case AgentActivity.WAITING_FOR_PERMISSION:
        return true;
      case AgentActivity.STARTING:
      case AgentActivity.IDLE:
        return false;
    }
  }
  return false;
}

export interface DiffSummary {
  path: string;
  added: number;
  removed: number;
}

const MAX_DIFF_CELLS = 250_000;

function splitDiffLines(text: string | undefined): string[] {
  if (!text) return [];
  const parts = text.split("\n");
  if (parts[parts.length - 1] === "") parts.pop();
  return parts.map((part) => (part.endsWith("\r") ? part.slice(0, -1) : part));
}

export function countDiffLines(
  oldText: string | undefined,
  newText: string | undefined,
): { added: number; removed: number } {
  const a = splitDiffLines(oldText);
  const b = splitDiffLines(newText);

  let start = 0;
  const minLen = Math.min(a.length, b.length);
  while (start < minLen && a[start] === b[start]) start++;

  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }

  const remA = endA - start;
  const remB = endB - start;
  if (remA === 0 || remB === 0 || remA * remB > MAX_DIFF_CELLS) {
    return { added: remB, removed: remA };
  }

  let prev = new Uint32Array(remB + 1);
  let curr = new Uint32Array(remB + 1);
  for (let i = remA - 1; i >= 0; i--) {
    curr.fill(0);
    const lineA = a[start + i];
    for (let j = remB - 1; j >= 0; j--) {
      curr[j] =
        lineA === b[start + j]
          ? prev[j + 1]! + 1
          : Math.max(prev[j]!, curr[j + 1]!);
    }
    const swap = prev;
    prev = curr;
    curr = swap;
  }

  const lcs = prev[0]!;
  return { added: remB - lcs, removed: remA - lcs };
}

export function summarizeDiffs(events: TranscriptEvent[]): DiffSummary[] {
  const byPath = new Map<string, { added: number; removed: number }>();
  for (const { event } of events) {
    if (event.case !== "toolCall" && event.case !== "toolCallUpdate") continue;
    const content =
      event.case === "toolCall"
        ? event.value.content
        : event.value.content?.items;
    for (const item of content ?? []) {
      if (item.content.case !== "diff") continue;
      const diff = item.content.value;
      const current = byPath.get(diff.path) ?? { added: 0, removed: 0 };
      const counts = countDiffLines(diff.oldText, diff.newText);
      current.added += counts.added;
      current.removed += counts.removed;
      byPath.set(diff.path, current);
    }
  }
  return Array.from(byPath.entries()).map(([path, counts]) => ({
    path,
    ...counts,
  }));
}

interface ChatTarget {
  organizationId: string;
  organizationName: string;
  product: string;
  sessionId: string;
}

export function Chat({
  organizationId,
  organizationName,
  product,
  sessionId,
}: ChatTarget) {
  const { t } = useI18n();
  const transport = useTransport();
  const service = useMemo(
    () => createClient(SessionService, transport),
    [transport],
  );
  const target = useMemo(
    () => ({ organizationId, sessionId }),
    [organizationId, sessionId],
  );
  const [message, setMessage] = useState("");
  const [inspectorOpen, setInspectorOpen] = useState(true);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const composerRef = useRef<HTMLFormElement>(null);
  const ids = useRequestIds();
  const client = useQueryClient();

  const metadata = useRpc(SessionService.method.getSession, target, {
    refetchInterval: 5000,
  });
  const session = metadata.data?.session;
  const key = ["events", target];
  const events = useQuery({
    queryKey: key,
    refetchInterval: 4000,
    queryFn: async ({ signal }) => {
      const previous = client.getQueryData<TranscriptEvent[]>(key) ?? [];
      let cursor = previous.at(-1)?.sequence ?? 0n;
      const fresh: TranscriptEvent[] = [];
      for (;;) {
        signal.throwIfAborted();
        const page = await service.listSessionEvents(
          { ...target, afterSequence: cursor },
          { signal },
        );
        fresh.push(...page.events);
        if (page.nextSequence === 0n) return previous.concat(fresh);
        if (page.nextSequence <= cursor)
          throw new Error("Invalid transcript cursor");
        cursor = page.nextSequence;
      }
    },
  });

  const secrets = useQuery({
    queryKey: ["session-secrets", organizationId],
    queryFn: async ({ signal }) => {
      try {
        const { secrets: list } = await createClient(
          CredentialService,
          transport,
        ).listSessionSecrets({ organizationId }, { signal });
        return list;
      } catch {
        return [];
      }
    },
  });

  const action = useMutation({
    mutationFn: async (
      input:
        | { text: string }
        | { stopAfterSequence: string }
        | { resume: true }
        | { delete: true }
        | { permissionRequestId: string; optionId: string },
    ) => {
      const requestKey = JSON.stringify(input);
      if ("resume" in input) {
        await service.resumeSession(target);
        return;
      }
      if ("delete" in input) {
        await service.deleteSession(target);
        return;
      }
      const args = { ...target, clientMessageId: ids.forInput(requestKey) };
      if ("text" in input)
        await service.sendMessage({ ...args, text: input.text });
      else if ("stopAfterSequence" in input) await service.cancelTurn(args);
      else await service.answerPermission({ ...args, ...input });
      ids.done(requestKey);
    },
    onSuccess: (_, input) => {
      if ("text" in input) setMessage((old) => (old === input.text ? "" : old));
      if ("delete" in input) {
        toast.success(t("session.deleted"));
        void client.invalidateQueries({ queryKey: ["sessions"] });
        navigate(hrefOf("sessions", organizationId), { replace: true });
        return;
      }
      void events.refetch();
      void metadata.refetch();
    },
  });

  const stopTurn = () => {
    const lastTurnEnded = events.data?.findLast(
      ({ event }) => event.case === "turnEnded",
    );
    action.mutate({
      stopAfterSequence: (lastTurnEnded?.sequence ?? 0n).toString(),
    });
  };

  const active = session ? session.state !== SessionState.ENDED : false;
  const isPaused = session?.state === SessionState.PAUSED;
  const canStop =
    !!session &&
    (session.state === SessionState.RUNNING ||
      session.state === SessionState.WAITING_FOR_INPUT) &&
    hasRunningTurn(events.data ?? []);

  const changedFiles = useMemo(
    () => summarizeDiffs(events.data ?? []),
    [events.data],
  );

  return (
    <div className="cockpit-main-wrap">
      <div className="chat-page">
        <header className="chat-header">
          <div className="chat-header-main">
            <div className="breadcrumb">
              <Link
                className="breadcrumb-link"
                to={hrefOf("sessions", organizationId)}
              >
                ← {t("nav.sessions")}
              </Link>
              <span aria-hidden="true">/</span>
              <span>{product}</span>
              <span aria-hidden="true">/</span>
              <span>{organizationName}</span>
            </div>
            <h1 className="chat-title" tabIndex={-1} data-screen-title="">
              {session
                ? session.label || t("session.untitled")
                : t("nav.sessions")}
            </h1>
            {session ? (
              <p className="chat-meta">
                Cloud · {vendors[session.vendor] ?? t("enum.unknown")} ·{" "}
                {t(permissionModeKey(session.permissionMode))}
              </p>
            ) : null}
          </div>
          <div className="chat-header-actions">
            {session ? (
              <Badge variant={sessionStateTone(session.state)}>
                {t(states[session.state] ?? "enum.unknown")}
              </Badge>
            ) : null}
            {isPaused ? (
              <Button
                size={ButtonSize.Small}
                disabled={action.isPending}
                onClick={() => action.mutate({ resume: true })}
              >
                {t("sandbox.resume")}
              </Button>
            ) : null}
            {canStop ? (
              <Button
                size={ButtonSize.Small}
                variant={ButtonVariant.Danger}
                disabled={action.isPending}
                onClick={stopTurn}
              >
                {t("chat.composer.stop")}
              </Button>
            ) : null}
            <Button
              size={ButtonSize.Small}
              variant={ButtonVariant.Secondary}
              aria-expanded={inspectorOpen}
              onClick={() => setInspectorOpen((open) => !open)}
            >
              {t("session.context")}
            </Button>
            {session ? (
              <Button
                size={ButtonSize.Small}
                variant={ButtonVariant.Secondary}
                disabled={action.isPending}
                onClick={() => setConfirmDelete(true)}
              >
                {t("common.delete")}
              </Button>
            ) : null}
          </div>
        </header>
        {metadata.isError || !session ? (
          metadata.isError || metadata.data ? (
            <Failure error={metadata.error} retry={metadata.refetch} />
          ) : (
            <LoadingList rows={3} />
          )
        ) : (
          <>
            {events.isError ? (
              <Failure error={events.error} retry={events.refetch} />
            ) : !events.data ? (
              <LoadingList rows={3} />
            ) : (
              <Transcript
                events={events.data}
                pending={action.isPending}
                active={active}
                composerRef={composerRef}
                answer={(permissionRequestId, optionId) =>
                  action.mutate({ permissionRequestId, optionId })
                }
              />
            )}
            {action.isError ? <Failure error={action.error} /> : null}
            {active ? (
              <form
                ref={composerRef}
                className="composer"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (message.trim() && !action.isPending)
                    action.mutate({ text: message });
                }}
              >
                <Textarea
                  label={t("chat.composer.label")}
                  value={message}
                  onValueChange={setMessage}
                  autoResize
                  rows={2}
                />
                <div className="composer-actions">
                  {canStop ? (
                    <Button
                      type="button"
                      variant={ButtonVariant.Danger}
                      disabled={action.isPending}
                      onClick={stopTurn}
                    >
                      {t("chat.composer.stop")}
                    </Button>
                  ) : null}
                  <Button
                    type="submit"
                    disabled={action.isPending || !message.trim()}
                  >
                    {t("chat.composer.send")}
                  </Button>
                </div>
              </form>
            ) : null}
          </>
        )}
      </div>

      {inspectorOpen && session ? (
        <SessionInspector
          session={session}
          changedFiles={changedFiles}
          secretNames={(secrets.data ?? []).map((item) => item.name)}
        />
      ) : null}

      <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <AlertDialogContent>
          <AlertDialogTitle>{t("session.deleteTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("session.deleteDescription")}
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </AlertDialogClose>
            <Button
              variant={ButtonVariant.Danger}
              disabled={action.isPending}
              onClick={() => {
                setConfirmDelete(false);
                action.mutate({ delete: true });
              }}
            >
              {t("common.delete")}
            </Button>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function SessionInspector({
  session,
  changedFiles,
  secretNames,
}: {
  session: Session;
  changedFiles: DiffSummary[];
  secretNames: string[];
}) {
  const { t } = useI18n();
  return (
    <aside className="cockpit-inspector" aria-label={t("session.context")}>
      <h2 className="inspector-heading">{t("session.context")}</h2>
      <div className="inspector-card">
        <h3 className="inspector-label">{t("session.details")}</h3>
        <p className="inspector-kv">
          <span className="muted">{t("newSession.agent")}</span>
          <span>{vendors[session.vendor] ?? t("enum.unknown")}</span>
        </p>
        <p className="inspector-kv">
          <span className="muted">{t("chat.options.permissions")}</span>
          <span>{t(permissionModeKey(session.permissionMode))}</span>
        </p>
        {session.runnerProfileId ? (
          <p className="inspector-kv">
            <span className="muted">{t("newSession.runnerProfile")}</span>
            <code className="mono">{session.runnerProfileId}</code>
          </p>
        ) : null}
      </div>

      <div className="inspector-card">
        <h3 className="inspector-label">{t("session.changedFiles")}</h3>
        {changedFiles.length === 0 ? (
          <p className="muted">{t("session.noChangedFiles")}</p>
        ) : (
          <ul className="inspector-list">
            {changedFiles.map((file) => (
              <li key={file.path} className="inspector-file-row">
                <span className="mono inspector-file-path">{file.path}</span>
                <span className="inspector-file-stats">
                  <span className="diff-added">+{file.added}</span>{" "}
                  <span className="diff-removed">−{file.removed}</span>
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="inspector-card">
        <div className="inspector-card-head">
          <h3 className="inspector-label">{t("session.availableSecrets")}</h3>
          <Link to={hrefOf("admin", "credentials")} className="text-link-small">
            {t("common.manage")}
          </Link>
        </div>
        {secretNames.length === 0 ? (
          <p className="muted">{t("session.noSecrets")}</p>
        ) : (
          <ul className="inspector-list">
            {secretNames.map((name) => (
              <li key={name} className="mono inspector-secret-row">
                {name}
              </li>
            ))}
          </ul>
        )}
      </div>
    </aside>
  );
}

function optionVariant(kind: PermissionOptionKind): ButtonVariant {
  if (kind === PermissionOptionKind.ALLOW_ONCE) return ButtonVariant.Primary;
  if (
    kind === PermissionOptionKind.REJECT_ONCE ||
    kind === PermissionOptionKind.REJECT_ALWAYS
  ) {
    return ButtonVariant.Danger;
  }
  return ButtonVariant.Secondary;
}

// Keep following while the end of the transcript stays near the unobstructed viewport edge.
const FOLLOW_SLACK_PX = 32;
// Account for the sticky composer bottom offset (12px) and chat-page gap (16px).
const COMPOSER_CLEARANCE_PX = 28;

function Transcript({
  events,
  pending,
  active,
  composerRef,
  answer,
}: {
  events: TranscriptEvent[];
  pending: boolean;
  active: boolean;
  composerRef: RefObject<HTMLFormElement | null>;
  answer: (id: string, option: string) => void;
}) {
  const { t } = useI18n();
  const end = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const composerOffset = useCallback(() => {
    const composer = composerRef.current;
    if (!composer) return 0;
    return composer.getBoundingClientRect().height + COMPOSER_CLEARANCE_PX;
  }, [composerRef]);
  const followEnd = useCallback(() => {
    const marker = end.current;
    if (!following.current || !marker) return;
    marker.style.scrollMarginBlockEnd = `${composerOffset()}px`;
    if (typeof marker.scrollIntoView === "function") {
      marker.scrollIntoView({ block: "end" });
    }
  }, [composerOffset]);

  useEffect(() => {
    const onScroll = () => {
      const marker = end.current;
      if (!marker) return;
      following.current =
        marker.getBoundingClientRect().top <=
        window.innerHeight - composerOffset() + FOLLOW_SLACK_PX;
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, [composerOffset]);

  useLayoutEffect(() => {
    followEnd();
  }, [events.length, followEnd]);

  const answered = new Set(
    events.flatMap(({ event }) =>
      event.case === "permissionResponse"
        ? [event.value.permissionRequestId]
        : [],
    ),
  );
  const rows: ReactNode[] = [];
  let text = "";
  let mine = false;
  function flush() {
    if (!text) return;
    rows.push(
      <li
        key={rows.length}
        className={mine ? "chat-message chat-user" : "chat-message chat-agent"}
      >
        <strong className="chat-role">
          {t(mine ? "chat.userMessage" : "chat.agentMessage")}
        </strong>
        {text}
      </li>,
    );
    text = "";
  }
  for (const { event } of events) {
    if (
      event.case === "userMessageChunk" ||
      event.case === "agentMessageChunk"
    ) {
      const user = event.case === "userMessageChunk";
      if (mine !== user) flush();
      mine = user;
      const block = event.value.content?.block;
      if (block?.case === "text") text += block.value;
      continue;
    }
    flush();
    if (event.case === "toolCall" || event.case === "toolCallUpdate") {
      const content =
        event.case === "toolCall"
          ? event.value.content
          : event.value.content?.items;
      const diffs = (content ?? []).filter(
        ({ content: item }) => item.case === "diff",
      );
      if (event.value.title || diffs.length > 0) {
        rows.push(
          <li key={rows.length} className="chat-tool">
            {event.value.title ? (
              <div className="chat-tool-header">
                <span className="chat-tool-title">{event.value.title}</span>
              </div>
            ) : null}
            {diffs.map(({ content: item }, index) =>
              item.case === "diff" ? (
                <Collapsible key={index} className="chat-diff-disclosure">
                  <CollapsibleTrigger size={ButtonSize.Small}>
                    {item.value.path}
                  </CollapsibleTrigger>
                  <CollapsiblePanel className="chat-diff-panel">
                    <pre className="code-block">
                      <span className="diff-line diff-removed">
                        − {item.value.oldText}
                      </span>
                      <span className="diff-line diff-added">
                        + {item.value.newText}
                      </span>
                    </pre>
                  </CollapsiblePanel>
                </Collapsible>
              ) : null,
            )}
          </li>,
        );
      }
    }
    if (
      event.case === "permissionRequest" &&
      active &&
      !answered.has(event.value.permissionRequestId)
    ) {
      const request = event.value;
      rows.push(
        <li
          key={rows.length}
          className="chat-permission chat-permission-pending"
        >
          <p className="chat-permission-title">
            {t("chat.permission.asks", {
              subject:
                request.toolCall?.title || t("chat.permission.aToolCall"),
            })}
          </p>
          <div className="chat-permission-options">
            {request.options.map((option) => (
              <Button
                key={option.optionId}
                variant={optionVariant(option.kind)}
                size={ButtonSize.Small}
                disabled={pending}
                onClick={() =>
                  answer(request.permissionRequestId, option.optionId)
                }
              >
                {option.name}
              </Button>
            ))}
          </div>
        </li>,
      );
    }
  }
  flush();

  return (
    <div className="chat-transcript">
      {rows.length === 0 ? (
        <EmptyState title={t("chat.transcript.empty")} />
      ) : (
        <ul className="chat-stream">{rows}</ul>
      )}
      <div ref={end} />
    </div>
  );
}
