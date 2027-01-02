// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { TranscriptEventSchema } from "@delino/sandcrew-protos/v1/session_pb";
import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { TranscriptView } from "./pages/session-chat.tsx";
import { buildTranscript } from "./transcript.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("transcript scrolling", () => {
  const chunks = (...values: string[]) =>
    buildTranscript(
      values.map((value, index) =>
        create(TranscriptEventSchema, {
          sequence: BigInt(index + 1),
          event: {
            case: "agentMessageChunk",
            value: { content: { block: { case: "text", value } } },
          },
        }),
      ),
    );

  test("follows a streamed message that grows, until the user scrolls away", () => {
    const scrolls: unknown[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (arg) {
      scrolls.push(arg);
    };
    try {
      const view = (values: string[]) => (
        <TranscriptView
          transcript={chunks(...values)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
        />
      );
      const { rerender, container } = render(view(["Hi"]));
      expect(scrolls).toHaveLength(1);
      // The chunk merges into the same message: no new item, but new output.
      rerender(view(["Hi", " there"]));
      expect(scrolls).toHaveLength(2);
      // The user scrolls up: the end of the transcript is far below the window.
      const marker = container.querySelector(".chat")!.lastElementChild!;
      marker.getBoundingClientRect = () =>
        ({ top: window.innerHeight + 2000 }) as DOMRect;
      fireEvent.scroll(window);
      rerender(view(["Hi", " there", "!"]));
      expect(scrolls).toHaveLength(2);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });
});

describe("transcript footnotes", () => {
  const message = (...chunks: string[]) =>
    buildTranscript(
      chunks.map((value, index) =>
        create(TranscriptEventSchema, {
          sequence: BigInt(index + 1),
          event: {
            case: "agentMessageChunk",
            value: { content: { block: { case: "text", value } } },
          },
        }),
      ),
    );

  test("keeps the current footnote target when an earlier definition streams in", () => {
    const initial =
      "First[^one] and second[^two].\n\n[^two]: Second explanation.";
    const append = "\n\nPlain text.\n\n[^one]: First explanation.";
    const view = (chunks: string[]) => (
      <TranscriptView
        transcript={message(...chunks)}
        loaded
        loadError={undefined}
        onRetry={() => {}}
      />
    );
    const { container, rerender } = render(view([initial]));
    const target = container
      .querySelector("a[data-footnote-ref]")
      ?.getAttribute("href");
    expect(target).toMatch(/^#/);
    expect(container.querySelector(target!)?.textContent).toContain(
      "Second explanation.",
    );
    rerender(view([initial, append]));
    expect(container.querySelector(target!)?.textContent).toContain(
      "Second explanation.",
    );
    const references = [...container.querySelectorAll("a[data-footnote-ref]")];
    expect(references).toHaveLength(2);
    expect(references[1]?.getAttribute("href")).toBe(target);
  });
});

describe("transcript notice", () => {
  const exchanges = (count: number) =>
    buildTranscript(
      Array.from({ length: count }, (_, index) =>
        create(TranscriptEventSchema, {
          sequence: BigInt(index + 1),
          event: {
            case: "agentMessageChunk",
            value: {
              content: { block: { case: "text", value: `Reply ${index}` } },
            },
          },
        }),
      ),
    );

  test("scrolls a notice at the end of a long chat into view with the end marker", () => {
    const scrolls: Element[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      scrolls.push(this);
    };
    try {
      const { container } = render(
        <TranscriptView
          transcript={exchanges(64)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
          notice={<p role="alert">Live updates stopped.</p>}
        />,
      );
      const chat = container.querySelector(".chat")!;
      const alert = within(chat as HTMLElement).getByRole("alert");
      // The notice sits between the last message and the end marker that the
      // view scrolls to, never above the first message.
      expect(chat.lastElementChild!.previousElementSibling).toBe(alert);
      expect(scrolls.at(-1)).toBe(chat.lastElementChild);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  test("keeps the notice while the transcript loads or fails to load", () => {
    const notice = <p role="alert">Live updates stopped.</p>;
    const { rerender } = render(
      <TranscriptView
        transcript={exchanges(0)}
        loaded={false}
        loadError={undefined}
        onRetry={() => {}}
        notice={notice}
      />,
    );
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    rerender(
      <TranscriptView
        transcript={exchanges(0)}
        loaded={false}
        loadError={new ConnectError("down", Code.Unavailable)}
        onRetry={() => {}}
        notice={notice}
      />,
    );
    expect(screen.getAllByRole("alert").length).toBe(2);
  });
});

describe("tool call resource links", () => {
  const LONG_NAME = "r".repeat(300);

  function renderLinks(links: { uri: string; name?: string; title: string }[]) {
    const transcript = buildTranscript([
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-links",
            title: "Fetch resources",
            content: links.map((link) => ({
              content: {
                case: "block" as const,
                value: {
                  block: {
                    case: "resourceLink" as const,
                    value: { name: "ignored", ...link },
                  },
                },
              },
            })),
          },
        },
      }),
    ]);
    return render(
      <TranscriptView
        transcript={transcript}
        loaded
        loadError={undefined}
        onRetry={() => {}}
      />,
    );
  }

  test("renders long and short titles for linked and unsafe URIs in full", () => {
    const { container } = renderLinks([
      { uri: "https://example.com/long", title: LONG_NAME },
      { uri: "javascript:alert(1)", title: LONG_NAME },
      { uri: "https://example.com/short", title: "Short" },
      { uri: "javascript:alert(2)", title: "Short code" },
    ]);
    fireEvent.click(screen.getByRole("button", { name: "Input and output" }));
    const blocks = Array.from(container.querySelectorAll(".resource-link"));
    expect(blocks.map((block) => block.textContent)).toEqual([
      LONG_NAME,
      LONG_NAME,
      "Short",
      "Short code",
    ]);
    const link = blocks[0]!.querySelector("a")!;
    expect(link.getAttribute("href")).toBe("https://example.com/long");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    expect(blocks[1]!.querySelector("a")).toBeNull();
    expect(blocks[1]!.querySelector("code")?.textContent).toBe(LONG_NAME);
  });

  test("uses the supplied name for a blank title and the URI for a blank name", () => {
    const { container } = renderLinks([
      {
        uri: "https://example.com/empty-title",
        name: "empty-title.txt",
        title: "",
      },
      {
        uri: "https://example.com/blank-title",
        name: "blank-title.txt",
        title: " \t ",
      },
      {
        uri: "https://example.com/blank-name",
        name: "  ",
        title: "  ",
      },
      {
        uri: "https://example.com/visible-title",
        name: "visible-title.txt",
        title: "Visible title",
      },
    ]);
    fireEvent.click(screen.getByRole("button", { name: "Input and output" }));
    const blocks = Array.from(container.querySelectorAll(".resource-link"));
    expect(blocks.map((block) => block.textContent)).toEqual([
      "empty-title.txt",
      "blank-title.txt",
      "https://example.com/blank-name",
      "Visible title",
    ]);
    expect(
      blocks.map((block) => block.querySelector("a")?.textContent),
    ).toEqual([
      "empty-title.txt",
      "blank-title.txt",
      "https://example.com/blank-name",
      "Visible title",
    ]);
  });
});
