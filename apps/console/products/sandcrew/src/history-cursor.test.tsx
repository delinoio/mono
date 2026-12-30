// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { AgentActivity } from "@delino/sandcrew-protos/v1/bridge_pb";
import { type Transport } from "@connectrpc/connect";
import { PermissionMode } from "@delino/sandcrew-protos/v1/common_pb";
import {
  ListSessionEventsResponseSchema,
  type TranscriptEvent,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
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

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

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

const chatPath = `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`;
const originalMatchMedia = window.matchMedia;

function stubMatchMedia(matcher: (query: string) => boolean) {
  window.matchMedia = ((query: string) =>
    ({
      matches: matcher(query),
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise;
  });
  return { promise, resolve };
}

// The sequences lie beyond the seeded transcript, so the live watch replays
// nothing over them.
function message(sequence: bigint, text: string) {
  return create(TranscriptEventSchema, {
    sequence,
    event: {
      case: "agentMessageChunk",
      value: { content: { block: { case: "text", value: text } } },
    },
  });
}

// A mode snapshot that differs from the session metadata.
const staleModes = create(TranscriptEventSchema, {
  sequence: 100_001n,
  event: {
    case: "modeChanged",
    value: {
      currentModeId: "stale",
      availableModes: [{ modeId: "stale", name: "Stale mode" }],
      permissionMode: PermissionMode.AUTO_APPROVE,
    },
  },
});

interface Page {
  events: TranscriptEvent[];
  nextSequence: bigint;
}

/** Answers ListSessionEvents with the given pages in turn. */
function paged(pages: Array<Page | Error | Promise<Page | Error>>) {
  const base = createMockTransport({ agentStepMs: 5 });
  const requested: bigint[] = [];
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
      if (method.name !== "ListSessionEvents") return response;
      requested.push((input as { afterSequence: bigint }).afterSequence);
      const page = pages.shift();
      if (!page) throw new Error("unexpected history page read");
      const resolvedPage = await page;
      if (resolvedPage instanceof Error) throw resolvedPage;
      return {
        ...response,
        message: create(ListSessionEventsResponseSchema, resolvedPage),
      } as never;
    },
  };
  return { transport, requested };
}

const queryClients = new QueryClientTracker();

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClients.dispose();
  window.matchMedia = originalMatchMedia;
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

function renderChat(transport: Transport) {
  window.history.replaceState(null, "", chatPath);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={config}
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

describe("a history cursor that stops advancing", () => {
  test.each([
    { name: "repeats", cursor: 100_001n },
    { name: "decreases", cursor: 5n },
  ])(
    "fails the load with a retry when the cursor $name",
    async ({ cursor }) => {
      const { transport, requested } = paged([
        {
          events: [message(100_000n, "First part. "), staleModes],
          nextSequence: 100_001n,
        },
        { events: [], nextSequence: cursor },
        // The retry reads on with a valid continuation and a terminal page.
        {
          events: [message(100_002n, "Second part. ")],
          nextSequence: 100_002n,
        },
        { events: [message(100_003n, "Last part.")], nextSequence: 0n },
      ]);
      renderChat(transport);

      const retry = await screen.findByRole("button", { name: "Try again" });
      expect(retry.closest("[role=alert]")?.textContent).toContain(
        "(internal)",
      );
      expect(screen.queryByRole("region", { name: "Transcript" })).toBeNull();
      expect(requested).toEqual([0n, 100_001n]);

      // The history is incomplete, so the session metadata supplies the
      // controls and not the snapshot of the loaded events.
      await click(screen.getByRole("button", { name: "Mode and model" }));
      const dialog = await screen.findByRole("dialog", {
        name: "Mode and model",
      });
      expect(
        within(dialog).getByRole("combobox", { name: "Mode" }).textContent,
      ).not.toContain("Stale mode");
      expect(
        within(dialog).getByRole("combobox", { name: "Permissions" })
          .textContent,
      ).toContain("Ask before tools run");

      await act(async () => {
        fireEvent.click(retry);
      });
      // The retry reads on from the last loaded event, and the earlier events
      // are still there.
      await waitFor(() =>
        expect(requested).toEqual([0n, 100_001n, 100_001n, 100_002n]),
      );
      await waitFor(() =>
        expect(
          within(dialog).getByRole("combobox", { name: "Mode" }).textContent,
        ).toContain("Stale mode"),
      );
      // The open dialog hides the page behind it from the accessibility tree.
      const transcript = screen.getByRole("region", {
        name: "Transcript",
        hidden: true,
      });
      expect(transcript.textContent).toContain(
        "First part. Second part. Last part.",
      );
    },
  );

  test("keeps turn controls unavailable until a failed continuation recovers", async () => {
    const working = create(TranscriptEventSchema, {
      sequence: 1n,
      event: {
        case: "sessionState",
        value: { state: AgentActivity.WORKING },
      },
    });
    const { transport, requested } = paged([
      { events: [working], nextSequence: 2n },
      new Error("history continuation failed"),
      { events: [message(2n, "Recovered history.")], nextSequence: 0n },
    ]);
    renderChat(transport);

    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(requested).toEqual([0n, 2n]);
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    expect(
      screen.getByRole("button", { name: "Send" }).matches(":disabled"),
    ).toBe(true);
    expect(
      screen.getByRole("textbox", { name: "Message" }).matches(":disabled"),
    ).toBe(true);

    await click(retry);

    await waitFor(() => {
      expect(requested).toEqual([0n, 2n, 1n]);
      expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();
      expect(
        screen.getByRole("button", { name: "Send" }).matches(":disabled"),
      ).toBe(false);
      expect(
        screen.getByRole("textbox", { name: "Message" }).matches(":disabled"),
      ).toBe(false);
    });
  });

  test("auto-focuses the composer after the first successful desktop history load", async () => {
    stubMatchMedia(() => false);
    const firstPage = deferred<Page | Error>();
    const { transport } = paged([firstPage.promise]);
    renderChat(transport);

    const composer = await screen.findByRole("textbox", { name: "Message" });
    expect(composer.matches(":disabled")).toBe(true);
    firstPage.resolve({ events: [], nextSequence: 0n });

    await waitFor(() => expect(document.activeElement).toBe(composer));
  });

  test("keeps user focus when history finishes loading on a desktop", async () => {
    stubMatchMedia(() => false);
    const firstPage = deferred<Page | Error>();
    const { transport } = paged([firstPage.promise]);
    renderChat(transport);

    const otherControl = await screen.findByRole("button", {
      name: "Mode and model",
    });
    otherControl.focus();
    firstPage.resolve({ events: [], nextSequence: 0n });

    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Send" }).matches(":disabled"),
      ).toBe(false),
    );
    expect(document.activeElement).toBe(otherControl);
  });
});
