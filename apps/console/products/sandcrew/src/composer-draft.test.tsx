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
  InputRejectionReason,
  PermissionOutcome,
  StopReason,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { SessionState } from "@delino/sandcrew-protos/v1/common_pb";
import {
  SessionService,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  type CancelTurnRequest,
  type SendMessageRequest,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  createEvent,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { QueryClientTracker } from "./testing/query-client-teardown.ts";
import { buildTranscript } from "./transcript.ts";

const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

const queryClients = new QueryClientTracker();

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(async () => {
  // Unmount first, so that no observer starts a fetch or a GC timer again.
  cleanup();
  await queryClients.dispose();
});

async function settle(ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

function openSession(sessionId: string) {
  window.history.replaceState(
    null,
    "",
    `/orgs/${MOCK_IDS.acme}/sessions/${sessionId}`,
  );
}

async function renderChat(transport: Transport) {
  openSession(MOCK_IDS.activeSession);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={queryClients.track(
          new QueryClient({
            defaultOptions: {
              queries: { retry: false },
              mutations: { retry: false },
            },
          }),
        )}
      />
    </AuthContextProvider>,
  );
  const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
    name: "Message",
  });
  await waitFor(() => expect(field.disabled).toBe(false));
  return field;
}

async function click(element: HTMLElement) {
  await act(async () => fireEvent.click(element));
}

async function submit(field: HTMLTextAreaElement, text: string) {
  await type(field, text);
  await click(screen.getByRole("button", { name: "Send" }));
}

async function stopAndConfirmDiscard() {
  await click(screen.getByRole("button", { name: "Stop" }));
  const dialog = await screen.findByRole("alertdialog");
  await click(within(dialog).getByRole("button", { name: "Stop and discard" }));
}

function userMessage(text: string, promptInputId?: string) {
  return {
    case: "userMessageChunk" as const,
    value: {
      content: { block: { case: "text" as const, value: text } },
      promptInputId,
    },
  };
}

function holdSendReply(base: Transport, sendNumber: number) {
  let sends = 0;
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const transport: Transport = {
    ...base,
    async unary(method, ...rest) {
      const hold =
        method.name === SessionService.method.sendMessage.name &&
        ++sends === sendNumber;
      const response = await base.unary(method, ...rest);
      if (hold) await held;
      return response;
    },
  };
  return { transport, release };
}

function inboxId(clientMessageId: string) {
  return `inbox-${clientMessageId}`;
}

function scriptedChat(
  activity: AgentActivity,
  sendMessage: (request: SendMessageRequest) => void = () => {},
  cancelTurn: (request: CancelTurnRequest) => void | Promise<void> = () => {},
  legacyAPI = false,
) {
  const base = createMockTransport();
  const events: TranscriptEvent[] = [];
  const inputIds = new Map<string, string>();
  const updates = new EventTarget();
  const publish = (
    event: NonNullable<MessageInitShape<typeof TranscriptEventSchema>["event"]>,
  ) => {
    events.push(
      create(TranscriptEventSchema, {
        sequence: BigInt(events.length + 1),
        event,
      }),
    );
    updates.dispatchEvent(new Event("transcript"));
  };
  publish({ case: "sessionState", value: { state: activity } });
  const fixture = createRouterTransport((router) =>
    router.service(SessionService, {
      listSessionEvents({ afterSequence }) {
        return {
          events: events.filter((event) => event.sequence > afterSequence),
        };
      },
      sendMessage(request) {
        sendMessage(request);
        const inputId = inboxId(request.clientMessageId);
        inputIds.set(request.text, inputId);
        return legacyAPI ? {} : { inputId };
      },
      async cancelTurn(request) {
        await cancelTurn(request);
        return {};
      },
      async *watchSession({ afterSequence }, { signal }) {
        yield create(WatchSessionResponseSchema, {
          event: { case: "caughtUp", value: {} },
        });
        while (!signal.aborted) {
          const next = events.find((event) => event.sequence > afterSequence);
          if (next !== undefined) {
            afterSequence = next.sequence;
            yield create(WatchSessionResponseSchema, {
              event: { case: "transcriptEvent", value: next },
            });
            continue;
          }
          await new Promise<void>((resolve) => {
            const done = () => {
              updates.removeEventListener("transcript", done);
              signal.removeEventListener("abort", done);
              resolve();
            };
            updates.addEventListener("transcript", done);
            signal.addEventListener("abort", done);
          });
        }
      },
    }),
  );
  const fixtureMethods = new Set([
    "ListSessionEvents",
    "SendMessage",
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
  return { transport, publish, inputIds };
}

/**
 * Renders the chat of the active mock session, submits `text` and holds the
 * SendMessage reply until the test releases it.
 */
async function sendHeld(text: string) {
  const base = createMockTransport({ agentStepMs: 5 });
  let release!: (failure?: ConnectError) => void;
  const held = new Promise<ConnectError | undefined>((resolve) => {
    release = resolve;
  });
  const transport: Transport = {
    ...base,
    async unary(method, ...rest) {
      if (method.name === SessionService.method.sendMessage.name) {
        const failure = await held;
        if (failure !== undefined) throw failure;
      }
      return base.unary(method, ...rest);
    },
  };
  const field = await renderChat(transport);
  await submit(field, text);
  await settle();
  return {
    field,
    reply: async (failure?: ConnectError) => {
      await act(async () => release(failure));
      await settle();
    },
  };
}

/**
 * Renders the chat of the active mock session with one accepted SendMessage
 * operation per client message ID. The first reply stays pending until the
 * test releases it as a success or a deadline error.
 */
async function followUpChat(firstReply: "success" | "timeout") {
  const scripted = scriptedChat(AgentActivity.IDLE);
  const requests: SendMessageRequest[] = [];
  const operations: string[] = [];
  const accepted = new Set<string>();
  let sends = 0;
  let release!: () => void;
  const held = new Promise<void>((resolve, reject) => {
    release = () => {
      if (firstReply === "timeout") {
        reject(new ConnectError("deadline exceeded", Code.DeadlineExceeded));
      } else {
        resolve();
      }
    };
  });
  const transport: Transport = {
    ...scripted.transport,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === SessionService.method.sendMessage.name) {
        const request = input as SendMessageRequest;
        requests.push(request);
        if (!accepted.has(request.clientMessageId)) {
          accepted.add(request.clientMessageId);
          operations.push(request.clientMessageId);
        }
        const response = await scripted.transport.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const index = sends++;
        if (index === 0) await held;
        return response;
      }
      return scripted.transport.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
    },
  };
  const field = await renderChat(transport);
  return {
    field,
    publish: scripted.publish,
    requests,
    operations,
    reply: async () => {
      await act(async () => release());
      await settle();
    },
  };
}

/**
 * Renders the chat of the active mock session with one accepted SendMessage
 * operation per client message ID. The first reply succeeds and the second
 * reply stays pending until the test releases it as a deadline error.
 */
async function queuedFollowUpChat() {
  const scripted = scriptedChat(AgentActivity.IDLE);
  const requests: SendMessageRequest[] = [];
  const operations: string[] = [];
  const accepted = new Set<string>();
  let sends = 0;
  let release!: () => void;
  const held = new Promise<void>((_resolve, reject) => {
    release = () =>
      reject(new ConnectError("deadline exceeded", Code.DeadlineExceeded));
  });
  const transport: Transport = {
    ...scripted.transport,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === SessionService.method.sendMessage.name) {
        const request = input as SendMessageRequest;
        requests.push(request);
        if (!accepted.has(request.clientMessageId)) {
          accepted.add(request.clientMessageId);
          operations.push(request.clientMessageId);
        }
        const response = await scripted.transport.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (sends++ === 1) await held;
        return response;
      }
      return scripted.transport.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
    },
  };
  const field = await renderChat(transport);
  return {
    field,
    publish: scripted.publish,
    requests,
    operations,
    reply: async () => {
      await act(async () => release());
      await settle();
    },
  };
}

describe("composer draft while a send is pending", () => {
  test("clears an untouched draft after the send succeeds", async () => {
    const { field, reply } = await sendHeld("Explain the fix");
    expect(field.value).toBe("Explain the fix");
    await reply();
    expect(field.value).toBe("");
  });

  test.each([
    ["the sent text again", "Explain the fix"],
    ["a different text", "And add a test"],
  ])("keeps a draft that enters %s", async (_, replacement) => {
    const { field, reply } = await sendHeld("Explain the fix");
    await type(field, "");
    await type(field, replacement);
    await reply();
    expect(field.value).toBe(replacement);
  });

  test("keeps the draft and shows the error when the send fails", async () => {
    const { field, reply } = await sendHeld("Explain the fix");
    await reply(new ConnectError("the service is down", Code.Unavailable));
    expect(field.value).toBe("Explain the fix");
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(
      screen.getByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();
  });

  test("keeps a failed message recoverable beside a newer draft", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sent: { clientMessageId: string; text: string }[] = [];
    let failFirst = true;
    let release!: () => void;
    // Workaround: the console tsconfig lib is ES2023, which lacks
    // Promise.withResolvers. Remove this wrapper when the lib includes ES2024.
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name === SessionService.method.sendMessage.name) {
          sent.push(input as { clientMessageId: string; text: string });
          if (failFirst) {
            failFirst = false;
            await held;
            throw new ConnectError("deadline exceeded", Code.DeadlineExceeded);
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
    const field = await renderChat(transport);
    const paragraph = "Explain the synthetic fix";
    await submit(field, paragraph);
    await waitFor(() => expect(sent).toHaveLength(1));
    await type(field, "And add a test");
    expect(field.value).toBe("And add a test");

    await act(async () => release());
    await waitFor(() =>
      expect(screen.getByText("Failed message")).toBeTruthy(),
    );
    expect(field.value).toBe("And add a test");
    expect(
      screen.getByText("Something went wrong. Try again. (deadline_exceeded)"),
    ).toBeTruthy();
    expect(screen.getByText(paragraph)).toBeTruthy();

    // Editing the newer draft leaves the failed message recoverable.
    await type(field, "And add another test");
    expect(screen.getByText(paragraph)).toBeTruthy();

    // Sending the newer draft with Control+Enter keeps the failed message.
    await act(async () =>
      fireEvent.keyDown(field, { key: "Enter", ctrlKey: true }),
    );
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]!.text).toBe("And add another test");
    expect(sent[1]!.clientMessageId).not.toBe(sent[0]!.clientMessageId);
    await waitFor(() => expect(field.value).toBe(""));
    expect(screen.getByText("Failed message")).toBeTruthy();

    await click(screen.getByRole("button", { name: "Retry failed message" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]!.text).toBe(paragraph);
    expect(sent[2]!.clientMessageId).toBe(sent[0]!.clientMessageId);
    await waitFor(() =>
      expect(screen.queryByText("Failed message")).toBeNull(),
    );
  });
});

describe("composer follow-up after a timed-out reply", () => {
  const message = "Next item";
  const answer = "Synthetic completed answer";

  async function finishFirstTurn(
    publish: (
      event: NonNullable<
        MessageInitShape<typeof TranscriptEventSchema>["event"]
      >,
    ) => void,
    promptInputId: string,
  ) {
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await act(async () => {
      publish(userMessage(message, promptInputId));
      publish({
        case: "agentMessageChunk",
        value: {
          content: { block: { case: "text", value: answer } },
        },
      });
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      publish({
        case: "sessionState",
        value: { state: AgentActivity.IDLE },
      });
    });
    await within(transcript).findByText(answer);
    await within(transcript).findByText("Turn ended");
  }

  test("starts a second operation when a retyped follow-up follows a completed timed-out turn", async () => {
    const chat = await followUpChat("timeout");
    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(1));
    const firstInputId = inboxId(chat.requests[0]!.clientMessageId);
    await finishFirstTurn(chat.publish, firstInputId);
    await type(chat.field, "");
    await type(chat.field, message);
    expect(chat.field.value).toBe(message);

    await chat.reply();
    await waitFor(() =>
      expect(screen.getByText("Failed message")).toBeTruthy(),
    );
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chat.field.value).toBe(""));

    expect(chat.requests).toHaveLength(2);
    expect(chat.operations).toHaveLength(2);
    expect(chat.requests[1]!.clientMessageId).not.toBe(
      chat.requests[0]!.clientMessageId,
    );
  });

  test("keeps the original operation ID for the failed-message retry action", async () => {
    const chat = await followUpChat("timeout");
    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(1));
    const firstInputId = inboxId(chat.requests[0]!.clientMessageId);
    await finishFirstTurn(chat.publish, firstInputId);
    await type(chat.field, "");
    await type(chat.field, message);

    await chat.reply();
    await waitFor(() =>
      expect(screen.getByText("Failed message")).toBeTruthy(),
    );
    await click(screen.getByRole("button", { name: "Retry failed message" }));
    await waitFor(() =>
      expect(screen.queryByText("Failed message")).toBeNull(),
    );

    expect(chat.field.value).toBe(message);
    expect(chat.requests).toHaveLength(2);
    expect(chat.requests[1]!.clientMessageId).toBe(
      chat.requests[0]!.clientMessageId,
    );
    expect(chat.operations).toHaveLength(1);
  });

  test("starts a second operation after a successful first reply", async () => {
    const chat = await followUpChat("success");
    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(1));
    const firstInputId = inboxId(chat.requests[0]!.clientMessageId);
    await finishFirstTurn(chat.publish, firstInputId);
    await type(chat.field, "");
    await type(chat.field, message);

    await chat.reply();
    expect(chat.field.value).toBe(message);
    expect(screen.queryByText("Failed message")).toBeNull();
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chat.field.value).toBe(""));

    expect(chat.requests).toHaveLength(2);
    expect(chat.operations).toHaveLength(2);
    expect(chat.requests[1]!.clientMessageId).not.toBe(
      chat.requests[0]!.clientMessageId,
    );
  });

  test("reuses the queued operation ID when an earlier identical turn completes", async () => {
    const chat = await queuedFollowUpChat();
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(1));
    await waitFor(() => expect(chat.field.value).toBe(""));
    const firstInputId = inboxId(chat.requests[0]!.clientMessageId);
    await act(async () => {
      chat.publish(userMessage(message, firstInputId));
      chat.publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
    });
    await within(transcript).findByText(message);
    await screen.findByRole("button", { name: "Stop" });

    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(2));
    await act(async () => {
      chat.publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
    });
    await within(transcript).findByText("Turn ended");
    await type(chat.field, "");
    await type(chat.field, message);

    await chat.reply();
    await waitFor(() =>
      expect(screen.getByText("Failed message")).toBeTruthy(),
    );
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chat.field.value).toBe(""));

    expect(chat.requests).toHaveLength(3);
    expect(chat.requests[2]!.clientMessageId).toBe(
      chat.requests[1]!.clientMessageId,
    );
    expect(chat.operations).toHaveLength(2);
  });

  test("preserves the follow-up attempt when a failed send recovers after leaving the chat", async () => {
    const chat = await followUpChat("timeout");
    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(1));
    const firstInputId = inboxId(chat.requests[0]!.clientMessageId);

    await click(screen.getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}/settings`);
    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: "Message",
    });
    await waitFor(() => expect(field.disabled).toBe(false));

    await chat.reply();
    await waitFor(() =>
      expect(
        screen.getByText(
          "Something went wrong. Try again. (deadline_exceeded)",
        ),
      ).toBeTruthy(),
    );
    await finishFirstTurn(chat.publish, firstInputId);
    await type(field, "");
    await type(field, message);

    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(field.value).toBe(""));

    expect(chat.requests).toHaveLength(2);
    expect(chat.operations).toHaveLength(2);
    expect(chat.requests[1]!.clientMessageId).not.toBe(
      chat.requests[0]!.clientMessageId,
    );
  });

  test("reuses the operation ID for an unchanged retry without a streamed receipt", async () => {
    const chat = await followUpChat("timeout");
    await submit(chat.field, message);
    await waitFor(() => expect(chat.requests).toHaveLength(1));

    await chat.reply();
    expect(chat.field.value).toBe(message);
    expect(
      screen.getByText("Something went wrong. Try again. (deadline_exceeded)"),
    ).toBeTruthy();
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chat.field.value).toBe(""));

    expect(chat.requests).toHaveLength(2);
    expect(chat.requests[1]!.clientMessageId).toBe(
      chat.requests[0]!.clientMessageId,
    );
    expect(chat.operations).toHaveLength(1);
  });
});

describe("composer send shortcut", () => {
  type ShortcutReply = "rejected" | "accepted" | "held";

  async function renderShortcutChat(reply: ShortcutReply) {
    const base = createMockTransport({ agentStepMs: 5 });
    const requests: { clientMessageId: string; text: string }[] = [];
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name === SessionService.method.sendMessage.name) {
          requests.push(input as { clientMessageId: string; text: string });
          if (reply === "rejected") {
            throw new ConnectError("Message rejected", Code.InvalidArgument);
          }
          if (reply === "held") await held;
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
    const field = await renderChat(transport);
    await type(field, "Explain the fix");
    return { field, requests, release };
  }

  async function pressShortcut(field: HTMLTextAreaElement, repeat = false) {
    const event = createEvent.keyDown(field, {
      key: "Enter",
      ctrlKey: true,
      repeat,
    });
    await act(async () => {
      fireEvent(field, event);
    });
    return event.defaultPrevented;
  }

  async function repeatShortcut(field: HTMLTextAreaElement) {
    let prevented = true;
    for (let index = 0; index < 3; index += 1) {
      prevented = (await pressShortcut(field, true)) && prevented;
    }
    await settle();
    return prevented;
  }

  test("retries nothing when a rejected send stays during key repeat", async () => {
    const { field, requests } = await renderShortcutChat("rejected");
    await pressShortcut(field);
    await settle();
    expect(
      screen.getByText("Message rejected (invalid_argument)"),
    ).toBeTruthy();

    expect(await repeatShortcut(field)).toBe(true);

    expect(requests).toHaveLength(1);
    expect(field.value).toBe("Explain the fix");
    expect(
      screen.getByText("Message rejected (invalid_argument)"),
    ).toBeTruthy();
  });

  test("does not validate a cleared composer during key repeat after success", async () => {
    const { field, requests } = await renderShortcutChat("accepted");
    await pressShortcut(field);
    await settle();
    expect(field.value).toBe("");

    expect(await repeatShortcut(field)).toBe(true);

    expect(requests).toHaveLength(1);
    expect(field.value).toBe("");
    expect(screen.queryByText("Enter a message.")).toBeNull();
  });

  test("sends once when the reply arrives after the shortcut keys release", async () => {
    const { field, requests, release } = await renderShortcutChat("held");
    await pressShortcut(field);
    expect(await repeatShortcut(field)).toBe(true);

    await act(async () => {
      fireEvent.keyUp(field, { key: "Enter", ctrlKey: true });
      release();
    });
    await settle();

    expect(requests).toHaveLength(1);
    expect(field.value).toBe("");
    expect(screen.queryByText("Enter a message.")).toBeNull();
  });
});

describe("follow-up acknowledgement", () => {
  const firstPrompt = "Request permission for a synthetic task";
  const followUp = "Explain the synthetic result";

  async function startBlockedTurn(transport: Transport) {
    const field = await renderChat(transport);
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await click(screen.getByRole("button", { name: "Allow once" }));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Stop" })).toBeNull(),
    );
    await submit(field, firstPrompt);
    await screen.findByRole("button", { name: "Allow once" });
    return { field, transcript };
  }

  async function startFollowUp() {
    await click(await screen.findByRole("button", { name: "Allow once" }));
  }

  test("keeps the latest acknowledgement until its turn starts when two prompts have identical text", async () => {
    const { field, transcript } = await startBlockedTurn(
      createMockTransport({ agentStepMs: 5 }),
    );
    await submit(field, firstPrompt);
    await screen.findByText("Message accepted");
    expect(field.value).toBe("");
    expect(within(transcript).getAllByText(firstPrompt)).toHaveLength(1);

    await submit(field, firstPrompt);
    await waitFor(() => expect(field.value).toBe(""));
    await startFollowUp();
    await waitFor(() =>
      expect(within(transcript).getAllByText(firstPrompt)).toHaveLength(2),
    );
    expect(screen.getByText("Message accepted")).toBeTruthy();
    await startFollowUp();
    await waitFor(() => {
      expect(within(transcript).getAllByText(firstPrompt)).toHaveLength(3);
      expect(screen.queryByText("Message accepted")).toBeNull();
    });
  });

  test("omits the receipt if the transcript arrives before the send reply", async () => {
    const { transport, release } = holdSendReply(
      createMockTransport({ agentStepMs: 5 }),
      2,
    );
    const { field, transcript } = await startBlockedTurn(transport);
    await submit(field, followUp);
    expect(screen.queryByText("Message accepted")).toBeNull();
    await startFollowUp();
    await within(transcript).findByText(followUp);
    await type(field, "Keep this synthetic draft");
    await act(async () => release());
    await waitFor(() =>
      expect(
        screen.getByRole<HTMLButtonElement>("button", { name: "Send" })
          .disabled,
      ).toBe(false),
    );
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(within(transcript).getAllByText(followUp)).toHaveLength(1);
    expect(field.value).toBe("Keep this synthetic draft");
  });

  test("scopes the acknowledgement to the chat that sent the prompt", async () => {
    const { transport, release } = holdSendReply(createMockTransport(), 3);
    const { field } = await startBlockedTurn(transport);
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await submit(field, "Explain the next synthetic result");
    await act(async () => {
      openSession(MOCK_IDS.pausedSession);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("button", { name: "Send and resume" });
    expect(screen.queryByText("Message accepted")).toBeNull();
    const nextField = screen.getByRole<HTMLTextAreaElement>("textbox", {
      name: "Message",
    });
    await type(nextField, "Draft for the other session");
    await act(async () => release());
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(nextField.value).toBe("Draft for the other session");
  });

  test("clears the receipt when the bridge confirms Stop dropped the follow-up", async () => {
    const { field, transcript } = await startBlockedTurn(createMockTransport());
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await click(screen.getByRole("button", { name: "Stop" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        "1 queued message is waiting. Stopping the active turn discards it.",
      ),
    ).toBeTruthy();
    await click(
      within(dialog).getByRole("button", { name: "Stop and discard" }),
    );
    await within(transcript).findByText("Turn stopped");
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(within(transcript).queryByText(followUp)).toBeNull();
  });

  test("acknowledges an accepted follow-up before busy activity arrives", async () => {
    const { transport, publish, inputIds } = scriptedChat(AgentActivity.IDLE);
    const field = await renderChat(transport);
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    await submit(field, followUp);
    await waitFor(() => expect(field.value).toBe(""));
    await act(async () => {
      publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
    });
    await screen.findByRole("button", { name: "Stop" });
    await screen.findByText("Message accepted");
    await act(async () => {
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      publish(userMessage(followUp, inputIds.get(followUp)!));
    });
    await waitFor(() =>
      expect(screen.queryByText("Message accepted")).toBeNull(),
    );
  });

  test("acknowledges a retry when the first attempt missed the server while idle", async () => {
    const ids: string[] = [];
    const { transport, publish } = scriptedChat(
      AgentActivity.IDLE,
      (request) => {
        ids.push(request.clientMessageId);
        if (ids.length === 1)
          throw new ConnectError("synthetic send failure", Code.Unavailable);
      },
    );
    const field = await renderChat(transport);
    await submit(field, followUp);
    await screen.findByText(/SandCrew is not available/);
    expect(field.value).toBe(followUp);
    expect(screen.queryByText("Message accepted")).toBeNull();
    await act(async () => {
      publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
    });
    await screen.findByRole("button", { name: "Stop" });
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    expect(ids).toEqual([ids[0], ids[0]]);
  });

  test("preserves a pending receipt when retrying an earlier message that already started", async () => {
    const ids: string[] = [];
    const { transport, publish, inputIds } = scriptedChat(
      AgentActivity.IDLE,
      (request) => {
        if (request.text !== firstPrompt) return;
        ids.push(request.clientMessageId);
        if (ids.length === 1)
          throw new ConnectError("synthetic reply lost", Code.Unavailable);
      },
    );
    const field = await renderChat(transport);
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await submit(field, firstPrompt);
    await screen.findByText(/SandCrew is not available/);
    await act(async () => publish(userMessage(firstPrompt, inboxId(ids[0]!))));
    await within(transcript).findByText(firstPrompt);

    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await submit(field, firstPrompt);
    await waitFor(() => expect(field.value).toBe(""));
    expect(ids).toEqual([ids[0], ids[0]]);
    expect(screen.getByText("Message accepted")).toBeTruthy();

    await act(async () => {
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      publish(userMessage(followUp, inputIds.get(followUp)!));
    });
    await within(transcript).findByText(followUp);
    expect(screen.queryByText("Message accepted")).toBeNull();
  });

  test("clears the receipt when an identical prompt sent after an observed Stop starts", async () => {
    const { field, transcript } = await startBlockedTurn(createMockTransport());
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await stopAndConfirmDiscard();
    await within(transcript).findByText("Turn stopped");
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(within(transcript).queryByText(followUp)).toBeNull();

    await submit(field, followUp);
    await within(transcript).findByText(followUp);
    await waitFor(() => expect(field.value).toBe(""));
    expect(screen.queryByText("Message accepted")).toBeNull();
  });

  test("keeps the second receipt when an identical prompt survives Stop and starts first", async () => {
    const ids: string[] = [];
    const { transport, publish } = scriptedChat(
      AgentActivity.WORKING,
      (request) => {
        ids.push(inboxId(request.clientMessageId));
      },
    );
    publish({
      case: "hello",
      value: { protocolVersion: { major: 1, minor: 4 } },
    });
    const field = await renderChat(transport);
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await click(screen.getByRole("button", { name: "Stop" }));
    // The bridge applied Stop before the first send, but the transcript is late.
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await act(async () =>
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      }),
    );
    await within(transcript).findByText("Turn stopped");
    await submit(field, followUp);
    await waitFor(() => expect(field.value).toBe(""));
    expect(ids).toHaveLength(2);

    await act(async () => publish(userMessage(followUp, ids[0]!)));
    await within(transcript).findByText(followUp);
    expect(screen.getByText("Message accepted")).toBeTruthy();

    await act(async () => {
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      publish(userMessage(followUp, ids[1]!));
    });
    await waitFor(() =>
      expect(screen.queryByText("Message accepted")).toBeNull(),
    );
  });

  test("clears a dropped receipt when the next identical send precedes the visible Stop", async () => {
    const ids: string[] = [];
    const { transport, publish } = scriptedChat(
      AgentActivity.WORKING,
      (request) => {
        ids.push(inboxId(request.clientMessageId));
      },
    );
    publish({
      case: "hello",
      value: { protocolVersion: { major: 1, minor: 4 } },
    });
    const field = await renderChat(transport);
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await stopAndConfirmDiscard();
    await submit(field, followUp);
    await waitFor(() => expect(field.value).toBe(""));
    expect(ids).toHaveLength(2);

    await act(async () => {
      publish({ case: "promptQueued", value: { inputId: ids[0]! } });
      publish({
        case: "inputAccepted",
        value: { inputId: "synthetic-stop", droppedQueuedPrompts: true },
      });
      publish({ case: "promptQueued", value: { inputId: ids[1]! } });
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
    });
    await within(transcript).findByText("Turn stopped");
    expect(screen.getByText("Message accepted")).toBeTruthy();
    await act(async () => publish(userMessage(followUp, ids[1]!)));
    await within(transcript).findByText(followUp);
    expect(screen.queryByText("Message accepted")).toBeNull();
  });

  test.each([
    { source: "an identified input", otherId: "other-tab-inbox-id" },
    { source: "an input without an ID", otherId: undefined },
  ])(
    "keeps a pending receipt when another client starts $source with identical text",
    async ({ otherId }) => {
      const { transport, publish, inputIds } = scriptedChat(
        AgentActivity.WORKING,
      );
      const field = await renderChat(transport);
      const transcript = screen.getByRole("region", { name: "Transcript" });
      await submit(field, followUp);
      await screen.findByText("Message accepted");
      await act(async () => {
        publish({
          case: "turnEnded",
          value: { stopReason: StopReason.END_TURN },
        });
        publish(userMessage(followUp, otherId));
      });
      await within(transcript).findByText(followUp);
      expect(screen.getByText("Message accepted")).toBeTruthy();
      await act(async () => {
        publish({
          case: "turnEnded",
          value: { stopReason: StopReason.END_TURN },
        });
        publish(userMessage(followUp, inputIds.get(followUp)!));
      });
      await waitFor(() =>
        expect(screen.queryByText("Message accepted")).toBeNull(),
      );
    },
  );

  test("clears a dropped receipt by its inbox ID before an unrelated turn ends", async () => {
    const { transport, publish, inputIds } = scriptedChat(
      AgentActivity.WORKING,
    );
    publish({
      case: "hello",
      value: { protocolVersion: { major: 1, minor: 4 } },
    });
    const field = await renderChat(transport);
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    // The delivered prompt carries only the inbox ID, even at the size limit.
    await act(async () => {
      publish({
        case: "promptQueued",
        value: { inputId: inputIds.get(followUp)! },
      });
      publish({
        case: "inputAccepted",
        value: { inputId: "synthetic-stop", droppedQueuedPrompts: true },
      });
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
      publish(userMessage("Unrelated synthetic prompt", "other-inbox-id"));
    });
    await screen.findByText("Unrelated synthetic prompt");
    expect(screen.queryByText("Message accepted")).toBeNull();
  });

  test("settles a cancellation of more than 32,768 queued inputs", () => {
    const queued = Array.from({ length: 32_769 }, (_, index) =>
      create(TranscriptEventSchema, {
        sequence: BigInt(index + 1),
        event: { case: "promptQueued", value: { inputId: `queue-${index}` } },
      }),
    );
    const transcript = buildTranscript([
      ...queued,
      create(TranscriptEventSchema, {
        sequence: 32_770n,
        event: {
          case: "inputAccepted",
          value: { inputId: "synthetic-stop", droppedQueuedPrompts: true },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: 32_771n,
        event: { case: "promptQueued", value: { inputId: "after-stop" } },
      }),
    ]);
    expect(transcript.settledInputIds.size).toBe(queued.length);
    expect(transcript.settledInputIds.has("queue-32768")).toBe(true);
    expect(transcript.settledInputIds.has("after-stop")).toBe(false);
  });

  test.each([
    { source: "an older bridge", minor: 3 },
    { source: "an older collector", minor: 4 },
  ])(
    "settles an admitted input on IDLE when using $source",
    async ({ minor }) => {
      const { transport, publish, inputIds } = scriptedChat(
        AgentActivity.WORKING,
      );
      publish({
        case: "hello",
        value: { protocolVersion: { major: 1, minor } },
      });
      const field = await renderChat(transport);
      await submit(field, followUp);
      await screen.findByText("Message accepted");
      await act(async () => {
        publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
      });
      expect(screen.getByText("Message accepted")).toBeTruthy();
      await act(async () => {
        publish({
          case: "inputAccepted",
          value: { inputId: inputIds.get(followUp)! },
        });
        publish(userMessage(followUp));
        publish({
          case: "sessionState",
          value: { state: AgentActivity.WORKING },
        });
      });
      await screen.findByText(followUp);
      expect(screen.getByText("Message accepted")).toBeTruthy();
      await act(async () => {
        publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
      });
      expect(screen.queryByText("Message accepted")).toBeNull();
    },
  );

  test.each([
    { source: "an older bridge", minor: 3, stop: false },
    { source: "an older collector", minor: 4, stop: true },
  ])(
    "dismisses the receipt after an uncorrelated recovered turn using $source",
    async ({ minor, stop }) => {
      const { transport, publish, inputIds } = scriptedChat(
        AgentActivity.WORKING,
      );
      const field = await renderChat(transport);
      await submit(field, followUp);
      await screen.findByText("Message accepted");
      await act(async () => {
        publish({
          case: "inputAccepted",
          value: { inputId: inputIds.get(followUp)! },
        });
        publish({
          case: "hello",
          value: { protocolVersion: { major: 1, minor } },
        });
        publish(userMessage("Synthetic startup replay"));
        publish({ case: "agentReady", value: {} });
        publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
      });
      await screen.findByText("Synthetic startup replay");
      expect(screen.getByText("Message accepted")).toBeTruthy();

      await act(async () => {
        // Recovery does not repeat the old input acceptance. This copy of
        // the turn start also has no inbox ID.
        publish(userMessage(followUp));
        publish({
          case: "sessionState",
          value: { state: AgentActivity.WORKING },
        });
      });
      await screen.findByText(followUp, { exact: false });
      expect(screen.getByText("Message accepted")).toBeTruthy();

      const later = "Synthetic input still in the API inbox";
      if (stop) {
        await stopAndConfirmDiscard();
        await submit(field, later);
        await waitFor(() => expect(field.value).toBe(""));
      }
      await act(async () => {
        publish({
          case: "turnEnded",
          value: {
            stopReason: stop ? StopReason.CANCELLED : StopReason.END_TURN,
          },
        });
        publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
      });
      if (stop) {
        // The API already confirmed a later send. Recovery did not consume
        // it, and the bridge has not admitted it yet.
        expect(screen.getByText("Message accepted")).toBeTruthy();
        await act(async () =>
          publish(userMessage(later, inputIds.get(later)!)),
        );
      }
      await waitFor(() =>
        expect(screen.queryByText("Message accepted")).toBeNull(),
      );
    },
  );

  test("keeps a recovered receipt when a different identified turn drains", async () => {
    const { transport, publish, inputIds } = scriptedChat(
      AgentActivity.WORKING,
    );
    const field = await renderChat(transport);
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await act(async () => {
      publish({
        case: "inputAccepted",
        value: { inputId: inputIds.get(followUp)! },
      });
      publish({ case: "hello", value: {} });
      publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
      publish(userMessage(followUp, "synthetic-other-tab-input"));
      publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
      publish(userMessage("Synthetic adapter echo"));
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
    });
    await screen.findByText(/Synthetic adapter echo/);
    expect(screen.getByText("Message accepted")).toBeTruthy();
    await act(async () =>
      publish(userMessage("Recovered synthetic turn", inputIds.get(followUp)!)),
    );
    await waitFor(() =>
      expect(screen.queryByText("Message accepted")).toBeNull(),
    );
  });

  test.each([
    { start: "an idle legacy bridge starts the prompt", queued: false },
    { start: "a legacy bridge starts its next queued prompt", queued: true },
  ])(
    "retires the old receipt after a restart when $start",
    async ({ queued }) => {
      const { transport, publish, inputIds } = scriptedChat(AgentActivity.IDLE);
      const activity = (state: AgentActivity) =>
        publish({ case: "sessionState", value: { state } });
      const hello = (minor: number) =>
        publish({
          case: "hello",
          value: { protocolVersion: { major: 1, minor } },
        });
      const accept = (text: string) =>
        publish({
          case: "inputAccepted",
          value: { inputId: inputIds.get(text)! },
        });
      hello(3);
      activity(AgentActivity.IDLE);
      const field = await renderChat(transport);
      await submit(field, followUp);
      await screen.findByText("Message accepted");
      await act(async () => {
        accept(followUp);
        publish(userMessage(followUp));
        activity(AgentActivity.WORKING);
      });

      const later = "Synthetic prompt still queued when the bridge stops";
      if (queued) {
        const next = "Synthetic prompt that will start from the old queue";
        await act(async () => {
          publish({
            case: "inputAccepted",
            value: { inputId: "synthetic-mode" },
          });
          publish({
            case: "modeChanged",
            value: { permissionInputId: "synthetic-mode" },
          });
          publish({
            case: "permissionRequest",
            value: { permissionRequestId: "synthetic-permission" },
          });
          activity(AgentActivity.WAITING_FOR_PERMISSION);
          publish({
            case: "inputAccepted",
            value: { inputId: "synthetic-answer" },
          });
          publish({
            case: "permissionResponse",
            value: {
              permissionRequestId: "synthetic-permission",
              outcome: PermissionOutcome.SELECTED,
            },
          });
          activity(AgentActivity.WORKING);
        });
        await submit(field, next);
        await waitFor(() => expect(field.value).toBe(""));
        await act(async () => {
          accept(next);
          publish({
            case: "turnEnded",
            value: { stopReason: StopReason.END_TURN },
          });
          publish(userMessage(next));
        });
        await submit(field, later);
        await waitFor(() => expect(field.value).toBe(""));
        await act(async () => {
          accept(later);
          publish(userMessage(later));
        });
      }
      await act(async () => {
        activity(AgentActivity.WAITING_FOR_PERMISSION);
        // The accepted turn was written to the old agent. No later process
        // replays that start. It can still recover a queued prompt.
        hello(4);
        publish(userMessage("Synthetic adapter startup replay"));
        activity(AgentActivity.IDLE);
        hello(4);
        publish({ case: "agentReady", value: {} });
        activity(AgentActivity.IDLE);
      });
      if (queued) {
        expect(screen.getByText("Message accepted")).toBeTruthy();
        await act(async () =>
          publish(userMessage(later, inputIds.get(later)!)),
        );
      } else {
        await act(async () => {
          publish(userMessage(followUp, "identified-prompt-from-another-tab"));
          activity(AgentActivity.WORKING);
          publish({
            case: "turnEnded",
            value: { stopReason: StopReason.END_TURN },
          });
          activity(AgentActivity.IDLE);
        });
      }
      await waitFor(() =>
        expect(screen.queryByText("Message accepted")).toBeNull(),
      );
    },
  );

  test.each([
    {
      control: "an option change",
      stopReason: StopReason.END_TURN,
      restart: "after a permission wait",
      permissionWait: true,
    },
    {
      control: "Stop",
      stopReason: StopReason.CANCELLED,
      restart: "after a permission wait",
      permissionWait: true,
    },
    {
      control: "an option change",
      stopReason: StopReason.END_TURN,
      restart: "with unchanged working activity",
      permissionWait: false,
    },
    {
      control: "Stop",
      stopReason: StopReason.CANCELLED,
      restart: "with unchanged working activity",
      permissionWait: false,
    },
  ])(
    "dismisses a legacy receipt across restart $restart when $control precedes the queued start",
    async ({ control, stopReason, permissionWait }) => {
      const { transport, publish, inputIds } = scriptedChat(
        AgentActivity.WORKING,
      );
      const activity = (state: AgentActivity) =>
        publish({ case: "sessionState", value: { state } });
      publish({
        case: "hello",
        value: { protocolVersion: { major: 1, minor: 3 } },
      });
      activity(AgentActivity.WORKING);
      const field = await renderChat(transport);
      if (control === "Stop") {
        await click(screen.getByRole("button", { name: "Stop" }));
      }
      await act(async () => {
        publish({
          case: "inputAccepted",
          value: { inputId: "synthetic-control" },
        });
        if (control === "an option change") {
          publish({ case: "configOptions", value: {} });
        }
      });

      await submit(field, followUp);
      await screen.findByText("Message accepted");
      await act(async () => {
        publish({
          case: "inputAccepted",
          value: { inputId: inputIds.get(followUp)! },
        });
        publish({ case: "turnEnded", value: { stopReason } });
        publish(userMessage(followUp));
        if (permissionWait) activity(AgentActivity.WAITING_FOR_PERMISSION);
      });
      const later = "Synthetic follow-up admitted after the queued turn starts";
      await submit(field, later);
      await waitFor(() => expect(field.value).toBe(""));
      await act(async () => {
        publish({
          case: "inputAccepted",
          value: { inputId: inputIds.get(later)! },
        });
        publish({
          case: "hello",
          value: { protocolVersion: { major: 1, minor: 4 } },
        });
        activity(AgentActivity.IDLE);
        publish(userMessage(followUp, "synthetic-other-tab"));
        activity(AgentActivity.WORKING);
        publish({
          case: "turnEnded",
          value: { stopReason: StopReason.END_TURN },
        });
        activity(AgentActivity.IDLE);
        publish(userMessage("Synthetic replay caught up"));
      });
      await screen.findByText("Synthetic replay caught up", { exact: false });
      expect(screen.getByText("Message accepted")).toBeTruthy();
      await act(async () => publish(userMessage(later, inputIds.get(later)!)));
      expect(screen.queryByText("Message accepted")).toBeNull();
    },
  );

  test("restores a receipt when the new bridge reports requeuing a possible old start", async () => {
    const { transport, publish, inputIds } = scriptedChat(AgentActivity.IDLE);
    const field = await renderChat(transport);
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    const inputId = inputIds.get(followUp)!;
    await act(async () => {
      publish({ case: "inputAccepted", value: { inputId } });
      publish(userMessage(followUp));
      publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
      publish({ case: "hello", value: {} });
      publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
    });
    expect(screen.queryByText("Message accepted")).toBeNull();
    await act(async () => {
      publish(
        userMessage("Synthetic turn before recovery", "new-bridge-active"),
      );
      publish({
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      });
      publish({ case: "promptQueued", value: { inputId } });
    });
    expect(screen.getByText("Message accepted")).toBeTruthy();
    await act(async () =>
      publish({
        case: "inputAccepted",
        value: { inputId: "synthetic-stop", droppedQueuedPrompts: true },
      }),
    );
    expect(screen.queryByText("Message accepted")).toBeNull();
  });

  test("bounds uncertain legacy receipts by observed admissions without settling them", () => {
    const events: TranscriptEvent[] = [];
    const publish = (
      event: NonNullable<
        MessageInitShape<typeof TranscriptEventSchema>["event"]
      >,
    ) =>
      events.push(
        create(TranscriptEventSchema, {
          sequence: BigInt(events.length + 1),
          event,
        }),
      );
    const accept = (inputId: string) =>
      publish({ case: "inputAccepted", value: { inputId } });
    const queue = (inputId: string) =>
      publish({ case: "promptQueued", value: { inputId } });
    publish({ case: "hello", value: {} });
    publish({ case: "sessionState", value: { state: AgentActivity.WORKING } });
    publish({ case: "turnEnded", value: { stopReason: StopReason.END_TURN } });
    accept("synthetic-control-from-another-tab");
    accept("possible-start");
    accept("still-queued");
    publish(userMessage("Synthetic start with no inbox ID"));
    accept("admitted-after-start");
    expect(buildTranscript(events).uncertainReceiptInputIds.size).toBe(0);

    publish({ case: "hello", value: {} });
    publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
    let transcript = buildTranscript(events);
    expect(transcript.uncertainReceiptInputIds.has("possible-start")).toBe(
      true,
    );
    expect(transcript.uncertainReceiptInputIds.has("still-queued")).toBe(true);
    expect(
      transcript.uncertainReceiptInputIds.has("admitted-after-start"),
    ).toBe(false);
    expect(transcript.settledInputIds.size).toBe(0);

    publish(userMessage("Synthetic intervening turn", "intervening-input"));
    publish({ case: "sessionState", value: { state: AgentActivity.WORKING } });
    queue("still-queued");
    publish({ case: "turnEnded", value: { stopReason: StopReason.END_TURN } });
    publish(userMessage("Synthetic turn with an inbox ID", "confirmed-input"));
    publish(userMessage("Synthetic in-turn adapter echo"));
    publish({ case: "hello", value: {} });
    publish(userMessage("Synthetic startup replay"));
    publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
    transcript = buildTranscript(events);
    expect(transcript.uncertainReceiptInputIds.has("still-queued")).toBe(false);
    expect(
      transcript.uncertainReceiptInputIds.has("admitted-after-start"),
    ).toBe(false);
    expect(transcript.settledInputIds).toEqual(
      new Set(["intervening-input", "confirmed-input"]),
    );
  });

  test("briefly confirms a send when an older API supplies no inbox ID", async () => {
    const { transport, publish } = scriptedChat(
      AgentActivity.WORKING,
      undefined,
      undefined,
      true,
    );
    const field = await renderChat(transport);
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await submit(field, followUp);
      expect(screen.getByText("Message accepted")).toBeTruthy();
      await act(async () => {
        publish(userMessage(followUp, "unrelated-input"));
        await rs.advanceTimersByTimeAsync(4_999);
      });
      expect(screen.getByText("Message accepted")).toBeTruthy();
      await act(async () => {
        await rs.advanceTimersByTimeAsync(1);
      });
      expect(screen.queryByText("Message accepted")).toBeNull();
    } finally {
      rs.useRealTimers();
    }
  });

  test("keeps an acknowledgement when Stop is stored and the bridge rejects it", async () => {
    const { transport, publish } = scriptedChat(AgentActivity.WORKING);
    const field = await renderChat(transport);
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await stopAndConfirmDiscard();
    await act(async () => {
      publish({
        case: "inputRejected",
        value: {
          inputId: "synthetic-stop",
          reason: InputRejectionReason.NO_ACTIVE_TURN,
        },
      });
    });
    await screen.findByText(/No active turn/i);
    expect(screen.getByText("Message accepted")).toBeTruthy();
  });

  test("keeps the later send acknowledgement when its reply precedes the Stop reply", async () => {
    let releaseStop!: () => void;
    const stopReply = new Promise<void>((resolve) => {
      releaseStop = resolve;
    });
    const { transport, publish } = scriptedChat(
      AgentActivity.WORKING,
      undefined,
      () => stopReply,
    );
    const field = await renderChat(transport);
    await click(screen.getByRole("button", { name: "Stop" }));
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    await act(async () => {
      releaseStop();
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
    });
    await screen.findByText("Turn stopped");
    expect(screen.getByText("Message accepted")).toBeTruthy();
  });

  test("keeps the acknowledgement through an in-turn echo and startup replay", async () => {
    const { transport, publish, inputIds } = scriptedChat(
      AgentActivity.WORKING,
    );
    const field = await renderChat(transport);
    await submit(field, followUp);
    await screen.findByText("Message accepted");
    const userChunk = userMessage(followUp);
    await act(async () => {
      const inputId = inputIds.get(followUp)!;
      publish({ case: "inputAccepted", value: { inputId } });
      publish({ case: "promptQueued", value: { inputId } });
      publish(userChunk);
    });
    await screen.findByText(followUp);
    expect(screen.getByText("Message accepted")).toBeTruthy();
    await act(async () => {
      publish({ case: "hello", value: {} });
      publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
      publish({
        case: "promptQueued",
        value: { inputId: "other-queued-input" },
      });
      publish({
        case: "inputAccepted",
        value: { inputId: "other-stop", droppedQueuedPrompts: true },
      });
      publish(userChunk);
      publish({
        case: "agentMessageChunk",
        value: {
          content: {
            block: { case: "text", value: "Synthetic replay finished" },
          },
        },
      });
      publish({ case: "hello", value: {} });
      publish({ case: "sessionState", value: { state: AgentActivity.IDLE } });
    });
    await screen.findByText("Synthetic replay finished");
    expect(screen.getByText("Message accepted")).toBeTruthy();
    await act(async () => {
      const inputId = inputIds.get(followUp)!;
      publish({ case: "agentReady", value: {} });
      publish({ case: "promptQueued", value: { inputId } });
      publish({
        case: "inputAccepted",
        value: { inputId: "synthetic-stop", droppedQueuedPrompts: true },
      });
    });
    await waitFor(() =>
      expect(screen.queryByText("Message accepted")).toBeNull(),
    );
  });
});

describe("Stop with queued follow-up messages", () => {
  const queuedMessages = ["First queued follow-up", "Second queued follow-up"];

  async function renderQueuedChat() {
    const queue: { text: string; inputId: string }[] = [];
    const cancels: string[] = [];
    const scripted = scriptedChat(AgentActivity.WORKING, undefined, () => {
      cancels.push("CancelTurn");
      queue.length = 0;
    });
    const { publish, inputIds } = scripted;
    publish(userMessage("Active turn request", "active-turn-input"));
    const workingTransport: Transport = {
      ...scripted.transport,
      async unary(method, ...rest) {
        const response = await scripted.transport.unary(method, ...rest);
        if (method.name !== SessionService.method.getSession.name) {
          return response;
        }
        const { session } = response.message as {
          session?: { state: SessionState };
        };
        if (session === undefined) return response;
        return {
          ...response,
          message: {
            ...(response.message as object),
            session: { ...session, state: SessionState.RUNNING },
          },
        } as never;
      },
    };
    const field = await renderChat(workingTransport);
    const transcript = screen.getByRole("region", { name: "Transcript" });
    return { field, transcript, publish, inputIds, queue, cancels };
  }

  async function submitQueued(
    fixture: Awaited<ReturnType<typeof renderQueuedChat>>,
  ) {
    for (const message of queuedMessages) {
      await submit(fixture.field, message);
      await waitFor(() => expect(fixture.field.value).toBe(""));
    }
    await act(async () => {
      for (const message of queuedMessages) {
        const inputId = fixture.inputIds.get(message)!;
        fixture.queue.push({ text: message, inputId });
        fixture.publish({ case: "inputAccepted", value: { inputId } });
      }
    });
    await screen.findByText("Message accepted");
  }

  test("warns that Stop discards two queued follow-up messages", async () => {
    const fixture = await renderQueuedChat();
    await submitQueued(fixture);
    expect(fixture.queue).toHaveLength(2);

    await click(screen.getByRole("button", { name: "Stop" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Stop the active turn?",
    });
    expect(
      within(dialog).getByText(
        "2 queued messages are waiting. Stopping the active turn discards them.",
      ),
    ).toBeTruthy();
    expect(fixture.cancels).toHaveLength(0);

    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(fixture.cancels).toHaveLength(0);
    expect(screen.getByText("Message accepted")).toBeTruthy();

    await click(screen.getByRole("button", { name: "Stop" }));
    const confirm = await screen.findByRole("alertdialog", {
      name: "Stop the active turn?",
    });
    await click(
      within(confirm).getByRole("button", { name: "Stop and discard" }),
    );
    await waitFor(() => expect(fixture.cancels).toHaveLength(1));
    expect(fixture.queue).toHaveLength(0);

    await act(async () => {
      fixture.publish({
        case: "inputAccepted",
        value: { inputId: "synthetic-stop", droppedQueuedPrompts: true },
      });
      fixture.publish({
        case: "turnEnded",
        value: { stopReason: StopReason.CANCELLED },
      });
      fixture.publish({
        case: "sessionState",
        value: { state: AgentActivity.IDLE },
      });
    });
    await within(fixture.transcript).findByText("Turn stopped");
    for (const message of queuedMessages) {
      expect(within(fixture.transcript).queryByText(message)).toBeNull();
    }
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test("delivers two queued follow-up messages in order on normal completion", async () => {
    const fixture = await renderQueuedChat();
    await submitQueued(fixture);
    const delivered = [...fixture.queue];
    fixture.queue.length = 0;

    await act(async () => {
      fixture.publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      for (const { text, inputId } of delivered) {
        fixture.publish(userMessage(text, inputId));
        fixture.publish({
          case: "turnEnded",
          value: { stopReason: StopReason.END_TURN },
        });
      }
      fixture.publish({
        case: "sessionState",
        value: { state: AgentActivity.IDLE },
      });
    });

    const rendered = within(fixture.transcript).getAllByText(
      /First queued follow-up|Second queued follow-up/,
    );
    expect(rendered.map((element) => element.textContent)).toEqual(
      queuedMessages,
    );
    expect(screen.queryByText("Message accepted")).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test("dismisses the confirmation when the active turn ends before confirmation", async () => {
    const fixture = await renderQueuedChat();
    await submitQueued(fixture);
    await click(screen.getByRole("button", { name: "Stop" }));
    await screen.findByRole("alertdialog", {
      name: "Stop the active turn?",
    });
    expect(fixture.cancels).toHaveLength(0);

    const first = fixture.queue.shift()!;
    await act(async () => {
      fixture.publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      fixture.publish(userMessage(first.text, first.inputId));
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await within(fixture.transcript).findByText(first.text);
    expect(fixture.cancels).toHaveLength(0);
    expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();

    await click(screen.getByRole("button", { name: "Stop" }));
    const nextDialog = await screen.findByRole("alertdialog", {
      name: "Stop the active turn?",
    });
    expect(
      within(nextDialog).getByText(
        "1 queued message is waiting. Stopping the active turn discards it.",
      ),
    ).toBeTruthy();
    expect(fixture.cancels).toHaveLength(0);
  });
});

describe("Stop retry identity", () => {
  test("reuses the cancellation ID when a timed-out Stop is retried on the same turn", async () => {
    const cancels: string[] = [];
    const sends: { clientMessageId: string; text: string }[] = [];
    const { transport } = scriptedChat(
      AgentActivity.WORKING,
      (request) => {
        sends.push({
          clientMessageId: request.clientMessageId,
          text: request.text,
        });
        if (sends.length === 1) {
          throw new ConnectError("deadline exceeded", Code.DeadlineExceeded);
        }
      },
      (request) => {
        cancels.push(request.clientMessageId);
        if (cancels.length === 1) {
          throw new ConnectError("deadline exceeded", Code.DeadlineExceeded);
        }
      },
    );
    const field = await renderChat(transport);
    const stop = await screen.findByRole("button", { name: "Stop" });

    await click(stop);
    await waitFor(() => expect(cancels).toHaveLength(1));
    await waitFor(() => expect(stop.hasAttribute("disabled")).toBe(false));

    // The turn did not change between the attempts, so Stop repeats its ID.
    await click(stop);
    await waitFor(() => expect(cancels).toHaveLength(2));
    await waitFor(() => expect(stop.hasAttribute("disabled")).toBe(false));
    expect(cancels[1]).toBe(cancels[0]);

    // Control: an unchanged message send repeats its ID after a timeout.
    const message = "Explain the synthetic fix";
    await submit(field, message);
    await waitFor(() => expect(sends).toHaveLength(1));
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Send" }).hasAttribute("disabled"),
      ).toBe(false),
    );
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sends).toHaveLength(2));
    expect(sends[1]).toEqual({
      clientMessageId: sends[0]!.clientMessageId,
      text: message,
    });
  });

  test("uses a new cancellation ID for a queued turn that starts after turnEnded", async () => {
    const cancels: string[] = [];
    const { transport, publish } = scriptedChat(
      AgentActivity.WORKING,
      undefined,
      (request) => {
        cancels.push(request.clientMessageId);
      },
    );
    await renderChat(transport);
    const stop = await screen.findByRole("button", { name: "Stop" });
    await click(stop);
    await waitFor(() => expect(cancels).toHaveLength(1));
    await waitFor(() => expect(stop.hasAttribute("disabled")).toBe(false));

    await act(async () => {
      publish({
        case: "turnEnded",
        value: { stopReason: StopReason.END_TURN },
      });
      // The next queued turn starts without an IDLE activity update.
      publish(userMessage("Queued prompt", "queued-prompt-input"));
    });
    const nextStop = await screen.findByRole("button", { name: "Stop" });
    await waitFor(() => expect(nextStop.hasAttribute("disabled")).toBe(false));

    await click(nextStop);
    await waitFor(() => expect(cancels).toHaveLength(2));
    expect(cancels[1]).not.toBe(cancels[0]);
  });

  test("uses a new cancellation ID and enables Stop after a bridge restart", async () => {
    const cancels: string[] = [];
    let releaseFirst!: () => void;
    const firstCancel = new Promise<void>((resolve) => {
      releaseFirst = resolve;
    });
    const { transport, publish } = scriptedChat(
      AgentActivity.WORKING,
      undefined,
      async (request) => {
        cancels.push(request.clientMessageId);
        if (cancels.length === 1) await firstCancel;
      },
    );
    await renderChat(transport);
    const stop = await screen.findByRole("button", { name: "Stop" });
    await click(stop);
    await waitFor(() => expect(cancels).toHaveLength(1));
    expect(stop.hasAttribute("disabled")).toBe(true);

    try {
      await act(async () => {
        publish({ case: "hello", value: {} });
        // The replacement bridge starts its turn without a turnEnded event.
        publish(
          userMessage("Replacement bridge prompt", "replacement-prompt-input"),
        );
      });
      const nextStop = await screen.findByRole("button", { name: "Stop" });
      await waitFor(() =>
        expect(nextStop.hasAttribute("disabled")).toBe(false),
      );

      await click(nextStop);
      await waitFor(() => expect(cancels).toHaveLength(2));
      expect(cancels[1]).not.toBe(cancels[0]);
    } finally {
      await act(async () => releaseFirst());
    }
  });
});
