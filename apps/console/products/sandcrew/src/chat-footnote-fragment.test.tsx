// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  ListSessionEventsResponseSchema,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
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

function storedTranscriptTransport(): Transport {
  const base = createMockTransport({ agentStepMs: 5 });
  const events = [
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

async function openChat(path: string, transport: Transport) {
  renderConsole(path, { transport });
  const transcript = await screen.findByRole("region", { name: "Transcript" });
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
});
