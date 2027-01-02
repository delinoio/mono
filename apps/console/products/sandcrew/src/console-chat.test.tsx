// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  AgentActivity,
  ConfigOptionCategory,
  ConfigOptionSchema,
  type ConfigOption,
  InputRejectionReason,
  PermissionOptionKind,
  PermissionResponseSchema,
  PermissionOptionSchema,
  PermissionOutcome,
  SessionModeSchema,
  StopReason,
  ToolCallStatus,
  ToolKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  PermissionMode,
  SessionEndReason,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  GetSessionResponseSchema,
  ListSessionEventsResponseSchema,
  SessionSchema,
  SessionService,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type GetSessionResponse,
  type ListSessionEventsResponse,
  type Session,
  type TranscriptEvent,
  type WatchSessionResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { QueryClient } from "@tanstack/react-query";
import type { Window as HappyDOMWindow } from "happy-dom";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ChatItemView } from "./components/chat-items.tsx";
import { ChatItemKind, type PermissionItem } from "./transcript.ts";
import {
  createMockTransport,
  LONG_UNKNOWN_UPDATE_JSON,
  MOCK_IDS,
  MOCK_USER,
} from "./mock/mock-api.ts";
import { sessionPath } from "./router.tsx";
import { STREAM_IDLE_TIMEOUT_MS } from "./streams.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  INCOMPLETE_REPLY_MESSAGE,
  choose,
  click,
  holdResponse,
  isDisabled,
  recording,
  renderConsole,
  settle,
  testQueryClient,
  type,
  withReplySession,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("chat view", () => {
  const chatPath = `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`;

  function withConfigOptions(
    base: Transport,
    options: ConfigOption[],
  ): Transport {
    const rewrite = (event: TranscriptEvent): TranscriptEvent =>
      event.event.case === "configOptions"
        ? {
            ...event,
            event: {
              ...event.event,
              value: { ...event.event.value, options },
            },
          }
        : event;
    return {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session?.agent) session.agent.configOptions = options;
        }
        if (method.name === "ListSessionEvents") {
          const { events } = response.message as ListSessionEventsResponse;
          return {
            ...response,
            message: { ...response.message, events: events.map(rewrite) },
          } as never;
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              yield event.case === "transcriptEvent"
                ? {
                    ...message,
                    event: { ...event, value: rewrite(event.value) },
                  }
                : message;
            }
          })(),
        } as never;
      },
    };
  }

  test("shows a session change missed before the chat stream reconnects", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession" && watches > 1) {
          const metadata = response.message as GetSessionResponse;
          metadata.session = {
            ...metadata.session!,
            state: SessionState.ENDED,
            endReason: SessionEndReason.AGENT_EXITED,
          };
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession" || ++watches > 1) return response;
        // The first stream fails after it caught up.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                throw new ConnectError("connection reset", Code.Unavailable);
              }
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const messages = () =>
      within(transcript)
        .getAllByRole("article", { name: "Your message" })
        .map((element) => element.textContent);
    const before = messages();
    expect(
      await screen.findByRole(
        "region",
        { name: "Session ended" },
        {
          timeout: 3000,
        },
      ),
    ).toBeTruthy();
    expect(messages()).toEqual(before);
    expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
  });

  test("retires Stop when the agent exits before session metadata catches up", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.activeSession,
    };
    const { session: initial } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const running: Session = { ...initial!, state: SessionState.RUNNING };
    const ended: Session = {
      ...running,
      state: SessionState.ENDED,
      endReason: SessionEndReason.AGENT_EXITED,
    };
    const deliver = holdResponse();
    const reconnect = holdResponse();
    let watches = 0;
    let endedMetadata = false;
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        getSession() {
          return { session: endedMetadata ? ended : running };
        },
        listSessionEvents() {
          return {
            events: [
              create(TranscriptEventSchema, {
                sequence: 1n,
                event: {
                  case: "sessionState",
                  value: { state: AgentActivity.WORKING },
                },
              }),
            ],
          };
        },
        async *watchSession(_request, { signal }) {
          watches++;
          if (watches === 1) {
            await deliver.promise;
            if (signal.aborted) return;
            yield create(WatchSessionResponseSchema, {
              event: {
                case: "transcriptEvent",
                value: create(TranscriptEventSchema, {
                  sequence: 2n,
                  event: {
                    case: "turnEnded",
                    value: { stopReason: StopReason.END_TURN },
                  },
                }),
              },
            });
            yield create(WatchSessionResponseSchema, {
              event: {
                case: "transcriptEvent",
                value: create(TranscriptEventSchema, {
                  sequence: 3n,
                  event: {
                    case: "agentExited",
                    value: { exitCodeUnsigned: 7 },
                  },
                }),
              },
            });
            throw new ConnectError("connection reset", Code.Unavailable);
          }
          await reconnect.promise;
          if (signal.aborted) return;
          endedMetadata = true;
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const fixtureMethods = ["GetSession", "ListSessionEvents"];
    const transport: Transport = {
      unary(method, ...args) {
        return fixtureMethods.includes(method.name)
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(chatPath, { transport });
      });
      await advance(100);
      // Before the exit the running metadata and working activity show Stop.
      expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();
      expect(watches).toBe(1);

      await act(async () => deliver.resolve());
      await advance(100);
      expect(screen.getByText("The agent exited with code 7.")).toBeTruthy();
      expect(screen.getByText("Reconnecting to the session…")).toBeTruthy();
      // The stale metadata still reports a running session, but the
      // transcript confirmed that the agent exited, so there is no turn to
      // stop. Do not activate Stop.
      expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();

      await advance(1_000);
      expect(watches).toBe(2);
      await act(async () => reconnect.resolve());
      await advance(100);
      expect(
        screen.getByRole("region", { name: "Session ended" }),
      ).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    } finally {
      deliver.resolve();
      reconnect.resolve();
      cleanup();
      rs.useRealTimers();
    }
  });

  test("resumes after the final transcript event when a chat stream closes cleanly", async () => {
    const requested: bigint[] = [];
    const message = (sequence: bigint) =>
      create(TranscriptEventSchema, {
        sequence,
        event: {
          case: "agentMessageChunk",
          value: {
            content: { block: { case: "text", value: String(sequence) } },
          },
        },
      });
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        listSessionEvents() {
          return { events: [message(1n), message(2n)] };
        },
        async *watchSession({ afterSequence }) {
          requested.push(afterSequence);
          if (requested.length > 1) return;
          // A clean end after one second reopens the stream without a delay.
          await new Promise((resolve) => setTimeout(resolve, 1_200));
          yield { event: { case: "caughtUp", value: {} } } as const;
          for (const sequence of [3n, 4n, 5n]) {
            yield {
              event: { case: "transcriptEvent", value: message(sequence) },
            } as const;
          }
        },
      }),
    );
    const base = createMockTransport();
    const transport: Transport = {
      unary(method, ...args) {
        return (method.name === "ListSessionEvents" ? fixture : base).unary(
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
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    try {
      await act(async () => {
        renderConsole(chatPath, { transport });
      });
      await act(async () => rs.advanceTimersByTimeAsync(100));
      expect(requested).toEqual([2n]);
      await act(async () => rs.advanceTimersByTimeAsync(1_200));
      expect(requested).toEqual([2n, 5n]);
      expect(
        screen.getByRole("region", { name: "Transcript" }).textContent,
      ).toContain("12345");
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("reconnects a chat stream that stops delivering frames and resumes after the last sequence", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const requested: bigint[] = [];
    let stalledEvents = 0;
    const transport: Transport = {
      ...base,
      async stream(method, signal, timeout, header, input, contextValues) {
        // The request is the first item of the input stream.
        const seen = (async function* () {
          for await (const request of input) {
            if (method.name === "WatchSession") {
              requested.push(
                (request as { afterSequence: bigint }).afterSequence,
              );
            }
            yield request;
          }
        })();
        const response = await base.stream(
          method,
          signal,
          timeout,
          header,
          seen as typeof input,
          contextValues,
        );
        if (method.name !== "WatchSession") return response;
        if (requested.length > 1) return response;
        // The first stream catches up and then goes silent without ending.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                stalledEvents++;
                await new Promise<void>((resolve) =>
                  signal?.addEventListener("abort", () => resolve(), {
                    once: true,
                  }),
                );
                return;
              }
            }
          })(),
        };
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(chatPath, { transport });
      });
      await advance(100);
      expect(stalledEvents).toBe(1);
      expect(requested).toHaveLength(1);
      expect(screen.queryByText("Reconnecting to the session…")).toBeNull();

      await advance(STREAM_IDLE_TIMEOUT_MS);
      expect(screen.getByText("Reconnecting to the session…")).toBeTruthy();
      expect(requested).toHaveLength(1);

      await advance(1_000);
      expect(requested).toHaveLength(2);
      // The loaded transcript sets the cursor. The new stream resumes there
      // and does not replay the transcript from the start.
      expect(requested[0]).toBeGreaterThan(0n);
      expect(requested[1]).toBe(requested[0]);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("reloads the session after the first stream catches up", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport: recorded, calls } = recording(base);
    let caughtUp = false;
    const transport: Transport = {
      ...recorded,
      async stream(method, ...rest) {
        const response = await recorded.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                caughtUp = true;
              }
              yield message;
            }
          })(),
        };
      },
    };
    const gets = () => calls.filter((c) => c.method === "GetSession").length;
    renderConsole(chatPath, { transport });
    await screen.findByRole("region", { name: "Transcript" });
    await waitFor(() => expect(caughtUp).toBe(true));
    // The session can change between its load and the subscription, and
    // the stream does not replay session changes.
    await waitFor(() => expect(gets()).toBeGreaterThan(1));
  });

  test.each([
    { failure: "an empty reply", deadline: false },
    { failure: "a deadline error", deadline: true },
  ])(
    "keeps the chat and draft with a metadata retry when a refresh fails with $failure",
    async ({ deadline }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      let caughtUp = false;
      let failRefresh = false;
      let refreshes = 0;
      let watchAborted = false;
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "GetSession" && caughtUp) {
            refreshes++;
            if (failRefresh) {
              if (deadline) {
                throw new ConnectError(
                  "deadline exceeded",
                  Code.DeadlineExceeded,
                );
              }
              const response = await base.unary(method, ...rest);
              return {
                ...response,
                message: create(GetSessionResponseSchema),
              } as never;
            }
          }
          return base.unary(method, ...rest);
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSession") return response;
          const signal = rest[0];
          signal?.addEventListener(
            "abort",
            () => {
              watchAborted = true;
            },
            { once: true },
          );
          return {
            ...response,
            message: (async function* () {
              for await (const message of response.message) {
                if (
                  (message as WatchSessionResponse).event.case === "caughtUp"
                ) {
                  caughtUp = true;
                  failRefresh = true;
                }
                yield message;
              }
            })(),
          };
        },
      };
      renderConsole(chatPath, { transport });
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      const field = screen.getByRole("textbox", { name: "Message" });
      await waitFor(() => expect(isDisabled(field)).toBe(false));
      const draft = "Twelve chars";
      expect(draft).toHaveLength(12);
      await type(field, draft);
      await waitFor(() => expect(caughtUp).toBe(true));
      await waitFor(() => expect(refreshes).toBeGreaterThan(0));

      const notice = await screen.findByText(/The last refresh failed/);
      expect(notice.closest('[role="alert"]')).not.toBeNull();
      // The failed refresh keeps the chat, its draft and its live stream.
      expect(screen.getByRole("region", { name: "Transcript" })).toBe(
        transcript,
      );
      expect(
        (
          screen.getByRole("textbox", {
            name: "Message",
          }) as HTMLTextAreaElement
        ).value,
      ).toBe(draft);
      expect(watchAborted).toBe(false);

      // The metadata retry reads the session again and clears the notice
      // while the draft stays.
      failRefresh = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(refreshes).toBeGreaterThan(1));
      await waitFor(() =>
        expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
      );
      expect(
        (
          screen.getByRole("textbox", {
            name: "Message",
          }) as HTMLTextAreaElement
        ).value,
      ).toBe(draft);
    },
  );

  test("shows a stopped chat stream inside the transcript, before its end", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        // The stream ends with a terminal error after it caught up.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                throw new ConnectError("gone", Code.NotFound);
              }
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const notice = await within(transcript).findByRole("alert");
    expect(notice.textContent).toContain("Live updates stopped.");
    // A reader who follows the end of a long chat sees the notice there, so
    // it follows the last message and precedes the end marker. A second
    // notice above the transcript would be out of view.
    expect(
      screen
        .getAllByRole("alert")
        .filter((alert) => alert.textContent?.includes("Live updates stopped")),
    ).toEqual([notice]);
    const last = transcript.lastElementChild!;
    expect(notice.nextElementSibling).toBe(last);
    expect(last.childElementCount).toBe(0);
    expect(
      within(transcript)
        .getAllByRole("article")
        .at(-1)!
        .compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      within(notice).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
  });

  test("surfaces reconnect and paused-session recovery at the end of a followed long chat", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.pausedSession,
    };
    const { session: paused } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const running: Session = {
      ...paused!,
      state: SessionState.RUNNING,
      pausedAt: undefined,
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    };
    const events = Array.from({ length: 65 }, (_, index) => [
      create(TranscriptEventSchema, {
        sequence: BigInt(index * 2 + 1),
        event: {
          case: "userMessageChunk",
          value: {
            content: {
              block: { case: "text", value: `Question ${index + 1}` },
            },
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: BigInt(index * 2 + 2),
        event: {
          case: "agentMessageChunk",
          value: {
            content: {
              block: { case: "text", value: `Paragraph ${index + 1}` },
            },
          },
        },
      }),
    ]).flat();
    events.push(
      create(TranscriptEventSchema, {
        sequence: 131n,
        event: {
          case: "sessionState",
          value: { state: AgentActivity.WORKING },
        },
      }),
    );
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          return {
            ...response,
            message: { ...(response.message as object), session: running },
          } as never;
        }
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
        watches++;
        if (watches === 1) {
          // The first watch catches up and then goes silent without ending.
          return {
            ...response,
            message: (async function* () {
              yield create(WatchSessionResponseSchema, {
                event: { case: "caughtUp", value: {} },
              });
              await new Promise<void>((resolve) => {
                if (rest[0]?.aborted) resolve();
                else {
                  rest[0]?.addEventListener("abort", () => resolve(), {
                    once: true,
                  });
                }
              });
            })(),
          } as never;
        }
        // The reopened watch delivers the paused snapshot, then stops with a
        // terminal stream error.
        return {
          ...response,
          message: (async function* () {
            yield create(WatchSessionResponseSchema, {
              event: { case: "session", value: paused! },
            });
            throw new ConnectError("permission denied", Code.PermissionDenied);
          })(),
        } as never;
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    const scrolls: Element[] = [];
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      scrolls.push(this);
    };
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
          transport,
        });
      });
      await advance(100);
      const transcript = screen.getByRole("region", {
        name: "Transcript",
      });
      expect(within(transcript).getByText("Paragraph 65")).toBeTruthy();
      expect(watches).toBe(1);
      expect(screen.queryByText("Reconnecting to the session…")).toBeNull();

      // Remove the scrolls from the initial load so the assertions below
      // check that the notices themselves keep the followed end in view.
      scrolls.length = 0;
      await advance(STREAM_IDLE_TIMEOUT_MS);
      const reconnecting = within(transcript).getByText(
        "Reconnecting to the session…",
      );
      expect(transcript.lastElementChild!.previousElementSibling).toBe(
        reconnecting,
      );
      expect(scrolls.at(-1)).toBe(transcript.lastElementChild);

      scrolls.length = 0;
      await advance(1_000);
      await advance(100);
      expect(watches).toBe(2);
      const stopped = within(transcript).getByRole("alert");
      expect(stopped.textContent).toContain("Live updates stopped.");
      const stateBanner = within(transcript).getByRole("status", {
        name: "Session state",
      });
      expect(stateBanner.textContent).toContain(
        "The wait to resume it exceeded the runner profile's limit",
      );
      const resumeAgain = within(stateBanner).getByRole("button", {
        name: "Resume again",
      });
      expect(resumeAgain).toBeTruthy();
      expect(
        within(stopped).getByRole("button", { name: "Try again" }),
      ).toBeTruthy();
      expect(screen.getAllByRole("status", { name: "Session state" })).toEqual([
        stateBanner,
      ]);
      expect(
        within(transcript)
          .getAllByRole("article")
          .at(-1)!
          .compareDocumentPosition(stateBanner) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(
        stateBanner.compareDocumentPosition(stopped) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      const end = transcript.lastElementChild!;
      expect(end.childElementCount).toBe(0);
      expect(
        stopped.compareDocumentPosition(end) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(scrolls.at(-1)).toBe(end);
    } finally {
      cleanup();
      Element.prototype.scrollIntoView = originalScrollIntoView;
      rs.useRealTimers();
    }
  });

  test("replaces the chat with the not-found notice when the stream reports a missing session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let caughtUp = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        // The session is gone once the stream reported it: a metadata read
        // after that fails like the server does for a deleted session.
        if (method.name === "GetSession" && caughtUp) {
          throw new ConnectError("gone", Code.NotFound);
        }
        return base.unary(method, ...rest);
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                caughtUp = true;
                throw new ConnectError("gone", Code.NotFound);
              }
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    expect(
      await screen.findByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeTruthy();
    // No permission, Stop, Send or option action stays on the missing session.
    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Send" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Options" })).toBeNull();
  });

  test("shows every kind of transcript event", async () => {
    renderConsole(chatPath);
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const firstMessage = within(transcript).getAllByRole("article", {
      name: "Your message",
    })[0]!;
    expect(firstMessage.textContent).toContain(
      "Clone https://github.com/example/uploader",
    );
    // GitHub Flavored Markdown links a bare URL.
    expect(
      within(firstMessage)
        .getByRole("link", { name: "https://github.com/example/uploader" })
        .getAttribute("rel"),
    ).toBe("noopener noreferrer");
    // Thoughts start collapsed.
    expect(
      within(transcript)
        .getByRole("button", { name: "Thought" })
        .getAttribute("aria-expanded"),
    ).toBe("false");
    expect(
      within(transcript).getByRole("article", { name: "Plan" }),
    ).toBeTruthy();
    expect(within(transcript).getByText("fixed").tagName).toBe("STRONG");
    const link = within(transcript).getByRole("link", { name: "the docs" });
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    expect(link.getAttribute("target")).toBe("_blank");
    const diff = within(transcript).getByLabelText(
      "Changes in uploader/upload_test.go",
    );
    expect(diff.tabIndex).toBe(0);
    expect(diff.querySelector('[data-line="added"]')?.textContent).toContain(
      "+ \twaitForRetry(t)",
    );
    expect(within(transcript).getByText("Auto-approved")).toBeTruthy();
    expect(
      within(transcript).getByText(/The agent rejected an option/),
    ).toBeTruthy();
    expect(
      within(transcript).getByRole("button", {
        name: "Agent update: usage_update",
      }),
    ).toBeTruthy();
    expect(within(transcript).getByText("Turn ended")).toBeTruthy();
    // The seeded input rejection and agent exit render as notices, and the
    // chat stays live with its pending permission.
    expect(
      within(transcript).getByText(
        "The agent did not accept an input: no active turn",
      ),
    ).toBeTruthy();
    expect(
      within(transcript).getByText("The agent exited with code 0."),
    ).toBeTruthy();
    expect(within(transcript).getByText(/Ask before tools run/)).toBeTruthy();
    const tool = within(transcript).getByRole("article", {
      name: "Tool call: go test ./...",
    });
    expect(within(tool).getByText("Pending")).toBeTruthy();
  });

  test("falls back to the supplied name when a resource link title is blank", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const session = create(SessionSchema, {
      sessionId: MOCK_IDS.activeSession,
      organizationId: ACME,
      ownerUserId: MOCK_USER,
      label: "Resource link labels",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.WAITING_FOR_INPUT,
      permissionMode: PermissionMode.ASK,
    });
    const events = [
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-resource-labels",
            title: "Read linked resources",
            kind: ToolKind.FETCH,
            status: ToolCallStatus.COMPLETED,
            content: [
              {
                uri: "http://localhost:3000/empty-title",
                name: "empty-title.txt",
                title: "",
              },
              {
                uri: "http://localhost:3000/blank-title",
                name: "blank-title.txt",
                title: "   ",
              },
              {
                uri: "http://localhost:3000/visible-title",
                name: "visible-title.txt",
                title: "Visible title",
              },
            ].map((value) => ({
              content: {
                case: "block" as const,
                value: { block: { case: "resourceLink" as const, value } },
              },
            })),
          },
        },
      }),
    ];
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
        // A silent watch stream that caught up and sends no further events.
        return {
          ...response,
          message: (async function* () {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    const tool = await screen.findByRole("article", {
      name: "Tool call: Read linked resources",
    });
    fireEvent.click(
      within(tool).getByRole("button", { name: "Input and output" }),
    );
    expect(
      within(tool)
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual(["empty-title.txt", "blank-title.txt", "Visible title"]);
    for (const name of [
      "empty-title.txt",
      "blank-title.txt",
      "Visible title",
    ]) {
      const link = within(tool).getByRole("link", { name });
      link.focus();
      expect(document.activeElement).toBe(link);
    }
  });

  test("uses the localized fallback for blank tool titles and permission subjects", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const session = create(SessionSchema, {
      sessionId: MOCK_IDS.activeSession,
      organizationId: ACME,
      ownerUserId: MOCK_USER,
      label: "Blank tool titles",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.WAITING_FOR_INPUT,
      permissionMode: PermissionMode.ASK,
    });
    const events = [
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-blank-title",
            title: "   ",
            kind: ToolKind.EXECUTE,
            status: ToolCallStatus.IN_PROGRESS,
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: 2n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-empty-title",
            title: "",
            kind: ToolKind.READ,
            status: ToolCallStatus.COMPLETED,
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: 3n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-normal-title",
            title: "Run tests",
            kind: ToolKind.EXECUTE,
            status: ToolCallStatus.COMPLETED,
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: 4n,
        event: {
          case: "permissionRequest",
          value: {
            permissionRequestId: "perm-blank-title",
            toolCallId: "tool-blank-title",
            options: [
              {
                optionId: "allow",
                name: "Allow once",
                kind: PermissionOptionKind.ALLOW_ONCE,
              },
            ],
          },
        },
      }),
    ];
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
        // A silent watch stream that caught up and sends no further events.
        return {
          ...response,
          message: (async function* () {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() =>
      expect(
        within(transcript).getAllByRole("article", {
          name: "Tool call: Untitled",
        }),
      ).toHaveLength(2),
    );
    for (const card of within(transcript).getAllByRole("article", {
      name: "Tool call: Untitled",
    })) {
      expect(within(card).getByText("Tool call")).toBeTruthy();
    }
    const normalCard = within(transcript).getByRole("article", {
      name: "Tool call: Run tests",
    });
    expect(within(normalCard).getByText("Run tests")).toBeTruthy();
    const request = within(transcript).getByRole("article", {
      name: "Permission request for a tool call",
    });
    expect(
      within(request).getByText(
        "The agent is requesting permission for a tool call",
      ),
    ).toBeTruthy();
  });

  test("uses the task checkbox as the marker in tight and loose task lists", async () => {
    const taskLists = [
      "- [x] tight done",
      "- [ ] tight open",
      "",
      "Control bullet:",
      "",
      "- plain item",
      "",
      "Loose tasks:",
      "",
      "- [x] loose done",
      "",
      "- [ ] loose open",
    ].join("\n");
    const base = createMockTransport({ agentStepMs: 5 });
    const session = create(SessionSchema, {
      sessionId: MOCK_IDS.activeSession,
      organizationId: ACME,
      ownerUserId: MOCK_USER,
      label: "Task list markers",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      state: SessionState.WAITING_FOR_INPUT,
      permissionMode: PermissionMode.ASK,
    });
    const events = [
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "agentMessageChunk",
          value: {
            content: {
              block: { case: "text", value: taskLists },
            },
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: 2n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-task-lists",
            title: "List task markers",
            kind: ToolKind.EXECUTE,
            status: ToolCallStatus.COMPLETED,
            content: [
              {
                content: {
                  case: "block",
                  value: { block: { case: "text", value: taskLists } },
                },
              },
            ],
            rawOutput: '{"result":"ok"}',
          },
        },
      }),
    ];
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
        // A silent watch stream that caught up and sends no further events.
        return {
          ...response,
          message: (async function* () {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
          })(),
        } as never;
      },
    };
    const style = document.createElement("style");
    style.textContent = readFileSync(
      new URL("./index.css", import.meta.url),
      "utf8",
    );
    document.head.append(style);
    try {
      renderConsole(chatPath, { transport });
      const message = await screen.findByRole("article", {
        name: "Agent message",
      });
      const tool = await screen.findByRole("article", {
        name: "Tool call: List task markers",
      });
      fireEvent.click(
        within(tool).getByRole("button", { name: "Input and output" }),
      );
      const markers = (root: HTMLElement) =>
        [...root.querySelectorAll("li")].map((item) => ({
          text: item.textContent?.trim(),
          checkboxOnly: window.getComputedStyle(item).listStyle === "none",
        }));
      const expected = [
        { text: "tight done", checkboxOnly: true },
        { text: "tight open", checkboxOnly: true },
        { text: "plain item", checkboxOnly: false },
        { text: "loose done", checkboxOnly: true },
        { text: "loose open", checkboxOnly: true },
      ];
      expect(markers(message)).toEqual(expected);
      expect(markers(tool)).toEqual(expected);
    } finally {
      style.remove();
    }
  });

  test("heads the transcript so that message headings skip no level", async () => {
    renderConsole(chatPath);
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    expect(
      within(transcript).getByRole("heading", { level: 2 }).textContent,
    ).toBe("Transcript");
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
  });

  test("shows raw agent JSON as text inside a collapsed section", async () => {
    renderConsole(chatPath);
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const toggle = within(transcript).getByRole("button", {
      name: "Agent update: usage_update",
    });
    await click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(within(transcript).getByText(LONG_UNKNOWN_UPDATE_JSON)).toBeTruthy();
  });

  test("labels unnamed permission choices and answers by their original IDs", async () => {
    const options = [
      create(PermissionOptionSchema, {
        optionId: "allow-original-id",
        name: "",
        kind: PermissionOptionKind.ALLOW_ONCE,
      }),
      create(PermissionOptionSchema, {
        optionId: "named-original-id",
        name: "Keep this label",
        kind: PermissionOptionKind.ALLOW_ALWAYS,
      }),
      create(PermissionOptionSchema, {
        optionId: "reject-original-id",
        name: "   ",
        kind: PermissionOptionKind.REJECT_ALWAYS,
      }),
    ];
    const item: PermissionItem = {
      kind: ChatItemKind.Permission,
      key: "synthetic-permission",
      permissionRequestId: "synthetic-request-id",
      toolCallId: "synthetic-tool-call-id",
      toolTitle: "synthetic command",
      options,
      response: undefined,
    };
    let answered: [string, string] | undefined;
    const pending = render(
      <ChatItemView
        item={item}
        actions={{
          answer: async (requestId, optionId) => {
            answered = [requestId, optionId];
          },
        }}
      />,
    );
    expect(
      screen.getAllByRole("button").map((button) => button.textContent),
    ).toEqual(["Allow once", "Keep this label", "Always reject"]);
    await click(screen.getByRole("button", { name: "Allow once" }));
    expect(answered).toEqual(["synthetic-request-id", "allow-original-id"]);
    pending.unmount();

    render(
      <ChatItemView
        item={item}
        actions={{
          answer: async () => undefined,
          acceptedOption: () => "reject-original-id",
        }}
      />,
    );
    expect(screen.getByText("Answer: Always reject")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    cleanup();

    render(
      <ChatItemView
        item={{
          ...item,
          response: create(PermissionResponseSchema, {
            outcome: PermissionOutcome.SELECTED,
            optionId: "reject-original-id",
          }),
        }}
        actions={{}}
      />,
    );
    expect(screen.getByText("Answer: Always reject")).toBeTruthy();
  });

  test("distinguishes colliding permission option names by scope in buttons and answers", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const gate = holdResponse();
    const events: TranscriptEvent[] = [];
    let sequence = 0n;
    const push = (
      event: NonNullable<
        MessageInitShape<typeof TranscriptEventSchema>["event"]
      >,
    ) => {
      sequence += 1n;
      events.push(create(TranscriptEventSchema, { sequence, event }));
    };
    const request = (
      permissionRequestId: string,
      toolCallId: string,
      title: string,
      options: {
        optionId: string;
        name: string;
        kind: PermissionOptionKind;
      }[],
      selected?: string,
    ) => {
      push({
        case: "toolCall",
        value: {
          toolCallId,
          title,
          kind: ToolKind.EXECUTE,
          status: ToolCallStatus.PENDING,
        },
      });
      push({
        case: "permissionRequest",
        value: { permissionRequestId, toolCallId, options },
      });
      if (selected !== undefined) {
        push({
          case: "permissionResponse",
          value: {
            permissionRequestId,
            outcome: PermissionOutcome.SELECTED,
            optionId: selected,
          },
        });
      }
    };
    const colliding = [
      {
        optionId: "allow-once",
        name: "Allow",
        kind: PermissionOptionKind.ALLOW_ONCE,
      },
      {
        optionId: "allow-always",
        name: "Allow",
        kind: PermissionOptionKind.ALLOW_ALWAYS,
      },
    ];
    request(
      "perm-history-once",
      "tool-history-once",
      "Replay once",
      colliding,
      "allow-once",
    );
    request(
      "perm-history-always",
      "tool-history-always",
      "Replay always",
      colliding,
      "allow-always",
    );
    request("perm-control", "tool-control", "Control", [
      {
        optionId: "control-once",
        name: "Allow",
        kind: PermissionOptionKind.ALLOW_ONCE,
      },
      {
        optionId: "control-always",
        name: "Allow always",
        kind: PermissionOptionKind.ALLOW_ALWAYS,
      },
    ]);
    request("perm-pending", "tool-pending", "Pending", colliding);
    sequence += 1n;
    const streamedResponse = create(TranscriptEventSchema, {
      sequence,
      event: {
        case: "permissionResponse",
        value: {
          permissionRequestId: "perm-pending",
          outcome: PermissionOutcome.SELECTED,
          optionId: "allow-always",
        },
      },
    });
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        listSessionEvents() {
          return { events, nextSequence: 0n };
        },
        async *watchSession({ afterSequence }) {
          for (const event of events) {
            if (event.sequence > afterSequence) {
              yield {
                event: { case: "transcriptEvent", value: event },
              } as const;
            }
          }
          yield { event: { case: "caughtUp", value: {} } } as const;
          await gate.promise;
          yield {
            event: { case: "transcriptEvent", value: streamedResponse },
          } as const;
        },
      }),
    );
    const transport: Transport = {
      ...base,
      unary(method, ...args) {
        return (method.name === "ListSessionEvents" ? fixture : base).unary(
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
    renderConsole(chatPath, { transport });
    const historyOnce = await screen.findByRole("article", {
      name: "Permission request for Replay once",
    });
    expect(
      within(historyOnce).getByText("Answer: Allow (one time)"),
    ).toBeTruthy();
    const historyAlways = await screen.findByRole("article", {
      name: "Permission request for Replay always",
    });
    expect(
      within(historyAlways).getByText("Answer: Allow (always)"),
    ).toBeTruthy();
    const control = await screen.findByRole("article", {
      name: "Permission request for Control",
    });
    expect(
      within(control)
        .getAllByRole("button")
        .map((button) => button.textContent),
    ).toEqual(["Allow", "Allow always"]);
    const pending = await screen.findByRole("article", {
      name: "Permission request for Pending",
    });
    expect(
      within(pending)
        .getAllByRole("button")
        .map((button) => button.textContent),
    ).toEqual(["Allow (one time)", "Allow (always)"]);
    await act(async () => {
      gate.resolve();
    });
    await waitFor(() =>
      expect(within(pending).getByText("Answer: Allow (always)")).toBeTruthy(),
    );
    expect(within(pending).queryByRole("button")).toBeNull();
  });

  test("answers a permission request with one button per option", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(
      within(request)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["Allow once", "Always allow", "Reject"]);
    expect(
      within(request)
        .getAllByRole("button")
        .map((button) => button.getAttribute("data-kind")),
    ).toEqual(["allow-once", "allow-always", "reject-once"]);
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(
      calls.find((c) => c.method === "AnswerPermission")?.input,
    ).toMatchObject({
      permissionRequestId: "perm-2",
      optionId: "allow",
    });
    await waitFor(() =>
      expect(
        within(request).queryByRole("button", { name: "Allow once" }),
      ).toBeNull(),
    );
    expect(await screen.findByText("The command finished.")).toBeTruthy();
  });

  test("announces a newly streamed permission request without moving focus from the composer", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const initialEvents = [
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "agentMessageChunk",
          value: {
            content: {
              block: { case: "text", value: "The storage layer is ready." },
            },
          },
        },
      }),
    ];
    const sessionFields = {
      sessionId: MOCK_IDS.activeSession,
      organizationId: ACME,
      ownerUserId: MOCK_USER,
      label: "Fix the flaky upload test",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      permissionMode: PermissionMode.ASK,
    };
    let nextSequence = 2n;
    let sessionState = SessionState.RUNNING;
    const live: WatchSessionResponse[] = [];
    const updates = new EventTarget();
    const enqueue = (response: WatchSessionResponse) => {
      live.push(response);
      updates.dispatchEvent(new Event("frame"));
    };
    const publishEvent = (
      event: NonNullable<
        MessageInitShape<typeof TranscriptEventSchema>["event"]
      >,
    ) => {
      enqueue(
        create(WatchSessionResponseSchema, {
          event: {
            case: "transcriptEvent",
            value: create(TranscriptEventSchema, {
              sequence: nextSequence++,
              event,
            }),
          },
        }),
      );
    };
    const publishSession = (state: SessionState) => {
      sessionState = state;
      enqueue(
        create(WatchSessionResponseSchema, {
          event: {
            case: "session",
            value: create(SessionSchema, { ...sessionFields, state }),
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
              state: sessionState,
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
    renderConsole(chatPath, { transport });
    const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: "Message",
    });
    await waitFor(() => expect(field.disabled).toBe(false));
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    expect(
      await within(transcript).findByText("The storage layer is ready."),
    ).toBeTruthy();
    field.focus();
    expect(document.activeElement).toBe(field);
    const liveStatusTexts = () =>
      Array.from(document.querySelectorAll('[role="status"], [aria-live]')).map(
        (element) => element.textContent ?? "",
      );
    expect(
      liveStatusTexts().some((text) => text.includes("requesting permission")),
    ).toBe(false);

    await act(async () => {
      publishEvent({
        case: "toolCall",
        value: {
          toolCallId: "tool-live",
          title: "go test ./...",
          kind: ToolKind.EXECUTE,
          status: ToolCallStatus.IN_PROGRESS,
        },
      });
    });
    expect(
      await within(transcript).findByRole("article", {
        name: "Tool call: go test ./...",
      }),
    ).toBeTruthy();
    expect(
      liveStatusTexts().some((text) => text.includes("requesting permission")),
    ).toBe(false);
    expect(document.activeElement).toBe(field);

    await act(async () => {
      publishEvent({
        case: "permissionRequest",
        value: {
          permissionRequestId: "perm-live",
          toolCallId: "tool-live",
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
          ],
        },
      });
    });
    const request = await within(transcript).findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(
      within(request)
        .getAllByRole("button")
        .map((button) => button.textContent),
    ).toEqual(["Allow once", "Always allow"]);
    await waitFor(() =>
      expect(
        liveStatusTexts().some((text) =>
          text.includes("The agent is requesting permission for go test ./..."),
        ),
      ).toBe(true),
    );
    expect(document.activeElement).toBe(field);

    await act(async () => {
      publishEvent({
        case: "sessionState",
        value: { state: AgentActivity.WAITING_FOR_PERMISSION },
      });
    });
    await act(async () => {
      publishSession(SessionState.WAITING_FOR_INPUT);
    });
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy(),
    );
    expect(document.activeElement).toBe(field);
    expect(
      liveStatusTexts().some((text) =>
        text.includes("The agent is requesting permission for go test ./..."),
      ),
    ).toBe(true);

    await act(async () => {
      publishSession(SessionState.DISCONNECTED);
    });
    const banner = await screen.findByRole("status", { name: "Session state" });
    expect(banner.textContent).toContain("The session's device is offline.");
    expect(document.activeElement).toBe(field);
  });

  test("marks an unanswered permission request interrupted in an ended session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "GetSession") return response;
        const { session } = response.message as GetSessionResponse;
        return {
          ...response,
          message: {
            ...response.message,
            session: {
              ...session!,
              state: SessionState.ENDED,
              endReason: SessionEndReason.DEVICE_LOST,
              endedAt: session!.createdAt,
            },
          },
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(
      await screen.findByRole("region", { name: "Session ended" }),
    ).toBeTruthy();
    expect(within(request).queryByText("Waiting for an answer.")).toBeNull();
    expect(
      within(request).getByText(
        "The request was interrupted because the session ended.",
      ),
    ).toBeTruthy();
    expect(request.className).not.toContain("chat-permission-pending");
    expect(within(request).queryByRole("button")).toBeNull();
  });

  test("shows the accepted answer of an ended session without the pending highlight", () => {
    const item: PermissionItem = {
      kind: ChatItemKind.Permission,
      key: "synthetic-ended-permission",
      permissionRequestId: "synthetic-request-id",
      toolCallId: "synthetic-tool-call-id",
      toolTitle: "synthetic command",
      options: [
        create(PermissionOptionSchema, {
          optionId: "reject-original-id",
          name: "Reject",
          kind: PermissionOptionKind.REJECT_ONCE,
        }),
      ],
      response: undefined,
    };
    render(
      <ChatItemView
        item={item}
        actions={{ ended: true, acceptedOption: () => "reject-original-id" }}
      />,
    );
    const article = screen.getByRole("article", {
      name: "Permission request for synthetic command",
    });
    expect(within(article).getByText("Answer: Reject")).toBeTruthy();
    expect(within(article).queryByText("Waiting for an answer.")).toBeNull();
    expect(article.className).not.toContain("chat-permission-pending");
  });

  test("offers only the permission options that the API accepts", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    // The control plane keeps the first 100 option IDs that are nonempty and
    // at most 500 bytes, and rejects every other answer.
    const options = [
      { optionId: "", name: "Empty ID" },
      { optionId: "x".repeat(501), name: "Long ID" },
      { optionId: "y".repeat(500), name: "Longest ID" },
      ...Array.from({ length: 101 }, (_, i) => ({
        optionId: `option-${i}`,
        name: `Choice ${i}`,
      })),
    ].map((option) =>
      create(PermissionOptionSchema, {
        ...option,
        kind: PermissionOptionKind.ALLOW_ONCE,
      }),
    );
    const widen = (event: TranscriptEvent): TranscriptEvent =>
      event.event.case === "permissionRequest"
        ? {
            ...event,
            event: {
              ...event.event,
              value: { ...event.event.value, options },
            },
          }
        : event;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessionEvents") return response;
        const { events } = response.message as ListSessionEventsResponse;
        return {
          ...response,
          message: { ...response.message, events: events.map(widen) },
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              yield event.case === "transcriptEvent"
                ? { ...message, event: { ...event, value: widen(event.value) } }
                : message;
            }
          })(),
        } as never;
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    const names = within(request)
      .getAllByRole("button")
      .map((button) => button.textContent);
    // The empty ID and the 501-byte ID are not offered; the 100 accepted
    // options end with the 98th choice, so the last two choices are dropped.
    expect(names).toHaveLength(100);
    expect(names[0]).toBe("Longest ID");
    expect(names.at(-1)).toBe("Choice 98");
    await click(within(request).getByRole("button", { name: "Choice 98" }));
    expect(
      calls.find((c) => c.method === "AnswerPermission")?.input,
    ).toMatchObject({ optionId: "option-98" });
  });

  test("offers no second choice for a permission answer that the API accepted", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    // The agent has not continued yet: the request stays pending in the
    // transcript although the API accepted its answer.
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessionEvents") {
          const { events } = response.message as ListSessionEventsResponse;
          return {
            ...response,
            message: {
              ...response.message,
              events: events.filter(
                (e) => e.event.case !== "permissionResponse",
              ),
            },
          } as never;
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              if (
                event.case === "transcriptEvent" &&
                event.value.event.case === "permissionResponse"
              ) {
                continue;
              }
              yield message;
            }
          })(),
        };
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    await waitFor(() =>
      expect(within(request).queryByRole("button")).toBeNull(),
    );
    expect(within(request).getByText("Answer: Allow once")).toBeTruthy();
    await settle();
    expect(calls.filter((c) => c.method === "AnswerPermission")).toHaveLength(
      1,
    );
  });

  test("retries a permission answer under the same client message ID", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let dropReply = true;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission" && dropReply) {
          // The first attempt fails, so its buttons stay for a retry. The
          // mock covers the dedup of an accepted answer whose reply was lost.
          dropReply = false;
          throw new ConnectError("answer reply was lost", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    await waitFor(() =>
      expect(calls.filter((c) => c.method === "AnswerPermission")).toHaveLength(
        1,
      ),
    );
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(await screen.findByText("The command finished.")).toBeTruthy();

    const answers = calls
      .filter((c) => c.method === "AnswerPermission")
      .map((c) => c.input as { clientMessageId: string; optionId: string });
    expect(answers).toHaveLength(2);
    expect(answers[0].clientMessageId).not.toBe("");
    expect(answers[1]).toMatchObject({
      clientMessageId: answers[0].clientMessageId,
      optionId: "allow",
    });
  });

  test("keeps Running and refreshes metadata when a permission retry replays Resume queued", async () => {
    const base = createMockTransport();
    // Keep the active session's outstanding permission in the transcript.
    const { session } = await createClient(SessionService, base).getSession({
      organizationId: ACME,
      sessionId: MOCK_IDS.activeSession,
    });
    const paused = { ...session!, state: SessionState.PAUSED };
    const running = { ...session!, state: SessionState.RUNNING };
    const watchUpdate = holdResponse();
    const refresh = holdResponse();
    const answers: string[] = [];
    let reads = 0;
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        async getSession() {
          if (++reads === 1) return { session: paused };
          // Keep the refresh from masking a stale write by the retry.
          await refresh.promise;
          return { session: running };
        },
        async answerPermission(request) {
          answers.push(request.clientMessageId);
          if (answers.length === 1) {
            throw new ConnectError("answer reply was lost", Code.Unavailable);
          }
          return {
            session: { ...session!, state: SessionState.RESUME_QUEUED },
          };
        },
        async *watchSession(_request, { signal }) {
          await watchUpdate.promise;
          if (signal.aborted) return;
          yield create(WatchSessionResponseSchema, {
            event: { case: "session", value: running },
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
        return method.name === "AnswerPermission" ||
          method.name === "GetSession"
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };

    try {
      renderConsole(chatPath, { transport });
      const request = within(
        await screen.findByRole("article", {
          name: "Permission request for go test ./...",
        }),
      );
      const allow = () => request.getByRole("button", { name: "Allow once" });
      await click(allow());
      await waitFor(() => expect(isDisabled(allow())).toBe(false));
      await act(async () => watchUpdate.resolve());
      await screen.findByText("Running");
      expect(reads).toBe(1);
      await click(allow());
      await request.findByText("Answer: Allow once");
      expect(answers).toHaveLength(2);
      expect(answers[1]).toBe(answers[0]);
      expect(screen.queryByText("Resume queued")).toBeNull();
      expect(screen.getByText("Running")).toBeTruthy();
      await waitFor(() => expect(reads).toBe(2));
    } finally {
      watchUpdate.resolve();
      refresh.resolve();
    }
  });

  describe("permission answer retry after leaving the chat", () => {
    interface AnswerInput {
      clientMessageId: string;
      optionId: string;
    }

    /**
     * A transport that loses the reply of the first `AnswerPermission` call.
     * With `reachApi` the mock accepts that answer before the reply is lost;
     * without it the call fails before the API. While `hide.on` is set, the
     * transcript history and stream omit permission responses, so the request
     * stays visible after the console returns to the chat.
     */
    function lostReply({ reachApi }: { reachApi: boolean }) {
      const base = createMockTransport({ agentStepMs: 5 });
      const hide = { on: true };
      const accepted: unknown[] = [];
      let first = true;
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name === "AnswerPermission" && first) {
            first = false;
            if (reachApi) await base.unary(method, ...rest);
            throw new ConnectError("answer reply was lost", Code.Unavailable);
          }
          const response = await base.unary(method, ...rest);
          if (method.name === "AnswerPermission") {
            accepted.push(response.message);
          }
          if (method.name === "ListSessionEvents" && hide.on) {
            const { events } = response.message as ListSessionEventsResponse;
            return {
              ...response,
              message: {
                ...response.message,
                events: events.filter(
                  (e) => e.event.case !== "permissionResponse",
                ),
              },
            } as never;
          }
          return response;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSession") return response;
          return {
            ...response,
            message: (async function* () {
              for await (const message of response.message) {
                const { event } = message as WatchSessionResponse;
                if (
                  hide.on &&
                  event.case === "transcriptEvent" &&
                  event.value.event.case === "permissionResponse"
                ) {
                  continue;
                }
                yield message;
              }
            })(),
          };
        },
      });
      const answers = () =>
        calls
          .filter((c) => c.method === "AnswerPermission")
          .map((c) => c.input as AnswerInput);
      return { transport, hide, answers, accepted };
    }

    async function answerAndLeave(
      transport: Transport,
      answers: () => AnswerInput[],
      option: string,
    ) {
      renderConsole(chatPath, { transport });
      const request = await screen.findByRole("article", {
        name: "Permission request for go test ./...",
      });
      await click(within(request).getByRole("button", { name: option }));
      await waitFor(() => expect(answers()).toHaveLength(1));
      await click(screen.getByRole("link", { name: "Settings" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(chatPath);
      return screen.findByRole("article", {
        name: "Permission request for go test ./...",
      });
    }

    test("replays an accepted answer under its original ID", async () => {
      const { transport, hide, answers, accepted } = lostReply({
        reachApi: true,
      });
      const request = await answerAndLeave(transport, answers, "Allow once");
      hide.on = false;
      await click(within(request).getByRole("button", { name: "Allow once" }));
      await waitFor(() => expect(answers()).toHaveLength(2));
      expect(answers()[1]).toMatchObject({
        clientMessageId: answers()[0].clientMessageId,
        optionId: "allow",
      });
      // The replay returned the recorded result instead of failing with
      // `failed_precondition`, which an answer under a new ID would.
      await waitFor(() => expect(accepted).toHaveLength(1));
      expect(await screen.findByText("The command finished.")).toBeTruthy();
    });

    test("reuses the ID of an answer that did not reach the API", async () => {
      const { transport, hide, answers } = lostReply({ reachApi: false });
      const request = await answerAndLeave(transport, answers, "Allow once");
      hide.on = false;
      await click(within(request).getByRole("button", { name: "Allow once" }));
      expect(await screen.findByText("The command finished.")).toBeTruthy();
      expect(answers()).toHaveLength(2);
      expect(answers()[1].clientMessageId).toBe(answers()[0].clientMessageId);
    });

    test("starts a new answer for a different option", async () => {
      const { transport, hide, answers } = lostReply({ reachApi: false });
      const request = await answerAndLeave(transport, answers, "Allow once");
      hide.on = false;
      await click(within(request).getByRole("button", { name: "Reject" }));
      await waitFor(() => expect(answers()).toHaveLength(2));
      expect(answers()[1].optionId).toBe("reject");
      expect(answers()[1].clientMessageId).not.toBe(
        answers()[0].clientMessageId,
      );
    });
  });

  test("disables the other options while one answer is pending and re-enables them after a failure", async () => {
    const held = holdResponse();
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission") {
          const first =
            calls.filter((c) => c.method === "AnswerPermission").length === 1;
          if (first) await held.promise;
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    const answers = () =>
      calls
        .filter((c) => c.method === "AnswerPermission")
        .map((c) => c.input as { clientMessageId: string; optionId: string });
    const button = (name: string) =>
      within(request).getByRole("button", { name });
    await click(button("Allow once"));
    await waitFor(() => expect(answers()).toHaveLength(1));
    await waitFor(() =>
      expect(button("Reject").hasAttribute("disabled")).toBe(true),
    );
    expect(button("Always allow").hasAttribute("disabled")).toBe(true);
    await click(button("Reject"));
    await click(button("Always allow"));
    expect(answers()).toHaveLength(1);

    await act(async () => {
      held.reject(new ConnectError("answer reply was lost", Code.Unavailable));
    });
    await waitFor(() =>
      expect(button("Reject").hasAttribute("disabled")).toBe(false),
    );
    expect(button("Always allow").hasAttribute("disabled")).toBe(false);

    await click(button("Allow once"));
    expect(await screen.findByText("The command finished.")).toBeTruthy();
    expect(answers()).toHaveLength(2);
    expect(answers()[1].clientMessageId).toBe(answers()[0].clientMessageId);
  });

  test("keeps an outstanding permission answer locked after reopening the chat", async () => {
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) =>
      ({
        matches: query.includes("max-width: 760px"),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList) as typeof window.matchMedia;
    const held = holdResponse();
    const base = createMockTransport({
      agentStepMs: 5,
      failWatchSessions: () => Code.Unavailable,
    });
    const calls: { method: string; input: unknown }[] = [];
    let firstAttemptStarted = false;
    let firstAttemptPending = false;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        calls.push({ method: method.name, input });
        if (method.name === "ListSessionEvents") {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          const { events } = response.message as ListSessionEventsResponse;
          const last = events.reduce(
            (max, event) => (event.sequence > max ? event.sequence : max),
            0n,
          );
          return {
            ...response,
            message: {
              ...(response.message as object),
              events: [
                ...events,
                create(TranscriptEventSchema, {
                  sequence: last + 1n,
                  event: {
                    case: "permissionRequest",
                    value: {
                      permissionRequestId: "perm-other",
                      toolCallId: "tool-other",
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
                  },
                }),
              ],
            },
          } as never;
        }
        if (method.name === "AnswerPermission") {
          const answer = input as {
            permissionRequestId: string;
            optionId: string;
            clientMessageId: string;
          };
          if (
            answer.permissionRequestId === "perm-2" &&
            answer.optionId === "allow" &&
            !firstAttemptStarted
          ) {
            firstAttemptStarted = true;
            firstAttemptPending = true;
            try {
              await held.promise;
            } finally {
              firstAttemptPending = false;
            }
            throw new ConnectError("answer reply was lost", Code.Unavailable);
          }
          if (answer.permissionRequestId === "perm-2" && firstAttemptPending) {
            throw new ConnectError(
              "the permission request is not pending",
              Code.FailedPrecondition,
            );
          }
        }
        return base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      },
      async stream(method, signal, timeout, header, input, contextValues) {
        const response = await base.stream(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const _ of response.message) {
              // Keep the watch open without delivering live updates.
            }
          })(),
        };
      },
    };
    const answers = () =>
      calls
        .filter((call) => call.method === "AnswerPermission")
        .map(
          (call) => call.input as { clientMessageId: string; optionId: string },
        );
    try {
      renderConsole(chatPath, { transport });
      const first = () =>
        screen.findByRole("article", {
          name: "Permission request for go test ./...",
        });
      const other = () =>
        screen.findByRole("article", {
          name: "Permission request for a tool call",
        });
      const firstRequest = await first();
      const otherRequest = await other();
      const button = (request: HTMLElement, name: string) =>
        within(request).getByRole("button", { name });
      expect(button(firstRequest, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(firstRequest, "Reject").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(otherRequest, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(otherRequest, "Deny").hasAttribute("disabled")).toBe(false);

      await click(button(firstRequest, "Allow once"));
      await waitFor(() => expect(answers()).toHaveLength(1));
      await waitFor(() =>
        expect(button(firstRequest, "Reject").hasAttribute("disabled")).toBe(
          true,
        ),
      );
      expect(button(firstRequest, "Allow once").hasAttribute("disabled")).toBe(
        true,
      );
      expect(button(otherRequest, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(otherRequest, "Deny").hasAttribute("disabled")).toBe(false);

      await click(screen.getByRole("link", { name: "Back to the sessions" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(chatPath);
      const reopenedFirst = await first();
      const reopenedOther = await other();
      expect(button(reopenedFirst, "Allow once").hasAttribute("disabled")).toBe(
        true,
      );
      expect(button(reopenedFirst, "Reject").hasAttribute("disabled")).toBe(
        true,
      );
      expect(button(reopenedOther, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(reopenedOther, "Deny").hasAttribute("disabled")).toBe(
        false,
      );

      await click(button(reopenedFirst, "Reject"));
      expect(answers()).toHaveLength(1);

      await act(async () => {
        held.reject(
          new ConnectError("answer reply was lost", Code.Unavailable),
        );
      });
      await settle();
      await waitFor(() =>
        expect(button(reopenedFirst, "Reject").hasAttribute("disabled")).toBe(
          false,
        ),
      );
      expect(button(reopenedFirst, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );

      await click(button(reopenedFirst, "Allow once"));
      await waitFor(() => expect(answers()).toHaveLength(2));
      expect(answers()[1]).toMatchObject({
        clientMessageId: answers()[0].clientMessageId,
        optionId: "allow",
      });
      await waitFor(() =>
        expect(within(reopenedFirst).queryByRole("button")).toBeNull(),
      );
      expect(button(reopenedOther, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });

  test("offers sign-in when a permission answer is unauthenticated", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission") {
          throw new ConnectError("expired", Code.Unauthenticated);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(
      await screen.findByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
  });

  test.each([true, false])(
    "keeps the sign-in outcome from the newer attempt when it fails: %s",
    async (newerFails) => {
      const older = holdResponse();
      const newer = holdResponse();
      const base = createMockTransport();
      const actions = createRouterTransport((router) =>
        router.service(SessionService, {
          async answerPermission() {
            await older.promise;
            return {};
          },
          async cancelTurn() {
            await newer.promise;
            return {};
          },
        }),
      );
      const { transport, calls } = recording({
        ...base,
        unary(method, ...args) {
          return method.name === "AnswerPermission" ||
            method.name === "CancelTurn"
            ? actions.unary(method, ...args)
            : base.unary(method, ...args);
        },
      });
      renderConsole(chatPath, { transport });
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      await click(
        within(transcript).getByRole("button", { name: "Allow once" }),
      );
      const stop = screen.getByRole("button", { name: "Stop" });
      await click(stop);
      expect(calls.map(({ method }) => method)).toEqual(
        expect.arrayContaining(["AnswerPermission", "CancelTurn"]),
      );

      const expired = new ConnectError("expired", Code.Unauthenticated);
      const signIn = () =>
        screen.queryByRole("button", { name: "Sign in with Delino" });
      const allow = within(transcript).getByRole("button", {
        name: "Allow once",
      });
      await act(async () => {
        if (newerFails) newer.reject(expired);
        else newer.resolve();
      });
      await waitFor(() => expect(stop.hasAttribute("disabled")).toBe(false));
      expect(signIn() !== null).toBe(newerFails);

      await act(async () => {
        if (newerFails) older.resolve();
        else older.reject(expired);
      });
      if (newerFails) {
        // The accepted answer replaces the choices of its request.
        await waitFor(() => expect(allow.isConnected).toBe(false));
        expect(within(transcript).getByText("Answer: Allow once")).toBeTruthy();
      } else {
        await waitFor(() => expect(allow.getAttribute("aria-busy")).toBeNull());
      }
      expect(signIn() !== null).toBe(newerFails);
      expect(screen.getByRole("region", { name: "Transcript" })).toBe(
        transcript,
      );
    },
  );

  test("offers Stop for the next turn while an earlier cancellation reply is delayed", async () => {
    const base = createMockTransport();
    const cancelReply = holdResponse();
    const cancels: string[] = [];
    const sessionFields = {
      sessionId: MOCK_IDS.activeSession,
      organizationId: ACME,
      ownerUserId: MOCK_USER,
      label: "Fix the flaky upload test",
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      permissionMode: PermissionMode.ASK,
    };
    const initialEvents = [
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "userMessageChunk",
          value: {
            content: { block: { case: "text", value: "First request" } },
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: 2n,
        event: {
          case: "sessionState",
          value: { state: AgentActivity.WORKING },
        },
      }),
    ];
    let nextSequence = 3n;
    let sessionState = SessionState.RUNNING;
    const live: WatchSessionResponse[] = [];
    const updates = new EventTarget();
    const enqueue = (response: WatchSessionResponse) => {
      live.push(response);
      updates.dispatchEvent(new Event("frame"));
    };
    const publishEvent = (
      event: NonNullable<
        MessageInitShape<typeof TranscriptEventSchema>["event"]
      >,
    ) =>
      enqueue(
        create(WatchSessionResponseSchema, {
          event: {
            case: "transcriptEvent",
            value: create(TranscriptEventSchema, {
              sequence: nextSequence++,
              event,
            }),
          },
        }),
      );
    const publishSession = (state: SessionState) => {
      sessionState = state;
      enqueue(
        create(WatchSessionResponseSchema, {
          event: {
            case: "session",
            value: create(SessionSchema, { ...sessionFields, state }),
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
              state: sessionState,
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
        async cancelTurn({ clientMessageId }) {
          cancels.push(clientMessageId);
          if (cancels.length === 1) await cancelReply.promise;
          return {};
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

    renderConsole(chatPath, { transport });
    const stop = await screen.findByRole("button", { name: "Stop" });
    await click(stop);
    await waitFor(() => expect(isDisabled(stop)).toBe(true));
    expect(cancels).toHaveLength(1);

    await act(async () => {
      publishEvent({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
      publishEvent({
        case: "sessionState",
        value: { state: AgentActivity.IDLE },
      });
    });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Stop" })).toBeNull(),
    );
    await act(async () => publishSession(SessionState.WAITING_FOR_INPUT));
    await settle();
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();

    await act(async () => {
      publishEvent({
        case: "userMessageChunk",
        value: {
          content: { block: { case: "text", value: "Next request" } },
        },
      });
      publishEvent({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
      publishSession(SessionState.RUNNING);
    });
    await screen.findByText("Next request");
    await settle();
    const nextStop = await screen.findByRole("button", { name: "Stop" });
    // The delayed reply of the first turn must not disable the new Stop.
    await waitFor(() => expect(isDisabled(nextStop)).toBe(false));

    await click(nextStop);
    await waitFor(() => expect(cancels).toHaveLength(2));
    await waitFor(() =>
      expect(isDisabled(screen.getByRole("button", { name: "Stop" }))).toBe(
        false,
      ),
    );

    await act(async () => cancelReply.resolve());
    await settle();
    expect(isDisabled(screen.getByRole("button", { name: "Stop" }))).toBe(
      false,
    );
  });

  test("keeps a newer session update when a Stop retry replays the first result", async () => {
    const base = createMockTransport();
    const watchUpdate = holdResponse();
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.activeSession,
    };
    const { session: loaded } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const running: Session = {
      ...loaded!,
      state: SessionState.RUNNING,
    };
    const waiting: Session = {
      ...running,
      state: SessionState.WAITING_FOR_INPUT,
    };
    let current = running!;
    const cancels: string[] = [];
    const initialEvents = [
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "sessionState",
          value: { state: AgentActivity.WORKING },
        },
      }),
    ];
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        async getSession() {
          return { session: current };
        },
        listSessionEvents({ afterSequence }) {
          return {
            events: initialEvents.filter(
              (event) => event.sequence > afterSequence,
            ),
          };
        },
        async cancelTurn(request) {
          cancels.push(request.clientMessageId);
          // The first attempt reaches the server, but its reply is lost. The
          // retry gets the stored first result, as the API replays it.
          if (cancels.length === 1) {
            throw new ConnectError("connection reset", Code.Unavailable);
          }
          return { session: running };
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
          await watchUpdate.promise;
          if (signal.aborted) return;
          current = waiting;
          yield create(WatchSessionResponseSchema, {
            event: { case: "session", value: waiting },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const queryClient = testQueryClient();
    const fixtureMethods = new Set([
      "GetSession",
      "ListSessionEvents",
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
    const key = createConnectQueryKey({
      schema: SessionService.method.getSession,
      input: target,
      transport,
      cardinality: "finite",
    });
    const state = () =>
      queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;

    try {
      renderConsole(chatPath, { transport, queryClient });
      const stop = await screen.findByRole("button", { name: "Stop" });
      await click(stop);
      await waitFor(() => expect(cancels).toHaveLength(1));
      await waitFor(() => expect(isDisabled(stop)).toBe(false));

      // A stream update marks the same active turn as waiting for input
      // before the retry.
      await act(async () => watchUpdate.resolve());
      await waitFor(() => expect(state()).toBe(SessionState.WAITING_FOR_INPUT));

      await click(screen.getByRole("button", { name: "Stop" }));
      await waitFor(() => expect(cancels).toHaveLength(2));
      expect(cancels[1]).toBe(cancels[0]);
      await settle();
      // The replayed first result does not revert the newer state.
      expect(state()).toBe(SessionState.WAITING_FOR_INPUT);
    } finally {
      watchUpdate.resolve();
    }
  });

  test("sends a message, shows the reply and stops a running turn", async () => {
    // The held turn stays running until Stop, so the Stop button cannot
    // disappear before the test finds and clicks it on a slow machine.
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5, holdTurns: true }),
    );
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    expect(calls.find((c) => c.method === "SendMessage")?.input).toMatchObject({
      text: "Explain the fix",
    });
    expect(
      await screen.findByText("I read your message: Explain the fix"),
    ).toBeTruthy();
    const stop = await screen.findByRole("button", { name: "Stop" });
    await click(stop);
    expect(calls.some((c) => c.method === "CancelTurn")).toBe(true);
    expect(await screen.findByText("Turn stopped")).toBeTruthy();
  });

  test.each([
    { prompt: "Delayed reply", elapsed: 0, beforeStop: [] },
    { prompt: "Delayed permission", elapsed: 0, beforeStop: [] },
    {
      prompt: "Reply before stop",
      elapsed: 100,
      beforeStop: ["agentMessageChunk"],
    },
    {
      prompt: "permission",
      elapsed: 100,
      beforeStop: ["toolCall", "permissionRequest"],
    },
  ])(
    "cancels outstanding work for $prompt",
    async ({ prompt, elapsed, beforeStop }) => {
      rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const client = createClient(
          SessionService,
          createMockTransport({ agentStepMs: 100 }),
        );
        const session = {
          organizationId: ACME,
          sessionId: MOCK_IDS.activeSession,
        };
        const baseline = await client.listSessionEvents(session);
        const afterSequence = baseline.events.at(-1)?.sequence;
        const events = async () =>
          (
            await client.listSessionEvents({ ...session, afterSequence })
          ).events.map(({ event }) => event);

        const sent = await client.sendMessage({
          ...session,
          clientMessageId: "send-first",
          text: prompt,
        });
        await rs.advanceTimersByTimeAsync(elapsed);
        await client.cancelTurn({ ...session, clientMessageId: "stop" });
        await client.cancelTurn({ ...session, clientMessageId: "stop-again" });
        const rejected = (await events()).find(
          ({ case: kind }) => kind === "inputRejected",
        );
        expect(rejected).toMatchObject({
          value: {
            inputId: expect.any(String),
            reason: InputRejectionReason.NO_ACTIVE_TURN,
          },
        });
        // A replay of the idle cancel must not reject the input twice.
        await client.cancelTurn({ ...session, clientMessageId: "stop-again" });
        await rs.advanceTimersByTimeAsync(200);

        const stopped = await events();
        const waitingForPermission = beforeStop.includes("permissionRequest");
        expect(stopped.map(({ case: kind }) => kind)).toEqual([
          "inputAccepted",
          "userMessageChunk",
          "sessionState",
          ...beforeStop,
          ...(waitingForPermission ? ["sessionState"] : []),
          "inputAccepted",
          ...(waitingForPermission ? ["permissionResponse"] : []),
          "turnEnded",
          "sessionState",
          "inputRejected",
        ]);
        expect(stopped[0]).toMatchObject({ value: { inputId: sent.inputId } });
        expect(stopped[1]).toMatchObject({
          value: { promptInputId: sent.inputId },
        });
        expect(
          stopped.filter(({ case: kind }) => kind === "inputRejected"),
        ).toEqual([rejected]);
        expect(
          stopped.filter(({ case: kind }) => kind === "turnEnded"),
        ).toEqual([
          {
            case: "turnEnded",
            value: expect.objectContaining({
              stopReason: StopReason.CANCELLED,
            }),
          },
        ]);
        const request = stopped.find(
          (event) => event.case === "permissionRequest",
        );
        if (request) {
          expect(
            stopped.find(({ case: kind }) => kind === "permissionResponse"),
          ).toMatchObject({
            value: {
              permissionRequestId: request.value.permissionRequestId,
              outcome: PermissionOutcome.CANCELLED,
            },
          });
          await expect(
            client.answerPermission({
              ...session,
              permissionRequestId: request.value.permissionRequestId,
              optionId: "allow",
            }),
          ).rejects.toMatchObject({ code: Code.FailedPrecondition });
        }

        await client.sendMessage({
          ...session,
          clientMessageId: "send-next",
          text: "Next prompt",
        });
        await rs.advanceTimersByTimeAsync(200);
        const next = (await events()).slice(stopped.length);
        expect(next.map(({ case: kind }) => kind)).toEqual([
          "inputAccepted",
          "userMessageChunk",
          "sessionState",
          "agentMessageChunk",
          "turnEnded",
          "sessionState",
        ]);
        expect(next[3]).toMatchObject({
          value: {
            content: { block: { value: "I read your message: Next prompt" } },
          },
        });
        expect(next[4]).toMatchObject({
          value: { stopReason: StopReason.END_TURN },
        });
      } finally {
        rs.useRealTimers();
      }
    },
  );

  test("stops permission work after the answer and leaves the next turn running", async () => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const client = createClient(
        SessionService,
        createMockTransport({ agentStepMs: 100 }),
      );
      const session = {
        organizationId: ACME,
        sessionId: MOCK_IDS.activeSession,
      };
      const { events } = await client.listSessionEvents(session);
      const afterSequence = events.at(-1)?.sequence;

      await client.answerPermission({
        ...session,
        permissionRequestId: "perm-2",
        optionId: "allow",
      });
      await client.cancelTurn({ ...session, clientMessageId: "stop" });
      await client.sendMessage({
        ...session,
        clientMessageId: "send-next",
        text: "Next prompt",
      });
      await rs.advanceTimersByTimeAsync(50);
      expect((await client.getSession(session)).session?.state).toBe(
        SessionState.RUNNING,
      );
      await rs.advanceTimersByTimeAsync(150);

      const { events: result } = await client.listSessionEvents({
        ...session,
        afterSequence,
      });
      expect(result.map(({ event }) => event.case)).toEqual([
        "permissionResponse",
        "sessionState",
        "inputAccepted",
        "turnEnded",
        "sessionState",
        "inputAccepted",
        "userMessageChunk",
        "sessionState",
        "agentMessageChunk",
        "turnEnded",
        "sessionState",
      ]);
      expect(
        result
          .map(({ event }) => event)
          .filter((event) => event.case === "turnEnded")
          .map((event) => event.value.stopReason),
      ).toEqual([StopReason.CANCELLED, StopReason.END_TURN]);
    } finally {
      rs.useRealTimers();
    }
  });

  test.each([
    { width: 375, restart: false, edit: false },
    { width: 320, restart: false, edit: false },
    { width: 320, restart: false, edit: true },
    { width: 320, restart: true, edit: false },
    { width: 375, restart: true, edit: false },
  ])(
    "recovers a rejection after returning to the chat at $width px (restart $restart, edit $edit)",
    async ({ width, restart, edit }) => {
      const viewport = (window as unknown as HappyDOMWindow).happyDOM;
      const originalWidth = window.innerWidth;
      const held = holdResponse();
      const methodName = restart
        ? "RestartSessionFromTranscript"
        : "SendMessage";
      const path = restart
        ? sessionPath(ACME, MOCK_IDS.endedSession)
        : chatPath;
      const fieldName = restart
        ? "First message of the new session"
        : "Message";
      const action = restart ? "Start new session from transcript" : "Send";
      const base = createMockTransport({ agentStepMs: 5 });
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name === methodName) await held.promise;
          return base.unary(method, ...rest);
        },
      });
      const requests = () => calls.filter((call) => call.method === methodName);
      const draft = "  Keep this message  ";
      viewport.setViewport({ width });
      try {
        renderConsole(path, { transport });
        await type(
          await screen.findByRole("textbox", { name: fieldName }),
          draft,
        );
        await click(screen.getByRole("button", { name: action }));
        expect(requests()).toHaveLength(1);
        await click(screen.getByRole("link", { name: "Back to the sessions" }));
        expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
        await act(async () => window.history.back());
        const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
          name: fieldName,
        });
        await waitFor(() => expect(field.disabled).toBe(false));
        expect(isDisabled(screen.getByRole("button", { name: action }))).toBe(
          true,
        );
        expect(field.readOnly).toBe(restart);
        if (restart) expect(field.value).toBe(draft);
        if (edit) await type(field, "New draft");
        await act(async () => {
          held.reject(
            new ConnectError("Message rejected", Code.InvalidArgument),
          );
        });
        expect(
          await screen.findByText("Message rejected (invalid_argument)"),
        ).toBeTruthy();
        expect(window.location.pathname).toBe(path);
        expect(field.readOnly).toBe(false);
        expect(field.value).toBe(edit ? "New draft" : draft);
        expect(requests()).toHaveLength(1);
        await click(
          screen.getByRole("button", {
            name: edit ? "Retry failed message" : action,
          }),
        );
        expect(requests()).toHaveLength(2);
        expect(requests()[1]!.input).toEqual(requests()[0]!.input);
        if (edit) expect(field.value).toBe("New draft");
      } finally {
        held.resolve();
        viewport.setViewport({ width: originalWidth });
      }
    },
  );

  test("clears a send error when the draft is replaced", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let rejectSend = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage" && rejectSend) {
          rejectSend = false;
          throw new ConnectError("Message rejected", Code.InvalidArgument);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Rejected message");
    await click(screen.getByRole("button", { name: "Send" }));
    expect(
      await screen.findByText("Message rejected (invalid_argument)"),
    ).toBeTruthy();
    expect((message as HTMLTextAreaElement).value).toBe("Rejected message");

    await type(message, "Adjusted.");

    expect(
      screen.queryByText("Message rejected (invalid_argument)"),
    ).toBeNull();
    expect((message as HTMLTextAreaElement).value).toBe("Adjusted.");
  });

  test("clears an obsolete message size error with the chat draft", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    const message = (await screen.findByRole("textbox", {
      name: "Message",
    })) as HTMLTextAreaElement;
    const oversized = "word ".repeat(210_000);
    const sizeAlert =
      "the prompt is larger than the 1 MiB input limit (invalid_argument)";

    await type(message, oversized);
    await click(screen.getByRole("button", { name: "Send" }));
    expect(await screen.findByText(sizeAlert)).toBeTruthy();
    expect(message.value).toBe(oversized);

    await type(message, "");
    expect(screen.queryByText(sizeAlert)).toBeNull();
    expect(message.getAttribute("aria-invalid")).toBeNull();

    await click(screen.getByRole("button", { name: "Send" }));
    expect(await screen.findByText("Enter a message.")).toBeTruthy();
    expect(screen.queryByText(sizeAlert)).toBeNull();
    expect(message.getAttribute("aria-invalid")).toBe("true");

    await type(message, "hi");
    expect(screen.queryByText("Enter a message.")).toBeNull();
    expect(screen.queryByText(sizeAlert)).toBeNull();
    expect(message.getAttribute("aria-invalid")).toBeNull();

    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(
        calls
          .filter((call) => call.method === "SendMessage")
          .map((call) => {
            const input = call.input;
            return input !== null &&
              typeof input === "object" &&
              "text" in input
              ? input.text
              : undefined;
          }),
      ).toContain("hi"),
    );
    await waitFor(() => expect(message.value).toBe(""));
  });

  test("reuses the message ID when a failed send is retried", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sent: { clientMessageId: string; text: string }[] = [];
    let loseResponse = true;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name === "SendMessage") {
          sent.push(input as { clientMessageId: string; text: string });
          // The server accepted the first message, but its response is lost.
          if (loseResponse) {
            loseResponse = false;
            throw new ConnectError("connection reset", Code.Unavailable);
          }
        }
        return response;
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect((message as HTMLTextAreaElement).value).toBe("Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]!.clientMessageId).toBe(sent[0]!.clientMessageId);
    await waitFor(() =>
      expect((message as HTMLTextAreaElement).value).toBe(""),
    );
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]!.clientMessageId).not.toBe(sent[0]!.clientMessageId);
  });

  test("reuses the failed message ID after leaving and reopening the chat", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sent: { clientMessageId: string; text: string }[] = [];
    let failing = true;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name === SessionService.method.sendMessage.name) {
          sent.push(input as { clientMessageId: string; text: string });
          if (failing) {
            throw new ConnectError("service unavailable", Code.Unavailable);
          }
        }
        return base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: "Message",
    });
    await waitFor(() => expect(message.disabled).toBe(false));
    const text = "Explain the fix";
    await type(message, text);
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(message.value).toBe(text);
    expect(
      screen.getByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();

    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]!.clientMessageId).toBe(sent[0]!.clientMessageId);

    await click(screen.getByRole("link", { name: "Sessions" }));
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(window.location.pathname).toBe(chatPath);
    const reopened = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: "Message",
    });
    await waitFor(() => expect(reopened.disabled).toBe(false));
    await type(reopened, text);
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]!.text).toBe(text);
    expect(sent[2]!.clientMessageId).toBe(sent[0]!.clientMessageId);

    failing = false;
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(4));
    expect(sent[3]!.clientMessageId).toBe(sent[0]!.clientMessageId);
    await waitFor(() => expect(reopened.value).toBe(""));
    await type(reopened, text);
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(5));
    expect(sent[4]!.clientMessageId).not.toBe(sent[0]!.clientMessageId);
  });

  test("reuses the ID of an earlier failed send after another send fails", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sent: { clientMessageId: string; text: string }[] = [];
    // The first two sends reach the server, but their responses are lost.
    let lost = 2;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name === "SendMessage") {
          sent.push(input as { clientMessageId: string; text: string });
          if (lost > 0) {
            lost -= 1;
            throw new ConnectError("connection reset", Code.Unavailable);
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              // Keep both sends unconfirmed by hiding their turn ends, so the
              // later identical text is still a retry of its first send.
              if (
                event.case === "transcriptEvent" &&
                event.value.event?.case === "turnEnded"
              ) {
                continue;
              }
              yield message;
            }
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Prompt A");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    await type(message, "Prompt B");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]!.clientMessageId).not.toBe(sent[0]!.clientMessageId);
    await type(message, "Prompt A");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]!.text).toBe("Prompt A");
    expect(sent[2]!.clientMessageId).toBe(sent[0]!.clientMessageId);
  });

  test("keeps a draft typed while a message is sending", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await held;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await type(message, "And add a test");
    await act(async () => release());
    await settle();
    expect((message as HTMLTextAreaElement).value).toBe("And add a test");
  });

  test("stops a turn that waits for a permission answer", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(await screen.findByRole("button", { name: "Stop" }));
    expect(calls.some((c) => c.method === "CancelTurn")).toBe(true);
    expect(await screen.findByText("Turn stopped")).toBeTruthy();
  });

  test("shows a read-only policy without mode controls or permission choices", async () => {
    const base = createMockTransport();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session) session.permissionMode = PermissionMode.READ_ONLY;
        }
        return response;
      },
    };
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(screen.getByText("Claude Code · Read-only")).toBeTruthy();
    expect(screen.getByText("Mode: Default · Read-only")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Mode and model" })).toBeNull();
    expect(
      within(request).queryByRole("button", { name: "Allow once" }),
    ).toBeNull();
    expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();
    expect(screen.getByRole("textbox", { name: "Message" })).toBeTruthy();
  });

  test("switches between auto-approve and ask in the mode menu, selects a model and Esc closes it", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const permissions = () =>
      within(dialog).getByRole("combobox", { name: "Permissions" });
    const permissionModes = () =>
      calls
        .filter((c) => c.method === "SetSessionMode")
        .map(
          (c) =>
            (c.input as { mode?: { case?: string; value?: unknown } }).mode,
        );
    await choose(permissions(), "Auto-approve");
    await waitFor(() =>
      expect(permissions().textContent).toContain("Auto-approve"),
    );
    expect(permissionModes()).toEqual([
      { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    ]);
    await choose(permissions(), "Ask before tools run");
    await waitFor(() =>
      expect(permissions().textContent).toContain("Ask before tools run"),
    );
    expect(permissionModes()).toEqual([
      { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
      { case: "permissionMode", value: PermissionMode.ASK },
    ]);
    await choose(
      within(dialog).getByRole("combobox", { name: "Model" }),
      "Opus",
    );
    expect(
      calls.find((c) => c.method === "SetSessionConfigOption")?.input,
    ).toMatchObject({
      configOptionId: "model",
      valueId: "opus",
    });
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  test("marks a configuration option with no choices as unavailable", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const emptyModel = create(ConfigOptionSchema, {
      configOptionId: "model",
      name: "Model",
      category: ConfigOptionCategory.MODEL,
      currentValueId: "",
      values: [],
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session?.agent) session.agent.configOptions = [emptyModel];
        }
        if (method.name === "ListSessionEvents") {
          const message = response.message as ListSessionEventsResponse;
          for (const event of message.events) {
            if (event.event?.case === "configOptions") {
              event.event.value.options = [emptyModel];
            }
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            const iterator = response.message[Symbol.asyncIterator]();
            try {
              for (;;) {
                const next = await iterator.next();
                if (next.done) return;
                const value = next.value;
                const watched = value as WatchSessionResponse;
                if (
                  watched.event.case === "transcriptEvent" &&
                  watched.event.value.event?.case === "configOptions"
                ) {
                  watched.event.value.event.value.options = [emptyModel];
                }
                if (
                  watched.event.case === "session" &&
                  watched.event.value.agent
                ) {
                  watched.event.value.agent.configOptions = [emptyModel];
                }
                yield value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const model = within(dialog).getByRole("combobox", { name: "Model" });
    expect(isDisabled(model)).toBe(true);
    expect(
      within(dialog).getByText(
        "The agent supplied no choices for this setting.",
      ),
    ).toBeTruthy();
  });

  test("labels configuration options that have no name", async () => {
    const options = [
      create(ConfigOptionSchema, {
        configOptionId: "synthetic-speed",
        name: "",
        description: "Speed",
        category: ConfigOptionCategory.SPEED,
        currentValueId: "fast",
        values: [{ valueId: "fast", name: "Fast" }],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "synthetic-config",
        name: "   ",
        description: "  ",
        category: ConfigOptionCategory.MODEL_CONFIG,
        currentValueId: "alpha",
        values: [{ valueId: "alpha", name: "Alpha" }],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "synthetic-other",
        name: "",
        description: "",
        category: ConfigOptionCategory.OTHER,
        currentValueId: "one",
        values: [{ valueId: "one", name: "One" }],
      }),
    ];
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessionEvents") return response;
        const message = response.message as ListSessionEventsResponse;
        return {
          ...response,
          message: {
            ...message,
            events: message.events.map((event) =>
              event.event?.case === "configOptions"
                ? create(TranscriptEventSchema, {
                    sequence: event.sequence,
                    event: {
                      case: "configOptions",
                      value: { options },
                    },
                  })
                : event,
            ),
          },
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message as AsyncIterable<WatchSessionResponse>) {
              const event = message.event;
              if (
                event.case === "transcriptEvent" &&
                event.value.event?.case === "configOptions"
              ) {
                yield create(WatchSessionResponseSchema, {
                  event: {
                    case: "transcriptEvent",
                    value: {
                      sequence: event.value.sequence,
                      event: {
                        case: "configOptions",
                        value: { options },
                      },
                    },
                  },
                });
                continue;
              }
              yield message;
            }
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    expect(
      await within(dialog).findByRole("combobox", { name: "Speed" }),
    ).toBeTruthy();
    expect(
      within(dialog).getByRole("combobox", { name: "Model configuration" }),
    ).toBeTruthy();
    expect(
      within(dialog).getByRole("combobox", { name: "Configuration option" }),
    ).toBeTruthy();
  });

  test("offers only the mode and configuration choices that the API accepts", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const longId = "x".repeat(201);
    const modes = [
      create(SessionModeSchema, { modeId: "", name: "Empty mode" }),
      create(SessionModeSchema, { modeId: longId, name: "Long mode" }),
      create(SessionModeSchema, { modeId: "default", name: "Default" }),
      create(SessionModeSchema, { modeId: "plan", name: "Plan" }),
    ];
    const configOptions = [
      create(ConfigOptionSchema, {
        configOptionId: "model",
        name: "Model",
        currentValueId: "opus",
        values: [
          { valueId: "opus", name: "Opus" },
          { valueId: "sonnet", name: "Sonnet" },
          { valueId: "y".repeat(200), name: "Longest" },
          { valueId: "", name: "Auto" },
          { valueId: longId, name: "Too long" },
          { valueId: "bad\nvalue", name: "Control" },
        ],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "effort",
        name: "Effort",
        currentValueId: "high",
        values: [
          { valueId: "high", name: "High" },
          { valueId: "", name: "Auto" },
        ],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "empty",
        name: "Empty option",
        currentValueId: "",
        values: [{ valueId: "", name: "Auto" }],
      }),
      create(ConfigOptionSchema, {
        configOptionId: longId,
        name: "Long option",
        values: [{ valueId: "a", name: "A" }],
      }),
    ];
    const replace = (event: TranscriptEvent): TranscriptEvent => {
      if (event.event.case === "configOptions") {
        return {
          ...event,
          event: {
            ...event.event,
            value: { ...event.event.value, options: configOptions },
          },
        };
      }
      if (event.event.case === "modeChanged") {
        return {
          ...event,
          event: {
            ...event.event,
            value: { ...event.event.value, availableModes: modes },
          },
        };
      }
      return event;
    };
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session?.agent) {
            session.agent.availableModes = modes;
            session.agent.configOptions = configOptions;
          }
          return response;
        }
        if (method.name !== "ListSessionEvents") return response;
        const { events } = response.message as ListSessionEventsResponse;
        return {
          ...response,
          message: { ...response.message, events: events.map(replace) },
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              yield event.case === "transcriptEvent"
                ? {
                    ...message,
                    event: { ...event, value: replace(event.value) },
                  }
                : message;
            }
          })(),
        } as never;
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(chatPath, { transport: recorded });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const empty = within(dialog).getByRole("combobox", {
      name: "Empty option",
    });
    expect(isDisabled(empty)).toBe(true);
    expect(
      within(dialog).getByText(
        "The agent supplied no choices for this setting.",
      ),
    ).toBeTruthy();
    expect(
      within(dialog).queryByRole("combobox", { name: "Long option" }),
    ).toBeNull();
    const mode = within(dialog).getByRole("combobox", { name: "Mode" });
    await click(mode);
    expect(screen.queryByRole("option", { name: "Empty mode" })).toBeNull();
    expect(screen.queryByRole("option", { name: "Long mode" })).toBeNull();
    await click(await screen.findByRole("option", { name: "Plan" }));
    await waitFor(() =>
      expect(
        calls.find((c) => c.method === "SetSessionMode")?.input,
      ).toMatchObject({ mode: { case: "modeId", value: "plan" } }),
    );
    const model = within(dialog).getByRole("combobox", { name: "Model" });
    await click(model);
    expect(screen.queryByRole("option", { name: "Auto" })).toBeNull();
    expect(screen.queryByRole("option", { name: "Too long" })).toBeNull();
    expect(screen.queryByRole("option", { name: "Control" })).toBeNull();
    expect(await screen.findByRole("option", { name: "Longest" })).toBeTruthy();
    await click(await screen.findByRole("option", { name: "Sonnet" }));
    await waitFor(() =>
      expect(
        calls.find((c) => c.method === "SetSessionConfigOption")?.input,
      ).toMatchObject({ configOptionId: "model", valueId: "sonnet" }),
    );
  });

  test("distinguishes model choices with the same display name", async () => {
    const options = [
      create(ConfigOptionSchema, {
        configOptionId: "model",
        name: "Model",
        currentValueId: "fast-a",
        values: [
          {
            valueId: "fast-a",
            name: "Fast",
            description: "Fast answers",
          },
          {
            valueId: "fast-b",
            name: "Fast",
            description: "Fast with deeper reasoning",
          },
        ],
      }),
    ];
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording(withConfigOptions(base, options));
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    await click(within(dialog).getByRole("combobox", { name: "Model" }));
    const choices = await screen.findAllByRole("option");
    expect(choices.map((choice) => choice.textContent)).toEqual([
      "Fast (Fast answers)",
      "Fast (Fast with deeper reasoning)",
    ]);
    await click(
      screen.getByRole("option", { name: "Fast (Fast with deeper reasoning)" }),
    );
    expect(
      calls.find((c) => c.method === "SetSessionConfigOption")?.input,
    ).toMatchObject({ configOptionId: "model", valueId: "fast-b" });
  });

  test("falls back to value IDs when model choices lack descriptions", async () => {
    const options = [
      create(ConfigOptionSchema, {
        configOptionId: "model",
        name: "Model",
        currentValueId: "fast-a",
        values: [
          { valueId: "fast-a", name: "Fast" },
          { valueId: "fast-b", name: "Fast" },
        ],
      }),
    ];
    const base = createMockTransport({ agentStepMs: 5 });
    renderConsole(chatPath, {
      transport: withConfigOptions(base, options),
    });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    await click(within(dialog).getByRole("combobox", { name: "Model" }));
    const choices = await screen.findAllByRole("option");
    expect(choices.map((choice) => choice.textContent)).toEqual([
      "Fast (fast-a)",
      "Fast (fast-b)",
    ]);
  });

  test("clears the session options after an empty transcript update", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const clearGate = holdResponse();
    const updateGate = holdResponse();
    const optionsEvent = (sequence: bigint, ids: string[]) =>
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: {
            sequence,
            event: {
              case: "configOptions",
              value: {
                options: ids.map((id) => ({
                  configOptionId: id,
                  name: id,
                  currentValueId: "high",
                  values: [
                    { valueId: "low", name: "Low" },
                    { valueId: "high", name: "High" },
                  ],
                })),
              },
            },
          },
        },
      });
    // The seeded transcript advertises the model option. Drop that event so
    // that the older session metadata is the only source until the updates.
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            // The base stream stays open, so race its next message against
            // the gates that publish the injected updates.
            const iterator = response.message[Symbol.asyncIterator]();
            const injected = [
              { gate: clearGate, event: optionsEvent(100_000n, []) },
              { gate: updateGate, event: optionsEvent(100_001n, ["effort"]) },
            ];
            let next = iterator.next();
            let published = 0;
            try {
              for (;;) {
                const gated = injected[published];
                const winner = await Promise.race([
                  next,
                  ...(gated ? [gated.gate.promise.then(() => null)] : []),
                ]);
                if (winner === null) {
                  published++;
                  yield gated!.event as never;
                  continue;
                }
                if (winner.done) return;
                next = iterator.next();
                const { event } = winner.value as WatchSessionResponse;
                if (
                  event.case === "transcriptEvent" &&
                  event.value.event?.case === "configOptions"
                ) {
                  continue;
                }
                yield winner.value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        };
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(chatPath, { transport: recorded });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    // Before the first update, the metadata supplies the options.
    expect(
      within(dialog).getByRole("combobox", { name: "Model" }),
    ).toBeTruthy();

    // An empty update is an explicit clear, not a missing update.
    await act(async () => clearGate.resolve());
    await waitFor(() =>
      expect(within(dialog).queryByRole("combobox", { name: "Model" })).toBe(
        null,
      ),
    );

    // A later nonempty update shows its own controls.
    await act(async () => updateGate.resolve());
    const effort = await within(dialog).findByRole("combobox", {
      name: "effort",
    });
    expect(within(dialog).queryByRole("combobox", { name: "Model" })).toBe(
      null,
    );
    await choose(effort, "Low");
    expect(
      calls.find((c) => c.method === "SetSessionConfigOption")?.input,
    ).toMatchObject({ configOptionId: "effort", valueId: "low" });
  });

  test("clears the session modes after an empty mode snapshot", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const clearGate = holdResponse();
    const updateGate = holdResponse();
    const modeEvent = (
      sequence: bigint,
      currentModeId: string,
      modeIds: string[],
    ) =>
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: {
            sequence,
            event: {
              case: "modeChanged",
              value: {
                currentModeId,
                availableModes: modeIds.map((id) => ({
                  modeId: id,
                  name: `Mode ${id}`,
                })),
              },
            },
          },
        },
      });
    // The seeded transcript advertises the modes. Drop that event so that
    // the older session metadata is the only source until the updates.
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            // The base stream stays open, so race its next message against
            // the gates that publish the injected updates.
            const iterator = response.message[Symbol.asyncIterator]();
            const injected = [
              { gate: clearGate, event: modeEvent(100_000n, "", []) },
              {
                gate: updateGate,
                event: modeEvent(100_001n, "review", ["review", "build"]),
              },
            ];
            let next = iterator.next();
            let published = 0;
            try {
              for (;;) {
                const gated = injected[published];
                const winner = await Promise.race([
                  next,
                  ...(gated ? [gated.gate.promise.then(() => null)] : []),
                ]);
                if (winner === null) {
                  published++;
                  yield gated!.event as never;
                  continue;
                }
                if (winner.done) return;
                next = iterator.next();
                const { event } = winner.value as WatchSessionResponse;
                if (
                  event.case === "transcriptEvent" &&
                  event.value.event?.case === "modeChanged"
                ) {
                  continue;
                }
                yield winner.value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    // Before the first snapshot, the metadata supplies the modes.
    expect(within(dialog).getByRole("combobox", { name: "Mode" })).toBeTruthy();

    // An empty snapshot is an explicit clear, not a missing update. The
    // permissions control stays.
    await act(async () => clearGate.resolve());
    await waitFor(() =>
      expect(within(dialog).queryByRole("combobox", { name: "Mode" })).toBe(
        null,
      ),
    );
    expect(
      within(dialog).getByRole("combobox", { name: "Permissions" }),
    ).toBeTruthy();

    // A later nonempty snapshot shows its own modes and selection.
    await act(async () => updateGate.resolve());
    const mode = await within(dialog).findByRole("combobox", { name: "Mode" });
    await waitFor(() => expect(mode.textContent).toContain("Mode review"));
  });

  test("clears the previous permission selection on an empty mode snapshot", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const approveGate = holdResponse();
    const sessionGate = holdResponse();
    const clearGate = holdResponse();
    const target = { organizationId: ACME, sessionId: MOCK_IDS.activeSession };
    const { session: seeded } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const running: Session = {
      ...seeded!,
      state: SessionState.RUNNING,
      permissionMode: PermissionMode.ASK,
    };
    const autoApproved: Session = {
      ...running,
      permissionMode: PermissionMode.AUTO_APPROVE,
    };
    const modeEvent = (
      sequence: bigint,
      currentModeId: string,
      modeIds: string[],
      permissionMode?: PermissionMode,
    ) =>
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: {
            sequence,
            event: {
              case: "modeChanged",
              value: {
                currentModeId,
                availableModes: modeIds.map((id) => ({
                  modeId: id,
                  name: `Mode ${id}`,
                })),
                ...(permissionMode === undefined ? {} : { permissionMode }),
              },
            },
          },
        },
      });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          return {
            ...response,
            message: { ...response.message, session: running },
          } as never;
        }
        if (method.name === "ListSessionEvents") {
          return {
            ...response,
            message: create(ListSessionEventsResponseSchema, {
              events: [
                create(TranscriptEventSchema, {
                  sequence: 100n,
                  event: {
                    case: "modeChanged",
                    value: {
                      currentModeId: "default",
                      availableModes: [{ modeId: "default", name: "Default" }],
                      permissionMode: PermissionMode.ASK,
                    },
                  },
                }),
              ],
              nextSequence: 0n,
            }),
          } as never;
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            // The base stream stays open, so race its next message against
            // the gates that publish the injected updates.
            const iterator = response.message[Symbol.asyncIterator]();
            const injected = [
              {
                gate: approveGate,
                event: modeEvent(
                  100_000n,
                  "default",
                  ["default"],
                  PermissionMode.AUTO_APPROVE,
                ),
              },
              {
                gate: sessionGate,
                event: create(WatchSessionResponseSchema, {
                  event: { case: "session", value: autoApproved },
                }),
              },
              { gate: clearGate, event: modeEvent(100_001n, "", []) },
            ];
            let next = iterator.next();
            let published = 0;
            try {
              for (;;) {
                const gated = injected[published];
                const winner = await Promise.race([
                  next,
                  ...(gated ? [gated.gate.promise.then(() => null)] : []),
                ]);
                if (winner === null) {
                  published++;
                  yield gated!.event as never;
                  continue;
                }
                if (winner.done) return;
                next = iterator.next();
                const { event } = winner.value as WatchSessionResponse;
                if (event.case === "transcriptEvent") continue;
                yield winner.value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    let dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const permissions = () =>
      within(dialog).getByRole("combobox", { name: "Permissions" });
    expect(permissions().textContent).toContain("Ask before tools run");

    // The running session reports AUTO_APPROVE in both the transcript and
    // the session snapshot.
    await act(async () => approveGate.resolve());
    await waitFor(() =>
      expect(permissions().textContent).toContain("Auto-approve"),
    );
    await act(async () => sessionGate.resolve());
    await settle();
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // An explicit empty mode snapshot clears the permission selection instead
    // of keeping the previous or the session metadata value.
    await act(async () => clearGate.resolve());
    await waitFor(() =>
      expect(screen.getByText("Claude Code · Unknown")).toBeTruthy(),
    );
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    expect(within(dialog).queryByRole("combobox", { name: "Mode" })).toBeNull();
    expect(permissions().textContent).toContain("Unknown");
    expect(permissions().textContent).not.toContain("Auto-approve");
  });

  test.each([
    { name: "a page read that fails", outcome: "failed" as const },
    { name: "a page read that is still pending", outcome: "pending" as const },
  ])(
    "keeps the session metadata options while the history has $name",
    async ({ outcome }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const secondPage = holdResponse();
      // The sequences lie beyond the seeded transcript, so the live watch
      // replays nothing over them. The first page ends with older snapshots than the session metadata:
      // other modes and options, and the other permission mode.
      const staleEvents = [
        create(TranscriptEventSchema, {
          sequence: 100_000n,
          event: {
            case: "modeChanged",
            value: {
              currentModeId: "stale",
              availableModes: [{ modeId: "stale", name: "Stale mode" }],
              permissionMode: PermissionMode.AUTO_APPROVE,
            },
          },
        }),
        create(TranscriptEventSchema, {
          sequence: 100_001n,
          event: {
            case: "configOptions",
            value: {
              options: [
                {
                  configOptionId: "stale",
                  name: "Stale option",
                  currentValueId: "a",
                  values: [{ valueId: "a", name: "A" }],
                },
              ],
            },
          },
        }),
      ];
      let pages = 0;
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "ListSessionEvents") {
            return base.unary(method, ...rest);
          }
          pages++;
          if (pages === 1) {
            const response = await base.unary(method, ...rest);
            return {
              ...response,
              message: create(ListSessionEventsResponseSchema, {
                events: staleEvents,
                nextSequence: 100_001n,
              }),
            } as never;
          }
          await secondPage.promise;
          const response = await base.unary(method, ...rest);
          return {
            ...response,
            message: create(ListSessionEventsResponseSchema, {
              events: [],
              nextSequence: 0n,
            }),
          } as never;
        },
      };
      renderConsole(chatPath, { transport });
      await click(
        await screen.findByRole("button", { name: "Mode and model" }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Mode and model",
      });
      await waitFor(() => expect(pages).toBe(2));
      if (outcome === "failed") {
        secondPage.reject(new ConnectError("unavailable", Code.Unavailable));
      }
      if (outcome === "failed") {
        await screen.findByRole("button", { name: "Try again" });
      }
      // The metadata supplies the controls, and the prefix does not.
      const mode = within(dialog).getByRole("combobox", { name: "Mode" });
      expect(mode.textContent).not.toContain("Stale mode");
      expect(
        within(dialog).getByRole("combobox", { name: "Model" }),
      ).toBeTruthy();
      expect(
        within(dialog).queryByRole("combobox", { name: "Stale option" }),
      ).toBeNull();
      expect(
        within(dialog).getByRole("combobox", { name: "Permissions" })
          .textContent,
      ).toContain("Ask before tools run");

      if (outcome === "pending") {
        // A complete history makes the transcript snapshots current.
        await act(async () => secondPage.resolve());
        await waitFor(() =>
          expect(
            within(dialog).getByRole("combobox", { name: "Stale option" }),
          ).toBeTruthy(),
        );
        expect(
          within(dialog).queryByRole("combobox", { name: "Model" }),
        ).toBeNull();
        expect(
          within(dialog).getByRole("combobox", { name: "Mode" }).textContent,
        ).toContain("Stale mode");
        expect(
          within(dialog).getByRole("combobox", { name: "Permissions" })
            .textContent,
        ).toContain("Auto-approve");
      }
    },
  );

  test("offers Resume again after a resume waited too long", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.pausedSession}`, {
      transport,
    });
    const banner = await screen.findByRole("status", { name: "Session state" });
    expect(
      within(banner).getByText(/The sandbox will be deleted on/),
    ).toBeTruthy();
    await click(within(banner).getByRole("button", { name: "Resume again" }));
    expect(calls.some((c) => c.method === "ResumeSession")).toBe(true);
    await waitFor(() =>
      expect(
        screen.queryByRole("status", { name: "Session state" }),
      ).toBeNull(),
    );
  });

  test.each([
    {
      replyState: SessionState.RESUME_QUEUED,
      watchState: SessionState.RUNNING,
      late: false,
    },
    {
      replyState: SessionState.RESUME_QUEUED,
      watchState: SessionState.RUNNING,
      late: true,
    },
    {
      replyState: SessionState.RESUMING,
      watchState: SessionState.RUNNING,
      late: true,
    },
    {
      replyState: SessionState.RESUME_QUEUED,
      watchState: SessionState.ENDED,
      late: true,
    },
  ])(
    "preserves session metadata for resume state $replyState and watch state $watchState with a late reply: $late",
    async ({ replyState, watchState, late }) => {
      const base = createMockTransport();
      const reply = holdResponse();
      const watchUpdate = holdResponse();
      const watchTimeout = holdResponse();
      const lookup = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.pausedSession,
      };
      const path = `/orgs/${ACME}/sessions/${target.sessionId}`;
      const { session: paused } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const resumed = {
        ...paused!,
        resumeWaitExpired: false,
        scheduledDeletionTime: undefined,
      };
      const fresh: Session =
        watchState === SessionState.ENDED
          ? {
              ...resumed,
              state: watchState,
              endReason: SessionEndReason.AGENT_EXITED,
            }
          : { ...resumed, state: watchState };
      let reads = 0;
      let lookupStarted = false;
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            if (++reads <= 2) return { session: paused };
            lookupStarted = true;
            await lookup.promise;
            return { session: fresh };
          },
          async resumeSession() {
            await reply.promise;
            return { session: { ...resumed, state: replyState } };
          },
          async *watchSession(_request, { signal }) {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            await watchUpdate.promise;
            if (signal.aborted) return;
            yield create(WatchSessionResponseSchema, {
              event: { case: "session", value: fresh },
            });
            if (watchState === SessionState.RUNNING) {
              yield create(WatchSessionResponseSchema, {
                event: {
                  case: "transcriptEvent",
                  value: {
                    sequence: 1000n,
                    event: {
                      case: "sessionState",
                      value: { state: AgentActivity.WORKING },
                    },
                  },
                },
              });
              if (late) {
                await watchTimeout.promise;
                if (signal.aborted) return;
                yield create(WatchSessionResponseSchema, {
                  event: { case: "session", value: paused! },
                });
              }
            }
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const transport: Transport = {
        unary(method, ...args) {
          return method.name === "ResumeSession" || method.name === "GetSession"
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const state = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;
      const banner = () =>
        screen.queryByRole("status", { name: "Session state" });
      const expectWatchedState = async () => {
        if (watchState === SessionState.RUNNING) {
          await screen.findByRole("button", { name: "Stop" });
        } else {
          await screen.findByRole("region", { name: "Session ended" });
        }
        expect(state()).toBe(watchState);
        expect(banner()).toBeNull();
      };

      try {
        renderConsole(path, { transport, queryClient });
        const resume = await screen.findByRole("button", {
          name: "Resume again",
        });
        await waitFor(() => {
          expect(reads).toBe(2);
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle");
        });
        await click(resume);
        if (!late) {
          await act(async () => reply.resolve());
          await screen.findByText(/waiting in the SandRun queue to resume/);
          expect(state()).toBe(replyState);
        }
        await act(async () => watchUpdate.resolve());
        await expectWatchedState();
        if (late) {
          await act(async () => reply.resolve());
          await waitFor(() => expect(lookupStarted).toBe(true));
          await expectWatchedState();
          if (watchState === SessionState.RUNNING) {
            await act(async () => watchTimeout.resolve());
            await screen.findByRole("button", { name: "Resume again" });
            await act(async () => lookup.resolve());
            await waitFor(() =>
              expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
            );
            expect(state()).toBe(SessionState.PAUSED);
            expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
          } else {
            await act(async () => lookup.resolve());
            await waitFor(() =>
              expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
            );
            await expectWatchedState();
          }
        } else {
          expect(lookupStarted).toBe(false);
        }
      } finally {
        reply.resolve();
        watchUpdate.resolve();
        watchTimeout.resolve();
        lookup.resolve();
      }
    },
  );

  test.each([{ refetchBeforeReply: true }, { refetchBeforeReply: false }])(
    "keeps a session refetched while an action waits only when $refetchBeforeReply",
    async ({ refetchBeforeReply }) => {
      const base = createMockTransport();
      const reply = holdResponse();
      const reconnect = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.pausedSession,
      };
      const { session: paused } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const ended: Session = {
        ...paused!,
        state: SessionState.ENDED,
        endReason: SessionEndReason.AGENT_EXITED,
      };
      const resumed: Session = {
        ...paused!,
        state: SessionState.RESUME_QUEUED,
        resumeWaitExpired: false,
        scheduledDeletionTime: undefined,
      };
      let reads = 0;
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            // The first read is the chat load; later ones follow a reconnect.
            return { session: ++reads === 1 ? paused : ended };
          },
          async resumeSession() {
            await reply.promise;
            return { session: resumed };
          },
          async *watchSession(_request, { signal }) {
            // Emit only caughtUp, as a reconnect does: the stream replays
            // transcript events but not session changes.
            await reconnect.promise;
            if (signal.aborted) return;
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const transport: Transport = {
        unary(method, ...args) {
          return method.name === "ResumeSession" || method.name === "GetSession"
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const state = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;
      const settled = () =>
        waitFor(() =>
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
        );

      try {
        renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
          transport,
          queryClient,
        });
        await click(
          await screen.findByRole("button", { name: "Resume again" }),
        );
        await settled();
        if (refetchBeforeReply) {
          await act(async () => reconnect.resolve());
          await screen.findByRole("region", { name: "Session ended" });
          await settled();
          expect(reads).toBe(2);
        }
        await act(async () => reply.resolve());
        if (refetchBeforeReply) {
          // The stale reply keeps the newer snapshot and asks for a fresh read.
          await waitFor(() => expect(reads).toBe(3));
          await settled();
          expect(state()).toBe(SessionState.ENDED);
          expect(
            screen.getByRole("region", { name: "Session ended" }),
          ).toBeTruthy();
          expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
        } else {
          // Nothing wrote to the cache meanwhile: the reply applies at once.
          await waitFor(() => expect(state()).toBe(SessionState.RESUME_QUEUED));
          await screen.findByText(/waiting in the SandRun queue to resume/);
          expect(reads).toBe(1);
        }
      } finally {
        reply.resolve();
        reconnect.resolve();
      }
    },
  );

  test.each([{ streamUpdate: false }, { streamUpdate: true }])(
    "keeps the resume reply over a stale session lookup in flight (stream update: $streamUpdate)",
    async ({ streamUpdate }) => {
      const base = createMockTransport();
      const reply = holdResponse();
      const catchUp = holdResponse();
      const watchUpdate = holdResponse();
      // The catch-up lookup and the lookup after the late resume reply.
      const catchUpLookup = holdResponse();
      const nextLookup = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.pausedSession,
      };
      const { session: paused } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const resumed: Session = {
        ...paused!,
        state: SessionState.RESUME_QUEUED,
        resumeWaitExpired: false,
        scheduledDeletionTime: undefined,
      };
      const running: Session = {
        ...resumed,
        state: SessionState.RUNNING,
      };
      let reads = 0;
      // The state that each held lookup answered, by read number.
      const answers = new Map<number, SessionState>();
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            // The first read is the chat load. The test holds every later
            // read. The request fixes its answer on arrival, so the catch-up
            // lookup stays older than a lookup that starts after it.
            const read = ++reads;
            if (read === 1) return { session: paused };
            const session = streamUpdate && read > 2 ? running : paused!;
            await (read === 2 ? catchUpLookup : nextLookup).promise;
            answers.set(read, session.state);
            return { session };
          },
          async resumeSession() {
            await reply.promise;
            return { session: resumed };
          },
          async *watchSession(_request, { signal }) {
            await catchUp.promise;
            if (signal.aborted) return;
            // The first stream after the load starts the catch-up lookup.
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            if (streamUpdate) {
              await watchUpdate.promise;
              if (signal.aborted) return;
              yield create(WatchSessionResponseSchema, {
                event: { case: "session", value: running },
              });
            }
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const transport: Transport = {
        unary(method, ...args) {
          return method.name === "ResumeSession" || method.name === "GetSession"
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const state = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;
      const settled = () =>
        waitFor(() =>
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
        );

      try {
        renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
          transport,
          queryClient,
        });
        await click(
          await screen.findByRole("button", { name: "Resume again" }),
        );
        // The catch-up lookup starts while the resume action is pending.
        await act(async () => catchUp.resolve());
        await waitFor(() => expect(reads).toBe(2));
        expect(queryClient.getQueryState(key)?.fetchStatus).toBe("fetching");
        if (streamUpdate) {
          await act(async () => watchUpdate.resolve());
          await waitFor(() => expect(state()).toBe(SessionState.RUNNING));
        }
        await act(async () => reply.resolve());
        if (streamUpdate) {
          // The older reply keeps the stream snapshot and asks for a lookup.
          await waitFor(() => expect(reads).toBe(3));
        } else {
          // The reply is newer than the lookup in flight: it cancels it.
          await screen.findByText(/waiting in the SandRun queue to resume/);
          expect(state()).toBe(SessionState.RESUME_QUEUED);
        }
        if (streamUpdate) {
          await act(async () => nextLookup.resolve());
          await settled();
          expect(state()).toBe(SessionState.RUNNING);
        }
        // The older lookup completes last, so it could overwrite the rest.
        await act(async () => catchUpLookup.resolve());
        await waitFor(() => expect(answers.has(2)).toBe(true));
        await settled();
        await settle();
        expect(reads).toBe(streamUpdate ? 3 : 2);
        expect(answers).toEqual(
          new Map(
            streamUpdate
              ? [
                  [2, SessionState.PAUSED],
                  [3, SessionState.RUNNING],
                ]
              : [[2, SessionState.PAUSED]],
          ),
        );
        if (streamUpdate) {
          expect(state()).toBe(SessionState.RUNNING);
          expect(
            screen.queryByRole("button", { name: "Resume again" }),
          ).toBeNull();
        } else {
          // The stale lookup did not overwrite the reply.
          expect(state()).toBe(SessionState.RESUME_QUEUED);
          expect(
            screen.getByText(/waiting in the SandRun queue to resume/),
          ).toBeTruthy();
        }
      } finally {
        reply.resolve();
        catchUp.resolve();
        watchUpdate.resolve();
        catchUpLookup.resolve();
        nextLookup.resolve();
      }
    },
  );

  test("keeps a newer session update when a send retry replays the first result", async () => {
    const base = createMockTransport();
    const watchUpdate = holdResponse();
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.pausedSession,
    };
    const { session: paused } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const resumed: Session = {
      ...paused!,
      state: SessionState.RESUME_QUEUED,
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    };
    const running: Session = { ...resumed, state: SessionState.RUNNING };
    let current: Session = paused!;
    const sent: { clientMessageId: string }[] = [];
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        async getSession() {
          return { session: current };
        },
        async sendMessage(request) {
          sent.push(request);
          // The first attempt reaches the server, but its reply is lost. The
          // retry gets the stored first result, as the API replays it.
          if (sent.length === 1) {
            throw new ConnectError("connection reset", Code.Unavailable);
          }
          return { session: resumed };
        },
        async *watchSession(_request, { signal }) {
          await watchUpdate.promise;
          if (signal.aborted) return;
          current = running;
          yield create(WatchSessionResponseSchema, {
            event: { case: "session", value: running },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const queryClient = testQueryClient();
    const transport: Transport = {
      unary(method, ...args) {
        return method.name === "SendMessage" || method.name === "GetSession"
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };
    const key = createConnectQueryKey({
      schema: SessionService.method.getSession,
      input: target,
      transport,
      cardinality: "finite",
    });
    const state = () =>
      queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;

    try {
      renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
        transport,
        queryClient,
      });
      const message = await screen.findByRole("textbox", { name: "Message" });
      await type(message, "Continue");
      await click(screen.getByRole("button", { name: "Send and resume" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      // A stream update marks the session running before the retry.
      await act(async () => watchUpdate.resolve());
      await waitFor(() => expect(state()).toBe(SessionState.RUNNING));
      await click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() => expect(sent).toHaveLength(2));
      expect(sent[1]!.clientMessageId).toBe(sent[0]!.clientMessageId);
      await settle();
      // The replayed first result does not revert the newer state.
      expect(state()).toBe(SessionState.RUNNING);
      expect(
        screen.queryByText(/waiting in the SandRun queue to resume/),
      ).toBeNull();
    } finally {
      watchUpdate.resolve();
    }
  });

  test.each([
    { kind: "mode", intervening: true },
    { kind: "option", intervening: true },
    { kind: "mode", intervening: false },
    { kind: "option", intervening: false },
  ] as const)(
    "applies a late $kind reply only without a newer session update (newer update: $intervening)",
    async ({ kind, intervening }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const reply = holdResponse();
      const watchUpdate = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.activeSession,
      };
      const { session: running } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const nextPermission =
        running!.permissionMode === PermissionMode.ASK
          ? PermissionMode.AUTO_APPROVE
          : PermissionMode.ASK;
      const changed: Session = { ...running!, label: "Changed by the reply" };
      const ended: Session = {
        ...running!,
        state: SessionState.ENDED,
        endReason: SessionEndReason.AGENT_EXITED,
      };
      let reads = 0;
      let watchedEnd = false;
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            reads++;
            return { session: watchedEnd ? ended : running };
          },
          async setSessionMode() {
            await reply.promise;
            return { session: { ...changed, permissionMode: nextPermission } };
          },
          async setSessionConfigOption() {
            await reply.promise;
            return { session: changed };
          },
          async *watchSession(_request, { signal }) {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            await watchUpdate.promise;
            if (signal.aborted) return;
            watchedEnd = true;
            yield create(WatchSessionResponseSchema, {
              event: { case: "session", value: ended },
            });
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const fixtureMethods = [
        "GetSession",
        "SetSessionMode",
        "SetSessionConfigOption",
      ];
      const transport: Transport = {
        unary(method, ...args) {
          return fixtureMethods.includes(method.name)
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const cached = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session;
      const settled = () =>
        waitFor(() =>
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
        );

      try {
        renderConsole(
          `/orgs/${target.organizationId}/sessions/${target.sessionId}`,
          {
            transport,
            queryClient,
          },
        );
        await click(
          await screen.findByRole("button", { name: "Mode and model" }),
        );
        const dialog = await screen.findByRole("dialog", {
          name: "Mode and model",
        });
        await settled();
        const readsBeforeReply = reads;
        if (kind === "mode") {
          await choose(
            within(dialog).getByRole("combobox", { name: "Permissions" }),
            nextPermission === PermissionMode.ASK
              ? "Ask before tools run"
              : "Auto-approve",
          );
        } else {
          await choose(
            within(dialog).getByRole("combobox", { name: "Model" }),
            "Opus",
          );
        }
        if (intervening) {
          await act(async () => watchUpdate.resolve());
          await screen.findByRole("region", { name: "Session ended" });
        }
        await act(async () => reply.resolve());
        if (intervening) {
          // The older reply keeps the ended snapshot and asks for a lookup.
          await waitFor(() => expect(reads).toBe(readsBeforeReply + 1));
          await settled();
          await settle();
          expect(cached()?.state).toBe(SessionState.ENDED);
          expect(cached()?.label).toBe(running!.label);
          expect(
            screen.getByRole("region", { name: "Session ended" }),
          ).toBeTruthy();
          expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
        } else {
          // Nothing wrote to the cache meanwhile: the reply applies at once.
          await waitFor(() =>
            expect(cached()?.label).toBe("Changed by the reply"),
          );
          expect(cached()?.state).toBe(running!.state);
          expect(reads).toBe(readsBeforeReply);
        }
      } finally {
        reply.resolve();
        watchUpdate.resolve();
      }
    },
  );

  test("shows only the feedback of the latest mode or option change in the options dialog", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.activeSession,
    };
    const { session: running } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const nextPermission =
      running!.permissionMode === PermissionMode.ASK
        ? "Auto-approve"
        : "Ask before tools run";
    let modeFails = true;
    let optionFails = true;
    // The fixture never changes the session, so the same controls stay
    // selectable for every attempt.
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        async setSessionMode() {
          if (modeFails) {
            throw new ConnectError(
              "mode change rejected",
              Code.FailedPrecondition,
            );
          }
          return { session: running };
        },
        async setSessionConfigOption() {
          if (optionFails) {
            throw new ConnectError(
              "model change rejected",
              Code.InvalidArgument,
            );
          }
          return { session: running };
        },
      }),
    );
    const transport: Transport = {
      unary(method, ...args) {
        return ["SetSessionMode", "SetSessionConfigOption"].includes(
          method.name,
        )
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream: (...args) => base.stream(...args),
    };
    const modeError = "mode change rejected (failed_precondition)";
    const optionError = "model change rejected (invalid_argument)";

    renderConsole(
      `/orgs/${target.organizationId}/sessions/${target.sessionId}`,
      {
        transport,
      },
    );
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const changePermission = () =>
      choose(
        within(dialog).getByRole("combobox", { name: "Permissions" }),
        nextPermission,
      );
    const changeModel = () =>
      choose(within(dialog).getByRole("combobox", { name: "Model" }), "Opus");

    // A failed mode change shows its own message and code.
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();

    // A later failed option change replaces it, not the other way around.
    await changeModel();
    expect(await within(dialog).findByText(optionError)).toBeTruthy();
    expect(within(dialog).queryByText(modeError)).toBeNull();

    // A later failed mode change replaces the option failure in turn.
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();
    expect(within(dialog).queryByText(optionError)).toBeNull();

    // A later success clears the failure of the other change.
    optionFails = false;
    await changeModel();
    await waitFor(() =>
      expect(within(dialog).queryByText(modeError)).toBeNull(),
    );
    expect(within(dialog).queryByRole("alert")).toBeNull();

    // A later success of the same kind clears its own failure.
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();
    modeFails = false;
    await changePermission();
    await waitFor(() =>
      expect(within(dialog).queryByText(modeError)).toBeNull(),
    );

    // Closing and reopening the dialog starts clean.
    modeFails = true;
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Done" }));
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "Mode and model" }),
      ).toBeNull(),
    );
    await click(screen.getByRole("button", { name: "Mode and model" }));
    const reopened = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    expect(within(reopened).queryByRole("alert")).toBeNull();
    expect(within(reopened).queryByText(modeError)).toBeNull();
  });

  test("keeps session option controls disabled after reopening while a change is pending", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetSessionMode") await held.promise;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const mode = within(dialog).getByRole("combobox", { name: "Mode" });
    const model = within(dialog).getByRole("combobox", { name: "Model" });
    try {
      await choose(mode, "Plan");
      await waitFor(() =>
        expect(
          calls.filter((call) => call.method === "SetSessionMode"),
        ).toHaveLength(1),
      );
      expect(isDisabled(mode)).toBe(true);
      expect(isDisabled(model)).toBe(true);
      await act(async () => {
        fireEvent.keyDown(dialog, { key: "Escape" });
      });
      await waitFor(() =>
        expect(
          screen.queryByRole("dialog", { name: "Mode and model" }),
        ).toBeNull(),
      );
      await click(screen.getByRole("button", { name: "Mode and model" }));
      const reopened = await screen.findByRole("dialog", {
        name: "Mode and model",
      });
      const reopenedMode = within(reopened).getByRole("combobox", {
        name: "Mode",
      });
      const reopenedModel = within(reopened).getByRole("combobox", {
        name: "Model",
      });
      expect(isDisabled(reopenedMode)).toBe(true);
      expect(isDisabled(reopenedModel)).toBe(true);
      await click(reopenedMode);
      expect(screen.queryByRole("option", { name: "Plan" })).toBeNull();
      expect(
        calls.filter((call) => call.method === "SetSessionMode"),
      ).toHaveLength(1);
      await act(async () => held.resolve());
      await settle();
      await waitFor(() => expect(isDisabled(reopenedMode)).toBe(false));
      expect(isDisabled(reopenedModel)).toBe(false);
    } finally {
      held.resolve();
    }
  });

  test("keeps mode and model changes disabled while a session pauses and resumes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.activeSession,
    };
    const { session } = await createClient(SessionService, base).getSession(
      target,
    );
    // The owner session advertises two modes and two models.
    const running: Session = { ...session!, state: SessionState.RUNNING };
    const resumeSteps = [
      {
        state: SessionState.PAUSING,
        banner:
          "The session is pausing. If you send a message now, the session resumes after the pause completes.",
      },
      {
        state: SessionState.PAUSED,
        banner:
          "The session is paused. Send a message or answer a permission request to resume it.",
      },
      {
        state: SessionState.RESUME_QUEUED,
        banner:
          "The session is waiting in the SandRun queue to resume once its device has capacity.",
      },
      {
        state: SessionState.RESUMING,
        banner: "The session is resuming.",
      },
    ].map((step) => ({ ...step, gate: holdResponse() }));
    const runningGate = holdResponse();
    let modeEdits = 0;
    let optionEdits = 0;
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        getSession: () => ({ session: running }),
        async setSessionMode() {
          modeEdits += 1;
          throw new ConnectError(
            "mode change rejected",
            Code.FailedPrecondition,
          );
        },
        async setSessionConfigOption() {
          optionEdits += 1;
          throw new ConnectError("model change rejected", Code.InvalidArgument);
        },
        async *watchSession(_request, { signal }) {
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          for (const step of resumeSteps) {
            await step.gate.promise;
            if (signal.aborted) return;
            yield create(WatchSessionResponseSchema, {
              event: {
                case: "session",
                value: { ...running, state: step.state },
              },
            });
          }
          await runningGate.promise;
          if (signal.aborted) return;
          yield create(WatchSessionResponseSchema, {
            event: {
              case: "session",
              value: { ...running, state: SessionState.RUNNING },
            },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const transport: Transport = {
      unary(method, ...args) {
        return [
          "GetSession",
          "SetSessionMode",
          "SetSessionConfigOption",
        ].includes(method.name)
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, { transport });
    await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const pausedDescription =
      "Resume the session to change these settings. Changes take effect from the agent’s next step.";
    const runningDescription =
      "Changes take effect from the running agent's next step.";
    expect(within(dialog).getByText(runningDescription)).toBeTruthy();

    try {
      for (const step of resumeSteps) {
        await act(async () => step.gate.resolve());
        await waitFor(() =>
          expect(
            screen.getByRole("status", { name: "Session state" }).textContent,
          ).toBe(step.banner),
        );
        expect(within(dialog).getByText(pausedDescription)).toBeTruthy();
        expect(within(dialog).queryByText(runningDescription)).toBeNull();
        const permissions = within(dialog).getByRole("combobox", {
          name: "Permissions",
        });
        const mode = within(dialog).getByRole("combobox", { name: "Mode" });
        const model = within(dialog).getByRole("combobox", { name: "Model" });
        expect(isDisabled(permissions)).toBe(true);
        expect(isDisabled(mode)).toBe(true);
        expect(isDisabled(model)).toBe(true);
        // Attempts to choose different settings do not open their menus or
        // send a request.
        await click(permissions);
        expect(screen.queryByRole("option")).toBeNull();
        await click(mode);
        expect(screen.queryByRole("option", { name: "Plan" })).toBeNull();
        expect(screen.queryByRole("option")).toBeNull();
        await click(model);
        expect(screen.queryByRole("option", { name: "Opus" })).toBeNull();
        expect(screen.queryByRole("option")).toBeNull();
        expect(modeEdits).toBe(0);
        expect(optionEdits).toBe(0);
      }
      await act(async () => runningGate.resolve());
      await waitFor(() =>
        expect(
          screen.queryByRole("status", { name: "Session state" }),
        ).toBeNull(),
      );
      expect(within(dialog).getByText(runningDescription)).toBeTruthy();
      expect(within(dialog).queryByText(pausedDescription)).toBeNull();
      expect(
        isDisabled(
          within(dialog).getByRole("combobox", { name: "Permissions" }),
        ),
      ).toBe(false);
      expect(
        isDisabled(within(dialog).getByRole("combobox", { name: "Mode" })),
      ).toBe(false);
      expect(
        isDisabled(within(dialog).getByRole("combobox", { name: "Model" })),
      ).toBe(false);
    } finally {
      for (const step of resumeSteps) step.gate.resolve();
      runningGate.resolve();
    }
  });

  test("shows the device-offline banner", async () => {
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.disconnectedSession}`);
    expect(
      await screen.findByText(/The session's device is offline/),
    ).toBeTruthy();
  });

  test("tells the user that a message can be sent while the session is pausing", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.pausedSession,
    };
    const { session: paused } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const pausing: Session = {
      ...paused!,
      state: SessionState.PAUSING,
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    };
    // The session stays PAUSING: the fixture never sends a later state.
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        getSession: () => ({ session: pausing }),
        async *watchSession(_request, { signal }) {
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const transport: Transport = {
      unary(method, ...args) {
        return method.name === "GetSession"
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, { transport });
    const banner = await screen.findByRole("status", { name: "Session state" });
    expect(banner.textContent).toBe(
      "The session is pausing. If you send a message now, the session resumes after the pause completes.",
    );
    // The composer stays usable and keeps the plain label: only PAUSED says
    // "Send and resume".
    expect(
      (screen.getByRole("textbox", { name: "Message" }) as HTMLTextAreaElement)
        .disabled,
    ).toBe(false);
    expect(screen.getByRole("button", { name: "Send" })).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Send and resume" }),
    ).toBeNull();
  });

  test("replaces the composer of an ended session with a restart from the transcript", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let restartedId: string | undefined;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "RestartSessionFromTranscript") {
          restartedId = (response.message as { session?: Session }).session
            ?.sessionId;
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    const ended = await screen.findByRole("region", { name: "Session ended" });
    expect(within(ended).getByText("The agent exited.")).toBeTruthy();
    expect(document.activeElement).toBe(
      within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }),
    );
    expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
    expect(await screen.findByText("The notes are in NOTES.md.")).toBeTruthy();
    await type(
      within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }),
      "Continue",
    );
    await click(
      within(ended).getByRole("button", {
        name: "Start new session from transcript",
      }),
    );
    expect(
      calls.find((c) => c.method === "RestartSessionFromTranscript")?.input,
    ).toMatchObject({
      sessionId: MOCK_IDS.endedSession,
      firstMessage: "Continue",
    });
    await waitFor(() => expect(restartedId).toBeTruthy());
    expect(restartedId).not.toBe(MOCK_IDS.endedSession);
    await waitFor(() =>
      expect(window.location.pathname).toBe(sessionPath(ACME, restartedId!)),
    );
  });

  test.each([
    ["opens the returned session", false],
    ["shows the incomplete-reply notice", true],
  ])(
    "shows the restart result before a held old-session refresh settles and %s",
    async (_, incomplete) => {
      const restartedId = "0194c200-1111-7000-8000-000000000099";
      const held = holdResponse();
      let holdOldSession = false;
      let heldReads = 0;
      const base = withReplySession(
        createMockTransport({ agentStepMs: 5 }),
        "RestartSessionFromTranscript",
        incomplete
          ? undefined
          : create(SessionSchema, { sessionId: restartedId }),
      );
      const { transport } = recording({
        ...base,
        async unary(method, signal, timeout, header, input, contextValues) {
          if (
            method.name === "GetSession" &&
            holdOldSession &&
            heldReads === 0
          ) {
            heldReads = 1;
            await held.promise;
          }
          return base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        },
      });
      const endedPath = `/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`;
      renderConsole(endedPath, { transport });
      const ended = await screen.findByRole("region", {
        name: "Session ended",
      });
      expect(
        await screen.findByText("The notes are in NOTES.md."),
      ).toBeTruthy();
      const field = within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }) as HTMLTextAreaElement;
      await type(field, "Continue");
      const restart = within(ended).getByRole<HTMLButtonElement>("button", {
        name: "Start new session from transcript",
      });
      holdOldSession = true;
      try {
        await click(restart);
        await waitFor(() => expect(heldReads).toBe(1));
        if (incomplete) {
          const notice = await within(ended).findByText(
            INCOMPLETE_REPLY_MESSAGE,
          );
          expect(notice.closest('[role="alert"]')).not.toBeNull();
          await waitFor(() => expect(restart.disabled).toBe(false));
          expect(field.readOnly).toBe(false);
          expect(field.value).toBe("Continue");
          expect(window.location.pathname).toBe(endedPath);
        } else {
          await waitFor(() =>
            expect(window.location.pathname).toBe(
              sessionPath(ACME, restartedId),
            ),
          );
        }
      } finally {
        await act(async () => held.resolve());
        await settle();
      }
    },
  );

  /** Delivers an ENDED state to the open chat of the active session. */
  async function endOpenChat(base: Transport = createMockTransport()) {
    const queryClient = testQueryClient();
    const { transport, calls } = recording(base);
    renderConsole(chatPath, { queryClient, transport });
    await screen.findByRole("textbox", { name: "Message" });
    const sessionKey = createConnectQueryKey({
      schema: SessionService.method.getSession,
      input: { organizationId: ACME, sessionId: MOCK_IDS.activeSession },
      transport,
      cardinality: "finite",
    });
    await waitFor(() => {
      expect(calls.filter((call) => call.method === "GetSession")).toHaveLength(
        2,
      );
      expect(queryClient.getQueryState(sessionKey)?.fetchStatus).toBe("idle");
    });
    const response = queryClient.getQueryData<GetSessionResponse>(sessionKey)!;
    return async () => {
      await act(async () => {
        queryClient.setQueryData<GetSessionResponse>(sessionKey, {
          ...response,
          session: {
            ...response.session!,
            state: SessionState.ENDED,
            endReason: SessionEndReason.AGENT_EXITED,
          },
        });
      });
    };
  }

  test("focuses the restart message when the composer that held the focus unmounts at the end of an open chat", async () => {
    const deliverEnded = await endOpenChat();
    const composer = screen.getByRole("textbox", { name: "Message" });
    composer.focus();
    expect(document.activeElement).toBe(composer);
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    });
    expect(document.activeElement).toBe(restartMessage);

    const restart = within(ended).getByRole("button", {
      name: "Start new session from transcript",
    });
    restart.focus();
    await click(restart);
    expect(
      within(ended).getByText("Enter the first message of the new session."),
    ).toBeTruthy();
    expect(document.activeElement).toBe(restart);
  });

  test("keeps the unsent composer text as the restart message when an open chat ends", async () => {
    const deliverEnded = await endOpenChat();
    await type(
      screen.getByRole("textbox", { name: "Message" }),
      "Draft that nobody sent",
    );
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    expect(restartMessage.value).toBe("Draft that nobody sent");
  });

  test("starts the restart message empty when the composer text was sent", async () => {
    const deliverEnded = await endOpenChat();
    await type(screen.getByRole("textbox", { name: "Message" }), "Sent text");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(
        (
          screen.getByRole("textbox", {
            name: "Message",
          }) as HTMLTextAreaElement
        ).value,
      ).toBe(""),
    );
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    expect(
      (
        within(ended).getByRole("textbox", {
          name: "First message of the new session",
        }) as HTMLTextAreaElement
      ).value,
    ).toBe("");
  });

  test.each([
    { fails: true, edit: false },
    { fails: true, edit: true },
    { fails: false, edit: true },
  ])(
    "recovers a draft when the watch ends the session during a send (fails=$fails, edit=$edit)",
    async ({ fails, edit }) => {
      const base = createMockTransport();
      const client = createClient(SessionService, base);
      const end = holdResponse();
      const reply = holdResponse();
      const sent: string[] = [];
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async sendMessage({ text }) {
            sent.push(text);
            await reply.promise;
            if (fails) {
              throw new ConnectError("Session ended", Code.FailedPrecondition);
            }
            return {};
          },
          async *watchSession(request, { signal }) {
            for await (const frame of client.watchSession(request, {
              signal,
            })) {
              yield frame;
              if (frame.event.case !== "caughtUp") continue;
              await end.promise;
              const { session } = await client.getSession({
                organizationId: request.organizationId,
                sessionId: request.sessionId,
              });
              yield create(WatchSessionResponseSchema, {
                event: {
                  case: "session",
                  value: {
                    ...session!,
                    state: SessionState.ENDED,
                    endReason: SessionEndReason.DEVICE_LOST,
                  },
                },
              });
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      renderConsole(chatPath, {
        queryClient,
        transport: {
          unary(method, ...args) {
            return (method.name === "SendMessage" ? fixture : base).unary(
              method,
              ...args,
            );
          },
          stream: fixture.stream,
        },
      });
      const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
        name: "Message",
      });
      await waitFor(() => expect(field.disabled).toBe(false));
      const original = "Explain the fix";
      const draft = edit ? "  Add a test\nnext  " : original;
      await type(field, original);
      await act(async () =>
        fireEvent.keyDown(field, { key: "Enter", ctrlKey: true }),
      );
      await waitFor(() => expect(sent).toEqual([original]));
      if (edit) await type(field, draft);
      await act(async () => end.resolve());
      const panel = within(
        await screen.findByRole("region", { name: "Session ended" }),
      );
      const restart = panel.getByRole<HTMLTextAreaElement>("textbox", {
        name: "First message of the new session",
      });
      expect(restart.value).toBe(draft);
      await act(async () => reply.resolve());
      await waitFor(() => expect(queryClient.isMutating()).toBe(0));
      if (fails) {
        const alert = await panel.findByRole("alert");
        expect(alert.textContent).toContain(
          "Session ended (failed_precondition)",
        );
        expect(alert.textContent).toContain(original);
        expect(
          panel.queryByRole("button", { name: "Retry failed message" }),
        ).toBeNull();
      } else {
        expect(panel.queryByRole("alert")).toBeNull();
      }
      expect(restart.value).toBe(draft);
    },
  );

  test("starts the restart message empty when a send finishes after the chat ended", async () => {
    const reply = holdResponse();
    const base = createMockTransport();
    const deliverEnded = await endOpenChat({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await reply.promise;
        return base.unary(method, ...rest);
      },
    });
    await type(screen.getByRole("textbox", { name: "Message" }), "Late text");
    await click(screen.getByRole("button", { name: "Send" }));
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    expect(restartMessage.value).toBe("Late text");
    await act(async () => reply.resolve());
    await waitFor(() => expect(restartMessage.value).toBe(""));
  });

  test("keeps an edited restart message when a send finishes after the chat ended", async () => {
    const reply = holdResponse();
    const base = createMockTransport();
    const deliverEnded = await endOpenChat({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await reply.promise;
        return base.unary(method, ...rest);
      },
    });
    await type(screen.getByRole("textbox", { name: "Message" }), "Late text");
    await click(screen.getByRole("button", { name: "Send" }));
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    await type(restartMessage, "Late text and more");
    await act(async () => reply.resolve());
    await settle(60);
    expect(restartMessage.value).toBe("Late text and more");
  });

  test("keeps a restart message that the user entered again when a send finishes after the chat ended", async () => {
    const reply = holdResponse();
    const base = createMockTransport();
    const deliverEnded = await endOpenChat({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await reply.promise;
        return base.unary(method, ...rest);
      },
    });
    await type(screen.getByRole("textbox", { name: "Message" }), "Late text");
    await click(screen.getByRole("button", { name: "Send" }));
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    await type(restartMessage, "");
    await type(restartMessage, "Late text");
    await act(async () => reply.resolve());
    await settle(60);
    expect(restartMessage.value).toBe("Late text");
  });

  for (const blurred of [false, true]) {
    test(`keeps the reading position when a scrolled-back chat ends with the composer ${blurred ? "blurred" : "focused"}`, async () => {
      const deliverEnded = await endOpenChat();
      const composer = screen.getByRole("textbox", { name: "Message" });
      composer.focus();
      if (blurred) composer.blur();
      else expect(document.activeElement).toBe(composer);
      const transcript = screen.getByRole("region", { name: "Transcript" });
      const end = transcript.lastElementChild as HTMLElement;
      // The user wheeled back: the end marker is below the viewport.
      end.getBoundingClientRect = () =>
        ({ top: window.innerHeight + 1000 }) as DOMRect;
      fireEvent.scroll(window);
      const focused: Element[] = [];
      const originalFocus = HTMLElement.prototype.focus;
      HTMLElement.prototype.focus = function (...args) {
        focused.push(this);
        return originalFocus.apply(this, args);
      };
      try {
        await deliverEnded();
        const ended = await screen.findByRole("region", {
          name: "Session ended",
        });
        const restartMessage = within(ended).getByRole("textbox", {
          name: "First message of the new session",
        });
        expect(focused).not.toContain(restartMessage);
        if (!blurred) {
          expect(document.activeElement).toBe(transcript);
        }
      } finally {
        HTMLElement.prototype.focus = originalFocus;
      }
    });
  }

  test("keeps the transcript focus and scroll position when an open chat ends", async () => {
    const deliverEnded = await endOpenChat();
    const control = document.querySelector<HTMLElement>(
      ".chat button, .chat a[href]",
    );
    expect(control).not.toBeNull();
    control!.focus();
    expect(document.activeElement).toBe(control);
    // The user scrolled up: the end of the transcript is far below the window.
    const scrolledUp = 480;
    Object.defineProperty(window, "scrollY", {
      configurable: true,
      value: scrolledUp,
    });
    const focused: Element[] = [];
    const originalFocus = HTMLElement.prototype.focus;
    HTMLElement.prototype.focus = function (...args) {
      focused.push(this);
      return originalFocus.apply(this, args);
    };
    try {
      await deliverEnded();
      const ended = await screen.findByRole("region", {
        name: "Session ended",
      });
      const restartMessage = within(ended).getByRole("textbox", {
        name: "First message of the new session",
      });
      expect(document.activeElement).toBe(control);
      expect(focused).not.toContain(restartMessage);
      expect(window.scrollY).toBe(scrolledUp);
    } finally {
      HTMLElement.prototype.focus = originalFocus;
      Reflect.deleteProperty(window, "scrollY");
    }
  });

  test("locks the first message while a restart is pending and unlocks it after a failure", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let fail: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      fail = resolve;
    });
    const { transport } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "RestartSessionFromTranscript") {
          await held;
          throw new ConnectError("unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const field = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    await type(field, "Continue");
    await click(
      within(ended).getByRole("button", {
        name: "Start new session from transcript",
      }),
    );
    expect(field.readOnly).toBe(true);
    await act(async () => fail());
    await waitFor(() => expect(field.readOnly).toBe(false));
    expect(field.value).toBe("Continue");
  });

  test("clears an obsolete message size error with the restart draft", async () => {
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`);
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const field = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    const submit = within(ended).getByRole("button", {
      name: "Start new session from transcript",
    });
    const oversized = "word ".repeat(210_000);
    const sizeAlert =
      "the prompt is larger than the 1 MiB input limit (invalid_argument)";

    await type(field, oversized);
    await click(submit);
    expect(await within(ended).findByText(sizeAlert)).toBeTruthy();
    expect(field.value).toBe(oversized);

    await type(field, "");
    expect(within(ended).queryByText(sizeAlert)).toBeNull();
    expect(field.getAttribute("aria-invalid")).toBeNull();

    await click(submit);
    expect(
      await within(ended).findByText(
        "Enter the first message of the new session.",
      ),
    ).toBeTruthy();
    expect(within(ended).queryByText(sizeAlert)).toBeNull();
    expect(field.getAttribute("aria-invalid")).toBe("true");

    await type(field, "hi");
    expect(
      within(ended).queryByText("Enter the first message of the new session."),
    ).toBeNull();
    expect(within(ended).queryByText(sizeAlert)).toBeNull();
    expect(field.getAttribute("aria-invalid")).toBeNull();
  });

  test("keeps the restart panel in view when an ended chat follows the end of the transcript", async () => {
    const panelHeight = 240;
    const original = Element.prototype.getBoundingClientRect;
    Element.prototype.getBoundingClientRect = function () {
      const rect = original.call(this);
      return this.classList.contains("ended")
        ? ({ ...rect.toJSON(), height: panelHeight } as DOMRect)
        : rect;
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`);
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      // The panel sits below the end marker. The marker keeps the panel's
      // height clear of the viewport bottom, as the composer's height for a
      // running chat, so the focused restart field is not scrolled away.
      const marker = transcript.lastElementChild as HTMLElement;
      await waitFor(() =>
        expect(marker.style.scrollMarginBlockEnd).toBe(`${panelHeight}px`),
      );
    } finally {
      Element.prototype.getBoundingClientRect = original;
    }
  });

  test("stays on another page when a restart finishes after the user left", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "RestartSessionFromTranscript") await held;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    const ended = await screen.findByRole("region", { name: "Session ended" });
    await type(
      within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }),
      "Continue",
    );
    await click(
      within(ended).getByRole("button", {
        name: "Start new session from transcript",
      }),
    );
    await click(screen.getByRole("link", { name: "Settings" }));
    const settingsPath = window.location.pathname;
    expect(settingsPath).toBe(`/orgs/${ACME}/settings`);
    await act(async () => release());
    await waitFor(() =>
      expect(
        calls.some((c) => c.method === "RestartSessionFromTranscript"),
      ).toBe(true),
    );
    await settle();
    expect(window.location.pathname).toBe(settingsPath);
  });

  test.each([
    ["omits the session", undefined],
    ["has an empty session id", create(SessionSchema, { sessionId: "" })],
  ])(
    "shows an error and keeps the draft when the restart reply %s",
    async (_, session) => {
      const endedPath = `/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`;
      renderConsole(endedPath, {
        transport: withReplySession(
          createMockTransport({ agentStepMs: 5 }),
          "RestartSessionFromTranscript",
          session,
        ),
      });
      const ended = await screen.findByRole("region", {
        name: "Session ended",
      });
      await type(
        within(ended).getByRole("textbox", {
          name: "First message of the new session",
        }),
        "Continue",
      );
      await click(
        within(ended).getByRole("button", {
          name: "Start new session from transcript",
        }),
      );
      const notice = await within(ended).findByText(INCOMPLETE_REPLY_MESSAGE);
      expect(notice.closest('[role="alert"]')).not.toBeNull();
      expect(window.location.pathname).toBe(endedPath);
      expect(
        (
          within(ended).getByRole("textbox", {
            name: "First message of the new session",
          }) as HTMLTextAreaElement
        ).value,
      ).toBe("Continue");
    },
  );

  test("explains an agent installation failure", async () => {
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.installFailedSession}`);
    expect(
      await screen.findByText(
        /The agent could not be installed in the sandbox/,
      ),
    ).toBeTruthy();
  });

  test("shows only metadata of another member's session", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.otherSession}`, {
      transport,
    });
    expect(
      await screen.findByText(
        "This session belongs to another member. Only its owner can read the chat.",
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Transcript" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete session" })).toBeNull();
    expect(calls.some((c) => c.method === "ListSessionEvents")).toBe(false);
  });

  test("deletes a session after a confirmation", async () => {
    renderConsole(chatPath);
    await click(await screen.findByRole("button", { name: "Delete session" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        /permanently deletes the session's sandbox and transcript/,
      ),
    ).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Delete session" }));
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`),
    );
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).queryByText("Fix the flaky upload test")).toBeNull();
  });

  test("keeps a reopened delete confirmation disabled while the first request is pending", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const first = holdResponse();
    let firstSettled = false;
    let deleteCalls = 0;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name !== "DeleteSession") {
          return base.unary(method, ...rest);
        }
        deleteCalls += 1;
        if (deleteCalls === 1) {
          try {
            await first.promise;
          } finally {
            firstSettled = true;
          }
        }
        if (!firstSettled) {
          throw new ConnectError("item was not found", Code.NotFound);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    await screen.findByRole("region", { name: "Session ended" });
    await click(await screen.findByRole("button", { name: "Delete session" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Delete session" }));
    const confirmButton = () =>
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: "Delete session",
      }) as HTMLButtonElement;
    try {
      await act(async () => {
        fireEvent.keyDown(dialog, { key: "Escape" });
      });
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      await click(
        await screen.findByRole("button", { name: "Delete session" }),
      );
      await screen.findByRole("alertdialog");
      expect(confirmButton().disabled).toBe(true);
      await click(confirmButton());
      expect(deleteCalls).toBe(1);
      expect(
        calls.filter((call) => call.method === "DeleteSession"),
      ).toHaveLength(1);
      expect(screen.queryByText(/not_found/)).toBeNull();
      await act(async () => {
        first.reject(new ConnectError("delete failed", Code.Unavailable));
      });
      await settle();
      expect(confirmButton().disabled).toBe(false);
      await click(confirmButton());
      await waitFor(() =>
        expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`),
      );
      expect(
        calls.filter((call) => call.method === "DeleteSession"),
      ).toHaveLength(2);
    } finally {
      if (!firstSettled) {
        first.reject(new ConnectError("delete failed", Code.Unavailable));
      }
    }
  });

  describe("a delete whose reply is held after the session is gone", () => {
    // The mock removes the session, then holds the reply. A metadata read in
    // between reports not_found and unmounts the chat view.
    async function startHeldDelete({
      dismissBeforeRemoval = false,
    }: { dismissBeforeRemoval?: boolean } = {}) {
      const base = createMockTransport({ agentStepMs: 5 });
      // The live stream reports not_found as soon as the mock removes the
      // session, which unmounts the chat like the metadata read below. A test
      // that needs the open dialog after the removal dismisses it before.
      let openRemoval: () => void = () => {};
      const removalAllowed = new Promise<void>((resolve) => {
        openRemoval = resolve;
      });
      let release: () => void = () => {};
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      let removed: () => void = () => {};
      const removedOnServer = new Promise<void>((resolve) => {
        removed = resolve;
      });
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "DeleteSession") {
            return base.unary(method, ...rest);
          }
          await removalAllowed;
          const response = await base.unary(method, ...rest);
          removed();
          await held;
          return response;
        },
      });
      const queryClient = testQueryClient();
      renderConsole(chatPath, { queryClient, transport });
      const sessionKey = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: { organizationId: ACME, sessionId: MOCK_IDS.activeSession },
        transport,
        cardinality: "finite",
      });
      await click(
        await screen.findByRole("button", { name: "Delete session" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      await click(
        within(dialog).getByRole("button", { name: "Delete session" }),
      );
      if (dismissBeforeRemoval) {
        const open = screen.getByRole("alertdialog");
        await act(async () => fireEvent.keyDown(open, { key: "Escape" }));
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
      }
      openRemoval();
      await removedOnServer;
      return { calls, queryClient, sessionKey, release };
    }

    async function failMetadataRead(
      queryClient: QueryClient,
      sessionKey: ReturnType<typeof createConnectQueryKey>,
    ) {
      await act(async () => {
        await queryClient.invalidateQueries({ queryKey: sessionKey });
      });
      expect(
        await screen.findByText(
          "This item was not found, or you no longer have access to it. (not_found)",
        ),
      ).toBeTruthy();
    }

    test("opens the session list after the chat view unmounted", async () => {
      const { calls, queryClient, sessionKey, release } =
        await startHeldDelete();
      await failMetadataRead(queryClient, sessionKey);
      expect(window.location.pathname).toBe(chatPath);
      await act(async () => release());
      await waitFor(() =>
        expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`),
      );
      expect(calls.filter((c) => c.method === "DeleteSession")).toHaveLength(1);
    });

    test("keeps the route when the confirmation was dismissed", async () => {
      const { queryClient, sessionKey, release } = await startHeldDelete({
        dismissBeforeRemoval: true,
      });
      await act(async () => release());
      await settle();
      await failMetadataRead(queryClient, sessionKey);
      await settle();
      expect(window.location.pathname).toBe(chatPath);
    });

    test("keeps the other route when the user left and came back", async () => {
      const { queryClient, sessionKey, release } = await startHeldDelete();
      await failMetadataRead(queryClient, sessionKey);
      await click(screen.getByRole("link", { name: "Settings" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(chatPath);
      await act(async () => release());
      await settle();
      expect(window.location.pathname).toBe(chatPath);
    });
  });

  test("returns to the session list without waiting for the deleted session lookup", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const heldLookup = holdResponse();
    let deleted = false;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "DeleteSession") {
          const response = await base.unary(method, ...rest);
          deleted = true;
          return response;
        }
        if (method.name === "GetSession" && deleted) {
          await heldLookup.promise;
          throw new ConnectError("session not found", Code.NotFound);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Delete session" }));
    const dialog = await screen.findByRole("alertdialog");
    try {
      await click(
        within(dialog).getByRole("button", { name: "Delete session" }),
      );
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      const list = await screen.findByRole("list", { name: "Sessions" });
      expect(within(list).queryByText("Fix the flaky upload test")).toBeNull();
      expect(within(list).getByText("Upgrade the build tools")).toBeTruthy();
    } finally {
      await act(async () => heldLookup.resolve());
    }
    await settle();
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).queryByText("Fix the flaky upload test")).toBeNull();
    expect(
      calls.filter(
        (call) =>
          call.method === "GetSession" &&
          (call.input as { sessionId?: string }).sessionId ===
            MOCK_IDS.activeSession,
      ).length,
    ).toBeGreaterThan(1);
  });

  test("shows a not-found notice for a deleted session", async () => {
    renderConsole(
      `/orgs/${ACME}/sessions/0194c200-0000-7000-8000-0000000000ff`,
    );
    expect(
      await screen.findByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeTruthy();
  });
});
