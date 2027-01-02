// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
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
  type TranscriptEvent,
  type WatchSessionResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  renderConsole,
} from "./console-test-support.tsx";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

const LINE_HEIGHT_PX = 20;
const COMPACT_CODE_MAX_HEIGHT_PX = 260;

function chunkEvent(
  sequence: bigint,
  kind: "userMessageChunk" | "agentMessageChunk",
  text: string,
): TranscriptEvent {
  return create(TranscriptEventSchema, {
    sequence,
    event: {
      case: kind,
      value: {
        content: { block: { case: "text", value: text } },
      },
    },
  });
}

function initialTranscript(): TranscriptEvent[] {
  const events: TranscriptEvent[] = [];
  let sequence = 1n;
  for (let index = 0; index < 30; index++) {
    events.push(
      chunkEvent(sequence++, "userMessageChunk", `Question ${index + 1}`),
      chunkEvent(sequence++, "agentMessageChunk", `Answer ${index + 1}`),
    );
  }
  events.push(
    chunkEvent(sequence++, "userMessageChunk", "Show the log."),
    chunkEvent(
      sequence,
      "agentMessageChunk",
      ["```text", ...Array.from({ length: 9 }, (_, i) => `line ${i + 1}`)].join(
        "\n",
      ),
    ),
  );
  return events;
}

function streamingTransport(initialEvents: TranscriptEvent[]): {
  transport: Transport;
  publishChunk: (text: string) => void;
} {
  const base = createMockTransport({ agentStepMs: 5 });
  const sessionFields = {
    sessionId: MOCK_IDS.activeSession,
    organizationId: ACME,
    ownerUserId: MOCK_USER,
    label: "Stream a long log",
    vendor: AgentVendor.CLAUDE_CODE,
    runnerProfileId: MOCK_IDS.linuxProfile,
    permissionMode: PermissionMode.ASK,
  };
  let nextSequence = BigInt(initialEvents.length + 1);
  const live: WatchSessionResponse[] = [];
  const updates = new EventTarget();
  const enqueue = (response: WatchSessionResponse) => {
    live.push(response);
    updates.dispatchEvent(new Event("frame"));
  };
  const publishChunk = (text: string) => {
    enqueue(
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: create(TranscriptEventSchema, {
            sequence: nextSequence++,
            event: {
              case: "agentMessageChunk",
              value: {
                content: { block: { case: "text", value: text } },
              },
            } satisfies NonNullable<
              MessageInitShape<typeof TranscriptEventSchema>["event"]
            >,
          }),
        },
      }),
    );
  };
  const fixture = createRouterTransport((router) =>
    router.service(SessionService, {
      getSession() {
        return {
          session: create(SessionSchema, {
            ...sessionFields,
            state: SessionState.RUNNING,
          }),
        };
      },
      listSessionEvents({ afterSequence }) {
        return {
          events: initialEvents.filter(
            (event) => event.sequence > afterSequence,
          ),
        };
      },
      async *watchSession({ afterSequence }, { signal }) {
        for (const event of initialEvents) {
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
            signal.addEventListener("abort", done, { once: true });
          });
        }
      },
    }),
  );
  const fixtureMethods = new Set([
    "GetSession",
    "ListSessionEvents",
    "WatchSession",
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
  return { transport, publishChunk };
}

function emulateCodePane(pane: HTMLElement, compact: boolean) {
  let scrollTop = 0;
  const lineCount = () => (pane.textContent?.match(/line \d+/g) ?? []).length;
  const scrollHeight = () => lineCount() * LINE_HEIGHT_PX;
  const clientHeight = () =>
    compact
      ? Math.min(scrollHeight(), COMPACT_CODE_MAX_HEIGHT_PX)
      : scrollHeight();
  Object.defineProperty(pane, "scrollHeight", {
    configurable: true,
    get: scrollHeight,
  });
  Object.defineProperty(pane, "clientHeight", {
    configurable: true,
    get: clientHeight,
  });
  Object.defineProperty(pane, "scrollTop", {
    configurable: true,
    get: () => scrollTop,
    set: (value: number) => {
      scrollTop = value;
    },
  });
}

describe("code block follow on compact chat", () => {
  test.each([320, 375, 760])(
    "follows streamed lines in the final code pane at %ipx and keeps a scroll back in the pane",
    async (width) => {
      const scrolls: Element[] = [];
      const originalScrollIntoView = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = function () {
        scrolls.push(this);
      };
      try {
        const { transport, publishChunk } =
          streamingTransport(initialTranscript());
        renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`, {
          transport,
        });
        const transcript = await screen.findByRole("region", {
          name: "Transcript",
        });
        await waitFor(() =>
          expect(
            transcript.querySelector("pre.code-block")?.textContent,
          ).toContain("line 9"),
        );
        const pane = transcript.querySelector<HTMLElement>("pre.code-block")!;
        emulateCodePane(pane, width <= 760);
        const lineCount = () =>
          (pane.textContent?.match(/line \d+/g) ?? []).length;
        const appendLines = async (first: number, count: number) => {
          await act(async () => {
            for (let offset = 0; offset < count; offset++) {
              publishChunk(`\nline ${first + offset}`);
            }
          });
          await waitFor(() => expect(lineCount()).toBe(first - 1 + count));
        };
        const latestLineVisible = () =>
          pane.scrollTop + pane.clientHeight >= pane.scrollHeight;

        await appendLines(10, 16);
        expect(latestLineVisible()).toBe(true);
        expect(scrolls.at(-1)).toBe(transcript.lastElementChild);

        // Returning the pane to its end resumes following appended lines.
        pane.scrollTop = Math.max(0, pane.scrollHeight - pane.clientHeight);
        fireEvent.scroll(pane);
        await appendLines(26, 7);
        expect(latestLineVisible()).toBe(true);
        expect(scrolls.at(-1)).toBe(transcript.lastElementChild);

        // Reading earlier lines in the pane keeps that position while lines arrive.
        pane.scrollTop = 35;
        fireEvent.scroll(pane);
        await appendLines(33, 4);
        expect(pane.scrollTop).toBe(35);
      } finally {
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
    },
  );

  test("stops following the compact code pane while the transcript is scrolled back", async () => {
    const scrolls: Element[] = [];
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      scrolls.push(this);
    };
    try {
      const { transport, publishChunk } =
        streamingTransport(initialTranscript());
      renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`, {
        transport,
      });
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      await waitFor(() =>
        expect(
          transcript.querySelector("pre.code-block")?.textContent,
        ).toContain("line 9"),
      );
      const pane = transcript.querySelector<HTMLElement>("pre.code-block")!;
      emulateCodePane(pane, true);
      const lineCount = () =>
        (pane.textContent?.match(/line \d+/g) ?? []).length;
      const appendLines = async (first: number, count: number) => {
        await act(async () => {
          for (let offset = 0; offset < count; offset++) {
            publishChunk(`\nline ${first + offset}`);
          }
        });
        await waitFor(() => expect(lineCount()).toBe(first - 1 + count));
      };
      const latestLineVisible = () =>
        pane.scrollTop + pane.clientHeight >= pane.scrollHeight;

      await appendLines(10, 16);
      expect(latestLineVisible()).toBe(true);
      const followedOffset = pane.scrollTop;
      const marker = transcript.lastElementChild!;
      marker.getBoundingClientRect = () =>
        ({ top: window.innerHeight + 2000 }) as DOMRect;
      fireEvent.scroll(window);
      const scrollsBefore = scrolls.length;

      // The pane remains internally at its end, but the reader stopped
      // following the transcript, so appended lines must not move the pane.
      await appendLines(26, 7);
      expect(pane.scrollTop).toBe(followedOffset);
      expect(latestLineVisible()).toBe(false);
      expect(scrolls.length).toBe(scrollsBefore);

      // Returning the transcript to its end resumes following the pane.
      marker.getBoundingClientRect = () => ({ top: 0 }) as DOMRect;
      fireEvent.scroll(window);
      expect(latestLineVisible()).toBe(true);
      await appendLines(33, 4);
      expect(latestLineVisible()).toBe(true);
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
    }
  });

  test.each([800, 1150])(
    "keeps the latest lines visible at %ipx without an internal pane scroll",
    async (width) => {
      const scrolls: Element[] = [];
      const originalScrollIntoView = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = function () {
        scrolls.push(this);
      };
      try {
        const { transport, publishChunk } =
          streamingTransport(initialTranscript());
        renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`, {
          transport,
        });
        const transcript = await screen.findByRole("region", {
          name: "Transcript",
        });
        await waitFor(() =>
          expect(
            transcript.querySelector("pre.code-block")?.textContent,
          ).toContain("line 9"),
        );
        const pane = transcript.querySelector<HTMLElement>("pre.code-block")!;
        emulateCodePane(pane, width <= 760);
        const lineCount = () =>
          (pane.textContent?.match(/line \d+/g) ?? []).length;
        const appendLines = async (first: number, count: number) => {
          await act(async () => {
            for (let offset = 0; offset < count; offset++) {
              publishChunk(`\nline ${first + offset}`);
            }
          });
          await waitFor(() => expect(lineCount()).toBe(first - 1 + count));
        };

        await appendLines(10, 16);
        expect(pane.scrollHeight).toBe(pane.clientHeight);
        expect(pane.scrollTop).toBe(0);
        expect(scrolls.at(-1)).toBe(transcript.lastElementChild);

        await appendLines(26, 7);
        expect(pane.scrollHeight).toBe(pane.clientHeight);
        expect(pane.scrollTop).toBe(0);
        expect(scrolls.at(-1)).toBe(transcript.lastElementChild);
      } finally {
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
    },
  );
});
