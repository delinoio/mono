// SPDX-License-Identifier: Apache-2.0
import { useMutation, useQuery } from "@connectrpc/connect-query";
import { Run, RunStatus } from "@delino/byoa-react";
import { AgentActivity } from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  PermissionMode,
  SessionEndReason,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  type Session,
  SessionService,
} from "@delino/sandcrew-protos/v1/session_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "delino-ui/menu";
import { Select, SelectOption } from "delino-ui/select";
import { Textarea } from "delino-ui/textarea";
import {
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useAnswerRetryStore } from "../answer-retry.tsx";
import { invalidateServices, uuidV7 } from "../api.ts";
import { ChatItemView } from "../components/chat-items.tsx";
import {
  scheduledDeletionText,
  SessionStateBadge,
} from "../components/session-state.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  ErrorNotice,
  IncompleteSessionReplyNotice,
  Loading,
  PageHeader,
  QueryBoundary,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { useCreationRequestIds } from "../creation-request.ts";
import {
  formatTime,
  guestOsName,
  labels,
  sessionTitle,
  vendorName,
} from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { Link, orgPath, RouteId, sessionPath, useRouter } from "../router.tsx";
import {
  type SessionAction,
  type SessionActionOptions,
  useSessionTranscript,
} from "../session-transcript.ts";
import { StreamStatus } from "../streams.ts";
import {
  buildTranscript,
  isTurnRunning,
  type Transcript,
} from "../transcript.ts";
import {
  COMPACT_VIEWPORT_QUERY,
  shouldAutoFocus,
  useMediaQuery,
} from "../viewport.ts";

enum ChatHeaderAction {
  Options = "options",
  Delete = "delete",
}

/** Route `SESSION_CHAT`: the chat view of the owner, or the metadata view. */
export function SessionChatPage({ sessionId }: { sessionId: string }) {
  const { organizationId, userId } = useOrg();
  const { t } = useI18n();
  const query = useQuery(SessionService.method.getSession, {
    organizationId,
    sessionId,
  });
  const session = query.data?.session;
  // A deleted session, or a session of another organization, shows the
  // not-found notice. The organization shell returns to the picker when the
  // organization itself is gone from the caller's list.
  return (
    <QueryBoundary query={query} loading={t("chat.loadingSession")}>
      {() =>
        session === undefined ? (
          <ErrorNotice error={new Error("missing session")} />
        ) : session.ownerUserId === userId ? (
          <OwnerChat session={session} />
        ) : (
          <MetadataView session={session} />
        )
      }
    </QueryBoundary>
  );
}

function SessionDetails({ session }: { session: Session }) {
  const { t, lang } = useI18n();
  return (
    <dl className="details">
      <Detail term={t("newSession.agent")}>
        {vendorName(session.vendor, t)}
      </Detail>
      <Detail term={t("chat.details.guestOs")}>
        {guestOsName(session.guestOs, t)}
      </Detail>
      <Detail term={t("chat.details.created")}>
        {formatTime(session.createdAt, lang)}
      </Detail>
      {session.startedAt !== undefined ? (
        <Detail term={t("chat.details.started")}>
          {formatTime(session.startedAt, lang)}
        </Detail>
      ) : null}
      {session.pausedAt !== undefined &&
      session.state === SessionState.PAUSED ? (
        <Detail term={t("chat.details.paused")}>
          {formatTime(session.pausedAt, lang)}
        </Detail>
      ) : null}
      {session.endedAt !== undefined ? (
        <Detail term={t("chat.details.ended")}>
          {formatTime(session.endedAt, lang)}
        </Detail>
      ) : null}
    </dl>
  );
}

/** Other members see the session metadata only, never the transcript. */
function MetadataView({ session }: { session: Session }) {
  const i18n = useI18n();
  const { t } = i18n;
  const deletion = scheduledDeletionText(session, i18n);
  return (
    <>
      <PageHeader
        title={sessionTitle(session, t)}
        description={t("chat.metadataDescription")}
        action={<SessionStateBadge session={session} />}
      />
      {deletion !== undefined ? <p className="muted">{deletion}</p> : null}
      <SessionDetails session={session} />
      <p>
        <Link to={orgPath(RouteId.SessionList, session.organizationId)}>
          {t("chat.backToSessions")}
        </Link>
      </p>
    </>
  );
}

function OwnerChat({ session }: { session: Session }) {
  const { organizationId } = useOrg();
  const { navigate, isCurrentVisit } = useRouter();
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const { sessionId } = session;
  const transcriptState = useSessionTranscript(organizationId, sessionId, true);
  const transcript = useMemo(
    () => buildTranscript(transcriptState.events),
    [transcriptState.events],
  );
  const compact = useMediaQuery(COMPACT_VIEWPORT_QUERY);
  const ended = session.state === SessionState.ENDED;
  // The live stream reported that the session is gone, while the session
  // metadata, which a lookup refreshes, can still show it. No operation on it
  // can succeed, so the chat offers none until the stream connects again.
  const { sessionGone } = transcriptState;
  const canConfigure =
    !ended &&
    !sessionGone &&
    session.permissionMode !== PermissionMode.READ_ONLY;
  const composerRef = useRef<HTMLFormElement>(null);
  // The ended panel replaces the composer below the transcript. Like the
  // composer, it hides the end of the transcript unless the transcript keeps
  // its height as scroll margin.
  const endedRef = useRef<HTMLElement>(null);
  // Whether the restart field takes focus when the ended panel mounts. Direct
  // entry to an ended session focuses it on fine-pointer desktops. A live
  // ENDED transition keeps the focus and the scroll position of a user who
  // reads the transcript, and focuses the field only when the composer that
  // unmounts held the focus (the browser then moves it to `body`), so keyboard
  // users keep their place.
  const enteredEnded = useState(ended)[0];
  const restartFocus = useRef<boolean>(undefined);
  if (ended && restartFocus.current === undefined) {
    // Read during the render that ends the session, before React removes the
    // composer: the DOM still shows the focus of the last commit.
    restartFocus.current =
      (enteredEnded && shouldAutoFocus()) ||
      (composerRef.current?.contains(document.activeElement) ?? false);
  }
  // The unsent message of the composer. It lives here, not in the composer, so
  // the end of the session, which replaces the composer with the ended panel,
  // keeps it as the start of the restart message.
  const [draft, setDraft] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [optionsOpen, setOptionsOpen] = useState(false);
  // An expired login fails these actions while the page and its stream stay
  // open: show a lasting sign-in notice instead of a toast.
  const { signInError, runAction } = useActionSignInNotice();
  const { runSessionAction } = transcriptState;
  const runDirectAction = (action: SessionAction) =>
    runAction(() => runSessionAction(action));

  const answer = useMutation(SessionService.method.answerPermission);
  // The retry identity of the answers that no reply confirmed yet, keyed by
  // request and option. A retry of the same choice reuses the ID, so the
  // server returns the first result; another choice starts a new answer. The
  // store outlives this page, so leaving and re-entering the chat keeps it.
  const answerRetry = useAnswerRetryStore();
  const { loaded: historyLoaded } = transcriptState;
  const { pendingPermissionIds } = transcript;
  useEffect(() => {
    // Wait for the whole stored history: an unloaded page may hide the
    // request that an unconfirmed answer belongs to.
    if (historyLoaded) {
      answerRetry.retainPending(
        organizationId,
        sessionId,
        pendingPermissionIds,
      );
    }
  }, [
    answerRetry,
    historyLoaded,
    organizationId,
    sessionId,
    pendingPermissionIds,
  ]);
  // The answers that the API accepted whose request still shows no response
  // (for example while a paused session resumes). The request stays closed:
  // another choice would fail because the first accepted answer decides it.
  // A page reload forgets them.
  const [acceptedAnswers, setAcceptedAnswers] = useState<
    ReadonlyMap<string, string>
  >(() => new Map());
  useEffect(() => {
    // Wait for the whole stored history, like the retry store above.
    if (!historyLoaded) return;
    setAcceptedAnswers((current) => {
      const pending = new Set(pendingPermissionIds);
      const kept = [...current].filter(([id]) => pending.has(id));
      return kept.length === current.size ? current : new Map(kept);
    });
  }, [historyLoaded, pendingPermissionIds]);
  const resume = useMutation(SessionService.method.resumeSession);
  const remove = useMutation(SessionService.method.deleteSession, {
    onSuccess: () => invalidateServices(queryClient, SessionService),
  });

  const title = sessionTitle(session, t);
  const headerDescription = t("chat.headerDescription", {
    vendor: vendorName(session.vendor, t),
    permissions: t(
      labels.permissionMode[session.permissionMode] ?? "enum.unknown",
    ),
  });

  return (
    <div className="chat-page">
      {compact ? (
        <header className="page-header chat-context-bar">
          <Link
            to={orgPath(RouteId.SessionList, organizationId)}
            className="chat-context-back"
            aria-label={t("chat.backToSessions")}
          >
            <span aria-hidden="true">←</span>
          </Link>
          <div className="page-header-text chat-context-title">
            <h1 tabIndex={-1}>{title}</h1>
            <p className="chat-context-description">{headerDescription}</p>
          </div>
          <div className="chat-context-actions">
            <SessionStateBadge session={session} />
            <Menu
              onAction={(value) => {
                if (value === ChatHeaderAction.Options) {
                  setOptionsOpen(true);
                } else if (value === ChatHeaderAction.Delete) {
                  setDeleting(true);
                }
              }}
            >
              <MenuTrigger
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                className="chat-context-menu-trigger"
                aria-label={t("chat.actions")}
              >
                <span aria-hidden="true">⋯</span>
              </MenuTrigger>
              <MenuContent align="end">
                {canConfigure ? (
                  <>
                    <MenuItem value={ChatHeaderAction.Options}>
                      {t("chat.options.title")}
                    </MenuItem>
                    <MenuSeparator />
                  </>
                ) : null}
                <MenuItem value={ChatHeaderAction.Delete} destructive>
                  {t("chat.delete")}
                </MenuItem>
              </MenuContent>
            </Menu>
          </div>
        </header>
      ) : (
        <PageHeader
          title={title}
          description={headerDescription}
          action={
            <div className="header-actions">
              <SessionStateBadge session={session} />
              {canConfigure ? (
                <Button
                  variant={ButtonVariant.Secondary}
                  onClick={() => setOptionsOpen(true)}
                >
                  {t("chat.options.title")}
                </Button>
              ) : null}
              <Button
                variant={ButtonVariant.Danger}
                onClick={() => setDeleting(true)}
              >
                {t("chat.delete")}
              </Button>
            </div>
          }
        />
      )}
      {sessionGone ? null : (
        <StateBanner
          session={session}
          onResume={() =>
            runDirectAction(() =>
              resume.mutateAsync({ organizationId, sessionId }),
            )
          }
        />
      )}
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <TranscriptView
        transcript={transcript}
        loaded={transcriptState.loaded}
        loadError={transcriptState.loadError}
        onRetry={transcriptState.retryLoad}
        notice={
          <>
            {transcriptState.stream.status === StreamStatus.Reconnecting ? (
              <p className="muted" role="status">
                {t("chat.reconnecting")}
              </p>
            ) : null}
            {transcriptState.stream.status === StreamStatus.Failed ? (
              <ErrorNotice
                title={t("chat.liveUpdatesStopped")}
                error={transcriptState.stream.error}
                onRetry={transcriptState.stream.retry}
              />
            ) : null}
          </>
        }
        composerRef={ended ? endedRef : composerRef}
        acceptedAnswers={acceptedAnswers}
        answer={
          !canConfigure
            ? undefined
            : (permissionRequestId, optionId) => {
                const clientMessageId = answerRetry.idFor(
                  organizationId,
                  sessionId,
                  permissionRequestId,
                  optionId,
                );
                return runDirectAction(async () => {
                  const reply = await answer.mutateAsync({
                    organizationId,
                    sessionId,
                    permissionRequestId,
                    optionId,
                    clientMessageId,
                  });
                  answerRetry.confirm(
                    organizationId,
                    sessionId,
                    permissionRequestId,
                    optionId,
                  );
                  setAcceptedAnswers((current) =>
                    new Map(current).set(permissionRequestId, optionId),
                  );
                  return reply;
                });
              }
        }
      />
      {sessionGone ? null : ended ? (
        <EndedPanel
          ref={endedRef}
          session={session}
          transcript={transcript}
          initialText={draft}
          autoFocus={restartFocus.current === true}
        />
      ) : (
        <Composer
          ref={composerRef}
          session={session}
          transcript={transcript}
          text={draft}
          onTextChange={setDraft}
          runSessionAction={runSessionAction}
          runDirectAction={runDirectAction}
        />
      )}
      {canConfigure ? (
        <SessionOptionsDialog
          open={optionsOpen}
          onOpenChange={setOptionsOpen}
          session={session}
          transcript={transcript}
          historyLoaded={transcriptState.loaded}
          runSessionAction={runSessionAction}
        />
      ) : null}
      <ConfirmDialog
        open={deleting}
        onOpenChange={setDeleting}
        title={t("chat.deleteTitle", { session: sessionTitle(session, t) })}
        description={t("chat.deleteDescription")}
        confirmLabel={t("chat.delete")}
        onConfirm={async (opening) => {
          // Capture the route visit at submission. A metadata read that
          // reports not_found unmounts this chat while the delete is still
          // pending, which ends the dialog opening; the visit still tells
          // whether the user stayed on this chat. Dismissal or leaving the
          // chat keeps the current route.
          const stillHere = isCurrentVisit;
          await remove.mutateAsync({ organizationId, sessionId });
          if (!opening.wasDismissed() && stillHere()) {
            navigate(orgPath(RouteId.SessionList, organizationId), {
              replace: true,
            });
          }
        }}
      />
    </div>
  );
}

/** The banner of the states in which the agent cannot answer at once. */
export function StateBanner({
  session,
  onResume,
}: {
  session: Session;
  onResume: () => unknown;
}) {
  const i18n = useI18n();
  const { t } = i18n;
  switch (session.state) {
    case SessionState.PAUSED: {
      const deletion = scheduledDeletionText(session, i18n);
      return (
        <section
          className="state-banner"
          role="status"
          aria-label={t("chat.state.label")}
        >
          {session.resumeWaitExpired ? (
            <>
              <p>{t("chat.state.resumeWaitExpired")}</p>
              <Button
                variant={ButtonVariant.Secondary}
                pendingAnnouncement={t("common.loading")}
                onClick={onResume}
              >
                {t("chat.state.resumeAgain")}
              </Button>
            </>
          ) : (
            <p>{t("chat.state.paused")}</p>
          )}
          {deletion !== undefined ? (
            <p className="muted">{t("chat.state.deletion", { deletion })}</p>
          ) : null}
        </section>
      );
    }
    case SessionState.PAUSING:
      return (
        <section
          className="state-banner"
          role="status"
          aria-label={t("chat.state.label")}
        >
          <p>{t("chat.state.pausing")}</p>
        </section>
      );
    case SessionState.RESUME_QUEUED:
      return (
        <section
          className="state-banner"
          role="status"
          aria-label={t("chat.state.label")}
        >
          <p>{t("chat.state.resumeQueued")}</p>
        </section>
      );
    case SessionState.RESUMING:
      return (
        <section
          className="state-banner"
          role="status"
          aria-label={t("chat.state.label")}
        >
          <p>{t("chat.state.resuming")}</p>
        </section>
      );
    case SessionState.DISCONNECTED:
      return (
        <section
          className="state-banner state-banner-warning"
          role="status"
          aria-label={t("chat.state.label")}
        >
          <p>{t("chat.state.disconnected")}</p>
        </section>
      );
    case SessionState.QUEUED:
    case SessionState.STARTING:
      return (
        <section
          className="state-banner"
          role="status"
          aria-label={t("chat.state.label")}
        >
          <p>
            {session.state === SessionState.QUEUED
              ? t("chat.state.queued")
              : t("chat.state.starting")}
          </p>
        </section>
      );
    default:
      return null;
  }
}

// Keep following within a small distance of the unobstructed viewport edge.
const FOLLOW_SLACK_PX = 24;

/** Renders the transcript and follows new output like a chat. */
export function TranscriptView({
  transcript,
  loaded,
  loadError,
  onRetry,
  composerRef,
  answer,
  notice,
  acceptedAnswers,
}: {
  transcript: Transcript;
  loaded: boolean;
  loadError: unknown;
  onRetry: () => void;
  /**
   * Live-update status (reconnecting, stopped with a retry action). It renders
   * at the end of the transcript, before the end marker, so a reader who
   * follows new messages sees it instead of finding it far above the viewport.
   */
  notice?: ReactNode;
  /** The composer or the ended panel: its height stays below the followed end of the transcript. */
  composerRef?: RefObject<HTMLElement | null>;
  answer?: (permissionRequestId: string, optionId: string) => Promise<unknown>;
  acceptedAnswers?: ReadonlyMap<string, string>;
}) {
  const { t } = useI18n();
  const end = useRef<HTMLDivElement>(null);
  const chat = useRef<HTMLElement>(null);
  const count = transcript.items.length;
  // True while the end of the transcript is in view. Content that is added
  // or that grows (streamed message chunks merge into one item) scrolls the
  // view only then, so a user who scrolled away keeps their position.
  const following = useRef(true);
  const composerHeight = useCallback(
    () => composerRef?.current?.getBoundingClientRect().height ?? 0,
    [composerRef],
  );
  const followEnd = useCallback(() => {
    const marker = end.current;
    if (!following.current || !marker) return;
    marker.style.scrollMarginBlockEnd = `${composerHeight()}px`;
    marker.scrollIntoView?.({ block: "end" });
  }, [composerHeight]);
  useEffect(() => {
    const onScroll = () => {
      const marker = end.current;
      if (!marker) return;
      const viewport = window.visualViewport;
      const viewportBottom = viewport
        ? viewport.offsetTop + viewport.height
        : window.innerHeight;
      following.current =
        marker.getBoundingClientRect().top <=
        viewportBottom - composerHeight() + FOLLOW_SLACK_PX;
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    const viewport = window.visualViewport;
    viewport?.addEventListener("resize", followEnd);
    viewport?.addEventListener("scroll", onScroll, { passive: true });
    const composer = composerRef?.current;
    const resize = composer ? new ResizeObserver(followEnd) : undefined;
    if (composer) resize?.observe(composer, { box: "border-box" });
    return () => {
      window.removeEventListener("scroll", onScroll);
      viewport?.removeEventListener("resize", followEnd);
      viewport?.removeEventListener("scroll", onScroll);
      resize?.disconnect();
    };
  }, [composerRef, composerHeight, followEnd]);
  // Content can grow without a React update, for example when a Markdown
  // image finishes loading. Follow that growth too; followEnd keeps the
  // position of a reader who scrolled away.
  useEffect(() => {
    const section = chat.current;
    if (!loaded || !section || typeof ResizeObserver === "undefined") return;
    const resize = new ResizeObserver(followEnd);
    resize.observe(section);
    return () => resize.disconnect();
  }, [loaded, followEnd]);
  useLayoutEffect(() => {
    followEnd();
  }, [followEnd, loaded, transcript]);
  if (loadError !== undefined && !loaded) {
    return (
      <>
        <ErrorNotice
          title={t("chat.transcript.loadFailed")}
          error={loadError}
          onRetry={onRetry}
        />
        {notice}
      </>
    );
  }
  if (!loaded) {
    return (
      <>
        <Loading label={t("chat.transcript.loading")} />
        {notice}
      </>
    );
  }
  return (
    <section
      ref={chat}
      className="chat"
      aria-label={t("chat.transcript.label")}
    >
      {count === 0 ? (
        <p className="muted">{t("chat.transcript.empty")}</p>
      ) : (
        transcript.items.map((item) => (
          <ChatItemView
            key={item.key}
            item={item}
            actions={{ answer, accepted: acceptedAnswers }}
          />
        ))
      )}
      {notice}
      <div ref={end} />
    </section>
  );
}

function Composer({
  ref,
  session,
  transcript,
  text,
  onTextChange: setText,
  runSessionAction,
  runDirectAction,
}: {
  ref: RefObject<HTMLFormElement | null>;
  session: Session;
  transcript: Transcript;
  /** The unsent message; the chat owns it so the ended panel can reuse it. */
  text: string;
  onTextChange: (text: string) => void;
  runSessionAction: (
    action: SessionAction,
    options?: SessionActionOptions,
  ) => Promise<void>;
  runDirectAction: (action: SessionAction) => Promise<void>;
}) {
  const { organizationId } = useOrg();
  const { t } = useI18n();
  const [error, setError] = useState<MessageKey>();
  // The ID of every send that did not succeed, by message text. A retry of the
  // same text reuses its ID, so the API deduplicates a message whose response
  // was lost, even when the user sent other messages in between.
  const unconfirmed = useRef(new Map<string, string>());
  // Counts the user's edits of the field. A send that succeeds compares it to
  // the count at submission, because a new draft can repeat the sent text.
  const draftRevision = useRef(0);
  const send = useMutation(SessionService.method.sendMessage);
  const cancel = useMutation(SessionService.method.cancelTurn);
  // A turn that waits for a permission answer is still running: the
  // session is WAITING_FOR_INPUT, and Stop cancels the suspended turn.
  // Paused and ended sessions have no agent to cancel.
  const running =
    isTurnRunning(transcript) &&
    (session.state === SessionState.RUNNING ||
      session.state === SessionState.WAITING_FOR_INPUT);

  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (send.isPending) return;
    const message = text.trim();
    if (message === "") {
      setError("chat.composer.error");
      return;
    }
    const earlierId = unconfirmed.current.get(message);
    const clientMessageId = earlierId ?? uuidV7();
    unconfirmed.current.set(message, clientMessageId);
    const submittedRevision = draftRevision.current;
    try {
      await runSessionAction(
        () =>
          send.mutateAsync({
            organizationId,
            sessionId: session.sessionId,
            clientMessageId,
            text: message,
          }),
        // A retry under an earlier ID gets the stored reply of the first
        // attempt, which can be older than the current session.
        { replay: earlierId !== undefined },
      );
      unconfirmed.current.delete(message);
      // The textarea stays editable while the message sends; clear only the
      // submitted draft, and keep one the user entered after submitting it.
      if (draftRevision.current === submittedRevision) setText("");
    } catch {
      // The composer shows the mutation error and keeps the text.
    }
  };
  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (
      event.key === "Enter" &&
      (event.metaKey || event.ctrlKey) &&
      !event.nativeEvent.isComposing
    ) {
      event.preventDefault();
      void submit();
    }
  };

  return (
    <form ref={ref} className="composer" onSubmit={submit} noValidate>
      <Textarea
        label={t("chat.composer.label")}
        description={t("chat.composer.help")}
        value={text}
        onValueChange={(v: string) => {
          draftRevision.current += 1;
          setText(v);
          setError(undefined);
        }}
        onKeyDown={onKeyDown}
        error={error === undefined ? undefined : t(error)}
        autoFocus={shouldAutoFocus()}
        autoResize
        rows={2}
      />
      {send.error ? <ErrorNotice error={send.error} /> : null}
      <div className="composer-actions">
        {running ? (
          <Run.CancelButton
            status={
              transcript.activity === AgentActivity.WAITING_FOR_PERMISSION
                ? RunStatus.WaitingForPermission
                : RunStatus.Running
            }
            render={
              <Button
                variant={ButtonVariant.Secondary}
                pendingAnnouncement={t("common.loading")}
              />
            }
            disabled={cancel.isPending}
            onCancel={() =>
              runDirectAction(() =>
                cancel.mutateAsync({
                  organizationId,
                  sessionId: session.sessionId,
                  clientMessageId: uuidV7(),
                }),
              )
            }
          >
            {t("chat.composer.stop")}
          </Run.CancelButton>
        ) : null}
        <Button type="submit" disabled={send.isPending}>
          {session.state === SessionState.PAUSED
            ? t("chat.composer.sendAndResume")
            : t("chat.composer.send")}
        </Button>
      </div>
    </form>
  );
}

function EndedPanel({
  ref,
  session,
  transcript,
  initialText,
  autoFocus,
}: {
  ref: RefObject<HTMLElement | null>;
  session: Session;
  transcript: Transcript;
  /** The unsent composer message of the session that just ended. */
  initialText: string;
  /** Whether the first-message field takes focus when the panel mounts. */
  autoFocus: boolean;
}) {
  const { organizationId } = useOrg();
  const { navigate, isCurrentVisit } = useRouter();
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const [text, setText] = useState(initialText);
  const [error, setError] = useState<MessageKey>();
  // A reply without a session id is not a request error, so the mutation
  // has no error to show for it.
  const [incompleteReply, setIncompleteReply] = useState(false);
  const restart = useMutation(
    SessionService.method.restartSessionFromTranscript,
    {
      onSuccess: () => invalidateServices(queryClient, SessionService),
    },
  );
  const requestIds = useCreationRequestIds();
  const installFailed =
    session.endReason === SessionEndReason.START_FAILED &&
    transcript.agentInstallFailed;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (restart.isPending) return;
    const message = text.trim();
    if (message === "") {
      setError("chat.ended.error");
      return;
    }
    setIncompleteReply(false);
    // The user can leave the chat while the new session starts; the redirect
    // then must not pull them away from the page they went to.
    const stillHere = isCurrentVisit;
    const request = {
      organizationId,
      sessionId: session.sessionId,
      firstMessage: message,
    };
    try {
      const res = await restart.mutateAsync({
        ...request,
        clientRequestId: requestIds.idFor(request),
      });
      if (!stillHere()) return;
      const sessionId = res.session?.sessionId;
      if (sessionId === undefined || sessionId === "") {
        // Keep the form and its draft; the user can try again.
        setIncompleteReply(true);
        return;
      }
      navigate(sessionPath(organizationId, sessionId));
    } catch {
      // The form shows the mutation error.
    }
  };

  return (
    <section ref={ref} className="ended" aria-label={t("chat.ended.label")}>
      <h2>{t("chat.ended.title")}</h2>
      <p>
        {t("chat.ended.reason", {
          reason: t(labels.endReason[session.endReason] ?? "enum.unknown"),
        })}
      </p>
      {installFailed ? <p>{t("chat.ended.installFailed")}</p> : null}
      <form className="form" onSubmit={submit} noValidate>
        <Textarea
          label={t("chat.ended.firstMessage")}
          autoFocus={autoFocus}
          description={t("chat.ended.firstMessageHelp")}
          value={text}
          onValueChange={(v: string) => {
            setText(v);
            setError(undefined);
          }}
          error={error === undefined ? undefined : t(error)}
          // Lock the submitted draft while the restart is pending: a
          // successful restart navigates to a new session whose composer
          // starts empty, so an edit made during the wait would be lost.
          // Read-only, not disabled, keeps the focus on the field when the
          // restart fails.
          readOnly={restart.isPending}
          rows={3}
        />
        {restart.error ? <ErrorNotice error={restart.error} /> : null}
        {incompleteReply ? <IncompleteSessionReplyNotice /> : null}
        <div className="form-actions">
          <Button type="submit" disabled={restart.isPending}>
            {t("chat.ended.restart")}
          </Button>
        </div>
      </form>
    </section>
  );
}

/** The select value of the agent's default. */
const NO_VALUE = "";

function SessionOptionsDialog({
  open,
  onOpenChange,
  session,
  transcript,
  historyLoaded,
  runSessionAction,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  session: Session;
  transcript: Transcript;
  /** Whether every stored transcript event has loaded. */
  historyLoaded: boolean;
  runSessionAction: (action: SessionAction) => Promise<void>;
}) {
  const { organizationId } = useOrg();
  const { t } = useI18n();
  const setMode = useMutation(SessionService.method.setSessionMode);
  const setOption = useMutation(SessionService.method.setSessionConfigOption);
  // The reply goes through the session action guard: a newer WatchSession
  // update, such as the end of the session, stays when an older reply arrives
  // late. The mutation keeps the failure, which the dialog shows below.
  // Each change first resets both mutations, so the dialog shows only the
  // feedback of the latest change: a later success clears an earlier failure
  // of the other mutation, and a later failure replaces it.
  const changeSession = (action: SessionAction) => {
    setMode.reset();
    setOption.reset();
    return runSessionAction(action).catch(() => {});
  };
  // The mutations live as long as the page, so closing the dialog drops the
  // feedback and a reopened dialog starts clean.
  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setMode.reset();
      setOption.reset();
    }
    onOpenChange(next);
  };
  // The latest values come from the transcript once the whole stored history
  // has loaded; the transcript of a partial history (a page still loading or
  // a failed page read) ends before the newest update, so the session
  // metadata, which is current, supplies the values until then. After the
  // history loaded, an empty mode snapshot or option update from the
  // transcript is an explicit clear, so the metadata supplies the values only
  // before the first update.
  const modeSnapshot = historyLoaded && transcript.modeSnapshotSeen;
  const modes = modeSnapshot
    ? transcript.availableModes
    : (session.agent?.availableModes ?? []);
  const currentModeId = modeSnapshot
    ? transcript.currentModeId || NO_VALUE
    : (session.agent?.currentModeId ?? NO_VALUE);
  const configOptions =
    historyLoaded && transcript.configOptionsSeen
      ? transcript.configOptions
      : (session.agent?.configOptions ?? []);
  const permissionMode =
    (historyLoaded ? transcript.permissionMode : undefined) ??
    session.permissionMode;
  const paused =
    session.state === SessionState.PAUSED ||
    session.state === SessionState.PAUSING;
  const pending = setMode.isPending || setOption.isPending;
  const error = setMode.error ?? setOption.error;

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogTitle>{t("chat.options.title")}</DialogTitle>
        <DialogDescription>
          {paused
            ? t("chat.options.descriptionPaused")
            : t("chat.options.description")}
        </DialogDescription>
        <div className="form">
          <Select
            label={t("chat.options.permissions")}
            description={t("chat.options.permissionsHelp")}
            value={String(permissionMode)}
            disabled={paused || pending}
            onValueChange={(v) => {
              if (v === null || Number(v) === permissionMode) return;
              void changeSession(() =>
                setMode.mutateAsync({
                  organizationId,
                  sessionId: session.sessionId,
                  clientMessageId: uuidV7(),
                  mode: {
                    case: "permissionMode",
                    value: Number(v) as PermissionMode,
                  },
                }),
              );
            }}
          >
            <SelectOption value={String(PermissionMode.AUTO_APPROVE)}>
              {t(labels.permissionMode[PermissionMode.AUTO_APPROVE])}
            </SelectOption>
            <SelectOption value={String(PermissionMode.ASK)}>
              {t(labels.permissionMode[PermissionMode.ASK])}
            </SelectOption>
          </Select>
          {modes.length > 0 ? (
            <Select
              label={t("newSession.mode")}
              value={currentModeId}
              disabled={paused || pending}
              onValueChange={(v) => {
                if (v === null || v === currentModeId) return;
                void changeSession(() =>
                  setMode.mutateAsync({
                    organizationId,
                    sessionId: session.sessionId,
                    clientMessageId: uuidV7(),
                    mode: { case: "modeId", value: v },
                  }),
                );
              }}
            >
              {modes.map((m) => (
                <SelectOption key={m.modeId} value={m.modeId}>
                  {m.name}
                </SelectOption>
              ))}
            </Select>
          ) : null}
          {configOptions.map((o) => (
            <Select
              key={o.configOptionId}
              label={o.name}
              value={o.currentValueId}
              disabled={paused || pending}
              onValueChange={(v) => {
                if (v === null || v === o.currentValueId) return;
                void changeSession(() =>
                  setOption.mutateAsync({
                    organizationId,
                    sessionId: session.sessionId,
                    clientMessageId: uuidV7(),
                    configOptionId: o.configOptionId,
                    valueId: v,
                  }),
                );
              }}
            >
              {o.values.map((value) => (
                <SelectOption key={value.valueId} value={value.valueId}>
                  {value.name}
                </SelectOption>
              ))}
            </Select>
          ))}
          {modes.length === 0 && configOptions.length === 0 ? (
            <p className="muted">{t("chat.options.none")}</p>
          ) : null}
          {error ? <ErrorNotice error={error} /> : null}
        </div>
        <DialogActions>
          <DialogClose>{t("common.done")}</DialogClose>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}
