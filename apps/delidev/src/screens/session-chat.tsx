// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useQuery as useRpc, useTransport } from "@connectrpc/connect-query";
import {
  AgentActivity,
  PermissionOptionKind,
  type ToolCallContent,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { SessionState } from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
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
import { Badge } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Collapsible,
  CollapsiblePanel,
  CollapsibleTrigger,
} from "delino-ui/collapsible";
import { EmptyState } from "delino-ui/empty-state";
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
import { useRequestIds } from "../api.ts";
import { useI18n } from "../i18n.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { LoadingList } from "../ui/screen.tsx";
import { summarizeDiffs, type DiffSummary } from "./session-diffs.ts";
import {
  permissionModeKey,
  sessionStateTone,
  states,
  vendors,
} from "./session-labels.ts";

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
        navigate(hrefOf("sessions"), { replace: true });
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
              <Link className="breadcrumb-link" to={hrefOf("sessions")}>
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
  const toolCalls = new Map<
    string,
    { title: string; content: ToolCallContent[] }
  >();
  for (const { event } of events) {
    if (event.case === "toolCall") {
      toolCalls.set(event.value.toolCallId, {
        title: event.value.title,
        content: event.value.content,
      });
    } else if (event.case === "toolCallUpdate") {
      const current = toolCalls.get(event.value.toolCallId);
      toolCalls.set(event.value.toolCallId, {
        title: event.value.title ?? current?.title ?? "",
        content: event.value.content?.items ?? current?.content ?? [],
      });
    }
  }
  const shownToolCalls = new Set<string>();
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
      const toolCallId = event.value.toolCallId;
      if (!shownToolCalls.has(toolCallId)) {
        shownToolCalls.add(toolCallId);
        const toolCall = toolCalls.get(toolCallId);
        const title = toolCall?.title ?? "";
        const diffs = (toolCall?.content ?? []).filter(
          ({ content: item }) => item.case === "diff",
        );
        if (title || diffs.length > 0) {
          rows.push(
            <li key={rows.length} className="chat-tool">
              {title ? (
                <div className="chat-tool-header">
                  <span className="chat-tool-title">{title}</span>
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
