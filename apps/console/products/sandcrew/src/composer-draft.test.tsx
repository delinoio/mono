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
  window.history.replaceState(
    null,
    "",
    `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
  );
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
  await type(field, text);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
  });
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
    expect(
      screen.getByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();
  });
});
