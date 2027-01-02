// SPDX-License-Identifier: Apache-2.0
import {
  clone,
  create,
  type MessageInitShape,
  toJsonString,
} from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type HandlerContext,
  type Transport,
} from "@connectrpc/connect";
import {
  ConfigOptionSchema,
  type ConfigOption,
  type ConfigOptionSelection,
  ConfigOptionValueSchema,
  type SessionMode,
  SessionModeSchema,
  AgentActivity,
  BridgeErrorKind,
  BridgeInputSchema,
  ConfigOptionCategory,
  InputRejectionReason,
  PermissionOptionKind,
  PermissionOutcome,
  type PermissionRequest,
  PermissionRequestSchema,
  PlanEntryPriority,
  PlanEntryStatus,
  StopReason,
  ToolCallStatus,
  ToolKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  CredentialUpdateSource,
  GuestOs,
  PermissionMode,
  ProfileIneligibility,
  Role,
  SessionEndReason,
  SessionState,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  type SessionSecret,
  SessionSecretSchema,
  SessionSecretWriteMode,
  type VendorCredential,
  VendorCredentialSchema,
} from "@delino/sandcrew-protos/v1/credential_pb";
import {
  NotificationService,
  type PushSubscription,
  PushSubscriptionSchema,
} from "@delino/sandcrew-protos/v1/notification_pb";
import {
  type Organization,
  OrganizationSchema,
  OrganizationService,
  type OrganizationSettings,
  OrganizationSettingsSchema,
  type RunnerProfile,
  RunnerProfileSchema,
} from "@delino/sandcrew-protos/v1/organization_pb";
import {
  type AgentInfo,
  AgentInfoSchema,
  type Session,
  SessionSchema,
  SessionService,
  type TranscriptEvent,
  TranscriptEventSchema,
  type WatchSessionResponse,
  WatchSessionResponseSchema,
  type WatchSessionsResponse,
  WatchSessionsResponseSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { uuidV7 } from "../api.ts";
import { MOCK_USER_ID } from "../auth.tsx";
import { compareTimestamps } from "../../../../src/shared/compare-timestamps.ts";
import { allowsCredentialKind, VENDOR_CREDENTIAL_KINDS } from "../format.ts";
import { secretNameError } from "../session-secret.ts";

/**
 * An in-browser fake of the SandCrew control plane for the development
 * server (`PUBLIC_SANDCREW_MOCK_API=true`), the unit tests and the
 * end-to-end suite. It applies the authorization rules of the control plane
 * contract, so hidden actions are also rejected. Production builds never
 * include it.
 */

export const MOCK_USER = MOCK_USER_ID;

/** The size limit of a `CODEX_AUTH_JSON` credential value (64 KiB). */
const CODEX_AUTH_JSON_MAX_BYTES = 64 * 1024;

/**
 * Session secret limits of the control plane contract
 * (`servers-sandcrew-api-foundation.md#credentials-and-secrets`).
 */
const SESSION_SECRET_LIMITS = {
  /** Secrets per organization and user. */
  maxCount: 100,
  /** Bytes of one secret value. */
  maxValueBytes: 32 * 1024,
  /** Bytes of the selected names and values of one session. */
  maxEnvironmentBytes: 192 * 1024,
} as const;
const utf8 = new TextEncoder();
const UUID_V7 =
  /^[\da-f]{8}-[\da-f]{4}-7[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/i;
/** Another member of the seeded organizations. */
export const MOCK_OTHER_USER = "mock-user-member";

/** Stable IDs of the seeded data, for tests. */
export const MOCK_IDS = {
  /** The caller is `owner`. Allowed profiles, credentials and sessions. */
  acme: "0194c000-0000-7000-8000-000000000001",
  /** The caller is `member`. No allowed runner profile. */
  northwind: "0194c000-0000-7000-8000-000000000002",
  /** The caller is `admin`. The SandRun session limit is reached. */
  globex: "0194c000-0000-7000-8000-000000000003",
  linuxProfile: "0194c100-0000-7000-8000-000000000001",
  macosProfile: "0194c100-0000-7000-8000-000000000002",
  windowsProfile: "0194c100-0000-7000-8000-000000000003",
  shortProfile: "0194c100-0000-7000-8000-000000000004",
  globexProfile: "0194c100-0000-7000-8000-000000000005",
  deletedProfile: "0194c100-0000-7000-8000-0000000000ff",
  /** Waits for a permission answer; its transcript has every event kind. */
  activeSession: "0194c200-0000-7000-8000-000000000001",
  /** Paused after a resume waited too long; limited retention. */
  pausedSession: "0194c200-0000-7000-8000-000000000002",
  /** Paused with an expired resume wait and no transcript; added by a fixture. */
  pausedEmptySession: "0194c200-0000-7000-8000-00000000000f",
  /** Ended because the agent exited. */
  endedSession: "0194c200-0000-7000-8000-000000000003",
  /** Ended because the agent could not be installed. */
  installFailedSession: "0194c200-0000-7000-8000-000000000004",
  /** Another member's session ended because the paused-session retention period expired; added by a fixture. */
  retentionExpiredSession: "0194c200-0000-7000-8000-00000000000e",
  /** Another member's running session. */
  otherSession: "0194c200-0000-7000-8000-000000000005",
  /** The device of this session is offline. */
  disconnectedSession: "0194c200-0000-7000-8000-000000000006",
  /** Another member's session with a label at the length limit. */
  otherLongLabelSession: "0194c200-0000-7000-8000-000000000007",
  /** Waits for capacity before the first start; it has no transcript yet. */
  queuedSession: "0194c200-0000-7000-8000-000000000008",
  /** The guest has started and sent hello, but no turn has run yet. */
  startingSession: "0194c200-0000-7000-8000-000000000009",
  /** An idle session that is pausing; its pause never settles. */
  pausingSession: "0194c200-0000-7000-8000-00000000000a",
  /** A paused session whose resume waits for capacity on the device. */
  resumeQueuedSession: "0194c200-0000-7000-8000-00000000000b",
  /** A paused session whose resume is in progress. */
  resumingSession: "0194c200-0000-7000-8000-00000000000c",
  /** The caller's own session while its agent works on a turn. */
  runningSession: "0194c200-0000-7000-8000-00000000000d",
};

/** The VAPID public key of the mock (an uncompressed P-256 point). */
const MOCK_VAPID_PUBLIC_KEY =
  "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U";

// A 120-character ASCII filename without a break opportunity, used to check
// that tool diff captions wrap inside the card at narrow viewports.
const LONG_DIFF_FILE_NAME = `${"a".repeat(116)}.txt`;
const LONG_DIFF_LINE = `${"x".repeat(160)}`;
const LONG_RESOURCE_TITLE = "r".repeat(300);

/**
 * A 187-character token without a break opportunity, seeded as plain
 * Markdown output, a terminal identifier, a resource title and fenced code
 * so browser tests can check that expanded tool details stay readable.
 */
const LONG_TOOL_OUTPUT_TOKEN = "O".repeat(187);

const LONG_UPLOAD_TEST_PATH =
  "uploader/internal/integration/storage/retry/scenarios/concurrentmultipartuploadretrytiming_test.go";

/**
 * A thought line without a break opportunity: the end-to-end suite expands the
 * seeded thought at 320 px and checks that the token wraps inside the chat.
 */
const LONG_THOUGHT_TOKEN = "W".repeat(256);

/**
 * Numbered Markdown lists that start at 100, 12345678 and 1. The end-to-end
 * suite renders the same Markdown in an agent message and an expanded tool
 * result and checks that every marker stays inside its visible bounds.
 */
const NUMBERED_LIST_MARKDOWN = [
  "Start at 100:",
  "",
  "100. hundred",
  "101. hundred one",
  "",
  "Start at 12345678:",
  "",
  "12345678. eight digits",
  "12345679. next eight digits",
  "",
  "Start at 1:",
  "",
  "1. one",
  "2. two",
].join("\n");

/**
 * The same sentence with an inline link as a paragraph, a tight list item and
 * a table cell. The end-to-end suite checks that every link is underlined at
 * rest.
 */
const INLINE_LINK_MARKDOWN = [
  "Read [the setup guide](https://example.com/guide) before you start.",
  "",
  "- Read [the setup guide](https://example.com/guide) before you start.",
  "",
  "| Notes |",
  "| --- |",
  "| Read [the setup guide](https://example.com/guide) before you start. |",
].join("\n");

/**
 * A 240-character single-line unknown update payload: the end-to-end suite
 * expands the seeded update at 320 px and checks that the raw JSON scrolls
 * inside the disclosure panel.
 */
export const LONG_UNKNOWN_UPDATE_JSON =
  '{"sessionUpdate":"usage_update","used":1200,"sampleId":9007199254740993,"limit":1e400,"note":"' +
  "u".repeat(144) +
  '"}';

/** The message of the SandRun session limit (control plane contract). */
export const SESSION_LIMIT_MESSAGE =
  "You have reached the session limit of this organization. Delete a session or ask an administrator.";

enum SessionRefreshFixture {
  Chat = "chat",
  List = "list",
  QuietList = "quiet-list",
  SnapshotFirst = "snapshot-first",
  WatchFirst = "watch-first",
  CachedList = "cached-list",
  CreationDuringFirstList = "creation-during-first-list",
}

enum ChatActionFixture {
  HoldResume = "hold-resume",
  HoldPermissionDenied = "hold-permission-denied",
  PermissionExpired = "permission-expired",
  PermissionWithoutSession = "permission-without-session",
  /**
   * Ends the active session while a mode or option reply is on its way, then
   * holds the reply, which still shows the running session, until the
   * browser test releases it. Shows a late reply after a newer WatchSession
   * update.
   */
  HoldOptionReply = "hold-option-reply",
}

export interface MockTransportOptions {
  /** Scripts direct chat action replies for browser tests. */
  chatActionFixture?: () => string | null;
  /** Controls list and watch timing in browser tests. */
  sessionRefreshFixture?: () => string | null;
  /** Adds another member's ended session whose end reason is the expired paused-session retention. */
  pausedRetentionExpiredSession?: () => boolean;
  /** Adds the owner's paused session with an expired resume wait and no transcript. */
  pausedEmptySession?: () => boolean;
  /** Fails SendMessage with the fixture's Connect code. */
  failSendMessage?: () => Code | undefined;
  /** Hides the caller's own sessions so the My sessions filter starts empty in browser tests. */
  emptyMineSessions?: () => boolean;
  /** Supplies the current VAPID key for notification tests. */
  vapidPublicKey?: () => string | null;
  /**
   * Receives a read-only view of the credential-to-organization index once, at
   * creation, so unit tests can check that no entry outlives its credential.
   * The index is not visible over RPC.
   */
  credentialIndexFixture?: (index: ReadonlyMap<string, string>) => void;
  /** The delay of each simulated agent step. Default 400 ms. */
  agentStepMs?: number;
  /** Starts the seeded session paused while its permission is pending. */
  pauseSeededPermission?: boolean;
  /** Fails the first ListSessions call with `unavailable`. */
  failFirstSessionList?: boolean;
  /** Fails ListOrganizations when the fixture supplies an error code. */
  failOrganizations?: () => Code | undefined;
  /**
   * Makes ListOrganizations return its first row with the same nonempty
   * continuation token on every page, so that the list never completes.
   */
  repeatOrganizationsToken?: () => boolean;
  /** Fails WatchSessions when the fixture supplies an error code. */
  failWatchSessions?: () => Code | undefined;
  /** Fails GetAgentOptions while the browser test holds the failure. */
  failAgentOptions?: () => boolean;
  /** Removes a mode from the advertised options during browser tests. */
  removedAgentMode?: () => string | null;
  /**
   * Overrides the advertised model option name with one `Small` value, so
   * browser tests can check long agent option labels in the new-session form.
   */
  agentModelOptionName?: () => string | null;
  /**
   * Seeds a mode change whose identifier has no friendly name, so browser
   * tests can check that a long unbroken identifier wraps in the divider.
   */
  longModeIdentifier?: () => string | null;
  /**
   * Seeds a mode change that selects a mode with this friendly name, so
   * browser tests can check that a long unbroken mode name wraps in the
   * divider.
   */
  longModeName?: () => string | null;
  /**
   * Gives the seeded completed permission request this option name, so
   * browser tests can check that a long unbroken answer wraps in the card.
   */
  longPermissionOption?: () => string | null;
  /** Simulates an administrator disallowing a profile outside the current page. */
  disallowedRunnerProfile?: () => string | null;
  /**
   * Simulates another administrator allowing a runner profile. The next
   * settings read adds the profile to the allowed list once.
   */
  adminAllowedRunnerProfile?: () => string | null;
  /** Simulates a secret removed outside the current page. */
  removedSessionSecret?: () => string | null;
  /** Overrides the seeded Linux runner profile name during browser tests. */
  runnerProfileName?: () => string | null;
  /** Simulates a lost SendMessage response after the mock accepts the input. */
  dropSendMessageResponse?: () => boolean;
  /** Delays every unary response, for loading states. */
  responseDelayMs?: number;
  /** Limits list responses to one row so browser tests exercise continuation. */
  singleRowListPages?: boolean;
  /**
   * Keeps a turn running after the agent's reply until CancelTurn ends it.
   * Without it, a turn ends on its own after `agentStepMs`, so a test that
   * stops a running turn races with that end.
   */
  holdTurns?: boolean;
  /**
   * The quiet period after which a watch sends a keepalive. Default 20 s; the
   * API contract requires one at least every 30 s.
   */
  watchKeepaliveMs?: number;
  /**
   * The lifetime after which a watch ends gracefully so the console
   * reconnects. Default 13 minutes; the API contract ends a stream before 14
   * minutes.
   */
  watchRotationMs?: number;
  /** Seeds the caller's running session with 18 tool calls for focus tests. */
  manyToolCalls?: () => boolean;
  /**
   * Seeds the caller's running session with 88 paragraphs and lets browser
   * tests append message chunks and end the session with window events.
   */
  longTranscript?: () => boolean;
  /** Seeds numbered Markdown lists in an agent message and a tool result. */
  numberedLists?: () => boolean;
  /** Seeds the same inline link in a Markdown paragraph, list item and table cell. */
  inlineLinks?: () => boolean;
  /**
   * Adds a tool call whose diffs and locations differ only in a run of
   * consecutive spaces in their paths.
   */
  spacedPaths?: () => boolean;
  /**
   * Adds four tool calls whose details hold the same long unbroken token as
   * plain Markdown output, a terminal identifier, a resource title and fenced
   * code, so browser tests can check that expanded details stay readable.
   */
  longToolOutput?: () => boolean;
}

interface OrgState {
  organization: Organization;
  settings: OrganizationSettings;
  profiles: RunnerProfile[];
  /** The SandRun per-user dev session limit, if any. */
  sessionLimit: number | undefined;
}

interface MockTurn {
  ended?: true;
  permission?: PermissionRequest;
  /**
   * The option of the first accepted answer to `permission`. An answer under
   * another client message ID fails as if the request were no longer
   * pending, even while the first answer still waits in the input queue. A
   * replay of the accepted ID returns the first result instead.
   */
  answeredOptionId?: string;
  /**
   * Workaround for the seeded active session: its pending permission request
   * has no running agent work behind it, and existing browser fixtures send a
   * prompt to it directly. A prompt replaces this turn instead of queueing
   * behind it, and the request stays answerable. Scope: the seeded turn only.
   * Remove once those fixtures answer the seeded request before they send.
   */
  replaceableByPrompt?: true;
}

/** Why the bridge cannot take accepted inputs yet. */
/**
 * The held session snapshot requests whose cancellation the browser tests
 * observe. The values are the keys of `window.sandcrewCanceledSnapshots`.
 */
enum HeldSnapshot {
  Session = "session",
  SessionList = "session-list",
}

/** Fired on the window each time the console cancels a held snapshot. */
const SNAPSHOT_CANCELED_EVENT = "sandcrew:session-snapshot-canceled";
const LONG_TRANSCRIPT_APPEND_EVENT =
  "sandcrew:append-long-transcript-paragraph";
const LONG_TRANSCRIPT_END_EVENT = "sandcrew:end-long-transcript";

/** Counts canceled held snapshot requests so a browser test can wait for one. */
function recordCanceledSnapshot(kind: HeldSnapshot) {
  const counts: Partial<Record<HeldSnapshot, number>> =
    Reflect.get(window, "sandcrewCanceledSnapshots") ?? {};
  counts[kind] = (counts[kind] ?? 0) + 1;
  Reflect.set(window, "sandcrewCanceledSnapshots", counts);
  window.dispatchEvent(
    new CustomEvent(SNAPSHOT_CANCELED_EVENT, { detail: kind }),
  );
}

enum InputHold {
  /** The guest has not sent hello, or the first prompt has not started. */
  STARTUP = "startup",
  /** The session is resuming from a pause. */
  RESUME = "resume",
}

interface PendingInput {
  run: () => void | Promise<void>;
  /** The input is a prompt, which starts a turn when it is delivered. */
  startsTurn: boolean;
}

interface SessionRecord {
  initialPermissionMode: PermissionMode;
  session: Session;
  /** Creation order, the tie-break for sessions that share a `createdAt`. */
  listOrder: number;
  events: TranscriptEvent[];
  acceptedInputs: Map<
    string,
    { session: Session; inputId: string; expiresAt: number }
  >;
  activeTurn?: MockTurn;
  // Pending requests stay answerable when the user sends another message.
  permissionTurns: Map<string, MockTurn>;
  /** While set, accepted inputs wait in `pendingInputs`. */
  inputHold?: InputHold;
  /** Accepted inputs in acceptance order, each delivered once the hold ends. */
  pendingInputs: PendingInput[];
  /**
   * Prompts delivered while a turn is active, in acceptance order. The bridge
   * runs one turn at a time, so each starts when the turn before it ends.
   */
  pendingPrompts: { text: string; inputId: string }[];
}

type Listener<T> = (value: T) => void;

const MINUTE_MS = 60_000;
const DAY_MS = 24 * 3600_000;

/**
 * The bridge rejects an inbox file that is larger than this many bytes with
 * `input_rejected` `MALFORMED` (`cmds/sandcrew-bridge/internal/inbox`). The
 * control plane checks the limit before it accepts a prompt, so no accepted
 * prompt can end in that rejection.
 */
const MAX_BRIDGE_INPUT_BYTES = 1 << 20;

/** The guest path of the previous transcript of a restarted session. */
const PREVIOUS_TRANSCRIPT_PATH = ".sandcrew/previous-session.md";

/**
 * The first prompt of a restarted session: the control plane names the
 * transcript file and then adds the message of the user. The wording belongs to
 * the control plane contract; the mock uses it to measure the envelope of the
 * restart prompt.
 */
const restartPromptText = (message: string) =>
  `The file ${PREVIOUS_TRANSCRIPT_PATH} holds the transcript of the previous session. The workspace is otherwise empty.\n\n${message}`;

/**
 * Returns the size in bytes of the inbox file of a prompt: the compact
 * protobuf JSON of its `BridgeInput`, which is the file that the bridge limits.
 * The measure includes the envelope (`input_id`, `create_time` and, for a
 * restart, the attachment path), the JSON escaping of the text and the
 * UTF-8 length of multi-byte text. Binary
 * protobuf under-counts JSON escaping.
 */
const promptInputBytes = (
  text: string,
  createTimeMs: number,
  attachmentPath?: string,
): number =>
  utf8.encode(
    toJsonString(
      BridgeInputSchema,
      create(BridgeInputSchema, {
        inputId: uuidV7(),
        createTime: timestampFromMs(Math.floor(createTimeMs / 1000) * 1000),
        input: {
          case: "prompt",
          value: { text, attachmentPath },
        },
      }),
    ),
  ).length;

const CLAUDE_MODES: SessionMode[] = [
  create(SessionModeSchema, {
    modeId: "default",
    name: "Default",
    description: "Ask before edits",
  }),
  create(SessionModeSchema, {
    modeId: "plan",
    name: "Plan",
    description: "Plan without changing files",
  }),
];

function claudeConfigOptions(): ConfigOption[] {
  return [
    create(ConfigOptionSchema, {
      configOptionId: "model",
      name: "Model",
      category: ConfigOptionCategory.MODEL,
      currentValueId: "sonnet",
      values: [
        { valueId: "sonnet", name: "Sonnet" },
        { valueId: "opus", name: "Opus" },
      ],
    }),
  ];
}

function mockAgentOptions(vendor: AgentVendor) {
  return vendor === AgentVendor.CLAUDE_CODE
    ? { availableModes: CLAUDE_MODES, configOptions: claudeConfigOptions() }
    : { availableModes: [], configOptions: [] };
}

/** A changed copy of the agent information of a session. */
function withAgent(
  agent: AgentInfo | undefined,
  change: (agent: AgentInfo) => void,
): AgentInfo {
  const next =
    agent === undefined
      ? create(AgentInfoSchema)
      : clone(AgentInfoSchema, agent);
  change(next);
  return next;
}

type EventInit = MessageInitShape<typeof TranscriptEventSchema>["event"];

/** The fake control plane state and its RPC handlers. */
export function createMockTransport(
  options: MockTransportOptions = {},
): Transport {
  const stepMs = options.agentStepMs ?? 400;
  const longTranscript = options.longTranscript?.() === true;
  let failSessionList = options.failFirstSessionList ?? false;
  let usedSessionRefreshFixture = false;
  let addedPausedRetentionExpiredSession = false;
  // Resolve when the browser event fires or the optional signal aborts. An
  // abort removes the window listener so a cancelled handler leaves nothing
  // registered behind.
  // `onAbort` runs only when the abort, not the event, ends the wait.
  const waitForBrowserEvent = (
    event: string,
    signal?: AbortSignal,
    onAbort?: () => void,
  ) =>
    new Promise<void>((resolve) => {
      if (signal?.aborted) {
        onAbort?.();
        resolve();
        return;
      }
      const done = () => {
        window.removeEventListener(event, done);
        signal?.removeEventListener("abort", aborted);
        resolve();
      };
      const aborted = () => {
        onAbort?.();
        done();
      };
      window.addEventListener(event, done, { once: true });
      signal?.addEventListener("abort", aborted, { once: true });
    });
  // Wait for a fixture promise, but stop waiting as soon as the signal aborts
  // and drop the abort listener once the promise settles.
  const waitUnlessAborted = (pending: Promise<void>, signal: AbortSignal) =>
    new Promise<void>((resolve) => {
      if (signal.aborted) {
        resolve();
        return;
      }
      const done = () => {
        signal.removeEventListener("abort", done);
        resolve();
      };
      signal.addEventListener("abort", done, { once: true });
      void pending.then(done);
    });
  // A request held here and then canceled by the console is recorded, so a
  // browser test can check that the console canceled this request instead of
  // only observing the request that replaced it.
  const waitForSnapshotRelease = (kind: HeldSnapshot, signal?: AbortSignal) =>
    waitForBrowserEvent("sandcrew:release-session-snapshot", signal, () =>
      recordCanceledSnapshot(kind),
    );
  const waitForActionRelease = (signal?: AbortSignal) =>
    waitForBrowserEvent("sandcrew:release-chat-action", signal);
  let markPausedSessionWatched = () => {};
  const pausedSessionWatched = new Promise<void>((resolve) => {
    markPausedSessionWatched = resolve;
  });
  let captureListSnapshot = () => {};
  const listSnapshotCaptured = new Promise<void>((resolve) => {
    captureListSnapshot = resolve;
  });
  let deleteBeforeRegistration = () => {};
  const deletedBeforeRegistration = new Promise<void>((resolve) => {
    deleteBeforeRegistration = resolve;
  });
  const now = () => Date.now();
  let adminAllowedApplied: string | null = null;
  const orgs = new Map<string, OrgState>();
  const credentials: VendorCredential[] = [];
  const secrets: {
    organizationId: string;
    userId: string;
    secret: SessionSecret;
    /** UTF-8 byte length of the name plus the value. The value is never kept. */
    encodedBytes: number;
  }[] = [];
  function availableSecretRows(organizationId: string) {
    const removedName = options.removedSessionSecret?.();
    return secrets.filter(
      (row) =>
        row.organizationId === organizationId &&
        row.userId === MOCK_USER &&
        row.secret.name !== removedName,
    );
  }
  function availableSecrets(organizationId: string) {
    return availableSecretRows(organizationId).map((row) => row.secret);
  }

  const pushSubscriptions = new Map<string, PushSubscription>();
  const sessions = new Map<string, SessionRecord>();
  // The created session of each `client_request_id` in an organization (the
  // mock has one user), with the request that created it.
  const creations = new Map<string, { request: string; sessionId: string }>();
  let nextSessionListOrder = 0;
  const sessionListeners = new Set<
    Listener<{ organizationId: string; response: WatchSessionsResponse }>
  >();
  const transcriptListeners = new Map<
    string,
    Set<Listener<WatchSessionResponse>>
  >();
  // Closes the transcript watches of a session when the session is deleted.
  const transcriptClosers = new Map<string, Set<() => void>>();

  // ---- Seed data ----------------------------------------------------------

  const linuxProfileName = options.runnerProfileName?.() ?? "Linux 4 vCPU";
  const profile = (
    id: string,
    name: string,
    guestOs: GuestOs,
    ineligibility: ProfileIneligibility[] = [],
  ) =>
    create(RunnerProfileSchema, {
      runnerProfileId: id,
      name,
      guestOs,
      vcpuCount: 4,
      memoryMib: 8192n,
      diskGib: 64n,
      selectable: ineligibility.length === 0,
      ineligibility,
    });

  const addOrg = (
    organizationId: string,
    name: string,
    role: Role,
    profiles: RunnerProfile[],
    allowed: string[],
    sessionLimit?: number,
  ) => {
    orgs.set(organizationId, {
      organization: create(OrganizationSchema, {
        organizationId,
        name,
        callerRole: role,
      }),
      settings: create(OrganizationSettingsSchema, {
        organizationId,
        allowedRunnerProfileIds: allowed,
        pauseDelay: durationFromMs(10 * MINUTE_MS),
        pausedSessionRetention: {
          retention: { case: "duration", value: durationFromMs(30 * DAY_MS) },
        },
        updateTime: timestampFromMs(now() - DAY_MS),
      }),
      profiles,
      sessionLimit,
    });
  };

  addOrg(
    MOCK_IDS.acme,
    "Acme Robotics",
    Role.OWNER,
    [
      profile(MOCK_IDS.linuxProfile, linuxProfileName, GuestOs.LINUX),
      profile(MOCK_IDS.macosProfile, "macOS 4 vCPU", GuestOs.MACOS),
      profile(MOCK_IDS.windowsProfile, "Windows 4 vCPU", GuestOs.WINDOWS, [
        ProfileIneligibility.GUEST_OS_UNSUPPORTED,
      ]),
      profile(MOCK_IDS.shortProfile, "Short-lived Linux", GuestOs.LINUX, [
        ProfileIneligibility.HAS_MAXIMUM_LIFETIME,
      ]),
    ],
    [MOCK_IDS.linuxProfile, MOCK_IDS.macosProfile, MOCK_IDS.deletedProfile],
  );
  addOrg(
    MOCK_IDS.northwind,
    "Northwind Labs",
    Role.MEMBER,
    [profile("0194c100-0000-7000-8000-000000000010", "Linux", GuestOs.LINUX)],
    [],
  );
  addOrg(
    MOCK_IDS.globex,
    "Globex",
    Role.ADMIN,
    [profile(MOCK_IDS.globexProfile, "Linux 2 vCPU", GuestOs.LINUX)],
    [MOCK_IDS.globexProfile],
    0,
  );

  const addCredential = (
    organizationId: string,
    scope: CredentialScope,
    vendor: AgentVendor,
    kind: VendorCredentialKind,
    ownerUserId = "",
  ) => {
    const credential = create(VendorCredentialSchema, {
      vendorCredentialId: uuidV7(),
      scope,
      vendor,
      kind,
      ownerUserId,
      createdAt: timestampFromMs(now() - 2 * DAY_MS),
      valueSetAt: timestampFromMs(now() - 2 * DAY_MS),
      updatedBy: CredentialUpdateSource.USER,
    });
    // Remember the organization through a side table.
    credentialOrg.set(credential.vendorCredentialId, organizationId);
    credentials.push(credential);
    return credential;
  };
  const credentialOrg = new Map<string, string>();
  options.credentialIndexFixture?.(credentialOrg);
  // Removes a credential row together with its organization index entry, so
  // that a replaced or deleted credential leaves nothing behind.
  const removeCredentialAt = (index: number) => {
    const [removed] = credentials.splice(index, 1);
    if (removed !== undefined) credentialOrg.delete(removed.vendorCredentialId);
  };
  addCredential(
    MOCK_IDS.acme,
    CredentialScope.ORGANIZATION,
    AgentVendor.CLAUDE_CODE,
    VendorCredentialKind.API_KEY,
  );
  addCredential(
    MOCK_IDS.globex,
    CredentialScope.ORGANIZATION,
    AgentVendor.CLAUDE_CODE,
    VendorCredentialKind.API_KEY,
  );
  addCredential(
    MOCK_IDS.northwind,
    CredentialScope.USER,
    AgentVendor.OPENAI_CODEX,
    VendorCredentialKind.CODEX_AUTH_JSON,
    MOCK_USER,
  );
  secrets.push({
    organizationId: MOCK_IDS.acme,
    userId: MOCK_USER,
    secret: create(SessionSecretSchema, {
      sessionSecretId: uuidV7(),
      name: "GITHUB_TOKEN",
      createdAt: timestampFromMs(now() - DAY_MS),
      valueSetAt: timestampFromMs(now() - DAY_MS),
    }),
    encodedBytes: utf8.encode("GITHUB_TOKEN").byteLength,
  });

  // ---- Sessions and transcripts -------------------------------------------

  const isLiveSession = (record: SessionRecord) =>
    sessions.get(record.session.sessionId) === record;

  const publishSession = (record: SessionRecord) => {
    const { session } = record;
    for (const listener of sessionListeners) {
      listener({
        organizationId: session.organizationId,
        response: create(WatchSessionsResponseSchema, {
          event: { case: "session", value: session },
        }),
      });
    }
    for (const listener of transcriptListeners.get(session.sessionId) ?? []) {
      listener(
        create(WatchSessionResponseSchema, {
          event: { case: "session", value: session },
        }),
      );
    }
  };

  const setState = (
    record: SessionRecord,
    state: SessionState,
    changes: Partial<Omit<Session, "$typeName">> = {},
  ) => {
    if (!isLiveSession(record)) return;
    const changed = record.session.state !== state;
    record.session = { ...record.session, ...changes, state };
    // A new state replaces the idle timer; an update that keeps the state
    // (a title or deletion-time change) leaves a running timer alone.
    if (changed) {
      clearPauseTimer(record);
      if (state === SessionState.WAITING_FOR_INPUT) armPauseTimer(record);
    }
    publishSession(record);
  };

  // An idle session pauses after the organization's pause delay: it enters
  // PAUSING, then PAUSED after one agent step. The delay is read when the
  // timer arms, so a later settings change applies from the next idle period.
  const pauseTimers = new Map<SessionRecord, ReturnType<typeof setTimeout>>();
  const clearPauseTimer = (record: SessionRecord) => {
    const timer = pauseTimers.get(record);
    if (timer === undefined) return;
    clearTimeout(timer);
    pauseTimers.delete(record);
  };
  const armPauseTimer = (record: SessionRecord) => {
    const pauseDelay = orgs.get(record.session.organizationId)?.settings
      ?.pauseDelay;
    if (pauseDelay === undefined) return;
    const waitMs =
      Number(pauseDelay.seconds) * 1000 + Math.floor(pauseDelay.nanos / 1e6);
    const timer = setTimeout(() => {
      pauseTimers.delete(record);
      if (
        !isLiveSession(record) ||
        record.session.state !== SessionState.WAITING_FOR_INPUT
      ) {
        return;
      }
      setState(record, SessionState.PAUSING);
      const settle = setTimeout(() => {
        pauseTimers.delete(record);
        if (
          !isLiveSession(record) ||
          record.session.state !== SessionState.PAUSING
        ) {
          return;
        }
        const pausedAt = timestampFromMs(now());
        const retention = orgs.get(record.session.organizationId)?.settings
          ?.pausedSessionRetention?.retention;
        setState(record, SessionState.PAUSED, {
          pausedAt,
          scheduledDeletionTime:
            retention?.case === "duration"
              ? {
                  ...pausedAt,
                  seconds: pausedAt.seconds + retention.value.seconds,
                }
              : undefined,
        });
        // Inputs accepted during the pause start the resume now, after the
        // watches have received PAUSED.
        if (record.pendingInputs.length > 0) void resume(record);
      }, stepMs);
      // setState above cleared the entry for the PAUSING transition.
      pauseTimers.set(record, settle);
    }, waitMs);
    pauseTimers.set(record, timer);
  };

  const removeSession = (record: SessionRecord) => {
    const { organizationId, sessionId } = record.session;
    clearPauseTimer(record);
    sessions.delete(sessionId);
    record.acceptedInputs.clear();
    // Settle the transcript watches before the list update so none of them
    // yields another frame for the removed session.
    for (const close of [...(transcriptClosers.get(sessionId) ?? [])]) close();
    for (const listener of sessionListeners) {
      listener({
        organizationId,
        response: create(WatchSessionsResponseSchema, {
          event: { case: "sessionDeleted", value: { sessionId } },
        }),
      });
    }
  };

  const append = (record: SessionRecord, event: EventInit) => {
    if (!isLiveSession(record)) return;
    const transcriptEvent = create(TranscriptEventSchema, {
      sequence: BigInt(record.events.length + 1),
      time: timestampFromMs(now()),
      event,
    });
    record.events.push(transcriptEvent);
    for (const listener of transcriptListeners.get(record.session.sessionId) ??
      []) {
      listener(
        create(WatchSessionResponseSchema, {
          event: { case: "transcriptEvent", value: transcriptEvent },
        }),
      );
    }
  };

  const text = (value: string) => ({
    content: { block: { case: "text" as const, value } },
  });

  const addSession = (
    init: MessageInitShape<typeof SessionSchema>,
    events: EventInit[] = [],
  ) => {
    const record: SessionRecord = {
      initialPermissionMode: init.permissionMode ?? PermissionMode.AUTO_APPROVE,
      session: create(SessionSchema, {
        permissionMode: PermissionMode.AUTO_APPROVE,
        guestOs: GuestOs.LINUX,
        createdAt: timestampFromMs(now() - 3 * 3600_000),
        startedAt: timestampFromMs(now() - 3 * 3600_000 + MINUTE_MS),
        ...init,
      }),
      events: [],
      acceptedInputs: new Map(),
      permissionTurns: new Map(),
      pendingInputs: [],
      pendingPrompts: [],
      listOrder: nextSessionListOrder++,
    };
    sessions.set(record.session.sessionId, record);
    for (const event of events) append(record, event);
    // Inserting a record bypasses setState, so a session that starts idle
    // (the seeded waiting session) arms its idle period here. Other initial
    // states start no timer: a paused seed is already paused.
    if (record.session.state === SessionState.WAITING_FOR_INPUT) {
      armPauseTimer(record);
    }
    return record;
  };

  const hello = (vendor: AgentVendor, guestOs: GuestOs): EventInit => ({
    case: "hello",
    value: {
      bridgeVersion: "1.0.0",
      protocolVersion: { major: 1, minor: 4 },
      vendor,
      agentVersion: "2.1.0",
      adapterVersion: "0.9.0",
      guestOs,
    },
  });

  const agentReady = (agentSessionId: string): EventInit => ({
    case: "agentReady",
    value: {
      agentSessionId,
      agentName: "claude-code",
      agentReportedVersion: "2.1.0",
    },
  });

  const seededPermission = create(PermissionRequestSchema, {
    permissionRequestId: "perm-2",
    toolCallId: "tool-3",
    options: [
      {
        optionId: "allow",
        name: "Allow once",
        kind: PermissionOptionKind.ALLOW_ONCE,
      },
      {
        optionId: "always",
        name: "Always allow",
        kind: PermissionOptionKind.ALLOW_ALWAYS,
      },
      {
        optionId: "reject",
        name: "Reject",
        kind: PermissionOptionKind.REJECT_ONCE,
      },
    ],
  });
  const longModeIdentifier = options.longModeIdentifier?.() ?? "";
  const longModeName = options.longModeName?.() ?? "";
  const longPermissionOption = options.longPermissionOption?.() ?? "";
  const activeSession = addSession(
    {
      sessionId: MOCK_IDS.activeSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Fix the flaky upload test",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: options.pauseSeededPermission
        ? SessionState.PAUSED
        : SessionState.WAITING_FOR_INPUT,
      permissionMode: PermissionMode.ASK,
      agent: create(AgentInfoSchema, {
        agentVersion: "2.1.0",
        currentModeId: "default",
        availableModes: CLAUDE_MODES,
        configOptions: claudeConfigOptions(),
      }),
    },
    [
      hello(AgentVendor.CLAUDE_CODE, GuestOs.LINUX),
      agentReady("claude-session-1"),
      {
        case: "modeChanged",
        value: {
          currentModeId: "default",
          availableModes: CLAUDE_MODES,
          permissionMode: PermissionMode.AUTO_APPROVE,
        },
      },
      { case: "configOptions", value: { options: claudeConfigOptions() } },
      { case: "inputAccepted", value: { inputId: "input-1" } },
      {
        case: "userMessageChunk",
        value: text(
          "Clone https://github.com/example/uploader and fix the flaky upload test.",
        ),
      },
      { case: "sessionState", value: { state: AgentActivity.WORKING } },
      {
        case: "agentThoughtChunk",
        value: text(
          `The test probably races with the retry timer.\n\n${LONG_THOUGHT_TOKEN}`,
        ),
      },
      {
        case: "plan",
        value: {
          entries: [
            {
              content: "Clone the repository",
              priority: PlanEntryPriority.HIGH,
              status: PlanEntryStatus.COMPLETED,
            },
            {
              content: `Fix the race in ${LONG_UPLOAD_TEST_PATH}`,
              priority: PlanEntryPriority.HIGH,
              status: PlanEntryStatus.IN_PROGRESS,
            },
            {
              content: "Run the test suite",
              priority: PlanEntryPriority.MEDIUM,
              status: PlanEntryStatus.PENDING,
            },
          ],
        },
      },
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-1",
          title: "git clone https://github.com/example/uploader",
          kind: ToolKind.EXECUTE,
          status: ToolCallStatus.IN_PROGRESS,
          rawInput:
            '{"command":"git clone https://github.com/example/uploader"}',
        },
      },
      {
        case: "permissionRequest",
        value: {
          permissionRequestId: "perm-1",
          toolCallId: "tool-1",
          options: [
            {
              optionId: "allow",
              name:
                longPermissionOption === "" ? "Allow" : longPermissionOption,
              kind: PermissionOptionKind.ALLOW_ONCE,
            },
            {
              optionId: "reject",
              name: "Reject",
              kind: PermissionOptionKind.REJECT_ONCE,
            },
          ],
        },
      },
      {
        case: "permissionResponse",
        value: {
          permissionRequestId: "perm-1",
          outcome: PermissionOutcome.SELECTED,
          optionId: "allow",
          autoApproved: true,
        },
      },
      {
        case: "toolCallUpdate",
        value: {
          toolCallId: "tool-1",
          status: ToolCallStatus.COMPLETED,
          rawOutput: '{"exitCode":0,"stdout":"Cloning into uploader..."}',
        },
      },
      {
        case: "agentMessageChunk",
        value: text("I cloned the repository. The test waits on a **fixed** "),
      },
      {
        case: "agentMessageChunk",
        value: text(
          "timeout. See [the docs](https://example.com/docs) and `upload_test.go`.",
        ),
      },
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-2",
          title: "Edit upload_test.go",
          kind: ToolKind.EDIT,
          status: ToolCallStatus.COMPLETED,
          content: [
            {
              content: {
                case: "diff",
                value: {
                  path: "uploader/upload_test.go",
                  oldText:
                    "func TestUpload(t *testing.T) {\n\ttime.Sleep(time.Second)\n}\n",
                  newText:
                    "func TestUpload(t *testing.T) {\n\twaitForRetry(t)\n}\n",
                },
              },
            },
          ],
          locations: [
            { path: "uploader/upload_test.go", line: 12 },
            { path: LONG_UPLOAD_TEST_PATH, line: 12 },
          ],
          rawInput: '{"path":"uploader/upload_test.go"}',
        },
      },
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-edit-line-endings",
          title: "Edit line endings",
          kind: ToolKind.EDIT,
          status: ToolCallStatus.COMPLETED,
          content: [
            { path: "added.txt", oldText: "hello", newText: "hello\n" },
            { path: "removed.txt", oldText: "hello\r\n", newText: "hello" },
            { path: "equal.txt", oldText: "hello", newText: "hello" },
            {
              path: "normalized.txt",
              oldText: "hello\r\n",
              newText: "hello\n",
            },
            {
              path: "mixed.txt",
              oldText: "hello\r\nworld\n",
              newText: "hello\nworld\r\n",
            },
            {
              path: "style-and-final.txt",
              oldText: "hello\nworld",
              newText: "hello\r\nworld\r\n",
            },
            { path: "blank.txt", oldText: "hello\n", newText: "hello\n\n" },
            { path: "new.txt", newText: "hello\n" },
          ].map((value) => ({ content: { case: "diff", value } })),
        },
      },
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-edit-long-diff-path",
          title: "Edit long diff path",
          kind: ToolKind.EDIT,
          status: ToolCallStatus.COMPLETED,
          content: [
            {
              content: {
                case: "diff",
                value: {
                  path: LONG_DIFF_FILE_NAME,
                  oldText: `${LONG_DIFF_LINE}\n`,
                  newText: `${LONG_DIFF_LINE}y\n`,
                },
              },
            },
          ],
        },
      },
      ...(options.spacedPaths?.()
        ? [
            {
              case: "toolCall" as const,
              value: {
                toolCallId: "tool-spaced-paths",
                title: "Edit spaced paths",
                kind: ToolKind.EDIT,
                status: ToolCallStatus.COMPLETED,
                content: ["report a.md", "report  a.md"].map((path) => ({
                  content: {
                    case: "diff" as const,
                    value: { path, oldText: "before\n", newText: "after\n" },
                  },
                })),
                locations: [
                  { path: "report a.md", line: 7 },
                  { path: "report  a.md", line: 7 },
                ],
              },
            },
          ]
        : []),
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-resource-links",
          title: "Read linked resources",
          kind: ToolKind.FETCH,
          status: ToolCallStatus.COMPLETED,
          content: [
            { uri: "https://example.com/long", title: LONG_RESOURCE_TITLE },
            { uri: "javascript:void(0)", title: LONG_RESOURCE_TITLE },
            { uri: "https://example.com/short", title: "Short title" },
          ].map((value) => ({
            content: {
              case: "block",
              value: { block: { case: "resourceLink", value } },
            },
          })),
        },
      },
      ...(options.longToolOutput?.()
        ? [
            {
              case: "toolCall" as const,
              value: {
                toolCallId: "tool-long-plain-output",
                title: "Plain Markdown output",
                kind: ToolKind.EXECUTE,
                status: ToolCallStatus.COMPLETED,
                content: [
                  {
                    content: {
                      case: "block" as const,
                      value: {
                        block: {
                          case: "text" as const,
                          value: LONG_TOOL_OUTPUT_TOKEN,
                        },
                      },
                    },
                  },
                ],
              },
            },
            {
              case: "toolCall" as const,
              value: {
                toolCallId: "tool-long-terminal-id",
                title: "Terminal identifier",
                kind: ToolKind.EXECUTE,
                status: ToolCallStatus.COMPLETED,
                content: [
                  {
                    content: {
                      case: "terminal" as const,
                      value: { terminalId: LONG_TOOL_OUTPUT_TOKEN },
                    },
                  },
                ],
              },
            },
            {
              case: "toolCall" as const,
              value: {
                toolCallId: "tool-long-resource-title",
                title: "Resource title",
                kind: ToolKind.FETCH,
                status: ToolCallStatus.COMPLETED,
                content: [
                  {
                    content: {
                      case: "block" as const,
                      value: {
                        block: {
                          case: "resourceLink" as const,
                          value: {
                            uri: "https://example.com/long-tool-output",
                            title: LONG_TOOL_OUTPUT_TOKEN,
                          },
                        },
                      },
                    },
                  },
                ],
              },
            },
            {
              case: "toolCall" as const,
              value: {
                toolCallId: "tool-long-fenced-code",
                title: "Fenced code",
                kind: ToolKind.EXECUTE,
                status: ToolCallStatus.COMPLETED,
                content: [
                  {
                    content: {
                      case: "block" as const,
                      value: {
                        block: {
                          case: "text" as const,
                          value: `\`\`\`\n${LONG_TOOL_OUTPUT_TOKEN}\n\`\`\``,
                        },
                      },
                    },
                  },
                ],
              },
            },
          ]
        : []),
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-check-retry",
          title: "Check the retry wait",
          kind: ToolKind.EXECUTE,
          status: ToolCallStatus.COMPLETED,
          rawOutput: '{"result":"Retry wait added"}',
        },
      },
      {
        case: "toolCallUpdate",
        value: {
          toolCallId: "tool-format",
          rawOutput: '{"result":"Formatting started"}',
        },
      },
      {
        case: "toolCall",
        value: {
          toolCallId: "tool-format",
          title: "Format the upload test",
          kind: ToolKind.EXECUTE,
          status: ToolCallStatus.COMPLETED,
          rawOutput: '{"result":"Formatting completed"}',
        },
      },
      {
        case: "toolCallUpdate",
        value: {
          toolCallId: "tool-2",
          rawOutput: '{"result":<em>File saved</em>}',
        },
      },
      {
        case: "unknownUpdate",
        value: {
          sessionUpdate: "usage_update",
          rawJson: LONG_UNKNOWN_UPDATE_JSON,
        },
      },
      {
        case: "bridgeError",
        value: {
          kind: BridgeErrorKind.OPTION_REJECTED,
          message: "The agent rejected the option thought_level.",
        },
      },
      { case: "inputAccepted", value: { inputId: "seed-follow-up" } },
      { case: "promptQueued", value: { inputId: "seed-follow-up" } },
      {
        case: "inputAccepted",
        value: { inputId: "seed-stop", droppedQueuedPrompts: true },
      },
      ...(options.numberedLists?.()
        ? [
            {
              case: "agentMessageChunk" as const,
              value: text(NUMBERED_LIST_MARKDOWN),
            },
            {
              case: "toolCall" as const,
              value: {
                toolCallId: "tool-numbered-lists",
                title: "Numbered lists",
                kind: ToolKind.EXECUTE,
                status: ToolCallStatus.COMPLETED,
                content: [
                  {
                    content: {
                      case: "block" as const,
                      value: {
                        block: {
                          case: "text" as const,
                          value: NUMBERED_LIST_MARKDOWN,
                        },
                      },
                    },
                  },
                ],
              },
            },
          ]
        : []),
      ...(options.inlineLinks?.()
        ? [
            {
              case: "agentMessageChunk" as const,
              value: text(INLINE_LINK_MARKDOWN),
            },
          ]
        : []),
      { case: "turnEnded", value: { stopReason: StopReason.END_TURN } },
      { case: "sessionState", value: { state: AgentActivity.IDLE } },
      // The designated complete transcript covers every event kind of the
      // transcript oneof, so the three kinds that the other seeds and the
      // mock flows produce only elsewhere appear here too. A cancel with no
      // active turn is rejected, the first bridge process then exits (as it
      // does for a pause) and a second one starts and reaches the ready
      // state. None of these events changes the derived state: the activity,
      // the pending permission and the composer follow the later events.
      {
        case: "inputRejected",
        value: {
          inputId: "input-2",
          reason: InputRejectionReason.NO_ACTIVE_TURN,
        },
      },
      {
        case: "agentExited",
        value: { exitCodeUnsigned: 0 },
      },
      hello(AgentVendor.CLAUDE_CODE, GuestOs.LINUX),
      agentReady("claude-session-2"),
      {
        case: "modeChanged",
        value: {
          currentModeId: "default",
          availableModes: CLAUDE_MODES,
          permissionMode: PermissionMode.ASK,
        },
      },
      ...(longModeIdentifier === ""
        ? []
        : [
            {
              case: "modeChanged" as const,
              value: {
                currentModeId: longModeIdentifier,
                availableModes: CLAUDE_MODES,
                permissionMode: PermissionMode.ASK,
              },
            },
          ]),
      ...(longModeName === ""
        ? []
        : [
            {
              case: "modeChanged" as const,
              value: {
                currentModeId: "long-mode",
                availableModes: [
                  ...CLAUDE_MODES,
                  create(SessionModeSchema, {
                    modeId: "long-mode",
                    name: longModeName,
                  }),
                ],
                permissionMode: PermissionMode.ASK,
              },
            },
          ]),
      { case: "userMessageChunk", value: text("Run the tests now.") },
      { case: "sessionState", value: { state: AgentActivity.WORKING } },
      {
        case: "toolCallUpdate",
        value: {
          toolCallId: seededPermission.toolCallId,
          rawOutput: '{"result":"Waiting for permission"}',
        },
      },
      {
        case: "toolCall",
        value: {
          toolCallId: seededPermission.toolCallId,
          title: "go test ./...",
          kind: ToolKind.EXECUTE,
          status: ToolCallStatus.PENDING,
          rawInput: '{"command":"go test ./..."}',
        },
      },
      {
        case: "permissionRequest",
        value: seededPermission,
      },
      {
        case: "sessionState",
        value: { state: AgentActivity.WAITING_FOR_PERMISSION },
      },
    ],
  );

  const seededTurn: MockTurn = {
    permission: seededPermission,
    replaceableByPrompt: true,
  };
  activeSession.activeTurn = seededTurn;
  activeSession.permissionTurns.set(
    seededPermission.permissionRequestId,
    seededTurn,
  );

  if (options.pausedEmptySession?.()) {
    addSession({
      sessionId: MOCK_IDS.pausedEmptySession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Resume the build tools",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.PAUSED,
      pausedAt: timestampFromMs(now() - 2 * 3600_000),
      scheduledDeletionTime: timestampFromMs(now() + 29 * DAY_MS),
      resumeWaitExpired: true,
    });
  }

  addSession(
    {
      sessionId: MOCK_IDS.pausedSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Upgrade the build tools",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.PAUSED,
      pausedAt: timestampFromMs(now() - 2 * 3600_000),
      scheduledDeletionTime: timestampFromMs(now() + 29 * DAY_MS),
      resumeWaitExpired: true,
    },
    [
      hello(AgentVendor.CLAUDE_CODE, GuestOs.LINUX),
      { case: "userMessageChunk", value: text("Upgrade the build tools.") },
      { case: "agentMessageChunk", value: text("Done. Anything else?") },
      { case: "turnEnded", value: { stopReason: StopReason.END_TURN } },
      { case: "sessionState", value: { state: AgentActivity.IDLE } },
    ],
  );

  // An ended session must have been created, and started, before it ended. The
  // `addSession` defaults put creation three hours ago, so the ended seeds set
  // their own creation and start times relative to their end time.
  const endedSessionEndMs = now() - DAY_MS;
  addSession(
    {
      sessionId: MOCK_IDS.endedSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Write release notes",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.ENDED,
      endReason: SessionEndReason.AGENT_EXITED,
      createdAt: timestampFromMs(endedSessionEndMs - 2 * 3600_000),
      startedAt: timestampFromMs(endedSessionEndMs - 2 * 3600_000 + MINUTE_MS),
      endedAt: timestampFromMs(endedSessionEndMs),
    },
    [
      hello(AgentVendor.CLAUDE_CODE, GuestOs.LINUX),
      { case: "userMessageChunk", value: text("Write the release notes.") },
      { case: "agentMessageChunk", value: text("The notes are in NOTES.md.") },
      { case: "turnEnded", value: { stopReason: StopReason.END_TURN } },
      {
        case: "agentExited",
        value: { exitCodeUnsigned: 1 },
      },
    ],
  );

  const installFailedEndMs = now() - 2 * DAY_MS;
  addSession(
    {
      sessionId: MOCK_IDS.installFailedSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "",
      vendor: AgentVendor.OPENAI_CODEX,
      runnerProfileId: MOCK_IDS.macosProfile,
      guestOs: GuestOs.MACOS,
      state: SessionState.ENDED,
      endReason: SessionEndReason.START_FAILED,
      createdAt: timestampFromMs(installFailedEndMs - 5 * MINUTE_MS),
      // The agent install failed, so the session never started.
      startedAt: undefined,
      endedAt: timestampFromMs(installFailedEndMs),
    },
    [
      hello(AgentVendor.OPENAI_CODEX, GuestOs.MACOS),
      {
        case: "bridgeError",
        value: {
          kind: BridgeErrorKind.AGENT_INSTALL_FAILED,
          message: "The agent download failed.",
        },
      },
    ],
  );

  addSession({
    sessionId: MOCK_IDS.otherSession,
    organizationId: MOCK_IDS.acme,
    ownerUserId: MOCK_OTHER_USER,
    label: "Refactor the billing module",
    vendor: AgentVendor.OPENAI_CODEX,
    runnerProfileId: MOCK_IDS.linuxProfile,
    state: SessionState.RUNNING,
  });

  addSession({
    sessionId: MOCK_IDS.otherLongLabelSession,
    organizationId: MOCK_IDS.acme,
    ownerUserId: MOCK_OTHER_USER,
    label: "W".repeat(100),
    vendor: AgentVendor.OPENAI_CODEX,
    runnerProfileId: MOCK_IDS.linuxProfile,
    state: SessionState.RUNNING,
  });

  addSession(
    {
      sessionId: MOCK_IDS.disconnectedSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Profile the image pipeline",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.macosProfile,
      guestOs: GuestOs.MACOS,
      state: SessionState.DISCONNECTED,
    },
    [hello(AgentVendor.CLAUDE_CODE, GuestOs.MACOS)],
  );

  // The remaining states of the owner organization are transient in the real
  // control plane, so these seeds are frozen snapshots: they start no timer
  // and their state never advances. `inputHold` keeps a message that the user
  // sends to one of them pending, as for a session that really is in that
  // state. Their creation times are older than every other seed so that the
  // newest-first order and the paging of the sessions above stay the same;
  // each is distinct, so the list order does not depend on the tie-break.
  const frozenCreatedMs = (index: number) =>
    now() - 3 * DAY_MS - index * 5 * MINUTE_MS;
  const frozenStartedAt = (index: number) =>
    timestampFromMs(frozenCreatedMs(index) + MINUTE_MS);
  const idleTranscript = (
    vendor: AgentVendor,
    guestOs: GuestOs,
    prompt: string,
    answer: string,
  ): EventInit[] => [
    hello(vendor, guestOs),
    { case: "userMessageChunk", value: text(prompt) },
    { case: "agentMessageChunk", value: text(answer) },
    { case: "turnEnded", value: { stopReason: StopReason.END_TURN } },
    { case: "sessionState", value: { state: AgentActivity.IDLE } },
  ];

  // QUEUED: the control plane waits for a runner. The guest has not started,
  // so there is no `startedAt` and no transcript event.
  addSession({
    sessionId: MOCK_IDS.queuedSession,
    organizationId: MOCK_IDS.acme,
    ownerUserId: MOCK_USER,
    label: "Migrate the import jobs",
    vendor: AgentVendor.CLAUDE_CODE,
    runnerProfileId: MOCK_IDS.linuxProfile,
    state: SessionState.QUEUED,
    createdAt: timestampFromMs(frozenCreatedMs(0)),
    startedAt: undefined,
  }).inputHold = InputHold.STARTUP;

  // STARTING: the guest started and sent hello; the agent is not ready.
  addSession(
    {
      sessionId: MOCK_IDS.startingSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Audit the API error codes",
      vendor: AgentVendor.OPENAI_CODEX,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.STARTING,
      createdAt: timestampFromMs(frozenCreatedMs(1)),
      startedAt: frozenStartedAt(1),
    },
    [hello(AgentVendor.OPENAI_CODEX, GuestOs.LINUX)],
  ).inputHold = InputHold.STARTUP;

  // PAUSING: `pausedAt` is set only when the pause completes.
  addSession(
    {
      sessionId: MOCK_IDS.pausingSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Trim the container image",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.PAUSING,
      createdAt: timestampFromMs(frozenCreatedMs(2)),
      startedAt: frozenStartedAt(2),
    },
    idleTranscript(
      AgentVendor.CLAUDE_CODE,
      GuestOs.LINUX,
      "Trim the container image.",
      "The image is 40 percent smaller. Anything else?",
    ),
  );

  // RESUME_QUEUED and RESUMING: a resume clears the scheduled deletion and
  // keeps `pausedAt` until the agent is ready, like `resume` above.
  addSession(
    {
      sessionId: MOCK_IDS.resumeQueuedSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Document the retry policy",
      vendor: AgentVendor.OPENAI_CODEX,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.RESUME_QUEUED,
      createdAt: timestampFromMs(frozenCreatedMs(3)),
      startedAt: frozenStartedAt(3),
      pausedAt: timestampFromMs(now() - 2 * DAY_MS),
    },
    idleTranscript(
      AgentVendor.OPENAI_CODEX,
      GuestOs.LINUX,
      "Document the retry policy.",
      "The policy is in docs/retries.md.",
    ),
  ).inputHold = InputHold.RESUME;

  addSession(
    {
      sessionId: MOCK_IDS.resumingSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Rename the feature flags",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.macosProfile,
      guestOs: GuestOs.MACOS,
      state: SessionState.RESUMING,
      createdAt: timestampFromMs(frozenCreatedMs(4)),
      startedAt: frozenStartedAt(4),
      pausedAt: timestampFromMs(now() - 2 * DAY_MS),
    },
    idleTranscript(
      AgentVendor.CLAUDE_CODE,
      GuestOs.MACOS,
      "Rename the feature flags.",
      "All flags use the new names.",
    ),
  ).inputHold = InputHold.RESUME;

  // RUNNING: the agent works on a turn of the caller's own session. The other
  // RUNNING seeds belong to another member, so this one is what the
  // "My sessions" list shows for the state. It is a frozen snapshot like the
  // seeds above: no timer finishes the turn and the state never advances.
  addSession(
    {
      sessionId: MOCK_IDS.runningSession,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_USER,
      label: "Speed up the search index",
      vendor: AgentVendor.OPENAI_CODEX,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.RUNNING,
      createdAt: timestampFromMs(frozenCreatedMs(5)),
      startedAt: frozenStartedAt(5),
    },
    [
      hello(AgentVendor.OPENAI_CODEX, GuestOs.LINUX),
      { case: "userMessageChunk", value: text("Speed up the search index.") },
      { case: "sessionState", value: { state: AgentActivity.WORKING } },
      {
        case: "agentMessageChunk",
        value: text("I am profiling the index build first."),
      },
      ...(longTranscript
        ? Array.from({ length: 88 }, (_, index) => ({
            case: "agentMessageChunk" as const,
            value: text(`\n\nParagraph ${index + 1}`),
          }))
        : []),
      ...(options.manyToolCalls?.()
        ? Array.from({ length: 18 }, (_, index) => ({
            case: "toolCall" as const,
            value: {
              toolCallId: `tool-focus-${index + 1}`,
              title: `Tool ${index + 1}`,
              kind: ToolKind.EXECUTE,
              status: ToolCallStatus.COMPLETED,
              rawOutput: `{"result":"ok ${index + 1}"}`,
            },
          }))
        : []),
    ],
  );

  // ---- Helpers ------------------------------------------------------------

  const delay = (ms: number) =>
    new Promise<void>((resolve) => setTimeout(resolve, ms));
  const respond = async () => {
    if (options.responseDelayMs) await delay(options.responseDelayMs);
  };

  const orgFor = (organizationId: string): OrgState => {
    const org = orgs.get(organizationId);
    if (org === undefined) {
      throw new ConnectError("organization not found", Code.NotFound);
    }
    return org;
  };
  const requireManager = (org: OrgState) => {
    const role = org.organization.callerRole;
    if (role !== Role.OWNER && role !== Role.ADMIN) {
      throw new ConnectError(
        "only owners and admins change these settings",
        Code.PermissionDenied,
      );
    }
  };
  const ownSession = (organizationId: string, sessionId: string) => {
    orgFor(organizationId);
    const record = sessions.get(sessionId);
    if (
      record === undefined ||
      record.session.organizationId !== organizationId ||
      record.session.ownerUserId !== MOCK_USER
    ) {
      throw new ConnectError("session not found", Code.NotFound);
    }
    return record;
  };
  /**
   * The HoldOptionReply fixture: ends the session after the input applied,
   * so the stream delivers ENDED first, and returns the older reply later.
   */
  const holdOptionReply = async (
    reply: { session: Session },
    signal: AbortSignal,
  ) => {
    if (
      options.chatActionFixture?.() !== ChatActionFixture.HoldOptionReply ||
      reply.session.sessionId !== MOCK_IDS.activeSession
    ) {
      return reply;
    }
    const record = sessions.get(reply.session.sessionId);
    if (record === undefined) return reply;
    setState(record, SessionState.ENDED, {
      endReason: SessionEndReason.AGENT_EXITED,
      endedAt: timestampFromMs(now()),
    });
    await waitForActionRelease(signal);
    return reply;
  };

  const acceptInput = (
    req: { organizationId: string; sessionId: string; clientMessageId: string },
    apply: (record: SessionRecord, inputId: string) => void,
  ) => {
    const record = ownSession(req.organizationId, req.sessionId);
    const { acceptedInputs } = record;
    const time = now();
    for (const [id, input] of acceptedInputs) {
      if (input.expiresAt <= time) acceptedInputs.delete(id);
    }
    const previous = acceptedInputs.get(req.clientMessageId);
    if (previous) {
      return {
        session: clone(SessionSchema, previous.session),
        inputId: previous.inputId,
      };
    }

    // Apply and record the input before another request can run.
    const inputId = uuidV7();
    apply(record, inputId);
    const session = record.session;
    if (req.clientMessageId !== "") {
      acceptedInputs.set(req.clientMessageId, {
        session: clone(SessionSchema, session),
        inputId,
        expiresAt: time + DAY_MS,
      });
    }
    return { session, inputId };
  };

  /** Other members get the metadata fields only. */
  const visibleSession = (session: Session): Session =>
    session.ownerUserId === MOCK_USER
      ? session
      : create(SessionSchema, { ...session, agent: undefined });
  const profilesOf = (org: OrgState): RunnerProfile[] => {
    const disallowedId = options.disallowedRunnerProfile?.();
    return org.profiles.map((p) =>
      create(RunnerProfileSchema, {
        ...p,
        allowed:
          p.runnerProfileId !== disallowedId &&
          org.settings.allowedRunnerProfileIds.includes(p.runnerProfileId),
      }),
    );
  };
  const validateVendorCredential = (
    vendor: AgentVendor,
    kind: VendorCredentialKind,
    value: Uint8Array,
  ) => {
    // An unspecified or unknown vendor has no entry; reject it as an invalid
    // argument instead of dereferencing `undefined` (which Connect reports as
    // Internal).
    const acceptedKinds = Object.hasOwn(VENDOR_CREDENTIAL_KINDS, vendor)
      ? VENDOR_CREDENTIAL_KINDS[vendor]
      : undefined;
    if (acceptedKinds === undefined) {
      throw new ConnectError(
        "vendor is unspecified or unknown",
        Code.InvalidArgument,
      );
    }
    if (!acceptedKinds.includes(kind)) {
      throw new ConnectError(
        "credential kind is not accepted for the vendor",
        Code.InvalidArgument,
      );
    }
    if (kind !== VendorCredentialKind.CODEX_AUTH_JSON) return;
    if (value.byteLength > CODEX_AUTH_JSON_MAX_BYTES) {
      throw new ConnectError(
        "CODEX_AUTH_JSON exceeds 64 KiB",
        Code.InvalidArgument,
      );
    }
    let parsed: unknown;
    try {
      // ignoreBOM keeps a leading UTF-8 byte order mark in the decoded text so
      // JSON.parse rejects it, as the control plane does.
      parsed = JSON.parse(
        new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(
          value,
        ),
      );
    } catch {
      throw new ConnectError(
        "CODEX_AUTH_JSON is not valid UTF-8 JSON",
        Code.InvalidArgument,
      );
    }
    if (
      typeof parsed !== "object" ||
      parsed === null ||
      Array.isArray(parsed)
    ) {
      throw new ConnectError(
        "CODEX_AUTH_JSON must be a JSON object",
        Code.InvalidArgument,
      );
    }
  };
  const requireText = (value: string, field: string) => {
    if (value.trim() === "") {
      throw new ConnectError(`${field} is empty`, Code.InvalidArgument);
    }
  };
  /**
   * Rejects a new prompt whose inbox file would exceed the bridge limit. It
   * runs before the handler changes any state, so a rejected prompt leaves no
   * session, pending input or replay entry. A replay of an accepted
   * `client_message_id` returns the first result and never reaches it.
   */
  const requirePromptFits = (text: string, attachmentPath?: string) => {
    if (
      promptInputBytes(text, now(), attachmentPath) > MAX_BRIDGE_INPUT_BYTES
    ) {
      throw new ConnectError(
        "the prompt is larger than the 1 MiB input limit",
        Code.InvalidArgument,
      );
    }
  };

  const requireMutablePermissions = (record: SessionRecord) => {
    if (record.session.permissionMode === PermissionMode.READ_ONLY) {
      throw new ConnectError(
        "the session is read-only",
        Code.FailedPrecondition,
      );
    }
  };

  const startTurn = (record: SessionRecord): MockTurn => {
    const turn: MockTurn = {};
    record.activeTurn = turn;
    return turn;
  };

  const isOpenTurn = (record: SessionRecord, turn: MockTurn) =>
    isLiveSession(record) &&
    !turn.ended &&
    record.session.state !== SessionState.ENDED;

  /** The option that auto-approval selects: allow once, else allow always. */
  const allowOptionOf = (permission: PermissionRequest) =>
    permission.options.find(
      ({ kind }) => kind === PermissionOptionKind.ALLOW_ONCE,
    ) ??
    permission.options.find(
      ({ kind }) => kind === PermissionOptionKind.ALLOW_ALWAYS,
    );

  /** Runs the agent's answer to a prompt in steps. */
  const runTurn = async (
    record: SessionRecord,
    turn: MockTurn,
    prompt: string,
    inputId = "",
  ) => {
    if (record.activeTurn !== turn || !isOpenTurn(record, turn)) return;
    append(record, {
      case: "userMessageChunk",
      value: { ...text(prompt), promptInputId: inputId },
    });
    append(record, {
      case: "sessionState",
      value: { state: AgentActivity.WORKING },
    });
    setState(record, SessionState.RUNNING);
    await delay(stepMs);
    if (!isOpenTurn(record, turn)) return;
    if (/permission/i.test(prompt)) {
      const toolCallId = `tool-${uuidV7()}`;
      const permissionRequestId = `perm-${uuidV7()}`;
      turn.permission = create(PermissionRequestSchema, {
        permissionRequestId,
        toolCallId,
        options: [
          // A prompt that mentions "without allow" offers only a reject
          // option, like an agent whose request has no allow choice.
          ...(/without allow/i.test(prompt)
            ? []
            : [
                {
                  optionId: "allow",
                  name: "Allow once",
                  kind: PermissionOptionKind.ALLOW_ONCE,
                },
              ]),
          {
            optionId: "reject",
            name: "Reject",
            kind: PermissionOptionKind.REJECT_ONCE,
          },
        ],
      });
      record.permissionTurns.set(permissionRequestId, turn);
      append(record, {
        case: "toolCall",
        value: {
          toolCallId,
          title: "rm -rf build",
          kind: ToolKind.DELETE,
          status: ToolCallStatus.PENDING,
          rawInput: '{"command":"rm -rf build"}',
        },
      });
      append(record, {
        case: "permissionRequest",
        value: turn.permission,
      });
      if (record.session.permissionMode === PermissionMode.READ_ONLY) {
        endTurn(record, turn, StopReason.END_TURN);
        return;
      }
      const autoAllow = allowOptionOf(turn.permission);
      if (
        record.session.permissionMode === PermissionMode.AUTO_APPROVE &&
        autoAllow !== undefined
      ) {
        await finishPermission(record, turn, autoAllow.optionId, true);
      } else {
        append(record, {
          case: "sessionState",
          value: { state: AgentActivity.WAITING_FOR_PERMISSION },
        });
        if (record.activeTurn === turn) {
          setState(record, SessionState.WAITING_FOR_INPUT);
        }
      }
      return;
    }
    append(record, {
      case: "agentMessageChunk",
      value: text(`I read your message: ${prompt}`),
    });
    await finishUnlessHeld(record, turn);
  };

  const endTurn = (
    record: SessionRecord,
    turn: MockTurn,
    stopReason: StopReason,
  ) => {
    if (!isOpenTurn(record, turn)) return;
    turn.ended = true;
    const isCurrent = record.activeTurn === turn;
    if (isCurrent) record.activeTurn = undefined;
    if (turn.permission !== undefined) {
      record.permissionTurns.delete(turn.permission.permissionRequestId);
      append(record, {
        case: "permissionResponse",
        value: {
          permissionRequestId: turn.permission.permissionRequestId,
          outcome: PermissionOutcome.CANCELLED,
        },
      });
    }
    append(record, { case: "turnEnded", value: { stopReason } });
    if (!isCurrent) return;
    // A queued prompt starts at once, so the session never reports idle
    // between the two turns. A held input that starts a turn counts even
    // when held inputs that do not start one (a mode change) sit before it.
    if (
      startNextPrompt(record) ||
      record.pendingInputs.some((input) => input.startsTurn)
    ) {
      return;
    }
    append(record, {
      case: "sessionState",
      value: { state: AgentActivity.IDLE },
    });
    setState(record, SessionState.WAITING_FOR_INPUT);
  };

  /** Starts the oldest queued prompt. Returns false when none can start. */
  const startNextPrompt = (record: SessionRecord): boolean => {
    if (
      record.pendingPrompts.length === 0 ||
      (record.activeTurn !== undefined &&
        !record.activeTurn.replaceableByPrompt)
    ) {
      return false;
    }
    if (!isLiveSession(record) || record.session.state === SessionState.ENDED) {
      record.pendingPrompts.length = 0;
      return false;
    }
    const prompt = record.pendingPrompts.shift()!;
    void runTurn(record, startTurn(record), prompt.text, prompt.inputId);
    return true;
  };

  /**
   * Delivers a prompt. While a turn is active the prompt waits for the end of
   * that turn, which includes a turn that waits for a permission answer or
   * for CancelTurn.
   */
  const deliverPrompt = (
    record: SessionRecord,
    text: string,
    inputId: string,
  ) => {
    append(record, { case: "inputAccepted", value: { inputId } });
    const prompt = { text, inputId };
    record.pendingPrompts.push(prompt);
    if (!startNextPrompt(record) && record.pendingPrompts.at(-1) === prompt) {
      append(record, { case: "promptQueued", value: { inputId } });
    }
  };

  const finishTurn = async (record: SessionRecord, turn: MockTurn) => {
    await delay(stepMs / 2);
    endTurn(record, turn, StopReason.END_TURN);
  };

  /** Ends the turn unless `holdTurns` keeps it running until CancelTurn. */
  const finishUnlessHeld = async (record: SessionRecord, turn: MockTurn) => {
    if (options.holdTurns) return;
    await finishTurn(record, turn);
  };

  const finishPermission = async (
    record: SessionRecord,
    turn: MockTurn,
    optionId: string,
    autoApproved: boolean,
  ) => {
    if (!isOpenTurn(record, turn) || turn.permission === undefined) return;
    const { permissionRequestId, toolCallId } = turn.permission;
    turn.permission = undefined;
    record.permissionTurns.delete(permissionRequestId);
    // An answered turn becomes the active turn again only when no other turn
    // is active. A newer turn that replaced this one keeps the Stop target.
    if (!autoApproved && record.activeTurn === undefined) {
      record.activeTurn = turn;
    }
    append(record, {
      case: "permissionResponse",
      value: {
        permissionRequestId,
        outcome: PermissionOutcome.SELECTED,
        optionId,
        autoApproved,
      },
    });
    append(record, {
      case: "sessionState",
      value: { state: AgentActivity.WORKING },
    });
    if (record.activeTurn === turn) setState(record, SessionState.RUNNING);
    await delay(stepMs / 2);
    if (!isOpenTurn(record, turn)) return;
    const allowed = optionId !== "reject";
    append(record, {
      case: "toolCallUpdate",
      value: {
        toolCallId,
        status: allowed ? ToolCallStatus.COMPLETED : ToolCallStatus.FAILED,
        rawOutput: allowed ? '{"exitCode":0}' : '{"rejected":true}',
      },
    });
    append(record, {
      case: "agentMessageChunk",
      value: text(
        allowed ? "The command finished." : "I did not run the command.",
      ),
    });
    await finishUnlessHeld(record, turn);
  };

  /**
   * Resolves the open permission requests that offer an allow option, as the
   * bridge does when the permission mode changes to AUTO_APPROVE. Allow once
   * wins over allow always. Requests without an allow option and requests
   * with an accepted answer stay as they are.
   */
  const autoApprovePending = (record: SessionRecord) => {
    for (const turn of [...record.permissionTurns.values()]) {
      const allow = turn.permission && allowOptionOf(turn.permission);
      if (allow === undefined || turn.answeredOptionId !== undefined) continue;
      void finishPermission(record, turn, allow.optionId, true);
    }
  };

  /** Ends the input hold and drops inputs that can no longer be delivered. */
  const releaseInputs = (record: SessionRecord) => {
    record.pendingInputs.length = 0;
    record.inputHold = undefined;
  };

  /**
   * Delivers the pending inputs one at a time in acceptance order. The hold
   * stays set until the queue is empty, so an input accepted meanwhile cannot
   * overtake a pending one.
   */
  const drainInputs = async (record: SessionRecord) => {
    while (record.pendingInputs.length > 0) {
      if (
        !isLiveSession(record) ||
        record.session.state === SessionState.ENDED
      ) {
        break;
      }
      await record.pendingInputs.shift()!.run();
    }
    releaseInputs(record);
  };

  /** Resumes a paused session in steps, then runs `then` and pending inputs. */
  const resume = async (record: SessionRecord, then?: () => Promise<void>) => {
    record.inputHold = InputHold.RESUME;
    setState(record, SessionState.RESUMING, {
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    });
    await delay(stepMs);
    if (
      !isLiveSession(record) ||
      record.session.state !== SessionState.RESUMING
    ) {
      releaseInputs(record);
      return;
    }
    setState(record, SessionState.WAITING_FOR_INPUT, { pausedAt: undefined });
    if (then) await then();
    await drainInputs(record);
  };

  const isPaused = (record: SessionRecord) =>
    record.session.state === SessionState.PAUSED ||
    record.session.state === SessionState.PAUSING;

  /**
   * Delivers an accepted input. While the session starts or resumes, the
   * input stays pending and runs after the bridge is ready, behind the inputs
   * accepted before it. An input to a paused session also starts the resume.
   * A pausing session completes its pause first, and the pause timer then
   * starts the resume.
   */
  const submitInput = (
    record: SessionRecord,
    run: () => void | Promise<void>,
    startsTurn = false,
  ) => {
    if (record.inputHold !== undefined) {
      record.pendingInputs.push({ run, startsTurn });
    } else if (isPaused(record)) {
      record.pendingInputs.push({ run, startsTurn });
      if (record.session.state === SessionState.PAUSED) void resume(record);
    } else {
      void run();
    }
  };

  const requireNotEnded = (record: SessionRecord) => {
    if (record.session.state === SessionState.ENDED) {
      throw new ConnectError("the session ended", Code.FailedPrecondition);
    }
  };

  // Like the control plane, a repeated `client_request_id` with an equal
  // request returns the first session and creates nothing, also when `create`
  // would reject the request now. A different request with that ID fails. A
  // rejected creation records nothing.
  const createOnce = (
    organizationId: string,
    clientRequestId: string,
    request: unknown[],
    create: () => SessionRecord,
  ): SessionRecord => {
    orgFor(organizationId);
    if (!UUID_V7.test(clientRequestId)) {
      throw new ConnectError(
        "invalid client_request_id: must be a UUID v7",
        Code.InvalidArgument,
      );
    }
    const key = `${organizationId}/${clientRequestId.toLowerCase()}`;
    const fingerprint = JSON.stringify(request);
    const previous = creations.get(key);
    // A deleted session releases its ID, as the control plane deletes the row.
    const first = previous && sessions.get(previous.sessionId);
    if (first !== undefined) {
      if (previous?.request !== fingerprint) {
        throw new ConnectError(
          "invalid client_request_id: it was used for a different request",
          Code.InvalidArgument,
        );
      }
      return first;
    }
    const record = create();
    creations.set(key, {
      request: fingerprint,
      sessionId: record.session.sessionId,
    });
    return record;
  };

  const createSessionRecord = (
    organizationId: string,
    init: {
      vendor: AgentVendor;
      runnerProfileId: string;
      label: string;
      firstMessage: string;
      permissionMode: PermissionMode;
      previousSessionId?: string;
      modeId?: string;
      configOptions?: ConfigOptionSelection[];
    },
  ) => {
    const org = orgFor(organizationId);
    const profile = profilesOf(org).find(
      (p) => p.runnerProfileId === init.runnerProfileId,
    );
    if (profile === undefined || !profile.allowed || !profile.selectable) {
      throw new ConnectError(
        "the runner profile is not allowed for SandCrew sessions",
        Code.InvalidArgument,
      );
    }
    // Like the control plane, reject a vendor that SandCrew does not support
    // (unspecified or a value outside the enum) before the credential lookup,
    // so that it never ends in the "add a vendor credential" failure and never
    // creates a session. The unspecified vendor has an empty kind list.
    if ((VENDOR_CREDENTIAL_KINDS[init.vendor]?.length ?? 0) === 0) {
      throw new ConnectError(
        "vendor is unspecified or unknown",
        Code.InvalidArgument,
      );
    }
    const hasCredential = credentials.some(
      (c) =>
        credentialOrg.get(c.vendorCredentialId) === organizationId &&
        c.vendor === init.vendor &&
        allowsCredentialKind(c) &&
        (c.scope === CredentialScope.ORGANIZATION ||
          c.ownerUserId === MOCK_USER),
    );
    if (!hasCredential) {
      throw new ConnectError(
        "Add a vendor credential for this agent in your settings.",
        Code.FailedPrecondition,
      );
    }
    const open = [...sessions.values()].filter(
      (r) =>
        r.session.organizationId === organizationId &&
        r.session.ownerUserId === MOCK_USER &&
        r.session.state !== SessionState.ENDED,
    ).length;
    if (org.sessionLimit !== undefined && open >= org.sessionLimit) {
      throw new ConnectError(SESSION_LIMIT_MESSAGE, Code.ResourceExhausted);
    }
    const record = addSession({
      sessionId: uuidV7(),
      organizationId,
      ownerUserId: MOCK_USER,
      label: init.label,
      vendor: init.vendor,
      runnerProfileId: init.runnerProfileId,
      guestOs: profile.guestOs,
      state: SessionState.QUEUED,
      permissionMode: init.permissionMode,
      createdAt: timestampFromMs(now()),
      startedAt: undefined,
      previousSessionId: init.previousSessionId ?? "",
    });
    record.inputHold = InputHold.STARTUP;
    publishSession(record);
    void (async () => {
      await delay(stepMs);
      if (!isLiveSession(record)) return;
      setState(record, SessionState.STARTING, {
        startedAt: timestampFromMs(now()),
      });
      await delay(stepMs);
      if (!isLiveSession(record)) return;
      append(record, hello(init.vendor, profile.guestOs));
      const { availableModes, configOptions } = mockAgentOptions(init.vendor);
      const rejectOption = (message: string) => {
        append(record, {
          case: "bridgeError",
          value: { kind: BridgeErrorKind.OPTION_REJECTED, message },
        });
      };
      let currentModeId = availableModes[0]?.modeId ?? "";
      if (init.permissionMode === PermissionMode.READ_ONLY) {
        currentModeId =
          init.vendor === AgentVendor.CLAUDE_CODE ? "plan" : "read-only";
      }
      if (init.modeId) {
        if (availableModes.some((mode) => mode.modeId === init.modeId)) {
          currentModeId = init.modeId;
        } else {
          rejectOption(`The agent rejected the mode ${init.modeId}.`);
        }
      }
      for (const { configOptionId, valueId } of init.configOptions ?? []) {
        const option = configOptions.find(
          (option) => option.configOptionId === configOptionId,
        );
        if (option?.values.some((value) => value.valueId === valueId)) {
          option.currentValueId = valueId;
        } else {
          rejectOption(
            `The agent rejected the value ${valueId} for the option ${configOptionId}.`,
          );
        }
      }
      append(record, {
        case: "modeChanged",
        value: {
          currentModeId,
          availableModes,
          permissionMode: record.session.permissionMode,
        },
      });
      if (configOptions.length > 0) {
        append(record, {
          case: "configOptions",
          value: { options: configOptions },
        });
      }
      record.session = {
        ...record.session,
        agent: create(AgentInfoSchema, {
          agentVersion: "2.1.0",
          currentModeId,
          availableModes,
          configOptions,
        }),
      };
      // Inputs accepted before hello run after the first prompt. Without
      // any, a message sent during the first turn runs at once.
      const queued = record.pendingInputs.length > 0;
      if (!queued) record.inputHold = undefined;
      await runTurn(record, startTurn(record), init.firstMessage);
      if (queued) await drainInputs(record);
    })();
    return record;
  };

  /**
   * An async queue for a server stream: listeners push into it, and the
   * handler yields until the client aborts, the stream is closed or the
   * rotation bound passes. The rotation deadline starts when the queue is
   * created, so it covers the replay and the catch-up marker before `drain`
   * as well as the live part; the handler checks `isRotated` between frames
   * and calls `release` when it ends. After the deadline `push` drops new
   * items, and the items that were already queued still drain in order, so a
   * busy producer cannot keep an old stream open. After `keepaliveMs` without output it yields a
   * keepalive. Queued items keep their order and are delivered before the
   * stream rotates. `close` ends the stream with a NotFound error at once and
   * drops anything still queued.
   */
  function streamQueue<T>(signal: AbortSignal, keepalive: () => T) {
    const keepaliveMs = options.watchKeepaliveMs ?? 20_000;
    const rotationMs = options.watchRotationMs ?? 13 * 60_000;
    const items: T[] = [];
    let wake: (() => void) | undefined;
    let closed = false;
    let rotated = false;
    // Fixture waits that run before `drain` (see `waitSignal`).
    let waits: AbortController | undefined;
    const endWaits = () => waits?.abort();
    const rotation = setTimeout(() => {
      rotated = true;
      endWaits();
      wake?.();
    }, rotationMs);
    const push = (item: T) => {
      if (rotated) return;
      items.push(item);
      wake?.();
    };
    const close = () => {
      closed = true;
      items.length = 0;
      wake?.();
    };
    async function* drain(): AsyncGenerator<T> {
      try {
        while (!signal.aborted && !closed) {
          if (items.length > 0) {
            yield items.shift()!;
            continue;
          }
          if (rotated) return;
          let quiet = false;
          await new Promise<void>((resolve) => {
            const idle = setTimeout(() => {
              quiet = true;
              resume();
            }, keepaliveMs);
            const resume = () => {
              wake = undefined;
              clearTimeout(idle);
              signal.removeEventListener("abort", resume);
              resolve();
            };
            wake = resume;
            signal.addEventListener("abort", resume, { once: true });
          });
          if (quiet && items.length === 0 && !rotated && !closed) {
            if (signal.aborted) return;
            yield keepalive();
          }
        }
        if (closed && !signal.aborted) {
          throw new ConnectError("session not found", Code.NotFound);
        }
      } finally {
        clearTimeout(rotation);
      }
    }
    return {
      push,
      close,
      drain,
      /** True once the rotation deadline has passed. */
      isRotated: () => rotated,
      /**
       * A signal that aborts when the client aborts or the rotation deadline
       * passes, for fixture waits that run before `drain`. Its client-abort
       * link is added on first use and removed by `release`.
       */
      waitSignal: () => {
        if (waits === undefined) {
          waits = new AbortController();
          if (signal.aborted || rotated) waits.abort();
          else signal.addEventListener("abort", endWaits, { once: true });
        }
        return waits.signal;
      },
      /**
       * Clears the rotation timer and the wait link on every exit, including
       * a replay exit.
       */
      release: () => {
        clearTimeout(rotation);
        signal.removeEventListener("abort", endWaits);
      },
      /** Throws the deleted-session result once the stream was closed. */
      assertOpen: () => {
        if (closed) throw new ConnectError("session not found", Code.NotFound);
      },
    };
  }

  /**
   * Rejects a negative `page_size` before any slicing, as the production API
   * does. Zero keeps its "use the default" meaning.
   */
  function requirePageSize(pageSize: number) {
    if (pageSize < 0) {
      throw new ConnectError("page_size is negative", Code.InvalidArgument);
    }
  }

  function listPage<T>(
    rows: readonly T[],
    req: { pageSize: number; pageToken: string },
  ) {
    requirePageSize(req.pageSize);
    const pageSize = Math.min(
      req.pageSize || 50,
      options.singleRowListPages ? 1 : 200,
    );
    const start = req.pageToken === "" ? 0 : Number(req.pageToken);
    const end = start + pageSize;
    return {
      rows: rows.slice(start, end),
      nextPageToken: end < rows.length ? String(end) : "",
    };
  }

  interface SessionListKey {
    seconds: bigint;
    nanos: number;
    listOrder: number;
  }

  /** Orders sessions newest first; equal creation times keep creation order. */
  function compareSessionListKeys(a: SessionListKey, b: SessionListKey) {
    if (a.seconds !== b.seconds) return a.seconds > b.seconds ? -1 : 1;
    return b.nanos - a.nanos || a.listOrder - b.listOrder;
  }

  /** Reads a continuation token; `undefined` means the token is malformed. */
  function parseSessionPageToken(token: string): SessionListKey | undefined {
    const match = /^(-?\d+):(\d+):(\d+)$/.exec(token);
    if (match === null) return undefined;
    return {
      seconds: BigInt(match[1]!),
      nanos: Number(match[2]),
      listOrder: Number(match[3]),
    };
  }

  /**
   * Pages the session list with a keyset continuation. The token names the
   * last returned row by `createdAt` and creation order instead of an array
   * offset, so deleting or adding sessions between page requests neither skips
   * nor repeats a remaining session, even when the token's own row is gone.
   */
  function listSessionPage(
    rows: readonly SessionRecord[],
    req: { pageSize: number; pageToken: string },
  ) {
    requirePageSize(req.pageSize);
    const pageSize = Math.min(
      req.pageSize || 50,
      options.singleRowListPages ? 1 : 200,
    );
    const keyOf = (r: SessionRecord): SessionListKey => ({
      seconds: r.session.createdAt?.seconds ?? 0n,
      nanos: r.session.createdAt?.nanos ?? 0,
      listOrder: r.listOrder,
    });
    const ordered = [...rows].sort((a, b) =>
      compareSessionListKeys(keyOf(a), keyOf(b)),
    );
    let remaining = ordered;
    if (req.pageToken !== "") {
      const after = parseSessionPageToken(req.pageToken);
      // A malformed token yields an empty page, as the offset parser did.
      remaining =
        after === undefined
          ? []
          : ordered.filter((r) => compareSessionListKeys(keyOf(r), after) > 0);
    }
    const page = remaining.slice(0, pageSize);
    const last = page.at(-1);
    const key = last === undefined ? undefined : keyOf(last);
    return {
      rows: page,
      nextPageToken:
        key !== undefined && remaining.length > page.length
          ? `${key.seconds}:${key.nanos}:${key.listOrder}`
          : "",
    };
  }

  // ---- RPC handlers -------------------------------------------------------

  return createRouterTransport((router) => {
    router.service(OrganizationService, {
      async listOrganizations(req) {
        await respond();
        const errorCode = options.failOrganizations?.();
        if (errorCode !== undefined) {
          throw new ConnectError("organizations failed", errorCode);
        }
        const all = [...orgs.values()].map((o) => o.organization);
        if (options.repeatOrganizationsToken?.()) {
          return { organizations: all.slice(0, 1), nextPageToken: "repeat" };
        }
        const { rows: organizations, nextPageToken } = listPage(all, req);
        return { organizations, nextPageToken };
      },
      async getOrganizationSettings(req) {
        await respond();
        const org = orgFor(req.organizationId);
        const allowed = options.adminAllowedRunnerProfile?.();
        if (
          allowed !== undefined &&
          allowed !== null &&
          allowed !== adminAllowedApplied &&
          !org.settings.allowedRunnerProfileIds.includes(allowed)
        ) {
          adminAllowedApplied = allowed;
          org.settings = create(OrganizationSettingsSchema, {
            ...org.settings,
            allowedRunnerProfileIds: [
              ...org.settings.allowedRunnerProfileIds,
              allowed,
            ],
            // One millisecond after the last update: a browser test that
            // fakes the clock must not date the change in the future.
            updateTime: timestampFromMs(
              Number(org.settings.updateTime?.seconds ?? 0n) * 1000 +
                (org.settings.updateTime?.nanos ?? 0) / 1e6 +
                1,
            ),
          });
        }
        return { settings: org.settings };
      },
      async updateOrganizationSettings(req) {
        await respond();
        const org = orgFor(req.organizationId);
        requireManager(org);
        const paths = req.updateMask?.paths ?? [];
        const next = create(OrganizationSettingsSchema, org.settings);
        for (const path of paths) {
          switch (path) {
            case "allowed_runner_profile_ids": {
              const ids = req.settings?.allowedRunnerProfileIds ?? [];
              const profiles = profilesOf(org);
              for (const id of ids) {
                const p = profiles.find((x) => x.runnerProfileId === id);
                const keptMissing =
                  p === undefined &&
                  org.settings.allowedRunnerProfileIds.includes(id);
                if (!keptMissing && (p === undefined || !p.selectable)) {
                  throw new ConnectError(
                    `runner profile ${id} is not selectable`,
                    Code.InvalidArgument,
                  );
                }
              }
              next.allowedRunnerProfileIds = [...ids];
              break;
            }
            case "pause_delay": {
              const d = req.settings?.pauseDelay;
              const ms =
                d === undefined ? 10 * MINUTE_MS : Number(d.seconds) * 1000;
              if (
                ms < MINUTE_MS ||
                ms > 24 * 3600_000 ||
                (d?.nanos ?? 0) !== 0
              ) {
                throw new ConnectError(
                  "pause_delay must be 1 minute to 24 hours in whole seconds",
                  Code.InvalidArgument,
                );
              }
              next.pauseDelay = durationFromMs(ms);
              break;
            }
            case "paused_session_retention": {
              const r = req.settings?.pausedSessionRetention?.retention;
              if (r === undefined || r.case === undefined) {
                next.pausedSessionRetention = {
                  $typeName: "delino.sandcrew.v1.PausedSessionRetention",
                  retention: {
                    case: "duration",
                    value: durationFromMs(30 * DAY_MS),
                  },
                };
              } else if (r.case === "unlimited") {
                next.pausedSessionRetention = {
                  $typeName: "delino.sandcrew.v1.PausedSessionRetention",
                  retention: { case: "unlimited", value: true },
                };
              } else {
                const days = Number(r.value.seconds) / 86_400;
                if (
                  r.value.nanos !== 0 ||
                  !Number.isInteger(days) ||
                  days < 1 ||
                  days > 365
                ) {
                  throw new ConnectError(
                    "paused_session_retention must be 1 to 365 whole days",
                    Code.InvalidArgument,
                  );
                }
                next.pausedSessionRetention = {
                  $typeName: "delino.sandcrew.v1.PausedSessionRetention",
                  retention: {
                    case: "duration",
                    value: durationFromMs(days * DAY_MS),
                  },
                };
              }
              break;
            }
            default:
              throw new ConnectError(
                `unknown path ${path}`,
                Code.InvalidArgument,
              );
          }
        }
        next.updateTime = timestampFromMs(now());
        org.settings = next;

        const retention = next.pausedSessionRetention?.retention;
        if (
          paths.includes("paused_session_retention") &&
          retention?.case === "duration"
        ) {
          for (const record of sessions.values()) {
            const { organizationId, state, pausedAt, scheduledDeletionTime } =
              record.session;
            if (
              organizationId !== req.organizationId ||
              state !== SessionState.PAUSED ||
              pausedAt === undefined
            ) {
              continue;
            }

            const deadline = {
              ...pausedAt,
              seconds: pausedAt.seconds + retention.value.seconds,
            };
            // Keep an earlier deadline that the console may already have shown.
            if (
              scheduledDeletionTime === undefined ||
              compareTimestamps(deadline, scheduledDeletionTime) < 0
            ) {
              setState(record, state, { scheduledDeletionTime: deadline });
            }
          }
        }
        return { settings: next };
      },
      async listRunnerProfiles(req) {
        await respond();
        const { rows: profiles, nextPageToken } = listPage(
          profilesOf(orgFor(req.organizationId)),
          req,
        );
        return { profiles, nextPageToken };
      },
    });

    router.service(CredentialService, {
      async setVendorCredential(req) {
        await respond();
        const org = orgFor(req.organizationId);
        // Only USER and ORGANIZATION name a stored credential scope; any other
        // value would save a row that no list filter returns.
        if (
          req.scope !== CredentialScope.USER &&
          req.scope !== CredentialScope.ORGANIZATION
        ) {
          throw new ConnectError(
            "scope is unspecified or unknown",
            Code.InvalidArgument,
          );
        }
        if (req.scope === CredentialScope.ORGANIZATION) requireManager(org);
        if (!allowsCredentialKind(req)) {
          throw new ConnectError(
            "Codex auth.json can only be saved as a personal credential.",
            Code.InvalidArgument,
          );
        }
        if (req.value.byteLength === 0) {
          throw new ConnectError("value is empty", Code.InvalidArgument);
        }
        // Validate before the replace below so a rejected request keeps the
        // saved row (`servers-sandcrew-api-foundation.md#credentials-and-secrets`).
        validateVendorCredential(req.vendor, req.kind, req.value);
        const ownerUserId = req.scope === CredentialScope.USER ? MOCK_USER : "";
        const index = credentials.findIndex(
          (c) =>
            credentialOrg.get(c.vendorCredentialId) === req.organizationId &&
            c.scope === req.scope &&
            c.vendor === req.vendor &&
            c.ownerUserId === ownerUserId,
        );
        if (index !== -1) removeCredentialAt(index);
        const credential = addCredential(
          req.organizationId,
          req.scope,
          req.vendor,
          req.kind,
          ownerUserId,
        );
        credential.createdAt = timestampFromMs(now());
        credential.valueSetAt = timestampFromMs(now());
        return { credential };
      },
      async listVendorCredentials(req) {
        await respond();
        orgFor(req.organizationId);
        const { rows: visibleCredentials, nextPageToken } = listPage(
          credentials.filter(
            (c) =>
              credentialOrg.get(c.vendorCredentialId) === req.organizationId &&
              (c.scope === CredentialScope.ORGANIZATION ||
                c.ownerUserId === MOCK_USER),
          ),
          req,
        );
        return { credentials: visibleCredentials, nextPageToken };
      },
      async deleteVendorCredential(req) {
        await respond();
        const org = orgFor(req.organizationId);
        const index = credentials.findIndex(
          (c) =>
            c.vendorCredentialId === req.vendorCredentialId &&
            credentialOrg.get(c.vendorCredentialId) === req.organizationId,
        );
        const credential = credentials[index];
        if (
          credential === undefined ||
          (credential.scope === CredentialScope.USER &&
            credential.ownerUserId !== MOCK_USER)
        ) {
          throw new ConnectError("credential not found", Code.NotFound);
        }
        if (credential.scope === CredentialScope.ORGANIZATION)
          requireManager(org);
        removeCredentialAt(index);
        return {};
      },
      async setSessionSecret(req) {
        await respond();
        orgFor(req.organizationId);
        if (SessionSecretWriteMode[req.writeMode] === undefined) {
          throw new ConnectError(
            "write_mode must be a defined value",
            Code.InvalidArgument,
          );
        }
        if (secretNameError(req.name) !== undefined) {
          throw new ConnectError(
            "the secret name is not valid",
            Code.InvalidArgument,
          );
        }
        // A NUL cannot be part of an environment value, so the bridge exec
        // could not pass it on. Reject it before any row changes.
        if (req.value.includes("\u0000")) {
          throw new ConnectError(
            "the secret value must not contain a NUL character",
            Code.InvalidArgument,
          );
        }
        // The value itself is never kept: only its encoded size, which
        // CreateSession needs for the combined environment limit.
        const valueBytes = utf8.encode(req.value).byteLength;
        if (valueBytes > SESSION_SECRET_LIMITS.maxValueBytes) {
          throw new ConnectError(
            "the secret value is longer than 32 KiB",
            Code.InvalidArgument,
          );
        }
        const encodedBytes = utf8.encode(req.name).byteLength + valueBytes;
        const existing = secrets.find(
          (s) =>
            s.organizationId === req.organizationId &&
            s.userId === MOCK_USER &&
            s.secret.name === req.name,
        );
        if (existing && req.writeMode === SessionSecretWriteMode.CREATE) {
          throw new ConnectError(
            "a session secret with this name already exists",
            Code.AlreadyExists,
          );
        }
        if (
          !existing &&
          availableSecretRows(req.organizationId).length >=
            SESSION_SECRET_LIMITS.maxCount
        ) {
          throw new ConnectError(
            "you have reached the limit of 100 session secrets",
            Code.ResourceExhausted,
          );
        }
        if (existing) {
          existing.encodedBytes = encodedBytes;
          existing.secret = create(SessionSecretSchema, {
            ...existing.secret,
            valueSetAt: timestampFromMs(now()),
          });
          return { secret: existing.secret };
        }
        const secret = create(SessionSecretSchema, {
          sessionSecretId: uuidV7(),
          name: req.name,
          createdAt: timestampFromMs(now()),
          valueSetAt: timestampFromMs(now()),
        });
        secrets.push({
          organizationId: req.organizationId,
          userId: MOCK_USER,
          secret,
          encodedBytes,
        });
        return { secret };
      },
      async listSessionSecrets(req) {
        await respond();
        orgFor(req.organizationId);
        const { rows: secrets, nextPageToken } = listPage(
          availableSecrets(req.organizationId),
          req,
        );
        return { secrets, nextPageToken };
      },
      async deleteSessionSecret(req) {
        await respond();
        orgFor(req.organizationId);
        const index = secrets.findIndex(
          (s) =>
            s.organizationId === req.organizationId &&
            s.userId === MOCK_USER &&
            s.secret.sessionSecretId === req.sessionSecretId,
        );
        if (index === -1)
          throw new ConnectError("secret not found", Code.NotFound);
        secrets.splice(index, 1);
        return {};
      },
    });

    router.service(SessionService, {
      async createSession(req) {
        await respond();
        requireText(req.firstMessage, "first_message");
        if ([...req.label].length > 100) {
          throw new ConnectError(
            "label is longer than 100 characters",
            Code.InvalidArgument,
          );
        }
        // Count each selected secret once, as the control plane does.
        const selectedIds = new Set(req.sessionSecretIds);
        const permissionMode =
          req.permissionMode === PermissionMode.UNSPECIFIED
            ? PermissionMode.AUTO_APPROVE
            : req.permissionMode;
        if (
          PermissionMode[permissionMode] === undefined ||
          (permissionMode === PermissionMode.READ_ONLY &&
            (selectedIds.size > 0 ||
              req.modeId ||
              req.configOptions.length > 0))
        ) {
          throw new ConnectError(
            "invalid permission mode or overrides",
            Code.InvalidArgument,
          );
        }
        const request = [
          req.vendor,
          req.runnerProfileId,
          req.label,
          req.firstMessage,
          [...selectedIds].sort(),
          permissionMode,
          req.modeId,
          req.configOptions.map((o) => [o.configOptionId, o.valueId]),
        ];
        const record = createOnce(
          req.organizationId,
          req.clientRequestId,
          request,
          () => {
            const secretIds = new Set(
              availableSecrets(req.organizationId).map(
                (secret) => secret.sessionSecretId,
              ),
            );
            if (req.sessionSecretIds.some((id) => !secretIds.has(id))) {
              throw new ConnectError("secret not found", Code.NotFound);
            }
            const environmentBytes = availableSecretRows(req.organizationId)
              .filter((row) => selectedIds.has(row.secret.sessionSecretId))
              .reduce((sum, row) => sum + row.encodedBytes, 0);
            if (environmentBytes > SESSION_SECRET_LIMITS.maxEnvironmentBytes) {
              throw new ConnectError(
                "the selected secrets are larger than 192 KiB together",
                Code.InvalidArgument,
              );
            }
            requirePromptFits(req.firstMessage);
            return createSessionRecord(req.organizationId, {
              vendor: req.vendor,
              permissionMode,
              runnerProfileId: req.runnerProfileId,
              label: req.label,
              firstMessage: req.firstMessage,
              modeId: req.modeId,
              configOptions: req.configOptions,
            });
          },
        );
        return { session: record.session };
      },
      async restartSessionFromTranscript(req) {
        await respond();
        requireText(req.firstMessage, "first_message");
        const record = createOnce(
          req.organizationId,
          req.clientRequestId,
          [req.sessionId, req.firstMessage],
          () => {
            const previous = ownSession(req.organizationId, req.sessionId);
            if (previous.session.state !== SessionState.ENDED) {
              throw new ConnectError(
                "the session has not ended",
                Code.FailedPrecondition,
              );
            }
            requirePromptFits(
              restartPromptText(req.firstMessage),
              PREVIOUS_TRANSCRIPT_PATH,
            );
            return createSessionRecord(req.organizationId, {
              vendor: previous.session.vendor,
              permissionMode: previous.initialPermissionMode,
              runnerProfileId: previous.session.runnerProfileId,
              label: previous.session.label,
              firstMessage: req.firstMessage,
              previousSessionId: previous.session.sessionId,
            });
          },
        );
        return { session: record.session };
      },
      async getSession(req, { signal }) {
        await respond();
        orgFor(req.organizationId);
        const record = sessions.get(req.sessionId);
        if (
          record === undefined ||
          record.session.organizationId !== req.organizationId
        ) {
          throw new ConnectError("session not found", Code.NotFound);
        }
        const session = visibleSession(record.session);
        if (
          !usedSessionRefreshFixture &&
          options.sessionRefreshFixture?.() === SessionRefreshFixture.Chat &&
          req.sessionId === MOCK_IDS.activeSession &&
          transcriptListeners.has(req.sessionId)
        ) {
          usedSessionRefreshFixture = true;
          const release = waitForSnapshotRelease(HeldSnapshot.Session, signal);
          setState(record, SessionState.ENDED, {
            endReason: SessionEndReason.AGENT_EXITED,
            endedAt: timestampFromMs(now()),
          });
          await release;
          return { session: { ...session, state: SessionState.RUNNING } };
        }
        return { session };
      },
      async listSessions(req, { signal }) {
        await respond();
        orgFor(req.organizationId);
        if (failSessionList) {
          failSessionList = false;
          throw new ConnectError("sessions are unavailable", Code.Unavailable);
        }
        // Generated enums are numeric, so an undefined number is a wire value
        // this API version does not know and must not silently match nothing.
        if (req.vendors.some((v) => AgentVendor[v] === undefined)) {
          throw new ConnectError(
            "vendors contains an unknown value",
            Code.InvalidArgument,
          );
        }
        if (req.states.some((v) => SessionState[v] === undefined)) {
          throw new ConnectError(
            "states contains an unknown value",
            Code.InvalidArgument,
          );
        }
        if (
          !addedPausedRetentionExpiredSession &&
          req.organizationId === MOCK_IDS.acme &&
          options.pausedRetentionExpiredSession?.()
        ) {
          addedPausedRetentionExpiredSession = true;
          const endedMs = now() - 2 * DAY_MS - 2 * 3600_000;
          addSession(
            {
              sessionId: MOCK_IDS.retentionExpiredSession,
              organizationId: MOCK_IDS.acme,
              ownerUserId: MOCK_OTHER_USER,
              label: "Prune the preview environments",
              vendor: AgentVendor.CLAUDE_CODE,
              runnerProfileId: MOCK_IDS.linuxProfile,
              state: SessionState.ENDED,
              endReason: SessionEndReason.PAUSED_RETENTION_EXPIRED,
              createdAt: timestampFromMs(endedMs - 2 * 3600_000),
              startedAt: timestampFromMs(endedMs - 2 * 3600_000 + MINUTE_MS),
              endedAt: timestampFromMs(endedMs),
            },
            [
              hello(AgentVendor.CLAUDE_CODE, GuestOs.LINUX),
              {
                case: "userMessageChunk",
                value: text("Prune the preview environments."),
              },
              {
                case: "turnEnded",
                value: { stopReason: StopReason.END_TURN },
              },
              { case: "sessionState", value: { state: AgentActivity.IDLE } },
            ],
          );
        }
        const emptyMine = options.emptyMineSessions?.() === true;
        const list = [...sessions.values()]
          .filter((r) => r.session.organizationId === req.organizationId)
          .filter(({ session: s }) =>
            req.owner.case === "ownedByCaller"
              ? !emptyMine && s.ownerUserId === MOCK_USER
              : req.owner.case === "ownerUserId"
                ? s.ownerUserId === req.owner.value
                : true,
          )
          .filter(
            ({ session: s }) =>
              req.vendors.length === 0 || req.vendors.includes(s.vendor),
          )
          .filter(
            ({ session: s }) =>
              req.states.length === 0 || req.states.includes(s.state),
          );
        const { rows, nextPageToken } = listSessionPage(list, req);
        let snapshot = rows.map((r) => visibleSession(r.session));
        const fixture = options.sessionRefreshFixture?.();
        if (
          !usedSessionRefreshFixture &&
          fixture === SessionRefreshFixture.CreationDuringFirstList &&
          req.organizationId === MOCK_IDS.acme
        ) {
          if (sessionListeners.size === 0) {
            captureListSnapshot();
            // The first keepalive cancels this request and starts another.
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          } else {
            usedSessionRefreshFixture = true;
            publishSession(
              addSession({
                sessionId: uuidV7(),
                organizationId: req.organizationId,
                ownerUserId: MOCK_USER,
                label: "Created during the first fetch",
                vendor: AgentVendor.CLAUDE_CODE,
                state: SessionState.QUEUED,
                createdAt: timestampFromMs(now()),
                startedAt: undefined,
              }),
            );
            // Deliver the watch event before returning this earlier snapshot.
            await delay(0);
          }
        }
        if (
          !usedSessionRefreshFixture &&
          req.organizationId === MOCK_IDS.acme &&
          (fixture === SessionRefreshFixture.SnapshotFirst ||
            fixture === SessionRefreshFixture.WatchFirst)
        ) {
          // Both waits end when this request is canceled, so a canceled list
          // does not stay pending until the fixture event arrives.
          const release =
            fixture === SessionRefreshFixture.WatchFirst
              ? waitForSnapshotRelease(HeldSnapshot.SessionList, signal)
              : waitUnlessAborted(deletedBeforeRegistration, signal);
          captureListSnapshot();
          await release;
        }
        if (
          !usedSessionRefreshFixture &&
          (fixture === SessionRefreshFixture.List ||
            fixture === SessionRefreshFixture.QuietList) &&
          req.organizationId === MOCK_IDS.acme &&
          sessionListeners.size > 0
        ) {
          usedSessionRefreshFixture = true;
          if (fixture === SessionRefreshFixture.List) {
            const release = waitForSnapshotRelease(
              HeldSnapshot.SessionList,
              signal,
            );
            removeSession(
              ownSession(req.organizationId, MOCK_IDS.activeSession),
            );
            await release;
          }
          // This change is visible only in the snapshot.
          const paused = ownSession(req.organizationId, MOCK_IDS.pausedSession);
          paused.session = {
            ...paused.session,
            label: "Updated while offline",
          };
          snapshot = snapshot.map((session) =>
            session.sessionId === paused.session.sessionId
              ? visibleSession(paused.session)
              : session,
          );
        }
        return { sessions: snapshot, nextPageToken };
      },
      async deleteSession(req) {
        await respond();
        removeSession(ownSession(req.organizationId, req.sessionId));
        return {};
      },
      async sendMessage(req) {
        await respond();
        const failure = options.failSendMessage?.();
        if (failure !== undefined) {
          throw new ConnectError(
            "The session cannot be resumed right now. Try again in a moment.",
            failure,
          );
        }
        const response = acceptInput(req, (record, inputId) => {
          requireText(req.text, "text");
          requireNotEnded(record);
          requirePromptFits(req.text);
          // The turn starts at delivery, so a turn that runs later does not
          // replace the active turn of one that is still waiting.
          submitInput(
            record,
            () => deliverPrompt(record, req.text, inputId),
            true,
          );
        });
        if (options.dropSendMessageResponse?.()) {
          throw new ConnectError("send response was lost", Code.Unavailable);
        }
        return response;
      },
      async resumeSession(req, { signal }) {
        await respond();
        const record = ownSession(req.organizationId, req.sessionId);
        if (record.session.state !== SessionState.PAUSED) {
          throw new ConnectError(
            "the session is not paused",
            Code.FailedPrecondition,
          );
        }
        if (
          options.chatActionFixture?.() === ChatActionFixture.HoldResume &&
          req.sessionId === MOCK_IDS.pausedSession
        ) {
          await waitUnlessAborted(pausedSessionWatched, signal);
          // A canceled resume must not start the session or change its state.
          if (signal.aborted) {
            throw new ConnectError("the request was canceled", Code.Canceled);
          }
          const release = waitForActionRelease(signal);
          void resume(record, async () => {
            startTurn(record);
            append(record, {
              case: "sessionState",
              value: { state: AgentActivity.WORKING },
            });
            setState(record, SessionState.RUNNING);
          });
          const session = record.session;
          await release;
          return { session };
        }
        void resume(record);
        return { session: record.session };
      },
      async answerPermission(req, { signal }) {
        await respond();
        ownSession(req.organizationId, req.sessionId);
        const fixture = options.chatActionFixture?.();
        if (fixture === ChatActionFixture.HoldPermissionDenied) {
          await waitForActionRelease(signal);
          throw new ConnectError("permission denied", Code.PermissionDenied);
        }
        if (fixture === ChatActionFixture.PermissionExpired) {
          throw new ConnectError("expired", Code.Unauthenticated);
        }
        const response = acceptInput(req, (accepting) => {
          requireNotEnded(accepting);
          requireMutablePermissions(accepting);
          const turn = accepting.permissionTurns.get(req.permissionRequestId);
          // A request that is settled or already holds an accepted answer
          // under another client message ID is not pending. A replay of the
          // accepted ID never reaches this check: acceptInput returns the
          // first result.
          if (
            turn?.permission === undefined ||
            turn.answeredOptionId !== undefined
          ) {
            throw new ConnectError(
              "the permission request is not pending",
              Code.FailedPrecondition,
            );
          }
          if (
            !turn.permission.options.some(
              ({ optionId }) => optionId === req.optionId,
            )
          ) {
            throw new ConnectError(
              "the option was not offered for this permission request",
              Code.InvalidArgument,
            );
          }
          turn.answeredOptionId = req.optionId;
          submitInput(accepting, () =>
            finishPermission(accepting, turn, req.optionId, false),
          );
        });
        return fixture === ChatActionFixture.PermissionWithoutSession
          ? {}
          : response;
      },
      async cancelTurn(req) {
        await respond();
        return acceptInput(req, (record, inputId) => {
          requireNotEnded(record);
          if (isPaused(record)) {
            throw new ConnectError(
              "the session is paused",
              Code.FailedPrecondition,
            );
          }
          // Evaluate the active turn at delivery: a cancel accepted before
          // the agent is ready or during resume runs after the inputs before
          // it, like a mode change. acceptInput short-circuits a replayed
          // clientMessageId, so this runs once per fresh request.
          const cancel = () => {
            const turn = record.activeTurn;
            if (turn !== undefined) {
              // Like the bridge, CancelTurn drops the prompts that wait
              // behind the turn, so none of them starts when the turn ends.
              // Inputs still pending stay queued.
              append(record, {
                case: "inputAccepted",
                value: {
                  inputId,
                  droppedQueuedPrompts: record.pendingPrompts.length > 0,
                },
              });
              record.pendingPrompts.length = 0;
              endTurn(record, turn, StopReason.CANCELLED);
              return;
            }
            append(record, {
              case: "inputRejected",
              value: {
                inputId,
                reason: InputRejectionReason.NO_ACTIVE_TURN,
              },
            });
          };
          // A message accepted before ready keeps the startup hold until the
          // first turn ends. A cancel accepted while that turn runs must not
          // wait behind such a message: it ends the turn now and, like the
          // bridge, drops the pending prompts.
          if (
            record.inputHold === InputHold.STARTUP &&
            record.activeTurn !== undefined
          ) {
            record.pendingInputs = record.pendingInputs.filter(
              (input) => !input.startsTurn,
            );
            cancel();
          } else {
            submitInput(record, cancel);
          }
        });
      },
      async setSessionMode(req, { signal }) {
        await respond();
        const reply = acceptInput(req, (record) => {
          requireNotEnded(record);
          requireMutablePermissions(record);
          if (isPaused(record)) {
            throw new ConnectError(
              "the session is paused",
              Code.FailedPrecondition,
            );
          }
          // Before startup attaches the agent, validate against the catalog
          // that the hello event will publish.
          const modeCatalog =
            record.session.agent ?? mockAgentOptions(record.session.vendor);
          if (
            req.mode.case === "modeId" &&
            !modeCatalog.availableModes.some((m) => m.modeId === req.mode.value)
          ) {
            throw new ConnectError("unknown mode", Code.InvalidArgument);
          }
          if (req.mode.case === undefined) {
            throw new ConnectError("mode is not set", Code.InvalidArgument);
          }
          if (
            req.mode.case === "permissionMode" &&
            (req.mode.value === PermissionMode.UNSPECIFIED ||
              req.mode.value === PermissionMode.READ_ONLY ||
              PermissionMode[req.mode.value] === undefined)
          ) {
            throw new ConnectError(
              "permission_mode must be ASK or AUTO_APPROVE",
              Code.InvalidArgument,
            );
          }
          // Apply against the state at delivery time: a change accepted
          // during startup or resume runs after the inputs before it.
          submitInput(record, () => {
            const agent = record.session.agent;
            const modes = agent?.availableModes ?? [];
            let modeId = agent?.currentModeId ?? "";
            let permissionMode = record.session.permissionMode;
            if (req.mode.case === "modeId") {
              modeId = req.mode.value;
            } else if (req.mode.case === "permissionMode") {
              permissionMode = req.mode.value;
            }
            // The bridge resolves the open requests before it reports the
            // new mode.
            if (
              req.mode.case === "permissionMode" &&
              permissionMode === PermissionMode.AUTO_APPROVE
            ) {
              autoApprovePending(record);
            }
            append(record, {
              case: "modeChanged",
              value: {
                currentModeId: modeId,
                availableModes: modes,
                permissionMode,
              },
            });
            setState(record, record.session.state, {
              permissionMode,
              agent: withAgent(agent, (a) => {
                a.currentModeId = modeId;
              }),
            });
          });
        });
        return holdOptionReply(reply, signal);
      },
      async setSessionConfigOption(req, { signal }) {
        await respond();
        const reply = acceptInput(req, (record) => {
          requireNotEnded(record);
          requireMutablePermissions(record);
          if (isPaused(record)) {
            throw new ConnectError(
              "the session is paused",
              Code.FailedPrecondition,
            );
          }
          // Before startup attaches the agent, validate against the catalog
          // that the hello event will publish.
          const current = (
            record.session.agent ?? mockAgentOptions(record.session.vendor)
          ).configOptions;
          const option = current.find(
            (o) => o.configOptionId === req.configOptionId,
          );
          if (
            option === undefined ||
            !option.values.some((v) => v.valueId === req.valueId)
          ) {
            throw new ConnectError(
              "unknown option or value",
              Code.InvalidArgument,
            );
          }
          submitInput(record, () => {
            const options = (record.session.agent?.configOptions ?? []).map(
              (o) =>
                o.configOptionId === req.configOptionId
                  ? create(ConfigOptionSchema, {
                      ...o,
                      currentValueId: req.valueId,
                    })
                  : o,
            );
            append(record, { case: "configOptions", value: { options } });
            setState(record, record.session.state, {
              agent: withAgent(record.session.agent, (a) => {
                a.configOptions = options;
              }),
            });
          });
        });
        return holdOptionReply(reply, signal);
      },
      async getAgentOptions(req) {
        await respond();
        orgFor(req.organizationId);
        // Like the control plane, the vendor is a required enum: reject the
        // unspecified vendor (and a value outside the enum) instead of
        // answering with empty lists, which stay reserved for a supported
        // vendor that advertised nothing. The organization check comes first,
        // so a missing organization keeps its not-found error.
        if (
          !Object.hasOwn(VENDOR_CREDENTIAL_KINDS, req.vendor) ||
          VENDOR_CREDENTIAL_KINDS[req.vendor].length === 0
        ) {
          throw new ConnectError(
            "vendor is unspecified or unknown",
            Code.InvalidArgument,
          );
        }
        if (options.failAgentOptions?.()) {
          throw new ConnectError("agent options unavailable", Code.Unavailable);
        }
        // The options are what the latest session of the vendor in the
        // organization advertised, like the server. A session whose agent has
        // not advertised anything yet (queued, starting or ended before the
        // hello event) is skipped, and no such session means no options.
        // Newest first by `createdAt`; the later-created session wins a tie.
        const createdKey = (r: SessionRecord) => ({
          seconds: r.session.createdAt?.seconds ?? 0n,
          nanos: r.session.createdAt?.nanos ?? 0,
          listOrder: 0,
        });
        const latest = [...sessions.values()]
          .filter(
            (r) =>
              r.session.organizationId === req.organizationId &&
              r.session.vendor === req.vendor &&
              r.session.agent !== undefined &&
              (r.session.agent.availableModes.length > 0 ||
                r.session.agent.configOptions.length > 0),
          )
          .sort(
            (a, b) =>
              compareSessionListKeys(createdKey(a), createdKey(b)) ||
              b.listOrder - a.listOrder,
          )[0];
        const agent = latest?.session.agent;
        const removedModeId = options.removedAgentMode?.();
        const modelOptionName = options.agentModelOptionName?.();
        return {
          availableModes: (agent?.availableModes ?? []).filter(
            (mode) => mode.modeId !== removedModeId,
          ),
          configOptions: (agent?.configOptions ?? []).map((option) => {
            const cloned = clone(ConfigOptionSchema, option);
            if (cloned.configOptionId === "model" && modelOptionName) {
              cloned.name = modelOptionName;
              cloned.currentValueId = "small";
              cloned.values = [
                create(ConfigOptionValueSchema, {
                  valueId: "small",
                  name: "Small",
                }),
              ];
            }
            return cloned;
          }),
        };
      },
      async listSessionEvents(req) {
        await respond();
        const record = ownSession(req.organizationId, req.sessionId);
        requirePageSize(req.pageSize);
        const pageSize = Math.min(req.pageSize || 200, 500);
        const after = record.events.filter(
          (e) => e.sequence > req.afterSequence,
        );
        const page = after.slice(0, pageSize);
        return {
          events: page,
          nextSequence: after.length > pageSize ? page.at(-1)!.sequence : 0n,
        };
      },
      async *watchSession(req, ctx: HandlerContext) {
        const record = ownSession(req.organizationId, req.sessionId);
        if (ctx.signal.aborted) return;
        const queue = streamQueue<WatchSessionResponse>(ctx.signal, () =>
          create(WatchSessionResponseSchema, {
            event: { case: "keepalive", value: {} },
          }),
        );
        const closers = transcriptClosers.get(req.sessionId) ?? new Set();
        transcriptClosers.set(req.sessionId, closers);
        const listeners = transcriptListeners.get(req.sessionId) ?? new Set();
        transcriptListeners.set(req.sessionId, listeners);
        // Live transcript events at or below the request cursor were already
        // covered by the client's cursor, so only newer ones are delivered.
        // Session metadata updates are not sequenced and always pass.
        const push = (response: WatchSessionResponse) => {
          if (
            response.event.case === "transcriptEvent" &&
            response.event.value.sequence <= req.afterSequence
          ) {
            return;
          }
          queue.push(response);
        };
        listeners.add(push);
        closers.add(queue.close);
        const longTranscriptWatch =
          longTranscript && req.sessionId === MOCK_IDS.runningSession;
        const appendLongParagraph = (event: Event) => {
          append(record, {
            case: "agentMessageChunk",
            value: text(
              event instanceof CustomEvent && typeof event.detail === "string"
                ? event.detail
                : "\n\nParagraph 89",
            ),
          });
        };
        const endLongTranscript = () => {
          setState(record, SessionState.ENDED, {
            endReason: SessionEndReason.AGENT_EXITED,
            endedAt: timestampFromMs(now()),
          });
        };
        if (longTranscriptWatch) {
          window.addEventListener(
            LONG_TRANSCRIPT_APPEND_EVENT,
            appendLongParagraph,
          );
          window.addEventListener(LONG_TRANSCRIPT_END_EVENT, endLongTranscript);
        }
        try {
          // Capture replay before the first yield. The queue receives later
          // updates while the client reads the stored events.
          const replay = record.events.filter(
            ({ sequence }) => sequence > req.afterSequence,
          );
          for (const event of replay) {
            if (ctx.signal.aborted) return;
            queue.assertOpen();
            if (queue.isRotated()) return;
            yield create(WatchSessionResponseSchema, {
              event: { case: "transcriptEvent", value: event },
            });
          }
          if (ctx.signal.aborted) return;
          queue.assertOpen();
          if (queue.isRotated()) return;
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          queue.assertOpen();
          if (req.sessionId === MOCK_IDS.pausedSession) {
            markPausedSessionWatched();
          }
          yield* queue.drain();
        } finally {
          if (longTranscriptWatch) {
            window.removeEventListener(
              LONG_TRANSCRIPT_APPEND_EVENT,
              appendLongParagraph,
            );
            window.removeEventListener(
              LONG_TRANSCRIPT_END_EVENT,
              endLongTranscript,
            );
          }
          queue.release();
          listeners.delete(push);
          if (listeners.size === 0) transcriptListeners.delete(req.sessionId);
          closers.delete(queue.close);
          if (closers.size === 0) transcriptClosers.delete(req.sessionId);
        }
      },
      async *watchSessions(req, ctx: HandlerContext) {
        orgFor(req.organizationId);
        if (ctx.signal.aborted) return;
        const error = options.failWatchSessions?.();
        if (error !== undefined) {
          throw new ConnectError("session watch failed", error);
        }
        // The rotation deadline starts here, so it also covers the fixture
        // waits below: a wait that outlasts the deadline ends the watch
        // without a frame instead of delaying the rotation.
        const queue = streamQueue<WatchSessionsResponse>(ctx.signal, () =>
          create(WatchSessionsResponseSchema, {
            event: { case: "keepalive", value: {} },
          }),
        );
        const listener: Listener<{
          organizationId: string;
          response: WatchSessionsResponse;
        }> = ({ organizationId, response }) => {
          if (organizationId !== req.organizationId) return;
          queue.push(
            response.event.case === "session"
              ? create(WatchSessionsResponseSchema, {
                  event: {
                    case: "session",
                    value: visibleSession(response.event.value),
                  },
                })
              : response,
          );
        };
        const ended = () => ctx.signal.aborted || queue.isRotated();
        try {
          const fixture = options.sessionRefreshFixture?.();
          if (
            fixture === SessionRefreshFixture.CreationDuringFirstList &&
            req.organizationId === MOCK_IDS.acme
          ) {
            await waitUnlessAborted(listSnapshotCaptured, queue.waitSignal());
            if (ended()) return;
          }
          if (
            !usedSessionRefreshFixture &&
            req.organizationId === MOCK_IDS.acme &&
            (fixture === SessionRefreshFixture.SnapshotFirst ||
              fixture === SessionRefreshFixture.WatchFirst ||
              fixture === SessionRefreshFixture.CachedList)
          ) {
            const release =
              fixture === SessionRefreshFixture.SnapshotFirst
                ? waitForBrowserEvent(
                    "sandcrew:release-session-watch",
                    queue.waitSignal(),
                  )
                : undefined;
            if (fixture !== SessionRefreshFixture.CachedList) {
              await waitUnlessAborted(listSnapshotCaptured, queue.waitSignal());
            }
            if (ended()) return;
            // Another watcher can pass the first check while this one waits
            // for the snapshot. Claim the fixture synchronously after the
            // wait so exactly one watcher applies it; the others continue as
            // normal watches.
            if (!usedSessionRefreshFixture) {
              usedSessionRefreshFixture = true;
              removeSession(
                ownSession(req.organizationId, MOCK_IDS.activeSession),
              );
              // Give the test a visible marker from the post-registration
              // list.
              const paused = ownSession(
                req.organizationId,
                MOCK_IDS.pausedSession,
              );
              paused.session = {
                ...paused.session,
                label: "Updated before registration",
              };
              deleteBeforeRegistration();
              await release;
              if (ended()) return;
              window.addEventListener(
                "sandcrew:delete-session-after-watch",
                () => removeSession(paused),
                { once: true, signal: ctx.signal },
              );
            }
          }
          sessionListeners.add(listener);
          yield create(WatchSessionsResponseSchema, {
            event: { case: "keepalive", value: {} },
          });
          yield* queue.drain();
        } finally {
          queue.release();
          sessionListeners.delete(listener);
        }
      },
    });

    router.service(NotificationService, {
      async getWebPushConfig() {
        await respond();
        return {
          vapidPublicKey: options.vapidPublicKey?.() ?? MOCK_VAPID_PUBLIC_KEY,
        };
      },
      async registerPushSubscription(req) {
        await respond();
        // The limit counts code points like the proto contract. Check it before
        // the replay lookup so that a replay cannot bypass it.
        if ([...req.label].length > 100) {
          throw new ConnectError(
            "label is longer than 100 characters",
            Code.InvalidArgument,
          );
        }
        if (req.endpoint === "" || req.p256dhKey === "" || req.authKey === "") {
          throw new ConnectError(
            "the subscription is incomplete",
            Code.InvalidArgument,
          );
        }
        // Parse before any state change so a malformed endpoint is an
        // InvalidArgument error, not an internal error. The message omits the
        // submitted value because the endpoint is a capability URL.
        let endpointOrigin: string;
        try {
          endpointOrigin = new URL(req.endpoint).origin;
        } catch {
          throw new ConnectError(
            "endpoint must be a valid URL",
            Code.InvalidArgument,
          );
        }
        const existing = pushSubscriptions.get(req.endpoint);
        if (existing !== undefined) return { subscription: existing };

        const subscription = create(PushSubscriptionSchema, {
          pushSubscriptionId: uuidV7(),
          label: req.label,
          endpointOrigin,
          createdAt: timestampFromMs(now()),
        });
        pushSubscriptions.set(req.endpoint, subscription);
        return { subscription };
      },
      async listPushSubscriptions(req) {
        await respond();
        const { rows: subscriptions, nextPageToken } = listPage(
          [...pushSubscriptions.values()],
          req,
        );
        return { subscriptions, nextPageToken };
      },
      async deletePushSubscription(req) {
        await respond();
        for (const [endpoint, subscription] of pushSubscriptions) {
          if (subscription.pushSubscriptionId === req.pushSubscriptionId) {
            pushSubscriptions.delete(endpoint);
            return {};
          }
        }
        throw new ConnectError("subscription not found", Code.NotFound);
      },
    });
  });
}
