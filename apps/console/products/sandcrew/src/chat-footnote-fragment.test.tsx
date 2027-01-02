// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { ToolCallStatus, ToolKind } from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  ListSessionEventsResponseSchema,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  click,
  renderConsole,
  settle,
} from "./console-test-support.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { COMPACT_VIEWPORT_QUERY } from "./viewport.ts";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

const CHAT_PATH = `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`;
const FOOTNOTE_MESSAGE =
  "Read the note[^note].\n\n[^note]: Footnote destination.";
const LONG_REPLY = Array.from(
  { length: 80 },
  (_, index) => `Filler paragraph ${index + 1}.`,
).join("\n\n");

function defaultTranscriptEvents(): TranscriptEvent[] {
  return [
    create(TranscriptEventSchema, {
      sequence: 1n,
      event: {
        case: "userMessageChunk",
        value: {
          content: { block: { case: "text", value: FOOTNOTE_MESSAGE } },
        },
      },
    }),
    create(TranscriptEventSchema, {
      sequence: 2n,
      event: {
        case: "agentMessageChunk",
        value: {
          content: { block: { case: "text", value: LONG_REPLY } },
        },
      },
    }),
  ];
}

function collapsedFootnoteEvents(kind: "thought" | "tool"): TranscriptEvent[] {
  const message = "Collapsed note[^note].\n\n[^note]: Collapsed destination.";
  return [
    create(TranscriptEventSchema, {
      sequence: 1n,
      event:
        kind === "thought"
          ? {
              case: "agentThoughtChunk",
              value: {
                content: { block: { case: "text", value: message } },
              },
            }
          : {
              case: "toolCall",
              value: {
                toolCallId: "tool-note",
                title: "Note tool",
                kind: ToolKind.EXECUTE,
                status: ToolCallStatus.COMPLETED,
                content: [
                  {
                    content: {
                      case: "block",
                      value: {
                        block: { case: "text", value: message },
                      },
                    },
                  },
                ],
              },
            },
    }),
    create(TranscriptEventSchema, {
      sequence: 2n,
      event: {
        case: "agentMessageChunk",
        value: {
          content: { block: { case: "text", value: LONG_REPLY } },
        },
      },
    }),
  ];
}

function storedTranscriptTransport(
  events: TranscriptEvent[] = defaultTranscriptEvents(),
): Transport {
  const base = createMockTransport({ agentStepMs: 5 });
  return {
    ...base,
    async unary(method, ...rest) {
      const response = await base.unary(method, ...rest);
      if (method.name !== "ListSessionEvents") return response;
      return {
        ...response,
        message: create(ListSessionEventsResponseSchema, {
          events,
          nextSequence: 0n,
        }),
      } as never;
    },
    async stream(method, ...rest) {
      const response = await base.stream(method, ...rest);
      if (method.name !== "WatchSession") return response;
      return {
        ...response,
        message: (async function* () {
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          await new Promise<void>((resolve) => {
            const signal = rest[0];
            if (signal?.aborted) resolve();
            else
              signal?.addEventListener("abort", () => resolve(), {
                once: true,
              });
          });
        })(),
      } as never;
    },
  };
}

function recordScrolls() {
  const scrolls: Element[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function () {
    scrolls.push(this);
  };
  return {
    scrolls,
    restore: () => {
      Element.prototype.scrollIntoView = original;
    },
  };
}

function stubCompactViewport() {
  const original = window.matchMedia;
  window.matchMedia = ((query: string) =>
    ({
      matches: query === COMPACT_VIEWPORT_QUERY,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
  return () => {
    window.matchMedia = original;
  };
}

async function openTranscript(path: string, transport: Transport) {
  renderConsole(path, { transport });
  const transcript = await screen.findByRole("region", { name: "Transcript" });
  await waitFor(() =>
    expect(
      within(transcript).getByText("Filler paragraph 1.", { exact: true }),
    ).toBeTruthy(),
  );
  return transcript;
}

async function openChat(path: string, transport: Transport) {
  const transcript = await openTranscript(path, transport);
  await waitFor(() =>
    expect(transcript.querySelector(".footnotes li")).toBeTruthy(),
  );
  const note = transcript.querySelector<HTMLElement>(".footnotes li")!;
  return { transcript, note };
}

describe("transcript footnote fragments", () => {
  test("restores the note target when the chat reloads with its generated fragment", async () => {
    const recorded = recordScrolls();
    try {
      const { note } = await openChat(CHAT_PATH, storedTranscriptTransport());
      expect(note.id).not.toBe("");
      const fragment = `#${note.id}`;

      await act(async () => {
        window.location.hash = note.id;
      });
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.hash).toBe("");
      await act(async () => {
        window.history.forward();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.hash).toBe(fragment);
      expect(document.getElementById(note.id)).toBe(note);

      cleanup();
      recorded.scrolls.length = 0;
      const reloaded = await openChat(
        `${CHAT_PATH}${fragment}`,
        storedTranscriptTransport(),
      );

      expect(window.location.hash).toBe(fragment);
      expect(reloaded.note.id).toBe(note.id);
      expect(recorded.scrolls.at(-1)).toBe(reloaded.note);
    } finally {
      recorded.restore();
    }
  });

  test("restores the note after returning to the session list on a compact viewport", async () => {
    const restoreViewport = stubCompactViewport();
    const recorded = recordScrolls();
    try {
      const { note } = await openChat(CHAT_PATH, storedTranscriptTransport());
      await act(async () => {
        window.location.hash = note.id;
      });
      expect(window.location.hash).toBe(`#${note.id}`);

      await click(screen.getByRole("link", { name: "Back to the sessions" }));
      await screen.findByRole("list", { name: "Sessions" });
      recorded.scrolls.length = 0;

      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      await settle();
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      await waitFor(() =>
        expect(transcript.querySelector(".footnotes li")).toBeTruthy(),
      );
      const restored = transcript.querySelector<HTMLElement>(".footnotes li")!;
      expect(restored.id).toBe(note.id);
      expect(window.location.hash).toBe(`#${note.id}`);
      expect(recorded.scrolls.at(-1)).toBe(restored);
    } finally {
      recorded.restore();
      restoreViewport();
    }
  });

  for (const [kind, disclosure] of [
    ["thought", "Thought"],
    ["tool", "Input and output"],
  ] as const) {
    test(`reveals a collapsed ${kind} disclosure and restores its note on reload`, async () => {
      const recorded = recordScrolls();
      try {
        const events = collapsedFootnoteEvents(kind);
        const initial = await openTranscript(
          CHAT_PATH,
          storedTranscriptTransport(events),
        );
        fireEvent.click(
          within(initial).getByRole("button", { name: disclosure }),
        );
        await waitFor(() =>
          expect(initial.querySelector(".footnotes li")).toBeTruthy(),
        );
        const note = initial.querySelector<HTMLElement>(".footnotes li")!;
        expect(note.id).not.toBe("");
        const fragment = `#${note.id}`;

        cleanup();
        recorded.scrolls.length = 0;
        const transcript = await openTranscript(
          `${CHAT_PATH}${fragment}`,
          storedTranscriptTransport(events),
        );
        expect(
          within(transcript)
            .getByRole("button", { name: disclosure })
            .getAttribute("aria-expanded"),
        ).toBe("true");
        expect(window.location.hash).toBe(fragment);
        const restored = transcript.querySelector<HTMLElement>(".footnotes li");
        expect(restored?.id).toBe(note.id);
        expect(recorded.scrolls.at(-1)).toBe(restored);
      } finally {
        recorded.restore();
      }
    });
  }
});
