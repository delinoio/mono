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
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import {
  SessionService,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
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
import { pages, uuidV7 } from "../api.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { ChevronIcon, LoadingList } from "../ui/screen.tsx";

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

const vendors: Record<number, string> = {
  [AgentVendor.CLAUDE_CODE]: "Claude Code",
  [AgentVendor.OPENAI_CODEX]: "OpenAI Codex",
};

function sessionStateTone(state: SessionState): BadgeVariant {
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

export function Sessions({
  organizationId,
  organizationName,
  product,
  inbox,
}: {
  organizationId: string;
  organizationName: string;
  product: string;
  inbox: boolean;
}) {
  const { t, lang } = useI18n();
  const service = createClient(SessionService, useTransport());
  const sessions = useQuery({
    queryKey: ["sessions", organizationId, inbox],
    refetchInterval: 10000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sessions: items, nextPageToken } = await service.listSessions(
          {
            organizationId,
            pageToken,
            owner: { case: "ownedByCaller", value: true },
            states: inbox
              ? [
                  SessionState.WAITING_FOR_INPUT,
                  SessionState.PAUSING,
                  SessionState.PAUSED,
                ]
              : [],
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
      if (s.state === SessionState.WAITING_FOR_INPUT) {
        needsInput++;
      } else if (
        s.state === SessionState.PAUSED ||
        s.state === SessionState.PAUSING
      ) {
        paused++;
      } else if (s.state === SessionState.ENDED) {
        ended++;
      } else {
        active++;
      }
    }
    return { active, needsInput, paused, ended };
  }, [sessions.data]);

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <Link
              className="breadcrumb-link"
              to={hrefOf(inbox ? "inbox" : "sessions")}
            >
              {product}
            </Link>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t(inbox ? "nav.inbox" : "nav.sessions")}
        description={t(inbox ? "sessions.kpi.needsInput" : "auth.intro")}
        meta={
          inbox && sessions.data && sessions.data.length > 0 ? (
            <Badge variant={BadgeVariant.Warning}>
              {formatNumber(sessions.data.length)}
            </Badge>
          ) : undefined
        }
        action={
          !inbox ? (
            <Button
              onClick={() =>
                navigate(hrefOf("sessions", organizationId, "new"))
              }
            >
              {t("nav.newSession")}
            </Button>
          ) : undefined
        }
      />
      {sessions.isError ? (
        <Failure error={sessions.error} retry={sessions.refetch} />
      ) : !sessions.data ? (
        <LoadingList rows={4} />
      ) : sessions.data.length ? (
        <>
          {!inbox ? (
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
          <ul
            className="list"
            aria-label={t(inbox ? "nav.inbox" : "nav.sessions")}
          >
            {sessions.data.map((s) => (
              <li key={s.sessionId} className="list-row list-row-link">
                <Link
                  className="list-link"
                  to={hrefOf("sessions", organizationId, s.sessionId)}
                >
                  <span className="list-main">
                    <span className="list-title">
                      {inbox && s.state === SessionState.WAITING_FOR_INPUT ? (
                        <span className="attention-dot" aria-hidden="true" />
                      ) : null}
                      <span>{s.label || t("session.untitled")}</span>
                    </span>
                    <span className="list-sub">
                      {vendors[s.vendor] ?? t("enum.unknown")}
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
        </>
      ) : (
        <EmptyState
          title={t(inbox ? "inbox.empty" : "sessions.empty.mine")}
          action={
            !inbox ? (
              <Button
                onClick={() =>
                  navigate(hrefOf("sessions", organizationId, "new"))
                }
              >
                {t("sessions.empty.start")}
              </Button>
            ) : undefined
          }
        />
      )}
    </div>
  );
}

// Reuse the UUID after an uncertain response. Editing the request starts a
// separate action. A successful action always consumes its ID.
function useRequestIds() {
  const ids = useRef(new Map<string, string>());
  return {
    forInput(key: string) {
      const id = ids.current.get(key) ?? uuidV7();
      ids.current.set(key, id);
      return id;
    },
    done(key: string) {
      ids.current.delete(key);
    },
  };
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
        <EmptyState title={t("newSession.noProfile.title")} />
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
            </div>
            <div className="callout">
              <span className="callout-label">
                {t("chat.options.permissions")}
              </span>
              <Badge variant={BadgeVariant.AccentSubtle}>
                {t("enum.permissionMode.autoApprove")}
              </Badge>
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
  const service = createClient(SessionService, useTransport());
  const target = useMemo(
    () => ({ organizationId, sessionId }),
    [organizationId, sessionId],
  );
  const [message, setMessage] = useState("");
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
  const action = useMutation({
    mutationFn: async (
      input:
        | { text: string }
        | { stop: true }
        | { permissionRequestId: string; optionId: string },
    ) => {
      const requestKey = JSON.stringify(input);
      const args = { ...target, clientMessageId: ids.forInput(requestKey) };
      if ("text" in input)
        await service.sendMessage({ ...args, text: input.text });
      else if ("stop" in input) await service.cancelTurn(args);
      else await service.answerPermission({ ...args, ...input });
      ids.done(requestKey);
    },
    onSuccess: (_, input) => {
      if ("text" in input) setMessage((old) => (old === input.text ? "" : old));
      void events.refetch();
      void metadata.refetch();
    },
  });

  const active = session ? session.state !== SessionState.ENDED : false;
  const canStop =
    !!session &&
    (session.state === SessionState.RUNNING ||
      session.state === SessionState.WAITING_FOR_INPUT) &&
    hasRunningTurn(events.data ?? []);

  return (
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
              {vendors[session.vendor] ?? t("enum.unknown")} ·{" "}
              {t(
                session.permissionMode === PermissionMode.ASK
                  ? "enum.permissionMode.ask"
                  : "enum.permissionMode.autoApprove",
              )}
            </p>
          ) : null}
        </div>
        {session ? (
          <Badge variant={sessionStateTone(session.state)}>
            {t(states[session.state] ?? "enum.unknown")}
          </Badge>
        ) : null}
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
                    onClick={() => action.mutate({ stop: true })}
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
  );
}

function optionVariant(kind: PermissionOptionKind): ButtonVariant {
  if (kind === PermissionOptionKind.ALLOW_ONCE) return ButtonVariant.Primary;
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
          {request.toolCall?.rawInput ? (
            <pre className="code-block">{request.toolCall.rawInput}</pre>
          ) : null}
          <div className="chat-permission-options">
            {request.options.map((o) => (
              <Button
                key={o.optionId}
                variant={optionVariant(o.kind)}
                size={ButtonSize.Small}
                disabled={pending}
                onClick={() => answer(request.permissionRequestId, o.optionId)}
              >
                {o.name}
              </Button>
            ))}
          </div>
        </li>,
      );
    }
    if (event.case === "bridgeError" || event.case === "inputRejected") {
      rows.push(
        <li key={rows.length}>
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("error.internal")}
          </Banner>
        </li>,
      );
    }
  }
  flush();
  return rows.length ? (
    <div className="chat-transcript">
      <ol className="chat-stream">{rows}</ol>
      <div ref={end} aria-hidden="true" />
    </div>
  ) : (
    <EmptyState title={t("chat.transcript.empty")} />
  );
}
