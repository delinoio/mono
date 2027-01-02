// SPDX-License-Identifier: Apache-2.0
// Focus when a streamed update removes the active chat control.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AgentActivity,
  type ContentBlockSchema,
  PermissionOptionKind,
  PermissionOutcome,
  StopReason,
  ToolCallStatus,
  ToolKind,
  type ToolCallContentSchema,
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
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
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

const focusEvents: FixtureEvent[] = [
  {
    case: "sessionState",
    value: { state: AgentActivity.WORKING },
  },
  {
    case: "toolCall",
    value: {
      toolCallId: "tool-output",
      title: "Check output",
      kind: ToolKind.EXECUTE,
      status: ToolCallStatus.COMPLETED,
      rawOutput: '{"result":"ok"}',
    },
  },
  {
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
  },
  {
    case: "sessionState",
    value: { state: AgentActivity.WAITING_FOR_PERMISSION },
  },
];

/**
 * A waiting owner session whose stored transcript holds the given events, by
 * default a tool output, a pending permission request and waiting activity.
 * The test delivers later transcript events over the mocked WatchSession
 * stream.
 */
function focusTransport(initialEvents: FixtureEvent[] = focusEvents) {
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
  const events = initialEvents.map((event, index) =>
    transcriptEvent(BigInt(index + 1), event),
  );
  let nextSequence = BigInt(events.length + 1);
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

type ToolContentInit = MessageInitShape<typeof ToolCallContentSchema>;

const RESOURCE_TOOL_ID = "tool-resources";

function resourceLink(title: string): ToolContentInit {
  return {
    content: {
      case: "block",
      value: {
        block: {
          case: "resourceLink",
          value: {
            uri: `https://example.com/${title.toLowerCase()}`,
            name: title,
            title,
          },
        },
      },
    },
  };
}

function unsupported(raw: string): ToolContentInit {
  return {
    content: {
      case: "block",
      value: { block: { case: "unsupported", value: raw } },
    },
  };
}

function resourceToolCall(content: ToolContentInit[]): FixtureEvent {
  return {
    case: "toolCall",
    value: {
      toolCallId: RESOURCE_TOOL_ID,
      title: "Fetch resources",
      kind: ToolKind.EXECUTE,
      status: ToolCallStatus.IN_PROGRESS,
      content,
    },
  };
}

function resourceToolUpdate(content: ToolContentInit[]): FixtureEvent {
  return {
    case: "toolCallUpdate",
    value: { toolCallId: RESOURCE_TOOL_ID, content: { items: content } },
  };
}

describe("footnotes in mixed messages", () => {
  const agent = (
    block: MessageInitShape<typeof ContentBlockSchema>["block"],
  ): FixtureEvent => ({
    case: "agentMessageChunk",
    value: { content: { block } },
  });
  const text = (value: string) => agent({ case: "text", value });
  const turn: FixtureEvent = {
    case: "userMessageChunk",
    value: { content: { block: { case: "text", value: "Next" } } },
  };
  const history = [
    text("Adjacent[^n]"),
    text("\n\n[^n]: First note"),
    turn,
    text("Resource[^n] and [analysis][r]"),
    agent({
      case: "resourceLink",
      value: { name: "Report", uri: "https://example.com/report" },
    }),
    text("\n\n[^n]: Second note\n\n[r]: https://example.com/analysis"),
    turn,
    text("Unsupported[^n]"),
    agent({ case: "unsupported", value: '{"example":1}' }),
  ];
  const last = text("\n\n[^n]: Third note");

  for (const live of [true, false]) {
    test(`links notes within their message during ${live ? "streaming" : "replay"}`, async () => {
      const { transport, sessionId, deliver } = focusTransport(
        live ? history : [...history, last],
      );
      renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
      const messages = await screen.findAllByRole("article", {
        name: "Agent message",
      });
      expect(messages).toHaveLength(3);
      const disclosure = within(messages[2]!).getByRole("button", {
        name: "Content that the console cannot show",
      });
      fireEvent.click(disclosure);
      disclosure.focus();
      if (live) {
        expect(messages[2]!.textContent).toContain("Unsupported[^n]");
        await act(async () => deliver(last));
        await waitFor(() =>
          expect(messages[2]!.textContent).toContain("Third note"),
        );
      }
      expect(document.activeElement).toBe(disclosure);
      expect(disclosure.getAttribute("aria-expanded")).toBe("true");
      for (const [index, message] of messages.entries()) {
        const refs = message.querySelectorAll("a[data-footnote-ref]");
        const returns = message.querySelectorAll("a[data-footnote-backref]");
        expect(refs).toHaveLength(1);
        expect(returns).toHaveLength(1);
        const note = message.querySelector(".footnotes li")!;
        expect(note.textContent).toContain(
          ["First note", "Second note", "Third note"][index],
        );
        expect(
          document.getElementById(refs[0]!.getAttribute("href")!.slice(1)),
        ).toBe(note);
        expect(
          document.getElementById(returns[0]!.getAttribute("href")!.slice(1)),
        ).toBe(refs[0]);
      }
      for (const name of ["Report", "analysis"]) {
        const link = within(messages[1]!).getByRole("link", { name });
        expect(link.getAttribute("href")).toBe(
          `https://example.com/${name.toLowerCase()}`,
        );
      }
    });
  }
});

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

describe("tool content identity after a streamed update reorders it", () => {
  const linkNames = (tool: HTMLElement) =>
    within(tool)
      .getAllByRole("link")
      .map((link) => link.textContent);

  test("keeps focus on a resource link when a tool update reorders its content", async () => {
    const alpha = resourceLink("Alpha");
    const beta = resourceLink("Beta");
    const gamma = resourceLink("Gamma");
    const { transport, sessionId, deliver } = focusTransport([
      resourceToolCall([alpha, beta]),
    ]);
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const tool = await screen.findByRole("article", {
      name: "Tool call: Fetch resources",
    });
    fireEvent.click(
      within(tool).getByRole("button", { name: "Input and output" }),
    );
    const betaLink = within(tool).getByRole("link", { name: "Beta" });
    await act(async () => {
      betaLink.focus();
    });
    expect(document.activeElement).toBe(betaLink);

    await act(async () => {
      deliver({
        case: "toolCallUpdate",
        value: { toolCallId: RESOURCE_TOOL_ID, title: "Fetch renamed" },
      });
    });
    await waitFor(() =>
      expect(
        screen.getByRole("article", { name: "Tool call: Fetch renamed" }),
      ).toBe(tool),
    );
    expect(document.activeElement).toBe(betaLink);

    await act(async () => {
      deliver(resourceToolUpdate([gamma, alpha, beta]));
    });
    await waitFor(() =>
      expect(linkNames(tool)).toEqual(["Gamma", "Alpha", "Beta"]),
    );
    expect(within(tool).getByRole("link", { name: "Beta" })).toBe(betaLink);
    expect(document.activeElement).toBe(betaLink);

    await act(async () => {
      deliver(resourceToolUpdate([gamma, beta, alpha]));
    });
    await waitFor(() =>
      expect(linkNames(tool)).toEqual(["Gamma", "Beta", "Alpha"]),
    );
    expect(within(tool).getByRole("link", { name: "Beta" })).toBe(betaLink);
    expect(document.activeElement).toBe(betaLink);
  });

  test("keeps focus on a resource link when a swap moves its element", async () => {
    const alpha = resourceLink("Alpha");
    const beta = resourceLink("Beta");
    const { transport, sessionId, deliver } = focusTransport([
      resourceToolCall([alpha, beta]),
    ]);
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const tool = await screen.findByRole("article", {
      name: "Tool call: Fetch resources",
    });
    fireEvent.click(
      within(tool).getByRole("button", { name: "Input and output" }),
    );
    const alphaLink = within(tool).getByRole("link", { name: "Alpha" });
    await act(async () => {
      alphaLink.focus();
    });
    expect(document.activeElement).toBe(alphaLink);

    await act(async () => {
      deliver(resourceToolUpdate([beta, alpha]));
    });
    await waitFor(() => expect(linkNames(tool)).toEqual(["Beta", "Alpha"]));
    expect(within(tool).getByRole("link", { name: "Alpha" })).toBe(alphaLink);
    expect(document.activeElement).toBe(alphaLink);
  });

  test("keeps footnote IDs for a tool text block when an update reorders content", async () => {
    const textBlock = (name: string): ToolContentInit => ({
      content: {
        case: "block",
        value: {
          block: {
            case: "text",
            value: `${name} reference[^note].\n\n[^note]: ${name} note.`,
          },
        },
      },
    });
    const alpha = textBlock("Alpha");
    const beta = textBlock("Beta");
    const gamma = textBlock("Gamma");
    const { transport, sessionId, deliver } = focusTransport([
      resourceToolCall([alpha, beta]),
    ]);
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const tool = await screen.findByRole("article", {
      name: "Tool call: Fetch resources",
    });
    fireEvent.click(
      within(tool).getByRole("button", { name: "Input and output" }),
    );
    const block = (name: string) =>
      [...tool.querySelectorAll(".markdown")].find((element) =>
        element.textContent?.includes(`${name} reference`),
      )!;
    const alphaBefore = block("Alpha");
    const alphaTarget = alphaBefore
      .querySelector("a[data-footnote-ref]")
      ?.getAttribute("href");
    expect(alphaTarget).toBeTruthy();
    expect(alphaBefore.querySelector(".footnotes li")?.id).toBe(
      alphaTarget!.slice(1),
    );
    const betaTarget = block("Beta")
      .querySelector("a[data-footnote-ref]")
      ?.getAttribute("href");
    expect(betaTarget).toBeTruthy();
    expect(betaTarget).not.toBe(alphaTarget);

    await act(async () => {
      deliver(resourceToolUpdate([gamma, alpha, beta]));
    });
    await waitFor(() => expect(block("Gamma")).toBeTruthy());
    const alphaAfter = block("Alpha");
    expect(alphaAfter.querySelector(".footnotes li")?.id).toBe(
      alphaTarget!.slice(1),
    );
    expect(
      alphaAfter.querySelector("a[data-footnote-ref]")?.getAttribute("href"),
    ).toBe(alphaTarget);
    expect(alphaAfter.querySelector(".footnotes li")?.textContent).toContain(
      "Alpha note.",
    );
    expect(block("Beta").querySelector(".footnotes li")?.id).toBe(
      betaTarget!.slice(1),
    );
  });

  test("keeps an expanded unsupported-content disclosure with its content", async () => {
    const a = unsupported('{"block":"a"}');
    const b = unsupported('{"block":"b"}');
    const c = unsupported('{"block":"c"}');
    const { transport, sessionId, deliver } = focusTransport([
      resourceToolCall([a, b]),
    ]);
    renderConsole(sessionPath(MOCK_IDS.acme, sessionId), { transport });
    const tool = await screen.findByRole("article", {
      name: "Tool call: Fetch resources",
    });
    fireEvent.click(
      within(tool).getByRole("button", { name: "Input and output" }),
    );
    const disclosures = () =>
      within(tool).getAllByRole("button", {
        name: "Content that the console cannot show",
      });
    const expanded = () =>
      disclosures().map((button) => button.getAttribute("aria-expanded"));
    expect(expanded()).toEqual(["false", "false"]);
    fireEvent.click(disclosures()[0]!);
    expect(expanded()).toEqual(["true", "false"]);
    expect(within(tool).getByText('{"block":"a"}')).toBeTruthy();

    await act(async () => {
      deliver(resourceToolUpdate([c, a, b]));
    });
    await waitFor(() => expect(disclosures()).toHaveLength(3));
    expect(expanded()).toEqual(["false", "true", "false"]);
    expect(within(tool).queryByText('{"block":"c"}')).toBeNull();
    expect(within(tool).getByText('{"block":"a"}')).toBeTruthy();

    await act(async () => {
      deliver(resourceToolUpdate([c, b, a]));
    });
    await waitFor(() => expect(disclosures()).toHaveLength(3));
    expect(expanded()).toEqual(["false", "false", "true"]);
    expect(within(tool).getByText('{"block":"a"}')).toBeTruthy();
  });
});
