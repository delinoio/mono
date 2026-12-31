// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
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
    expect(screen.queryByText(/Queued messages/)).toBeNull();
    expect(
      screen.getByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();
  });
});

describe("follow-up acknowledgement", () => {
  const firstPrompt = "Request permission for a synthetic task";
  const followUp = "Explain the synthetic result";

  async function startBlockedTurn(transport: Transport) {
    const field = await renderChat(transport);
    const transcript = screen.getByRole("region", { name: "Transcript" });
    await submit(field, firstPrompt);
    // The seed's permission prompt stays in the transcript when the first
    // real turn starts. Answer the permission from the real turn.
    await waitFor(() =>
      expect(
        screen.getAllByRole("button", { name: "Allow once" }),
      ).toHaveLength(2),
    );
    return { field, transcript };
  }

  async function startFollowUp() {
    await click(screen.getAllByRole("button", { name: "Allow once" })[1]!);
  }

  test("counts accepted prompts with identical text and clears each as its turn begins", async () => {
    const { field, transcript } = await startBlockedTurn(
      createMockTransport({ agentStepMs: 5 }),
    );
    await submit(field, firstPrompt);
    await screen.findByText("Queued messages (1)");
    expect(field.value).toBe("");
    expect(within(transcript).getAllByText(firstPrompt)).toHaveLength(1);

    await submit(field, firstPrompt);
    await screen.findByText("Queued messages (2)");
    await startFollowUp();
    await screen.findByText("Queued messages (1)");
    expect(within(transcript).getAllByText(firstPrompt)).toHaveLength(2);
    await waitFor(() =>
      expect(
        screen.getAllByRole("button", { name: "Allow once" }),
      ).toHaveLength(2),
    );
    await startFollowUp();
    await waitFor(() => {
      expect(within(transcript).getAllByText(firstPrompt)).toHaveLength(3);
      expect(screen.queryByText(/Queued messages/)).toBeNull();
    });
  });

  test("does not queue a prompt whose transcript arrives before the send reply", async () => {
    const { transport, release } = holdSendReply(
      createMockTransport({ agentStepMs: 5 }),
      2,
    );
    const { field, transcript } = await startBlockedTurn(transport);
    await submit(field, followUp);
    expect(screen.queryByText(/Queued messages/)).toBeNull();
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
    expect(screen.queryByText(/Queued messages/)).toBeNull();
    expect(within(transcript).getAllByText(followUp)).toHaveLength(1);
    expect(field.value).toBe("Keep this synthetic draft");
  });

  test("scopes the acknowledgement to the chat that sent the prompt", async () => {
    const { transport, release } = holdSendReply(createMockTransport(), 3);
    const { field } = await startBlockedTurn(transport);
    await submit(field, followUp);
    await screen.findByText("Queued messages (1)");
    await submit(field, "Explain the next synthetic result");
    await act(async () => {
      openSession(MOCK_IDS.pausedSession);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("button", { name: "Send and resume" });
    expect(screen.queryByText(/Queued messages/)).toBeNull();
    const nextField = screen.getByRole<HTMLTextAreaElement>("textbox", {
      name: "Message",
    });
    await type(nextField, "Draft for the other session");
    await act(async () => release());
    expect(screen.queryByText(/Queued messages/)).toBeNull();
    expect(nextField.value).toBe("Draft for the other session");
  });

  test("clears the acknowledgement when Stop drops queued prompts", async () => {
    const { field, transcript } = await startBlockedTurn(createMockTransport());
    await submit(field, followUp);
    await screen.findByText("Queued messages (1)");
    await click(screen.getByRole("button", { name: "Stop" }));
    await waitFor(() =>
      expect(screen.queryByText(/Queued messages/)).toBeNull(),
    );
    expect(within(transcript).queryByText(followUp)).toBeNull();
  });
});
