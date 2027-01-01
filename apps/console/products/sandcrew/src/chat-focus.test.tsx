// SPDX-License-Identifier: Apache-2.0
// Focus when a streamed update removes the active chat control.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AgentActivity,
  PermissionOptionKind,
  PermissionOutcome,
  StopReason,
  ToolCallStatus,
  ToolKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  PermissionMode,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  ListSessionEventsResponseSchema,
  SessionSchema,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type TranscriptEvent,
  type WatchSessionResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { sessionPath } from "./router.tsx";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

type FixtureEvent = MessageInitShape<typeof TranscriptEventSchema>["event"];

function transcriptEvent(
  sequence: bigint,
  event: FixtureEvent,
): TranscriptEvent {
  return create(TranscriptEventSchema, { sequence, event });
}

/**
 * A waiting owner session whose stored transcript holds a tool output, a
 * pending permission request and waiting activity. The test delivers later
 * transcript events over the mocked WatchSession stream.
 */
function focusTransport() {
  const base = createMockTransport({ agentStepMs: 5 });
  const sessionId = MOCK_IDS.activeSession;
  const session = create(SessionSchema, {
    sessionId,
    organizationId: MOCK_IDS.acme,
    ownerUserId: MOCK_USER,
    label: "Focus fixture session",
    vendor: AgentVendor.CLAUDE_CODE,
    runnerProfileId: MOCK_IDS.linuxProfile,
    state: SessionState.WAITING_FOR_INPUT,
    permissionMode: PermissionMode.ASK,
  });
  const events = [
    transcriptEvent(1n, {
      case: "sessionState",
      value: { state: AgentActivity.WORKING },
    }),
    transcriptEvent(2n, {
      case: "toolCall",
      value: {
        toolCallId: "tool-output",
        title: "Check output",
        kind: ToolKind.EXECUTE,
        status: ToolCallStatus.COMPLETED,
        rawOutput: '{"result":"ok"}',
      },
    }),
    transcriptEvent(3n, {
      case: "permissionRequest",
      value: {
        permissionRequestId: "perm-focus",
        toolCallId: "tool-output",
        options: [
          {
            optionId: "allow",
            name: "Allow once",
            kind: PermissionOptionKind.ALLOW_ONCE,
          },
          {
            optionId: "reject",
            name: "Reject",
            kind: PermissionOptionKind.REJECT_ONCE,
          },
        ],
      },
    }),
    transcriptEvent(4n, {
      case: "sessionState",
      value: { state: AgentActivity.WAITING_FOR_PERMISSION },
    }),
  ];
  let nextSequence = 5n;
  const pending: WatchSessionResponse[] = [];
  let wake: (() => void) | undefined;
  const deliver = (event: FixtureEvent) => {
    pending.push(
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: transcriptEvent(nextSequence, event),
        },
      }),
    );
    nextSequence += 1n;
    wake?.();
    wake = undefined;
  };
  const transport: Transport = {
    ...base,
    async unary(method, ...rest) {
      const response = await base.unary(method, ...rest);
      if (method.name === "GetSession") {
        return {
          ...response,
          message: { ...(response.message as object), session },
        } as never;
      }
      if (method.name === "ListSessionEvents") {
        return {
          ...response,
          message: create(ListSessionEventsResponseSchema, {
            events,
            nextSequence: 0n,
          }),
        } as never;
      }
      return response;
    },
    async stream(method, ...rest) {
      const response = await base.stream(method, ...rest);
      if (method.name !== "WatchSession") return response;
      const signal = rest[0];
      return {
        ...response,
        message: (async function* () {
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          for (;;) {
            if (signal?.aborted) return;
            const next = pending.shift();
            if (next !== undefined) {
              yield next;
              continue;
            }
            await new Promise<void>((resolve) => {
              wake = resolve;
              signal?.addEventListener("abort", () => resolve(), {
                once: true,
              });
            });
          }
        })(),
      } as never;
    },
  };
  return { transport, sessionId, deliver };
}

describe("focus after a streamed update removes the active chat control", () => {
  test("moves focus to the permission row when a cancellation removes its choices", async () => {
    const { transport, sessionId, deliver } = focusTransport();
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for Check output",
    });
    const allow = within(request).getByRole("button", { name: "Allow once" });
    await act(async () => {
      allow.focus();
    });
    expect(document.activeElement).toBe(allow);

    await act(async () => {
      deliver({
        case: "permissionResponse",
        value: {
          permissionRequestId: "perm-focus",
          outcome: PermissionOutcome.CANCELLED,
        },
      });
    });
    await waitFor(() =>
      expect(
        within(request).queryByRole("button", { name: "Allow once" }),
      ).toBeNull(),
    );
    expect(request.isConnected).toBe(true);
    expect(document.activeElement).toBe(request);
  });

  test("moves focus to the transcript when the turn end removes Stop", async () => {
    const { transport, sessionId, deliver } = focusTransport();
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const stop = await screen.findByRole("button", { name: "Stop" });
    await act(async () => {
      stop.focus();
    });
    expect(document.activeElement).toBe(stop);

    await act(async () => {
      deliver({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
    });
    expect(await screen.findByText("Turn stopped")).toBeTruthy();
    expect(document.activeElement).toBe(stop);

    await act(async () => {
      deliver({
        case: "sessionState",
        value: { state: AgentActivity.IDLE },
      });
    });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Stop" })).toBeNull(),
    );
    expect(document.activeElement).toBe(transcript);
  });

  test("moves focus to the tool row when an output clear removes its details trigger", async () => {
    const { transport, sessionId, deliver } = focusTransport();
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const tool = await screen.findByRole("article", {
      name: "Tool call: Check output",
    });
    const details = within(tool).getByRole("button", {
      name: "Input and output",
    });
    await act(async () => {
      details.focus();
    });
    expect(document.activeElement).toBe(details);

    await act(async () => {
      deliver({
        case: "toolCallUpdate",
        value: { toolCallId: "tool-output", rawOutput: "" },
      });
    });
    await waitFor(() =>
      expect(
        within(tool).queryByRole("button", { name: "Input and output" }),
      ).toBeNull(),
    );
    expect(tool.isConnected).toBe(true);
    expect(document.activeElement).toBe(tool);
  });
});
