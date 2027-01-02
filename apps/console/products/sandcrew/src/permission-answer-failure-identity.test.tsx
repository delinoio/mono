// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  PermissionOptionKind,
  PermissionOutcome,
  PermissionResponseSchema,
  ToolCallStatus,
  ToolKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  SessionService,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type AnswerPermissionRequest,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import {
  ACME,
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  holdResponse,
  renderConsole,
  settle,
} from "./console-test-support.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";

const NOTES = "Read notes";
const REPORT = "Read report";
const PERM_NOTES = "perm-notes";
const PERM_REPORT = "perm-report";
const CHAT_PATH = `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`;
const ERROR_TITLE = "Something went wrong. Try again. (deadline_exceeded)";
const FAILED_DETAIL =
  "Could not answer the permission request for {subject} with {option}.";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

function permissionEvents(): TranscriptEvent[] {
  const events: TranscriptEvent[] = [];
  let sequence = 0n;
  const push = (
    event: NonNullable<MessageInitShape<typeof TranscriptEventSchema>["event"]>,
  ) => {
    sequence += 1n;
    events.push(create(TranscriptEventSchema, { sequence, event }));
  };
  const addRequest = (
    permissionRequestId: string,
    toolCallId: string,
    title: string,
  ) => {
    push({
      case: "toolCall",
      value: {
        toolCallId,
        title,
        kind: ToolKind.READ,
        status: ToolCallStatus.PENDING,
      },
    });
    push({
      case: "permissionRequest",
      value: {
        permissionRequestId,
        toolCallId,
        options: [
          {
            optionId: "allow",
            name: "Allow once",
            kind: PermissionOptionKind.ALLOW_ONCE,
          },
          {
            optionId: "reject",
            name: "Deny",
            kind: PermissionOptionKind.REJECT_ONCE,
          },
        ],
      },
    });
  };
  addRequest(PERM_NOTES, "tool-notes", NOTES);
  addRequest(PERM_REPORT, "tool-report", REPORT);
  return events;
}

interface PendingAnswer {
  readonly request: AnswerPermissionRequest;
  readonly resolve: () => void;
  readonly reject: (error: unknown) => void;
}

/**
 * Serves two pending permission requests whose WatchSession delivers the
 * successful permissionResponse only after the test releases it.
 */
function createPermissionTransport() {
  const base = createMockTransport({ agentStepMs: 5 });
  const events = permissionEvents();
  const pending = new Map<string, PendingAnswer>();
  const calls: AnswerPermissionRequest[] = [];
  const succeeded = new Map<string, string>();
  const releaseWatch = holdResponse();
  const releaseState = { frames: false };
  const fixture = createRouterTransport((router) =>
    router.service(SessionService, {
      async listSessionEvents() {
        return { events, nextSequence: 0n };
      },
      async answerPermission(request) {
        calls.push(request);
        const held = holdResponse();
        pending.set(request.permissionRequestId, {
          request,
          resolve: held.resolve,
          reject: held.reject,
        });
        await held.promise;
        succeeded.set(request.permissionRequestId, request.optionId);
        return {};
      },
      async *watchSession(_request, { signal }) {
        await releaseWatch.promise;
        if (signal.aborted) return;
        releaseState.frames = true;
        let sequence = BigInt(events.length);
        for (const [permissionRequestId, optionId] of succeeded) {
          sequence += 1n;
          yield create(WatchSessionResponseSchema, {
            event: {
              case: "transcriptEvent",
              value: create(TranscriptEventSchema, {
                sequence,
                event: {
                  case: "permissionResponse",
                  value: create(PermissionResponseSchema, {
                    permissionRequestId,
                    outcome: PermissionOutcome.SELECTED,
                    optionId,
                  }),
                },
              }),
            },
          });
        }
        if (signal.aborted) return;
        yield create(WatchSessionResponseSchema, {
          event: { case: "caughtUp", value: {} },
        });
        if (!signal.aborted) {
          await new Promise<void>((resolve) =>
            signal.addEventListener("abort", () => resolve(), { once: true }),
          );
        }
      },
    }),
  );
  const transport: Transport = {
    unary(method, ...args) {
      return method.name === "ListSessionEvents" ||
        method.name === "AnswerPermission"
        ? fixture.unary(method, ...args)
        : base.unary(method, ...args);
    },
    stream(method, ...args) {
      return method.name === "WatchSession"
        ? fixture.stream(method, ...args)
        : base.stream(method, ...args);
    },
  };
  return {
    transport,
    pending,
    calls,
    releaseWatch,
    releaseState,
    succeeded,
  };
}

describe("failed permission answer identifies its request and answer", () => {
  test.each([
    {
      failingId: PERM_NOTES,
      failingSubject: NOTES,
      failingOption: "Allow once",
      succeedingId: PERM_REPORT,
      succeedingSubject: REPORT,
      succeedingOption: "Deny",
    },
    {
      failingId: PERM_REPORT,
      failingSubject: REPORT,
      failingOption: "Deny",
      succeedingId: PERM_NOTES,
      succeedingSubject: NOTES,
      succeedingOption: "Allow once",
    },
  ])(
    "keeps the error title and names $failingSubject and $failingOption when the other answer succeeds",
    async ({
      failingId,
      failingSubject,
      failingOption,
      succeedingId,
      succeedingSubject,
      succeedingOption,
    }) => {
      const {
        transport,
        pending,
        calls,
        releaseWatch,
        releaseState,
        succeeded,
      } = createPermissionTransport();
      try {
        renderConsole(CHAT_PATH, { transport });
        const notes = await screen.findByRole("article", {
          name: `Permission request for ${NOTES}`,
        });
        const report = await screen.findByRole("article", {
          name: `Permission request for ${REPORT}`,
        });
        await click(within(notes).getByRole("button", { name: "Allow once" }));
        await click(within(report).getByRole("button", { name: "Deny" }));
        await waitFor(() => expect(calls).toHaveLength(2));
        expect(calls.map((call) => call.permissionRequestId).sort()).toEqual(
          [PERM_NOTES, PERM_REPORT].sort(),
        );

        const failing = pending.get(failingId)!;
        const succeeding = pending.get(succeedingId)!;
        expect(failing.request.optionId).toBe(
          failingOption === "Allow once" ? "allow" : "reject",
        );
        expect(succeeding.request.optionId).toBe(
          succeedingOption === "Allow once" ? "allow" : "reject",
        );

        await act(async () => {
          succeeding.resolve();
          await Promise.resolve();
        });
        await act(async () => {
          failing.reject(
            new ConnectError("deadline exceeded", Code.DeadlineExceeded),
          );
        });
        await settle();

        const failedDetail = FAILED_DETAIL.replace(
          "{subject}",
          failingSubject,
        ).replace("{option}", failingOption);
        const otherDetail = FAILED_DETAIL.replace(
          "{subject}",
          succeedingSubject,
        ).replace("{option}", succeedingOption);
        expect(await screen.findByText(ERROR_TITLE)).toBeTruthy();
        expect(await screen.findByText(failedDetail)).toBeTruthy();
        expect(screen.queryByText(otherDetail)).toBeNull();

        // The WatchSession catch-up has not arrived yet, so the failed request
        // must already identify itself and stay ready for the retry.
        expect(releaseState.frames).toBe(false);
        expect(succeeded.get(succeedingId)).toBe(
          succeedingOption === "Allow once" ? "allow" : "reject",
        );
        const failedCard = screen.getByRole("article", {
          name: `Permission request for ${failingSubject}`,
        });
        const failedButton = within(failedCard).getByRole("button", {
          name: failingOption,
        });
        expect(failedButton.hasAttribute("disabled")).toBe(false);
        const succeededCard = screen.getByRole("article", {
          name: `Permission request for ${succeedingSubject}`,
        });
        expect(
          within(succeededCard).getByText(`Answer: ${succeedingOption}`),
        ).toBeTruthy();

        await act(async () => {
          releaseWatch.resolve();
        });
        await waitFor(() => expect(releaseState.frames).toBe(true));
        expect(screen.getByText(ERROR_TITLE)).toBeTruthy();
        expect(screen.getByText(failedDetail)).toBeTruthy();
      } finally {
        releaseWatch.resolve();
      }
    },
  );

  test("keeps a permission_denied error title while naming the request and answer", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission") {
          throw new ConnectError("permission denied", Code.PermissionDenied);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(CHAT_PATH, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(
      await screen.findByText(
        "You do not have permission to do this. (permission_denied)",
      ),
    ).toBeTruthy();
    expect(
      screen.getByText(
        "Could not answer the permission request for go test ./... with Allow once.",
      ),
    ).toBeTruthy();
  });
});
