// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  AgentActivity,
  PermissionOptionKind,
  PermissionOutcome,
  StopReason,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  PermissionMode,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  SessionSchema,
  SessionService,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type AnswerPermissionRequest,
  type CancelTurnRequest,
  type TranscriptEvent,
  type WatchSessionResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, screen, waitFor } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  ACME,
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  holdResponse,
  renderConsole,
  settle,
} from "./console-test-support.tsx";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const chatPath = `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`;
const DEADLINE_NOTICE = "Something went wrong. Try again. (deadline_exceeded)";

type EventInit = NonNullable<
  MessageInitShape<typeof TranscriptEventSchema>["event"]
>;

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

function ownerChatFixture({
  initialEvents,
  sessionState = SessionState.RUNNING,
  answerPermission = async () => {},
  cancelTurn = async () => {},
}: {
  initialEvents: EventInit[];
  sessionState?: SessionState;
  answerPermission?: (request: AnswerPermissionRequest) => Promise<void>;
  cancelTurn?: (request: CancelTurnRequest) => Promise<void>;
}) {
  const base = createMockTransport();
  const sessionFields = {
    sessionId: MOCK_IDS.activeSession,
    organizationId: ACME,
    ownerUserId: MOCK_USER,
    label: "Fix the flaky upload test",
    vendor: AgentVendor.CLAUDE_CODE,
    runnerProfileId: MOCK_IDS.linuxProfile,
    permissionMode: PermissionMode.ASK,
  };
  let currentState = sessionState;
  const session = (state = currentState) =>
    create(SessionSchema, { ...sessionFields, state });
  const events: TranscriptEvent[] = initialEvents.map((event, index) =>
    create(TranscriptEventSchema, {
      sequence: BigInt(index + 1),
      event,
    }),
  );
  let nextSequence = BigInt(events.length + 1);
  const live: WatchSessionResponse[] = [];
  const updates = new EventTarget();
  const enqueue = (response: WatchSessionResponse) => {
    live.push(response);
    updates.dispatchEvent(new Event("frame"));
  };
  const publish = (event: EventInit) => {
    const transcriptEvent = create(TranscriptEventSchema, {
      sequence: nextSequence++,
      event,
    });
    events.push(transcriptEvent);
    enqueue(
      create(WatchSessionResponseSchema, {
        event: { case: "transcriptEvent", value: transcriptEvent },
      }),
    );
  };
  const publishSession = (state: SessionState) => {
    currentState = state;
    enqueue(
      create(WatchSessionResponseSchema, {
        event: { case: "session", value: session(state) },
      }),
    );
  };
  const answers: AnswerPermissionRequest[] = [];
  const cancels: CancelTurnRequest[] = [];
  const fixture = createRouterTransport((router) =>
    router.service(SessionService, {
      getSession() {
        return { session: session() };
      },
      listSessionEvents({ afterSequence }) {
        return {
          events: events.filter((event) => event.sequence > afterSequence),
        };
      },
      async answerPermission(request) {
        answers.push(request);
        await answerPermission(request);
        return {};
      },
      async cancelTurn(request) {
        cancels.push(request);
        await cancelTurn(request);
        return {};
      },
      async *watchSession({ afterSequence }, { signal }) {
        for (const event of events) {
          if (event.sequence > afterSequence) {
            yield create(WatchSessionResponseSchema, {
              event: { case: "transcriptEvent", value: event },
            });
          }
        }
        yield create(WatchSessionResponseSchema, {
          event: { case: "caughtUp", value: {} },
        });
        while (!signal.aborted) {
          const next = live.shift();
          if (next !== undefined) {
            yield next;
            continue;
          }
          await new Promise<void>((resolve) => {
            const done = () => {
              updates.removeEventListener("frame", done);
              signal.removeEventListener("abort", done);
              resolve();
            };
            updates.addEventListener("frame", done);
            signal.addEventListener("abort", done);
          });
        }
      },
    }),
  );
  const fixtureMethods = new Set([
    "GetSession",
    "ListSessionEvents",
    "AnswerPermission",
    "CancelTurn",
  ]);
  const transport: Transport = {
    unary(method, ...args) {
      return (fixtureMethods.has(method.name) ? fixture : base).unary(
        method,
        ...args,
      );
    },
    stream(method, ...args) {
      return (method.name === "WatchSession" ? fixture : base).stream(
        method,
        ...args,
      );
    },
  };
  return { transport, publish, publishSession, answers, cancels };
}

function permissionRequestEvent(): EventInit {
  return {
    case: "permissionRequest",
    value: {
      permissionRequestId: "perm-1",
      toolCallId: "tool-1",
      options: [
        {
          optionId: "allow",
          name: "Allow once",
          kind: PermissionOptionKind.ALLOW_ONCE,
        },
        {
          optionId: "deny",
          name: "Deny",
          kind: PermissionOptionKind.REJECT_ONCE,
        },
      ],
    },
  };
}

describe("late chat action failures after the transcript confirms the outcome", () => {
  test("does not show a retry notice after the stream confirms the answer", async () => {
    const held = holdResponse();
    const fixture = ownerChatFixture({
      initialEvents: [
        {
          case: "sessionState",
          value: { state: AgentActivity.WAITING_FOR_PERMISSION },
        },
        permissionRequestEvent(),
      ],
      sessionState: SessionState.WAITING_FOR_INPUT,
      answerPermission: () => held.promise,
    });
    renderConsole(chatPath, { transport: fixture.transport });
    await click(await screen.findByRole("button", { name: "Deny" }));
    await waitFor(() => expect(fixture.answers).toHaveLength(1));
    expect(fixture.answers[0]).toMatchObject({
      permissionRequestId: "perm-1",
      optionId: "deny",
    });

    await act(async () => {
      fixture.publish({
        case: "permissionResponse",
        value: {
          permissionRequestId: "perm-1",
          outcome: PermissionOutcome.SELECTED,
          optionId: "deny",
        },
      });
      fixture.publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
      fixture.publishSession(SessionState.RUNNING);
    });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Deny" })).toBeNull(),
    );
    expect(screen.getByText("Answer: Deny")).toBeTruthy();

    await act(async () => {
      held.reject(new ConnectError("deadline exceeded", Code.DeadlineExceeded));
    });
    await settle();
    expect(screen.queryByText(DEADLINE_NOTICE)).toBeNull();
    expect(toast.toasts().map((item) => item.title)).not.toContain(
      DEADLINE_NOTICE,
    );
    expect(screen.getByText("Answer: Deny")).toBeTruthy();
  });

  test("does not show a retry notice after the stream records the stopped turn", async () => {
    const held = holdResponse();
    const fixture = ownerChatFixture({
      initialEvents: [
        { case: "sessionState", value: { state: AgentActivity.WORKING } },
      ],
      cancelTurn: () => held.promise,
    });
    renderConsole(chatPath, { transport: fixture.transport });
    await click(await screen.findByRole("button", { name: "Stop" }));
    await waitFor(() => expect(fixture.cancels).toHaveLength(1));

    await act(async () => {
      fixture.publish({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
      fixture.publish({
        case: "sessionState",
        value: { state: AgentActivity.IDLE },
      });
      fixture.publishSession(SessionState.WAITING_FOR_INPUT);
    });
    expect(await screen.findByText("Turn stopped")).toBeTruthy();
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Stop" })).toBeNull(),
    );

    await act(async () => {
      held.reject(new ConnectError("deadline exceeded", Code.DeadlineExceeded));
    });
    await settle();
    expect(screen.queryByText(DEADLINE_NOTICE)).toBeNull();
    expect(toast.toasts().map((item) => item.title)).not.toContain(
      DEADLINE_NOTICE,
    );
    expect(screen.getByText("Turn stopped")).toBeTruthy();
  });

  test("keeps the retry notice and the choice when no confirmation arrives", async () => {
    const held = holdResponse();
    const fixture = ownerChatFixture({
      initialEvents: [
        {
          case: "sessionState",
          value: { state: AgentActivity.WAITING_FOR_PERMISSION },
        },
        permissionRequestEvent(),
      ],
      sessionState: SessionState.WAITING_FOR_INPUT,
      answerPermission: () => held.promise,
    });
    renderConsole(chatPath, { transport: fixture.transport });
    await click(await screen.findByRole("button", { name: "Deny" }));
    await waitFor(() => expect(fixture.answers).toHaveLength(1));

    await act(async () => {
      held.reject(new ConnectError("deadline exceeded", Code.DeadlineExceeded));
    });
    await settle();
    expect(await screen.findByText(DEADLINE_NOTICE)).toBeTruthy();
    const deny = screen.getByRole("button", { name: "Deny" });
    await waitFor(() => expect(deny.hasAttribute("disabled")).toBe(false));
  });
});
