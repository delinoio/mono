// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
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
  cleanup();
  await queryClients.dispose();
});

function renderAt(path: string, transport: Transport) {
  window.history.replaceState(null, "", path);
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
}

function recording(transport: Transport) {
  const calls: { method: string; input: unknown }[] = [];
  const recorded: Transport = {
    ...transport,
    async unary(method, signal, timeout, header, input, contextValues) {
      calls.push({ method: method.name, input });
      return transport.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
    },
  };
  return { transport: recorded, calls };
}

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

// Leading indentation and trailing whitespace of a code snippet are part of
// the message the agent receives.
const codeSnippet = "    const answer = 42;\n    return answer;\n";

test("preserves leading and trailing whitespace in a sent chat message", async () => {
  const { transport, calls } = recording(
    createMockTransport({ agentStepMs: 5 }),
  );
  renderAt(
    `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
    transport,
  );
  const field = await screen.findByRole("textbox", { name: "Message" });
  await waitFor(() =>
    expect((field as HTMLTextAreaElement).disabled).toBe(false),
  );
  await type(field, codeSnippet);
  await click(screen.getByRole("button", { name: "Send" }));
  await waitFor(() =>
    expect(calls.some((c) => c.method === "SendMessage")).toBe(true),
  );
  expect(calls.find((c) => c.method === "SendMessage")?.input).toMatchObject({
    text: codeSnippet,
  });
});

test("rejects a whitespace-only chat message", async () => {
  const { transport, calls } = recording(
    createMockTransport({ agentStepMs: 5 }),
  );
  renderAt(
    `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
    transport,
  );
  const field = await screen.findByRole("textbox", { name: "Message" });
  await waitFor(() =>
    expect((field as HTMLTextAreaElement).disabled).toBe(false),
  );
  await type(field, "   \n\t ");
  await click(screen.getByRole("button", { name: "Send" }));
  expect(await screen.findByText("Enter a message.")).toBeTruthy();
  expect(calls.some((c) => c.method === "SendMessage")).toBe(false);
});

test("preserves whitespace in the first message of a restarted session", async () => {
  const { transport, calls } = recording(
    createMockTransport({ agentStepMs: 5 }),
  );
  renderAt(
    `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.endedSession}`,
    transport,
  );
  const ended = await screen.findByRole("region", { name: "Session ended" });
  const field = within(ended).getByRole("textbox", {
    name: "First message of the new session",
  });
  await type(field, codeSnippet);
  await click(
    within(ended).getByRole("button", {
      name: "Start new session from transcript",
    }),
  );
  await waitFor(() =>
    expect(calls.some((c) => c.method === "RestartSessionFromTranscript")).toBe(
      true,
    ),
  );
  expect(
    calls.find((c) => c.method === "RestartSessionFromTranscript")?.input,
  ).toMatchObject({ firstMessage: codeSnippet });
});

test("preserves whitespace in the first message of a new session", async () => {
  const { transport, calls } = recording(
    createMockTransport({ agentStepMs: 5 }),
  );
  renderAt(`/orgs/${MOCK_IDS.acme}/sessions/new`, transport);
  const field = await screen.findByRole("textbox", { name: "First message" });
  await type(field, codeSnippet);
  await click(screen.getByRole("button", { name: "Start session" }));
  await waitFor(() =>
    expect(calls.some((c) => c.method === "CreateSession")).toBe(true),
  );
  expect(calls.find((c) => c.method === "CreateSession")?.input).toMatchObject({
    firstMessage: codeSnippet,
  });
});
