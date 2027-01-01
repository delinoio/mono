// SPDX-License-Identifier: Apache-2.0
// Footnotes that span content blocks in one Markdown message.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AgentVendor,
  PermissionMode,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import { ContentBlockSchema } from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  ListSessionEventsResponseSchema,
  SessionSchema,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type TranscriptEvent,
  type WatchSessionResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { sessionPath } from "./router.tsx";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

type BlockInit = MessageInitShape<typeof ContentBlockSchema>["block"];

const FIRST = "First reference[^note].\n\n";
const SECOND = "Second reference[^note].";
const THIRD = "Third reference[^note].";
const FIRST_DEFINITION = "[^note]: First note.";
const SECOND_DEFINITION = "[^note]: Second note.";
const THIRD_DEFINITION = "[^note]: Third note.";

function agentText(sequence: bigint, value: string): TranscriptEvent {
  return textEvent(sequence, "agentMessageChunk", value);
}

function userText(sequence: bigint, value: string): TranscriptEvent {
  return textEvent(sequence, "userMessageChunk", value);
}

function textEvent(
  sequence: bigint,
  kind: "agentMessageChunk" | "userMessageChunk",
  value: string,
): TranscriptEvent {
  return create(TranscriptEventSchema, {
    sequence,
    event: {
      case: kind,
      value: { content: { block: { case: "text", value } } },
    },
  });
}

function agentBlock(sequence: bigint, block: BlockInit): TranscriptEvent {
  return create(TranscriptEventSchema, {
    sequence,
    event: { case: "agentMessageChunk", value: { content: { block } } },
  });
}

const thirdDefinition = agentText(10n, THIRD_DEFINITION);

const storedEvents: TranscriptEvent[] = [
  agentText(1n, FIRST),
  agentText(2n, FIRST_DEFINITION),
  userText(3n, "First question"),
  agentText(4n, SECOND),
  agentBlock(5n, {
    case: "resourceLink",
    value: {
      uri: "https://example.com/second",
      name: "second.txt",
      title: "Second source",
    },
  }),
  agentText(6n, SECOND_DEFINITION),
  userText(7n, "Second question"),
  agentText(8n, THIRD),
  agentBlock(9n, { case: "unsupported", value: '{"kind":"mystery"}' }),
];

/**
 * An owner session whose stored history holds the given events. The watch
 * stream yields caughtUp and then waits until the test delivers more events.
 */
function footnoteTransport(events: TranscriptEvent[]) {
  const base = createMockTransport({ agentStepMs: 5 });
  const sessionId = MOCK_IDS.activeSession;
  const session = create(SessionSchema, {
    sessionId,
    organizationId: MOCK_IDS.acme,
    ownerUserId: MOCK_USER,
    label: "Footnote fixture session",
    vendor: AgentVendor.CLAUDE_CODE,
    runnerProfileId: MOCK_IDS.linuxProfile,
    state: SessionState.WAITING_FOR_INPUT,
    permissionMode: PermissionMode.ASK,
  });
  const pending: WatchSessionResponse[] = [];
  let wake: (() => void) | undefined;
  const deliver = (event: TranscriptEvent) => {
    pending.push(
      create(WatchSessionResponseSchema, {
        event: { case: "transcriptEvent", value: event },
      }),
    );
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
  return { transport, deliver };
}

function expectResolvedFootnote(
  article: HTMLElement,
  reference: string,
  noteText: string,
) {
  expect(article.textContent).toContain(reference);
  expect(article.textContent).not.toContain("[^note]");
  const references = [
    ...article.querySelectorAll<HTMLAnchorElement>("a[data-footnote-ref]"),
  ];
  const returns = [
    ...article.querySelectorAll<HTMLAnchorElement>("a[data-footnote-backref]"),
  ];
  const note = article.querySelector<HTMLElement>(".footnotes li");
  const label = article.querySelector<HTMLElement>(".footnotes h3");
  expect(references).toHaveLength(1);
  expect(returns).toHaveLength(1);
  expect(note?.textContent).toContain(noteText);
  expect(label?.textContent).toBe("Footnotes");
  expect(references[0]?.getAttribute("href")).toBe(`#${note?.id}`);
  expect(references[0]?.getAttribute("aria-describedby")).toBe(label?.id);
  expect(returns[0]?.getAttribute("href")).toBe(`#${references[0]?.id}`);
  expect(returns[0]?.hasAttribute("target")).toBe(false);
}

function agentArticles(transcript: HTMLElement): HTMLElement[] {
  return within(transcript).getAllByRole("article", {
    name: "Agent message",
  });
}

function expectResolvedHistory(transcript: HTMLElement) {
  const agents = agentArticles(transcript);
  expect(agents).toHaveLength(3);
  expectResolvedFootnote(agents[0]!, "First reference", "First note.");
  expectResolvedFootnote(agents[1]!, "Second reference", "Second note.");
  expectResolvedFootnote(agents[2]!, "Third reference", "Third note.");
  const link = within(agents[1]!).getByRole("link", {
    name: "Second source",
  });
  expect(link.getAttribute("href")).toBe("https://example.com/second");
  expect(
    within(agents[2]!).getByRole("button", {
      name: "Content that the console cannot show",
    }),
  ).toBeTruthy();
}

describe("chat footnotes across content blocks", () => {
  test("resolves footnotes across a resource link and unsupported content in live and replayed history", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const live = footnoteTransport(storedEvents);
    renderConsole(path, { transport: live.transport });
    let transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(3));
    // The first two messages resolve their notes while the third waits for
    // the definition that arrives on the watch stream.
    await waitFor(() =>
      expect(transcript.querySelectorAll("a[data-footnote-ref]")).toHaveLength(
        2,
      ),
    );
    expect(transcript.querySelectorAll("a[data-footnote-ref]")).toHaveLength(2);

    await act(async () => {
      live.deliver(thirdDefinition);
    });
    await waitFor(() =>
      expect(transcript.querySelectorAll("a[data-footnote-ref]")).toHaveLength(
        3,
      ),
    );
    expectResolvedHistory(transcript);

    // Replaying the complete stored history produces the same resolved
    // messages.
    cleanup();
    const replay = footnoteTransport([...storedEvents, thirdDefinition]);
    renderConsole(path, { transport: replay.transport });
    transcript = await screen.findByRole("region", { name: "Transcript" });
    await waitFor(() =>
      expect(transcript.querySelectorAll("a[data-footnote-ref]")).toHaveLength(
        3,
      ),
    );
    expectResolvedHistory(transcript);
  });

  test("keeps a resource link and unsupported content after an unclosed code fence", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "Before fence[^note].\n\n~~~text\nconst open = true;"),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/after-fence",
          name: "after-fence.txt",
          title: "After fence",
        },
      }),
      agentBlock(3n, { case: "unsupported", value: '{"kind":"image"}' }),
      agentText(4n, "Later text.\n\n[^note]: Later note."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).toContain("Before fence");
    expect(article!.textContent).toContain("Later text.");
    expect(article!.textContent).not.toContain("~~~text");
    expect(
      article!.querySelector("pre.code-block code")?.textContent,
    ).toContain("const open = true;");
    const link = within(article!).getByRole("link", { name: "After fence" });
    expect(link.getAttribute("href")).toBe("https://example.com/after-fence");
    expect(
      within(article!).getByRole("button", {
        name: "Content that the console cannot show",
      }),
    ).toBeTruthy();
    expectResolvedFootnote(article!, "Before fence", "Later note.");
  });

  test("ignores a fenced definition example nested in a list", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "- ```markdown\n  [^note]: Example only.\n  ```\n- Second item",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/list-source",
          name: "list-source.md",
          title: "List source",
        },
      }),
      agentText(3n, "Real[^note].\n\n[^note]: Real note."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).toContain("Second item");
    expect(
      article!.querySelector("pre.code-block code")?.textContent,
    ).toContain("[^note]: Example only.");
    const references = [
      ...article!.querySelectorAll<HTMLAnchorElement>("a[data-footnote-ref]"),
    ];
    expect(references).toHaveLength(1);
    const notes = [...article!.querySelectorAll<HTMLElement>(".footnotes li")];
    expect(notes).toHaveLength(1);
    expect(references[0]?.getAttribute("href")).toBe(`#${notes[0]?.id}`);
    expect(notes[0]?.textContent).toContain("Real note.");
    expect(notes[0]?.textContent).not.toContain("Example only.");
    expect(
      within(article!).getByRole("link", { name: "List source" }),
    ).toBeTruthy();
  });

  test("carries link and image definitions used by a shared footnote", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: See [the source][source] and ![evidence][image].\n\n[source]: https://example.com/evidence\n[image]: https://example.com/evidence.png",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/evidence-source",
          name: "evidence.md",
          title: "Evidence source",
        },
      }),
      agentText(3n, "Result[^note]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "See");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    expect(note).toBeTruthy();
    const link = within(note!).getByRole("link", { name: "the source" });
    expect(link.getAttribute("href")).toBe("https://example.com/evidence");
    const image = note!.querySelector("img");
    expect(image?.getAttribute("src")).toBe("https://example.com/evidence.png");
    expect(image?.getAttribute("alt")).toBe("evidence");
    expect(note!.textContent).not.toContain("[the source][source]");
    expect(note!.textContent).not.toContain("![evidence][image]");
  });

  test("keeps a destination block's link definitions and imports only needed footnote dependencies", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^shared]: Shared note with [shared link][shared-source].\n\n[source]: https://first.example/source\n[shared-source]: https://first.example/shared\n[extra]: https://first.example/extra",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/definition-source",
          name: "definition-source.md",
          title: "Definition source",
        },
      }),
      agentText(
        3n,
        "Local[^local] and shared[^shared]. Literal [extra].\n\n[^local]: Local note with [local link][source].\n\n[source]: https://later.example/source",
      ),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).toContain("Literal [extra].");
    expect(article!.textContent).not.toContain("[^");
    const references = article!.querySelectorAll("a[data-footnote-ref]");
    expect(references).toHaveLength(2);
    const notes = [...article!.querySelectorAll<HTMLElement>(".footnotes li")];
    expect(notes).toHaveLength(2);
    const sharedNote = notes.find((note) =>
      note.textContent?.includes("Shared note"),
    );
    const localNote = notes.find((note) =>
      note.textContent?.includes("Local note"),
    );
    expect(sharedNote).toBeTruthy();
    expect(localNote).toBeTruthy();
    expect(
      within(sharedNote!)
        .getByRole("link", { name: "shared link" })
        .getAttribute("href"),
    ).toBe("https://first.example/shared");
    expect(
      within(localNote!)
        .getByRole("link", { name: "local link" })
        .getAttribute("href"),
    ).toBe("https://later.example/source");
    expect(
      article!.querySelector('a[href="https://first.example/extra"]'),
    ).toBeNull();
  });

  test("does not duplicate text after a fenced code block inside a shared footnote", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: Before fence.\n    ```markdown\n    const example = 1;\n    ```\nOutside paragraph.",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/fence-source",
          name: "fence-source.md",
          title: "Fence source",
        },
      }),
      agentText(3n, "Result[^note]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    const occurrences =
      article!.textContent?.match(/Outside paragraph\./g) ?? [];
    expect(occurrences).toHaveLength(1);
    expectResolvedFootnote(article!, "Result", "Before fence.");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    expect(note?.textContent).not.toContain("Outside paragraph.");
    expect(note?.textContent).toContain("const example = 1;");
  });

  test("does not import a link definition with invalid trailing text", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: See [source].\n\n[source]: https://example.com not-a-title",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/invalid-link",
          name: "invalid-link.md",
          title: "Invalid link source",
        },
      }),
      agentText(3n, "Result[^note]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    const occurrences = article!.textContent?.match(/not-a-title/g) ?? [];
    expect(occurrences).toHaveLength(1);
    expectResolvedFootnote(article!, "Result", "See");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    expect(note?.textContent).not.toContain("not-a-title");
  });

  test("ends lazy continuation after a setext heading inside a shared footnote", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "[^note]: Heading\n    =======\nOutside paragraph."),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/setext-source",
          name: "setext-source.md",
          title: "Setext source",
        },
      }),
      agentText(3n, "Result[^note]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    const occurrences =
      article!.textContent?.match(/Outside paragraph\./g) ?? [];
    expect(occurrences).toHaveLength(1);
    expectResolvedFootnote(article!, "Result", "Heading");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    expect(note?.textContent).not.toContain("Outside paragraph.");
  });

  test("does not import dependencies of an unused sibling footnote", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^unused]: See [source].\n\n[source]: https://example.com/evidence",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/unused-footnote",
          name: "unused-footnote.md",
          title: "Unused footnote source",
        },
      }),
      agentText(
        3n,
        "Local[^local]. Literal [source].\n\n[^local]: Local note.",
      ),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).toContain("Literal [source].");
    expect(
      article!.querySelector('a[href="https://example.com/evidence"]'),
    ).toBeNull();
    expectResolvedFootnote(article!, "Local", "Local note.");
  });

  test("keeps a shortcut reference followed by a colon as a footnote dependency", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: See [source]: the evidence.\n\n[source]: https://example.com/evidence",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/shortcut-source",
          name: "shortcut-source.md",
          title: "Shortcut source",
        },
      }),
      agentText(3n, "Result[^note]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "See");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    expect(note?.textContent).toContain(": the evidence.");
    const link = within(note!).getByRole("link", { name: "source" });
    expect(link.getAttribute("href")).toBe("https://example.com/evidence");
    expect(note?.textContent).not.toContain("[source]");
  });

  test("does not import a dependency used only in a fenced code example", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: Example.\n\n    ~~~text\n    [source]\n    ~~~\n\n[source]: https://example.com/evidence",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/code-source",
          name: "code-source.md",
          title: "Code source",
        },
      }),
      agentText(3n, "Result[^note]. Literal [source]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "Example.");
    expect(article!.textContent).toContain("Literal [source].");
    expect(
      article!.querySelector('a[href="https://example.com/evidence"]'),
    ).toBeNull();
    expect(
      article!.querySelector("pre.code-block code")?.textContent,
    ).toContain("[source]");
  });

  test("ignores a footnote reference inside a multiline code span", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: See [source].\n\n[source]: https://example.com/evidence",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/code-span-source",
          name: "code-span-source.md",
          title: "Code span source",
        },
      }),
      agentText(3n, "`example\n[^note]`. Literal [source]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).toContain("Literal [source].");
    expect(article!.querySelectorAll("a[data-footnote-ref]")).toHaveLength(0);
    expect(
      article!.querySelector('a[href="https://example.com/evidence"]'),
    ).toBeNull();
    expect(article!.querySelector("code")?.textContent).toContain("[^note]");
  });

  test("keeps a local link definition after a setext heading", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: See [source].\n\n[source]: https://example.com/earlier",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/setext-link-source",
          name: "setext-link-source.md",
          title: "Setext link source",
        },
      }),
      agentText(
        3n,
        "Result[^note].\n\nHeading\n=======\n[source]: https://later.example/evidence",
      ),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "See");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    const link = within(note!).getByRole("link", { name: "source" });
    expect(link.getAttribute("href")).toBe("https://later.example/evidence");
    expect(
      article!.querySelector('a[href="https://example.com/earlier"]'),
    ).toBeNull();
  });

  test("keeps footnote link dependencies after a multiline code span", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^note]: See `example\n    text` and [real].\n\n[real]: https://example.com/real",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/multiline-code-source",
          name: "multiline-code-source.md",
          title: "Multiline code source",
        },
      }),
      agentText(3n, "Result[^note]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "See");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    const link = within(note!).getByRole("link", { name: "real" });
    expect(link.getAttribute("href")).toBe("https://example.com/real");
    expect(note?.textContent).not.toContain("[real]");
    expect(note?.querySelector("code")?.textContent).toContain("example");
    expect(note?.querySelector("code")?.textContent).toContain("text");
  });

  test("resolves a footnote after an unmatched backtick", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "Unmatched `literal Result[^note]."),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/unmatched-backtick",
          name: "unmatched-backtick.md",
          title: "Unmatched backtick source",
        },
      }),
      agentText(3n, "[^note]: Note text."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "Note text.");
    expect(article!.textContent).toContain("Unmatched `literal Result");
  });

  test("preserves distinct link destinations across imported footnotes", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^a]: See [source].\n\n[source]: https://first.example/evidence",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/first-footnote",
          name: "first-footnote.md",
          title: "First footnote source",
        },
      }),
      agentText(
        3n,
        "[^b]: See [source].\n\n[source]: https://second.example/evidence",
      ),
      agentBlock(4n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/second-footnote",
          name: "second-footnote.md",
          title: "Second footnote source",
        },
      }),
      agentText(5n, "Compare A[^a] and B[^b]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).not.toContain("[^");
    expect(article!.querySelectorAll("a[data-footnote-ref]")).toHaveLength(2);
    const notes = [...article!.querySelectorAll<HTMLElement>(".footnotes li")];
    expect(notes).toHaveLength(2);
    const hrefs = notes
      .map((note) =>
        within(note).getByRole("link", { name: "source" }).getAttribute("href"),
      )
      .sort();
    expect(hrefs).toEqual([
      "https://first.example/evidence",
      "https://second.example/evidence",
    ]);
  });

  test("resolves a footnote in an indented paragraph continuation", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "Result\n    [^note]."),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/indented-paragraph",
          name: "indented-paragraph.md",
          title: "Indented paragraph source",
        },
      }),
      agentText(3n, "[^note]: Note text."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "Note text.");
    expect(article!.querySelector("pre")).toBeNull();
  });

  test("resumes scanning after an invalid inline link opener", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "See [broken](unfinished and Result[^note]."),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/invalid-link-opener",
          name: "invalid-link-opener.md",
          title: "Invalid link opener source",
        },
      }),
      agentText(3n, "[^note]: Note text."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "Note text.");
    expect(article!.textContent).toContain(
      "See [broken](unfinished and Result",
    );
  });

  test("preserves fenced code while rewriting conflicting footnote labels", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        "[^a]: See [source].\n\n[source]: https://first.example/evidence",
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/first-coded-footnote",
          name: "first-coded-footnote.md",
          title: "First coded footnote source",
        },
      }),
      agentText(
        3n,
        "[^b]: See [source].\n\n    ~~~text\n    [source]\n    ~~~\n\n        [source]\n\n[source]: https://second.example/evidence",
      ),
      agentBlock(4n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/second-coded-footnote",
          name: "second-coded-footnote.md",
          title: "Second coded footnote source",
        },
      }),
      agentText(5n, "Compare A[^a] and B[^b]."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expect(article!.textContent).not.toContain("[^");
    const notes = [...article!.querySelectorAll<HTMLElement>(".footnotes li")];
    expect(notes).toHaveLength(2);
    const hrefs = notes
      .map((note) =>
        within(note).getByRole("link", { name: "source" }).getAttribute("href"),
      )
      .sort();
    expect(hrefs).toEqual([
      "https://first.example/evidence",
      "https://second.example/evidence",
    ]);
    const codes = [...article!.querySelectorAll("pre.code-block code")].map(
      (code) => code.textContent?.trim(),
    );
    expect(codes).toEqual(["[source]", "[source]"]);
    expect(article!.textContent).not.toContain("source-shared");
  });

  test("scans a footnote reference after a bracketed label", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "[claim][^note]."),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/bracketed-label",
          name: "bracketed-label.md",
          title: "Bracketed label source",
        },
      }),
      agentText(3n, "[^note]: Note text."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "[claim]", "Note text.");
    expect(article!.textContent).toContain("[claim]");
  });

  test("preserves a local link definition with a multiline title", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(
        1n,
        'Result[^note] and [local link][source].\n\n[source]: https://local.example "A title\non two lines"',
      ),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/multiline-title",
          name: "multiline-title.md",
          title: "Multiline title source",
        },
      }),
      agentText(
        3n,
        "[^note]: See [source].\n\n[source]: https://external.example/evidence",
      ),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "See");
    const note = article!.querySelector<HTMLElement>(".footnotes li");
    expect(
      within(note!).getByRole("link", { name: "source" }).getAttribute("href"),
    ).toBe("https://local.example/");
    expect(
      within(article!)
        .getByRole("link", { name: "local link" })
        .getAttribute("href"),
    ).toBe("https://local.example/");
    expect(
      article!.querySelector('a[href="https://external.example/evidence"]'),
    ).toBeNull();
  });

  test("scans a rejected link definition line for footnote references", async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);
    const events: TranscriptEvent[] = [
      agentText(1n, "[source]: https://example.com not-a-title Result[^note]."),
      agentBlock(2n, {
        case: "resourceLink",
        value: {
          uri: "https://example.com/rejected-definition",
          name: "rejected-definition.md",
          title: "Rejected definition source",
        },
      }),
      agentText(3n, "[^note]: Note text."),
    ];
    const { transport } = footnoteTransport(events);
    renderConsole(path, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() => expect(agentArticles(transcript)).toHaveLength(1));
    const [article] = agentArticles(transcript);
    expectResolvedFootnote(article!, "Result", "Note text.");
    expect(article!.textContent).toContain("not-a-title Result");
  });
});
