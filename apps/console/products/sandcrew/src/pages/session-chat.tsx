// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import { Run, RunStatus } from "@delino/byoa-react";
import {
  AgentActivity,
  ConfigOptionCategory,
  type ConfigOption,
  PermissionOutcome,
  StopReason,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  PermissionMode,
  SessionEndReason,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  type Session,
  SessionService,
} from "@delino/sandcrew-protos/v1/session_pb";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
  useSyncExternalStore,
} from "react";
import { useAnswerRetryStore } from "../answer-retry.tsx";
import { validChoiceId } from "../agent-choice-id.ts";
import { agentChoiceLabels } from "../agent-choice-labels.ts";
import { invalidateServices, uuidV7 } from "../api.ts";
import { useChatSubmissions, useSubmission } from "../chat-submission.tsx";
import {
  ChatItemView,
  type PermissionAnswerLabels,
} from "../components/chat-items.tsx";
import { useRemovedControlFocus } from "../components/focus.ts";
import {
  scheduledDeletionText,
  SessionStateBadge,
} from "../components/session-state.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  type ActionFailureContext,
  ConfirmDialog,
  Detail,
  ErrorNotice,
  IncompleteSessionReplyNotice,
  Loading,
  PageHeader,
  QueryBoundary,
  SignInAction,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { useCreationRequestIds } from "../creation-request.ts";
import { fragmentIdsFromHash } from "../footnote-fragment.ts";
import {
  errorCodeLabel,
  errorMessageWithCode,
  formatTime,
  guestOsName,
  labels,
  sessionTitle,
  timestampMs,
  vendorName,
} from "../format.ts";
import { type MessageKey, type Translate, useI18n } from "../i18n.ts";
import {
  type MessageSendAttempt,
  useMessageRetryStore,
} from "../message-retry.tsx";
import { Link, orgPath, RouteId, sessionPath, useRouter } from "../router.tsx";
import {
  type SessionAction,
  type SessionSnapshot,
  useSessionTranscript,
} from "../session-transcript.ts";
import { StreamStatus } from "../streams.ts";
import {
  buildTranscript,
  ChatItemKind,
  type ContentItem,
  isTurnRunning,
  type PermissionItem,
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
  const query = useSession(organizationId, sessionId);
  // A deleted session, or a session of another organization, shows the
  // not-found notice. The organization shell returns to the picker when the
  // organization itself is gone from the caller's list.
  return (
    <QueryBoundary query={query} loading={t("chat.loadingSession")}>
      {({ session }) =>
        session.ownerUserId === userId ? (
          <OwnerChat session={session} />
        ) : (
          <MetadataView session={session} />
        )
      }
    </QueryBoundary>
  );
}

/**
 * Reads the session metadata. The chat needs the session message, so a reply
 * without it fails the read and is not cached: a failed refresh then keeps
 * the last loaded chat and its unsent input, and offers a metadata retry.
 */
function useSession(organizationId: string, sessionId: string) {
  const options = createQueryOptions(
    SessionService.method.getSession,
    { organizationId, sessionId },
    { transport: useTransport() },
  );
  return useQuery({
    ...options,
    async queryFn(context: Parameters<typeof options.queryFn>[0]) {
      const { session, ...response } = await options.queryFn(context);
      if (session === undefined) {
        throw new ConnectError("session reply has no session", Code.Internal);
      }
      return { ...response, session };
    },
  });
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
  // Pending actions read the transcript of the latest render, not the one of
  // the render that started them.
  const latestTranscript = useRef(transcript);
  latestTranscript.current = transcript;
  const compact = useMediaQuery(COMPACT_VIEWPORT_QUERY);
  const ended = session.state === SessionState.ENDED;
  const { loaded: historyLoaded } = transcriptState;
  // The latest transcript update supplies the permission mode once the whole
  // stored history has loaded; the session metadata supplies it until then.
  // A read-only policy from either source stays visible and locks the controls.
  const transcriptPermissionMode = historyLoaded
    ? transcript.permissionMode
    : undefined;
  const readOnly =
    session.permissionMode === PermissionMode.READ_ONLY ||
    transcriptPermissionMode === PermissionMode.READ_ONLY;
  const permissionMode = readOnly
    ? PermissionMode.READ_ONLY
    : (transcriptPermissionMode ?? session.permissionMode);
  const canConfigure = !ended && !readOnly;
  const pageRef = useRef<HTMLDivElement>(null);
  // Keep the keyboard position when a streamed update removes the focused
  // chat control, such as a permission option, Stop or a tool details trigger.
  useRemovedControlFocus(pageRef);
  const composerRef = useRef<HTMLFormElement>(null);
  // Whether the transcript follows its end, shared so an ending session keeps
  // the reading position of a user who scrolled back in the composer.
  const followingRef = useRef(true);
  // The unsent text of the composer. The composer unmounts when the session
  // ends, and the restart field of the ended panel starts from this text, so
  // the draft stays available to copy or to start the new session with.
  const composerDraft = useRef("");
  // A send can fail after the ended panel replaces the composer.
  const failures = useSendFailures();
  // The last message that the composer sent, which can succeed after the
  // session ended and the composer unmounted. The ended panel drops a draft
  // that it took from the composer when that draft turns out to be sent.
  const [sentDraft, setSentDraft] = useState<{ text: string }>();
  // The ended panel takes the place of the composer below the transcript, so
  // it holds back the end of the transcript from the viewport bottom the same
  // way: following the end then leaves the restart field in view.
  const endedPanelRef = useRef<HTMLElement>(null);
  // Whether the restart field takes focus when the ended panel mounts. Direct
  // entry to an ended session focuses it on fine-pointer desktops. A live
  // ENDED transition keeps the focus and the scroll position of a user who
  // reads the transcript, and focuses the field only when the composer that
  // unmounts held the focus and the reader follows the end of the transcript,
  // so a reader who scrolled back keeps their visible passage instead of
  // scrolling to the field.
  const enteredEnded = useState(ended)[0];
  const restartFocus = useRef<boolean>(undefined);
  if (ended && restartFocus.current === undefined) {
    // Read during the render that ends the session, before React removes the
    // composer: the DOM still shows the focus of the last commit.
    restartFocus.current =
      (enteredEnded && shouldAutoFocus()) ||
      (followingRef.current &&
        (composerRef.current?.contains(document.activeElement) ?? false));
  }
  const [deleting, setDeleting] = useState(false);
  const [optionsOpen, setOptionsOpen] = useState(false);
  // An expired login fails these actions while the page and its stream stay
  // open: show a lasting sign-in notice instead of a toast.
  const { signInError, runAction } = useActionSignInNotice();
  const { runSessionAction } = transcriptState;
  const runDirectAction = (
    action: SessionAction,
    since?: SessionSnapshot,
    confirmed?: (transcript: Transcript) => boolean,
    failure?: ActionFailureContext,
  ) =>
    runAction(
      () => runSessionAction(action, since),
      confirmed === undefined
        ? undefined
        : () => confirmed(latestTranscript.current),
      failure,
    );

  const answer = useMutation(SessionService.method.answerPermission);
  // The retry identity of the answers that no reply confirmed yet, keyed by
  // request and option. A retry of the same choice reuses the ID, so the
  // server returns the first result; another choice starts a new answer. The
  // store outlives this page, so leaving and re-entering the chat keeps it.
  const answerRetry = useAnswerRetryStore();
  // A reply that accepted an answer ends the choice for its request, although
  // the request stays pending until the agent continues: a second answer would
  // fail at the API. The version makes this render read the store again.
  useSyncExternalStore(answerRetry.subscribe, answerRetry.getVersion);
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
  const resume = useMutation(SessionService.method.resumeSession);
  const remove = useMutation(SessionService.method.deleteSession, {
    onSuccess: () => {
      // Start the cache refresh without awaiting it. Invalidating the cached
      // session starts a metadata read for the deleted ID; awaiting that read
      // keeps the confirmation open and blocks the return to the session list
      // until it settles.
      void invalidateServices(queryClient, SessionService);
    },
  });

  const title = sessionTitle(session, t);
  const headerDescription = t("chat.headerDescription", {
    vendor: vendorName(session.vendor, t),
    permissions: t(labels.permissionMode[permissionMode] ?? "enum.unknown"),
  });
  const modes =
    historyLoaded && transcript.modeSnapshotSeen
      ? transcript.availableModes
      : (session.agent?.availableModes ?? []);
  const currentModeId =
    historyLoaded && transcript.modeSnapshotSeen
      ? transcript.currentModeId
      : (session.agent?.currentModeId ?? "");
  // Follow the transcript end only when the visible notice changes. Using the
  // notice element itself would rerun the scroll on every render and move
  // focus navigation away from an in-page link target.
  const bannerState = [
    SessionState.PAUSED,
    SessionState.PAUSING,
    SessionState.RESUME_QUEUED,
    SessionState.RESUMING,
    SessionState.DISCONNECTED,
    SessionState.QUEUED,
    SessionState.STARTING,
  ].includes(session.state)
    ? session.state
    : "";
  const streamError = transcriptState.stream.error;
  const streamNotice =
    transcriptState.stream.status === StreamStatus.Reconnecting ||
    transcriptState.stream.status === StreamStatus.Failed
      ? transcriptState.stream.status
      : "";
  const noticeKey = [
    bannerState,
    session.state === SessionState.PAUSED
      ? `${session.resumeWaitExpired ? "1" : "0"}:${
          timestampMs(session.scheduledDeletionTime) ?? ""
        }`
      : "",
    streamNotice,
    streamNotice === StreamStatus.Failed
      ? `${errorCodeLabel(streamError) ?? ""}:${
          streamError instanceof Error
            ? streamError.message
            : String(streamError ?? "")
        }`
      : "",
  ].join("|");
  const readOnlyPolicy = readOnly ? (
    <p className="chat-policy" role="note">
      {t("chat.modeChanged", {
        mode:
          modes.find((m) => m.modeId === currentModeId)?.name ||
          currentModeId ||
          t("chat.agentDefaultMode"),
        permissions: t(labels.permissionMode[PermissionMode.READ_ONLY]),
      })}
    </p>
  ) : undefined;

  return (
    <div ref={pageRef} className="chat-page">
      {compact ? (
        <header
          className={
            readOnly
              ? "page-header chat-context-bar chat-context-bar-readonly"
              : "page-header chat-context-bar"
          }
        >
          <Link
            to={orgPath(RouteId.SessionList, organizationId)}
            className="chat-context-back"
            aria-label={t("chat.backToSessions")}
          >
            <span aria-hidden="true">←</span>
          </Link>
          <div className="page-header-text chat-context-title">
            <h1 tabIndex={-1}>{title}</h1>
            {readOnly ? null : (
              <p className="chat-context-description">{headerDescription}</p>
            )}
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
          {readOnly ? (
            <p className="chat-context-policy">{headerDescription}</p>
          ) : null}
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
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <TranscriptView
        transcript={transcript}
        loaded={transcriptState.loaded}
        loadError={transcriptState.loadError}
        onRetry={transcriptState.retryLoad}
        policy={readOnlyPolicy}
        noticeKey={noticeKey}
        notice={
          <>
            <StateBanner
              session={session}
              onResume={() =>
                runDirectAction(() =>
                  resume.mutateAsync({ organizationId, sessionId }),
                )
              }
            />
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
        composerRef={ended ? endedPanelRef : composerRef}
        followingRef={followingRef}
        ended={ended}
        acceptedOption={(permissionRequestId) =>
          answerRetry.acceptedOption(
            organizationId,
            sessionId,
            permissionRequestId,
          )
        }
        pendingOption={(permissionRequestId) =>
          answerRetry.pendingOption(
            organizationId,
            sessionId,
            permissionRequestId,
          )
        }
        answer={
          !canConfigure
            ? undefined
            : (permissionRequestId, optionId, labels) => {
                if (
                  !answerRetry.beginAnswer(
                    organizationId,
                    sessionId,
                    permissionRequestId,
                    optionId,
                  )
                ) {
                  return Promise.resolve();
                }
                const { clientMessageId, since } = answerRetry.attemptFor(
                  organizationId,
                  sessionId,
                  permissionRequestId,
                  optionId,
                  transcriptState.snapshotSession,
                );
                return runDirectAction(
                  async () => {
                    try {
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
                      return reply;
                    } finally {
                      answerRetry.endAnswer(
                        organizationId,
                        sessionId,
                        permissionRequestId,
                      );
                    }
                  },
                  since,
                  (current) =>
                    permissionAnswerConfirmed(
                      current,
                      permissionRequestId,
                      optionId,
                    ),
                  {
                    key: "chat.permission.failed",
                    values: {
                      subject: labels.subject,
                      option: labels.option,
                    },
                  },
                );
              }
        }
      />
      {ended ? (
        <EndedPanel
          ref={endedPanelRef}
          session={session}
          transcript={transcript}
          initialText={composerDraft.current}
          failedMessages={failures.messages}
          sentDraft={sentDraft}
          autoFocus={restartFocus.current === true}
        />
      ) : (
        <Composer
          ref={composerRef}
          session={session}
          transcript={transcript}
          historyLoaded={transcriptState.loaded}
          snapshotSession={transcriptState.snapshotSession}
          draftRef={composerDraft}
          failures={failures}
          onDraftSent={setSentDraft}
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
        pendingKey={sessionId}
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
function StateBanner({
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

/**
 * The element inside the transcript that the current URL fragment names, if
 * any. Browsers decode percent escapes when they match a fragment to an ID.
 */
function fragmentTarget(section: HTMLElement): HTMLElement | null {
  for (const id of fragmentIdsFromHash(window.location.hash)) {
    const target = document.getElementById(id);
    if (target instanceof HTMLElement && section.contains(target)) {
      return target;
    }
  }
  return null;
}

/** Renders the transcript and follows new output like a chat. */
export function TranscriptView({
  transcript,
  loaded,
  loadError,
  onRetry,
  composerRef,
  followingRef,
  answer,
  acceptedOption,
  pendingOption,
  notice,
  noticeKey,
  policy,
  ended,
}: {
  transcript: Transcript;
  loaded: boolean;
  loadError: unknown;
  onRetry: () => void;
  /** The session policy, shown at the top of the transcript when restricted. */
  policy?: ReactNode;
  /**
   * Connection and recovery notices (session state, reconnecting, stopped with
   * a retry action). They render at the end of the transcript, before the end
   * marker, so a reader who follows new messages sees them instead of finding
   * them far above the viewport.
   */
  notice?: ReactNode;
  /**
   * Identity of the notice content. It changes when the notice appears, updates
   * or clears, without changing on renders that draw the same notice.
   */
  noticeKey?: string;
  composerRef?: RefObject<HTMLElement | null>;
  /**
   * Whether the transcript follows its end, shared with the chat page so an
   * ended session can keep the position of a reader who scrolled back.
   */
  followingRef?: RefObject<boolean>;
  answer?: (
    permissionRequestId: string,
    optionId: string,
    labels: PermissionAnswerLabels,
  ) => Promise<unknown>;
  acceptedOption?: (permissionRequestId: string) => string | undefined;
  pendingOption?: (permissionRequestId: string) => string | undefined;
  /** Whether the session ended, so an unanswered permission request is interrupted. */
  ended?: boolean;
}) {
  const { t } = useI18n();
  const end = useRef<HTMLDivElement>(null);
  const chat = useRef<HTMLElement>(null);
  const count = transcript.items.length;
  const [permissionAnnouncement, setPermissionAnnouncement] = useState<{
    id: number;
    text: string;
  }>();
  const announcedPermissions = useRef<Set<string> | null>(null);
  useEffect(() => {
    if (!loaded) {
      announcedPermissions.current = null;
      return;
    }
    const pending = transcript.items.filter(
      (item): item is PermissionItem =>
        item.kind === ChatItemKind.Permission && item.response === undefined,
    );
    if (announcedPermissions.current === null) {
      // Requests in the stored history are already part of the transcript.
      // Only a request that streams in after the history announces itself.
      announcedPermissions.current = new Set(pending.map((item) => item.key));
      return;
    }
    const announced = announcedPermissions.current;
    const fresh = pending.filter((item) => !announced.has(item.key));
    for (const item of pending) announced.add(item.key);
    const latest = fresh.at(-1);
    if (latest === undefined) return;
    const subject =
      latest.toolTitle.trim() !== ""
        ? latest.toolTitle
        : t("chat.permission.aToolCall");
    setPermissionAnnouncement((current) => ({
      id: (current?.id ?? 0) + 1,
      text: t("chat.permission.asks", { subject }),
    }));
  }, [loaded, t, transcript]);
  // True while the end of the transcript is in view. Content that is added
  // or that grows (streamed message chunks merge into one item) scrolls the
  // view only then, so a user who scrolled away keeps their position.
  const ownFollowing = useRef(true);
  const following = followingRef ?? ownFollowing;
  // Compact code blocks cap their height and scroll on their own, so new
  // streamed lines can arrive below the visible pane while the outer
  // transcript stays at its end. Track whether each pane is at its end to
  // keep those lines visible; a reader who scrolls back in a pane keeps its
  // position until they return to its end.
  const codePaneFollowing = useRef(new WeakMap<HTMLElement, boolean>());
  const onCodePaneScroll = useCallback((event: Event) => {
    const pane = event.target;
    if (
      !(pane instanceof HTMLElement) ||
      !pane.classList.contains("code-block")
    ) {
      return;
    }
    codePaneFollowing.current.set(
      pane,
      pane.scrollHeight - pane.scrollTop - pane.clientHeight <= FOLLOW_SLACK_PX,
    );
  }, []);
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
  const followCodePanes = useCallback(() => {
    if (!loaded) return;
    const section = chat.current;
    if (!section) return;
    const transcriptFollowing = following.current;
    for (const pane of section.querySelectorAll<HTMLElement>(".code-block")) {
      let paneFollowing = codePaneFollowing.current.get(pane);
      if (paneFollowing === undefined) {
        // A pane that appears with more lines than its height limit starts at
        // its top, so it must keep that reading position rather than jump.
        paneFollowing =
          pane.scrollHeight - pane.scrollTop - pane.clientHeight <=
          FOLLOW_SLACK_PX;
        codePaneFollowing.current.set(pane, paneFollowing);
      }
      if (!transcriptFollowing || !paneFollowing) continue;
      pane.scrollTop = Math.max(0, pane.scrollHeight - pane.clientHeight);
    }
  }, [following, loaded]);
  useEffect(() => {
    const onScroll = () => {
      const marker = end.current;
      if (!marker) return;
      const viewport = window.visualViewport;
      const viewportBottom = viewport
        ? viewport.offsetTop + viewport.height
        : window.innerHeight;
      const wasFollowing = following.current;
      following.current =
        marker.getBoundingClientRect().top <=
        viewportBottom - composerHeight() + FOLLOW_SLACK_PX;
      if (!wasFollowing && following.current) followCodePanes();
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
  }, [composerRef, composerHeight, followCodePanes, following, followEnd]);
  useEffect(() => {
    const section = chat.current;
    if (!loaded || !section) return;
    section.addEventListener("scroll", onCodePaneScroll, true);
    return () => section.removeEventListener("scroll", onCodePaneScroll, true);
  }, [loaded, onCodePaneScroll]);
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
  // A history entry can name a footnote of the stored transcript, for example
  // after a reload or a return from the session list. Restore that target
  // once the transcript renders instead of following the end, so the note
  // stays below the top bar at the reading position of the history entry.
  // A target inside a disclosure mounts after its owner opens it; keep waiting
  // for that content instead of treating the fragment as handled.
  const restoredFragment = useRef(false);
  useLayoutEffect(() => {
    if (!loaded || restoredFragment.current) return;
    const section = chat.current;
    if (!section || fragmentIdsFromHash(window.location.hash).length === 0) {
      return;
    }
    const restore = () => {
      const target = fragmentTarget(section);
      if (!target) return false;
      restoredFragment.current = true;
      following.current = false;
      target.scrollIntoView?.({ block: "start" });
      return true;
    };
    if (restore() || typeof MutationObserver === "undefined") return;
    const observer = new MutationObserver(() => {
      if (restore()) observer.disconnect();
    });
    observer.observe(section, { childList: true, subtree: true });
    return () => observer.disconnect();
  }, [following, loaded]);
  useLayoutEffect(() => {
    followEnd();
  }, [followEnd, loaded, noticeKey, transcript]);
  useLayoutEffect(() => {
    followCodePanes();
  }, [followCodePanes, loaded, transcript]);
  const urlFragmentIds = fragmentIdsFromHash(window.location.hash);
  return (
    // Keep the notice at the same tree position across the loading, error and
    // loaded branches so a recovery action that mounts while the transcript
    // loads is not remounted and loses its DOM node. `chat-contents` makes the
    // wrapper layout-neutral while the transcript is not loaded.
    <section
      ref={chat}
      data-chat-transcript=""
      tabIndex={-1}
      className={loaded ? "chat" : "chat-contents"}
      aria-label={loaded ? t("chat.transcript.label") : undefined}
    >
      {/* Persistent polite status so a streamed permission request reaches
          assistive technology without moving focus from the composer. */}
      <div
        className="dui-sr-only"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        {permissionAnnouncement === undefined ? null : (
          <span key={permissionAnnouncement.id}>
            {permissionAnnouncement.text}
          </span>
        )}
      </div>
      {loadError !== undefined && !loaded ? (
        <ErrorNotice
          title={t("chat.transcript.loadFailed")}
          error={loadError}
          onRetry={onRetry}
        />
      ) : !loaded ? (
        <Loading label={t("chat.transcript.loading")} />
      ) : (
        <>
          {/* Message headings start at `h3`, below this level of the outline. */}
          <h2 className="dui-sr-only">{t("chat.transcript.label")}</h2>
          {policy}
          {count === 0 ? (
            <p className="muted">{t("chat.transcript.empty")}</p>
          ) : (
            transcript.items.map((item) => (
              <ChatItemView
                key={item.key}
                item={item}
                actions={{ answer, acceptedOption, pendingOption, ended }}
                fragmentIds={urlFragmentIds}
              />
            ))
          )}
        </>
      )}
      {notice}
      {loaded ? <div ref={end} /> : null}
    </section>
  );
}

/** Publishes the sticky composer height as `--composer-height` on `<html>`. */
function useComposerHeight(ref: RefObject<HTMLElement | null>) {
  useLayoutEffect(() => {
    const composer = ref.current;
    if (!composer) return;
    const root = document.documentElement;
    const publish = () =>
      root.style.setProperty(
        "--composer-height",
        `${composer.getBoundingClientRect().height}px`,
      );
    publish();
    const observer =
      typeof ResizeObserver === "undefined"
        ? undefined
        : new ResizeObserver(publish);
    observer?.observe(composer, { box: "border-box" });
    return () => {
      observer?.disconnect();
      root.style.removeProperty("--composer-height");
    };
  }, [ref]);
}

interface FailedMessage {
  readonly text: string;
  readonly error: unknown;
  readonly inDraft: boolean;
}

function useSendFailures() {
  const [messages, setMessages] = useState<readonly FailedMessage[]>([]);
  return {
    messages,
    clearDraftError() {
      if (messages.some((failed) => failed.inDraft)) {
        setMessages((current) => current.filter((failed) => !failed.inDraft));
      }
    },
    remove(text: string) {
      setMessages((current) =>
        current.filter((failed) => failed.text !== text),
      );
    },
    record(message: FailedMessage) {
      setMessages((current) => [
        ...current.filter((failed) => failed.text !== message.text),
        message,
      ]);
    },
  };
}

function FailedMessageNotice({
  failed,
  children,
}: {
  failed: FailedMessage;
  children?: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <div className="notice notice-error" role="alert">
      <div className="chat-failed-message">
        <p>{errorMessageWithCode(failed.error, t)}</p>
        <p className="muted">{t("chat.composer.failedMessage")}</p>
        <p className="chat-failed-message-text">{failed.text}</p>
      </div>
      {failed.error instanceof ConnectError &&
      failed.error.code === Code.Unauthenticated ? (
        <SignInAction variant={ButtonVariant.Secondary} />
      ) : (
        children
      )}
    </div>
  );
}

function userMessageText(item: ContentItem): string {
  let text = "";
  for (const block of item.blocks) {
    if (block.block.case === "text") text += block.block.value;
  }
  return text;
}

function itemSequence(key: string): bigint | undefined {
  const match = /^e(\d+)$/.exec(key);
  return match === null ? undefined : BigInt(match[1]!);
}

/**
 * Whether a user message with this exact text that started after the sequence
 * finished a turn. A turn that was already running at submission does not
 * confirm the submitted operation.
 */
function submittedTurnCompleted(
  transcript: Transcript,
  message: string,
  afterSequence: bigint,
): boolean {
  let matching = false;
  for (const item of transcript.items) {
    if (item.kind === ChatItemKind.UserMessage) {
      const sequence = itemSequence(item.key);
      if (
        sequence !== undefined &&
        sequence > afterSequence &&
        userMessageText(item) === message
      ) {
        matching = true;
      }
    } else if (item.kind === ChatItemKind.TurnEnded && matching) {
      return true;
    }
  }
  return false;
}

/** Whether the transcript already records the requested permission answer. */
function permissionAnswerConfirmed(
  transcript: Transcript,
  permissionRequestId: string,
  optionId: string,
): boolean {
  // A replacement bridge can reuse a request ID, so only its latest request
  // decides whether the answer is recorded.
  const request = transcript.items
    .filter(
      (item): item is PermissionItem =>
        item.kind === ChatItemKind.Permission &&
        item.permissionRequestId === permissionRequestId,
    )
    .at(-1);
  return (
    request !== undefined &&
    request.response?.outcome === PermissionOutcome.SELECTED &&
    request.response.optionId === optionId
  );
}

/**
 * Whether the transcript records the cancellation of the turn that Stop
 * targeted, counted by the turn ends before it.
 */
function turnCancellationConfirmed(
  transcript: Transcript,
  endedTurnCount: number,
): boolean {
  const endedTurns = transcript.items.filter(
    (item) => item.kind === ChatItemKind.TurnEnded,
  );
  return endedTurns[endedTurnCount]?.stopReason === StopReason.CANCELLED;
}

function Composer({
  ref,
  session,
  transcript,
  historyLoaded,
  snapshotSession,
  draftRef,
  failures,
  onDraftSent,
  runSessionAction,
  runDirectAction,
}: {
  ref: RefObject<HTMLFormElement | null>;
  session: Session;
  transcript: Transcript;
  historyLoaded: boolean;
  snapshotSession: () => SessionSnapshot;
  /** Receives the text of the field, for the ended panel to start from. */
  draftRef: RefObject<string>;
  failures: ReturnType<typeof useSendFailures>;
  /** Receives the text of a sent draft, also after the composer unmounted. */
  onDraftSent: (sent: { text: string }) => void;
  runSessionAction: (
    action: SessionAction,
    since?: SessionSnapshot,
  ) => Promise<void>;
  runDirectAction: (
    action: SessionAction,
    since?: SessionSnapshot,
    confirmed?: (transcript: Transcript) => boolean,
  ) => Promise<void>;
}) {
  const { organizationId } = useOrg();
  const { t, plural } = useI18n();
  useComposerHeight(ref);
  const [text, setText] = useState("");
  const [error, setError] = useState<MessageKey>();
  // The composer belongs to one mounted chat. Resolve against the whole
  // transcript because an input can start before its SendMessage reply.
  const [receipts, setReceipts] = useState<
    readonly { inputId: string; queued: boolean }[]
  >([]);
  const [legacyReceipt, setLegacyReceipt] = useState<{
    clientMessageId: string;
    queued: boolean;
  }>();
  const pending = receipts.filter(
    ({ inputId }) => !transcript.settledInputIds.has(inputId),
  );
  if (pending.length !== receipts.length) setReceipts(pending);
  const showReceipt =
    pending.some(
      ({ inputId }) => !transcript.uncertainReceiptInputIds.has(inputId),
    ) || legacyReceipt !== undefined;
  // Prompts waiting behind the active turn that an accepted cancellation
  // discards: the current visit's sends submitted during the turn plus any
  // queue reports from the bridge. A legacy receipt has no inbox ID, so its
  // own marker counts it until the short confirmation expires.
  const queuedInputIds = new Set(transcript.queuedInputIds);
  for (const { inputId, queued } of pending) {
    if (queued && !transcript.uncertainReceiptInputIds.has(inputId)) {
      queuedInputIds.add(inputId);
    }
  }
  if (legacyReceipt?.queued) {
    queuedInputIds.add(`legacy:${legacyReceipt.clientMessageId}`);
  }
  const queuedCount = queuedInputIds.size;
  useEffect(() => {
    if (legacyReceipt === undefined) return;
    // Without a server input ID we can only confirm the send briefly.
    const timeout = setTimeout(() => setLegacyReceipt(undefined), 5_000);
    return () => clearTimeout(timeout);
  }, [legacyReceipt]);
  const historyLoadedAtRender = useRef(historyLoaded);
  const focusMovedWhileLoading = useRef(false);
  useEffect(() => {
    if (historyLoaded) return;
    const focusAtStart = document.activeElement;
    const noteFocusMove = (event: FocusEvent) => {
      if (event.target !== focusAtStart) focusMovedWhileLoading.current = true;
    };
    document.addEventListener("focusin", noteFocusMove);
    return () => document.removeEventListener("focusin", noteFocusMove);
  }, [historyLoaded]);
  useEffect(() => {
    const justLoaded = !historyLoadedAtRender.current && historyLoaded;
    historyLoadedAtRender.current = historyLoaded;
    if (!justLoaded || !shouldAutoFocus() || focusMovedWhileLoading.current) {
      return;
    }
    ref.current?.querySelector("textarea")?.focus();
  }, [historyLoaded, ref]);
  // The failed-send attempts keyed by message text, in a per-user store above
  // the routes. The API stores a message before the resume that can fail, so
  // a message stays pending after its send fails, even when another message is
  // sent next, and leaving and reopening the chat keeps its retry ID. A retry
  // of the same text reuses its ID, so the API deduplicates a message whose
  // response was lost; an interleaved send of another text must not make this
  // retry start a duplicate. Once the transcript shows the submitted input's
  // own turn finishing, an edited draft with the same text is a new operation,
  // while an unchanged draft retry and a failed-message retry action still
  // repeat the original ID. The entry also keeps the session snapshot of the
  // first attempt: the API answers a retry with the stored first result, which
  // a session update in between has superseded. It keeps the transcript
  // sequence at submission so an earlier identical turn that ends later does
  // not confirm this send.
  const messageRetry = useMessageRetryStore();
  // Identifies this composer visit, so a draft typed after reopening the chat
  // counts as retyped for the completed-turn rule.
  const [visit] = useState(() => Symbol("chat-visit"));
  // Counts the user's edits of the field. A send that succeeds compares it to
  // the count at submission, because a new draft can repeat the sent text.
  const draftRevision = useRef(0);
  const send = useMutation(SessionService.method.sendMessage);
  const submission = useSubmission(
    useChatSubmissions().send,
    session,
    ({ text, attempt }, error) => {
      const untouched = draftRevision.current === 0;
      messageRetry.set(
        organizationId,
        session.sessionId,
        text,
        untouched
          ? {
              ...attempt,
              submittedVisit: visit,
              submittedRevision: draftRevision.current,
            }
          : attempt,
      );
      if (untouched) {
        draftRef.current = text;
        setText(text);
        setError(undefined);
      }
      failures.record({ text, error, inDraft: untouched });
    },
  );
  const sending = send.isPending || submission.previous !== undefined;
  const cancel = useMutation(SessionService.method.cancelTurn);
  // A turn that waits for a permission answer is still running: the
  // session is WAITING_FOR_INPUT, and Stop cancels the suspended turn.
  // Paused and ended sessions have no agent to cancel.
  const running =
    historyLoaded &&
    isTurnRunning(transcript) &&
    (session.state === SessionState.RUNNING ||
      session.state === SessionState.WAITING_FOR_INPUT);
  // Each transcript turn and bridge process has its own Stop action. A
  // cancellation whose reply is delayed belongs to the turn that requested
  // it, so it must not disable Stop after the transcript confirms that turn
  // ended and a new turn starts. The turn count follows `turn_ended` events
  // because a queued turn can start directly after one while activity stays
  // WORKING; the bridge generation follows `hello` events because a
  // replacement bridge can start another turn before `turn_ended` arrives.
  const turn = `${transcript.bridgeGeneration}:${transcript.turnEndedCount}`;
  const [cancellingTurn, setCancellingTurn] = useState<string>();
  // A Button stays pending while its onClick promise runs. Give a new turn a
  // fresh Stop button when the previous turn's cancellation reply is still
  // pending, so that reply cannot keep the new turn's Stop disabled. Keep the
  // same button across ordinary turn changes so a focused Stop keeps focus.
  const [stopButtonEpoch, setStopButtonEpoch] = useState(0);
  const stopButtonTurn = useRef(turn);
  if (stopButtonTurn.current !== turn) {
    stopButtonTurn.current = turn;
    if (cancellingTurn !== undefined && cancellingTurn !== turn) {
      setStopButtonEpoch((epoch) => epoch + 1);
    }
  }
  // Retry identity of the cancellation for a turn. Stop repeats the ID and
  // first-attempt session snapshot after an unconfirmed reply, so the API
  // returns the first result instead of queuing a second cancellation and a
  // replayed reply cannot overwrite a newer session update. A new turn gets a
  // new ID and snapshot.
  const cancelAttempt = useRef<{
    turn: string;
    clientMessageId: string;
    since: SessionSnapshot;
  }>(undefined);
  const [stopTurnBoundary, setStopTurnBoundary] = useState<number>();
  const stopDialogOpen =
    stopTurnBoundary !== undefined &&
    stopTurnBoundary === transcript.turnBoundary &&
    running &&
    queuedCount > 0;
  useEffect(() => {
    if (stopTurnBoundary !== undefined && !stopDialogOpen) {
      setStopTurnBoundary(undefined);
    }
  }, [stopDialogOpen, stopTurnBoundary]);

  const deliver = async (message: string, fromDraft: boolean) => {
    if (!historyLoaded || sending) return;
    const queuedBehindTurn = running;
    setError(undefined);
    failures.clearDraftError();
    const submittedRevision = draftRevision.current;
    const previous = messageRetry.get(
      organizationId,
      session.sessionId,
      message,
    );
    const retyped =
      previous !== undefined &&
      (previous.submittedVisit !== visit ||
        previous.submittedRevision !== submittedRevision);
    const completed =
      previous !== undefined &&
      submittedTurnCompleted(transcript, message, previous.submittedSequence);
    let attempt: MessageSendAttempt;
    if (previous !== undefined && (!fromDraft || !retyped || !completed)) {
      // This draft now belongs to the reused operation, so only an edit after
      // this submission can mark a later completed-turn submission as new.
      attempt = fromDraft
        ? { ...previous, submittedRevision, submittedVisit: visit }
        : previous;
    } else {
      attempt = {
        clientMessageId: uuidV7(),
        since: snapshotSession(),
        submittedSequence: transcript.lastSequence,
        submittedRevision,
        submittedVisit: visit,
      };
    }
    const { clientMessageId, since } = attempt;
    messageRetry.set(organizationId, session.sessionId, message, attempt);
    try {
      const result = runSessionAction(async () => {
        const response = await send.mutateAsync({
          organizationId,
          sessionId: session.sessionId,
          clientMessageId,
          text: message,
        });
        if (response.inputId) {
          setReceipts((current) => [
            ...current,
            { inputId: response.inputId, queued: queuedBehindTurn },
          ]);
        } else {
          setLegacyReceipt({ clientMessageId, queued: queuedBehindTurn });
        }
        return response;
      }, since);
      await submission.track({ text: message, attempt, result });
      messageRetry.delete(organizationId, session.sessionId, message);
      failures.remove(message);
      // The textarea stays editable while the message sends; clear only the
      // submitted draft, and keep one the user entered after submitting it.
      if (fromDraft && draftRevision.current === submittedRevision) {
        draftRef.current = "";
        onDraftSent({ text: message });
        setText("");
      }
    } catch (error) {
      // An edit detaches the failed submission from the current draft.
      failures.record({
        text: message,
        error,
        inDraft: fromDraft && draftRevision.current === submittedRevision,
      });
    }
  };
  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (!historyLoaded || sending) return;
    // Send the entered text unchanged so indentation and trailing whitespace
    // reach the agent; only a message without non-whitespace is rejected.
    const message = text;
    if (message.trim() === "") {
      setError("chat.composer.error");
      return;
    }
    await deliver(message, true);
  };
  const cancelTurn = async () => {
    const stoppedTurn = turn;
    const endedTurnCount = transcript.turnEndedCount;
    setCancellingTurn(stoppedTurn);
    const attempt =
      cancelAttempt.current?.turn === stoppedTurn
        ? cancelAttempt.current
        : {
            turn: stoppedTurn,
            clientMessageId: uuidV7(),
            since: snapshotSession(),
          };
    cancelAttempt.current = attempt;
    try {
      await runDirectAction(
        () =>
          cancel.mutateAsync({
            organizationId,
            sessionId: session.sessionId,
            clientMessageId: attempt.clientMessageId,
          }),
        attempt.since,
        (current) => turnCancellationConfirmed(current, endedTurnCount),
      );
    } finally {
      setCancellingTurn((current) =>
        current === stoppedTurn ? undefined : current,
      );
    }
  };
  const stop = async () => {
    if (queuedCount > 0) {
      setStopTurnBoundary(transcript.turnBoundary);
      return;
    }
    await cancelTurn();
  };
  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (
      event.key === "Enter" &&
      (event.metaKey || event.ctrlKey) &&
      !event.nativeEvent.isComposing
    ) {
      // Prevent the line break for every repeated keydown, and send only on
      // the first keydown of one press.
      event.preventDefault();
      if (event.repeat) return;
      void submit();
    }
  };

  return (
    <>
      <form ref={ref} className="composer" onSubmit={submit} noValidate>
        <div>
          <Textarea
            label={t("chat.composer.label")}
            description={t("chat.composer.help")}
            value={text}
            onValueChange={(v: string) => {
              draftRevision.current += 1;
              draftRef.current = v;
              setText(v);
              setError(undefined);
              failures.clearDraftError();
            }}
            onKeyDown={onKeyDown}
            error={error === undefined ? undefined : t(error)}
            autoFocus={shouldAutoFocus()}
            disabled={!historyLoaded}
            autoResize
            rows={2}
          />
          <div className="muted" role="status">
            {showReceipt ? t("chat.composer.accepted") : null}
          </div>
        </div>
        {failures.messages.map((failed) =>
          failed.inDraft ? (
            <ErrorNotice key={failed.text} error={failed.error} />
          ) : (
            <FailedMessageNotice key={failed.text} failed={failed}>
              <Button
                type="button"
                variant={ButtonVariant.Secondary}
                pendingAnnouncement={t("common.loading")}
                disabled={!historyLoaded || sending}
                onClick={() => void deliver(failed.text, false)}
              >
                {t("chat.composer.retryFailed")}
              </Button>
            </FailedMessageNotice>
          ),
        )}
        <div className="composer-actions">
          {running ? (
            <Run.CancelButton
              key={stopButtonEpoch}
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
              disabled={cancellingTurn === turn}
              onCancel={stop}
            >
              {t("chat.composer.stop")}
            </Run.CancelButton>
          ) : null}
          <Button type="submit" disabled={!historyLoaded || sending}>
            {session.state === SessionState.PAUSED
              ? t("chat.composer.sendAndResume")
              : t("chat.composer.send")}
          </Button>
        </div>
      </form>
      <ConfirmDialog
        open={stopDialogOpen}
        onOpenChange={(open) => {
          if (!open) setStopTurnBoundary(undefined);
        }}
        title={t("chat.stopConfirm.title")}
        description={plural("chat.stopConfirm.description", queuedCount)}
        confirmLabel={t("chat.stopConfirm.confirm")}
        pendingKey={`${session.sessionId}:${transcript.turnBoundary}:${turn}`}
        onConfirm={() => cancelTurn()}
      />
    </>
  );
}

function EndedPanel({
  ref,
  session,
  transcript,
  initialText,
  failedMessages,
  sentDraft,
  autoFocus,
}: {
  ref: RefObject<HTMLElement | null>;
  session: Session;
  transcript: Transcript;
  /** The first message at mount, for example the draft of the composer. */
  initialText: string;
  failedMessages: readonly FailedMessage[];
  /**
   * The last draft that the composer sent. The send can finish after this
   * panel mounted with that text, which then is no longer a draft.
   */
  sentDraft: { text: string } | undefined;
  /** Whether the first-message field takes focus when the panel mounts. */
  autoFocus: boolean;
}) {
  const { organizationId } = useOrg();
  const { navigate, isCurrentVisit } = useRouter();
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const [text, setText] = useState(initialText);
  const [error, setError] = useState<MessageKey>();
  // Whether the user changed the field since the panel mounted. Equal text
  // does not prove that the field is untouched: the user can clear the field
  // and enter the same message again, which then is a new draft.
  const edited = useRef(false);
  // Clear the field when it still holds the sent draft; an edited field is
  // not that draft any more and stays. A send that finished before this panel
  // mounted already cleared the draft that the panel started from.
  const sentAtMount = useRef(sentDraft);
  useEffect(() => {
    if (sentDraft === undefined || sentDraft === sentAtMount.current) return;
    if (edited.current) return;
    setText((current) => (current === sentDraft.text ? "" : current));
  }, [sentDraft]);
  // A reply without a session id is not a request error, so the mutation
  // has no error to show for it.
  const [incompleteReply, setIncompleteReply] = useState(false);
  const restart = useMutation(
    SessionService.method.restartSessionFromTranscript,
    {
      onSuccess: () => {
        // Start the cache refresh without awaiting it. Invalidating the service
        // refetches the active reads of the old session; awaiting them keeps
        // the restart pending and delays the returned session or the
        // incomplete-reply notice until those reads settle.
        void invalidateServices(queryClient, SessionService);
      },
    },
  );
  const requestIds = useCreationRequestIds();
  const [restartError, setRestartError] = useState<unknown>();
  const submission = useSubmission(
    useChatSubmissions().restart,
    session,
    ({ request, clientRequestId }, error) => {
      requestIds.remember(request, clientRequestId);
      setText(request.firstMessage);
      setRestartError(error);
    },
  );
  const restarting = restart.isPending || submission.previous !== undefined;
  const installFailed =
    session.endReason === SessionEndReason.START_FAILED &&
    transcript.agentInstallFailed;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (restarting) return;
    // Keep the entered text unchanged so indentation and trailing whitespace
    // reach the agent; only a message without non-whitespace is rejected.
    const message = text;
    if (message.trim() === "") {
      setError("chat.ended.error");
      return;
    }
    setIncompleteReply(false);
    setRestartError(undefined);
    // The user can leave the chat while the new session starts; the redirect
    // then must not pull them away from the page they went to.
    const stillHere = isCurrentVisit;
    const request = {
      organizationId,
      sessionId: session.sessionId,
      firstMessage: message,
    };
    try {
      const clientRequestId = requestIds.idFor(request);
      const res = await submission.track({
        request,
        clientRequestId,
        result: restart.mutateAsync({ ...request, clientRequestId }),
      });
      if (!stillHere()) return;
      const sessionId = res.session?.sessionId;
      if (sessionId === undefined || sessionId === "") {
        // Keep the form and its draft; the user can try again.
        setIncompleteReply(true);
        return;
      }
      navigate(sessionPath(organizationId, sessionId));
    } catch (error) {
      setRestartError(error);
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
      {failedMessages.map((failed) => (
        <FailedMessageNotice key={failed.text} failed={failed} />
      ))}
      <form className="form" onSubmit={submit} noValidate>
        <Textarea
          label={t("chat.ended.firstMessage")}
          autoFocus={autoFocus}
          description={t("chat.ended.firstMessageHelp")}
          value={submission.previous?.request.firstMessage ?? text}
          onValueChange={(v: string) => {
            edited.current = true;
            setText(v);
            setError(undefined);
            setRestartError(undefined);
          }}
          error={error === undefined ? undefined : t(error)}
          // The pending restart carries the submitted text, and a successful
          // reply leaves this page for the new session. Lock the field so no
          // edit is accepted and then lost; a failed restart unlocks it.
          readOnly={restarting}
          rows={3}
        />
        {restartError ? <ErrorNotice error={restartError} /> : null}
        {incompleteReply ? <IncompleteSessionReplyNotice /> : null}
        <div className="form-actions">
          <Button type="submit" disabled={restarting}>
            {t("chat.ended.restart")}
          </Button>
        </div>
      </form>
    </section>
  );
}

/** The select value of the agent's default. */
const NO_VALUE = "";

/**
 * The visible label of a configuration option. An agent can advertise an empty
 * name, so the description, the category and finally a generic option label
 * stand in, because the select always needs a nonblank label.
 */
function configOptionLabel(
  option: Pick<ConfigOption, "name" | "description" | "category">,
  t: Translate,
): string {
  if (option.name.trim() !== "") return option.name;
  if (option.description.trim() !== "") return option.description;
  switch (option.category) {
    case ConfigOptionCategory.MODE:
      return t("chat.options.category.mode");
    case ConfigOptionCategory.MODEL:
      return t("chat.options.category.model");
    case ConfigOptionCategory.MODEL_CONFIG:
      return t("chat.options.category.modelConfig");
    case ConfigOptionCategory.SPEED:
      return t("chat.options.category.speed");
    case ConfigOptionCategory.THOUGHT_LEVEL:
      return t("chat.options.category.thoughtLevel");
    default:
      return t("chat.options.category.unknown");
  }
}

/**
 * The configuration options and choices that SetSessionConfigOption accepts.
 * The picker offers only choices that the API accepts, because it rejects
 * every other ID with `invalid_argument`. An option whose ID the API rejects
 * is not offered. An option without an accepted choice stays so the dialog
 * shows it as unavailable.
 */
function acceptedConfigOptions(
  options: readonly ConfigOption[],
): ConfigOption[] {
  const accepted: ConfigOption[] = [];
  for (const option of options) {
    if (!validChoiceId(option.configOptionId)) continue;
    const values = option.values.filter((value) =>
      validChoiceId(value.valueId),
    );
    accepted.push({ ...option, values });
  }
  return accepted;
}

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
  // feedback and a reopened dialog starts clean. Keep an in-flight change:
  // resetting it would drop the pending state that keeps the controls
  // disabled and let a reopened dialog send a second change.
  const handleOpenChange = (next: boolean) => {
    if (!next) {
      if (!setMode.isPending) setMode.reset();
      if (!setOption.isPending) setOption.reset();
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
  const modes = (
    modeSnapshot
      ? transcript.availableModes
      : (session.agent?.availableModes ?? [])
  ).filter((mode) => validChoiceId(mode.modeId));
  const modeLabels = agentChoiceLabels(
    modes.map((m) => ({
      id: m.modeId,
      name: m.name,
      description: m.description,
    })),
  );
  const currentModeId = modeSnapshot
    ? transcript.currentModeId || NO_VALUE
    : (session.agent?.currentModeId ?? NO_VALUE);
  const configOptions = acceptedConfigOptions(
    historyLoaded && transcript.configOptionsSeen
      ? transcript.configOptions
      : (session.agent?.configOptions ?? []),
  );
  const permissionMode =
    (historyLoaded ? transcript.permissionMode : undefined) ??
    session.permissionMode;
  const paused = [
    SessionState.PAUSING,
    SessionState.PAUSED,
    SessionState.RESUME_QUEUED,
    SessionState.RESUMING,
  ].includes(session.state);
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
            {permissionMode !== PermissionMode.AUTO_APPROVE &&
            permissionMode !== PermissionMode.ASK ? (
              <SelectOption value={String(permissionMode)} disabled>
                {t(labels.permissionMode[permissionMode] ?? "enum.unknown")}
              </SelectOption>
            ) : null}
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
                  {modeLabels.get(m.modeId) ?? m.name}
                </SelectOption>
              ))}
            </Select>
          ) : null}
          {configOptions.map((o) => {
            const noChoices = o.values.length === 0;
            const labels = agentChoiceLabels(
              o.values.map((value) => ({
                id: value.valueId,
                name: value.name,
                description: value.description,
              })),
            );
            return (
              <Select
                key={o.configOptionId}
                label={configOptionLabel(o, t)}
                description={
                  noChoices ? t("chat.options.noChoices") : undefined
                }
                value={o.currentValueId}
                disabled={paused || pending || noChoices}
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
                    {labels.get(value.valueId) ?? value.name}
                  </SelectOption>
                ))}
              </Select>
            );
          })}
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
