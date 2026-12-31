// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  Priority,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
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

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

/**
 * Renders a console page whose first list read returns one active row. The
 * live queue then reports an empty snapshot, and later list reads return no
 * rows, as after the work ended.
 */
function renderPage(path: string) {
  const reads = { requests: 0, runners: 0 };
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      listRequests: () => ({
        requests:
          reads.requests++ === 0
            ? [
                {
                  requestId: "0193b000-0000-7000-8000-0000000000a1",
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  kind: WorkloadKind.GITHUB_JOB,
                  state: RequestState.QUEUED,
                  priority: Priority.NORMAL,
                },
              ]
            : [],
      }),
      listRunners: () => ({
        runners:
          reads.runners++ === 0
            ? [
                {
                  runnerId: "0193b000-0000-7000-8000-0000000000b1",
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  kind: WorkloadKind.GITHUB_JOB,
                  state: RunnerState.WARM,
                },
              ]
            : [],
      }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        yield { event: { case: "snapshotComplete", value: {} } };
        // Keep the stream open until the Overview page unmounts.
        if (!signal.aborted) {
          await new Promise<void>((resolve) => {
            signal.addEventListener("abort", () => resolve(), { once: true });
          });
        }
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === "ListRequests" || method.name === "ListRunners"
        ? router
        : mock
      ).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? router : mock).stream(method, ...rest),
  };
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/${path}`);
  // A list stays fresh for good, so only a reset can make the next visit read.
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
  return reads;
}

describe("live Overview updates and cached work lists", () => {
  test("reads Requests again after the live view changed", async () => {
    const reads = renderPage("requests");
    const row = await screen.findByRole("row", { name: /00a1/ });
    expect(
      within(row).getByRole("button", { name: /^Cancel request / }),
    ).toBeTruthy();

    await click(screen.getByRole("link", { name: "Overview" }));
    await click(
      await screen.findByRole("button", { name: /Waiting in queue/ }),
    );

    await screen.findByRole("heading", { level: 1, name: "Requests" });
    await waitFor(() => expect(reads.requests).toBe(2));
    await waitFor(() =>
      expect(
        screen.queryByRole("button", { name: /^Cancel request / }),
      ).toBeNull(),
    );
  });

  test("reads Runners again after the live view changed", async () => {
    const reads = renderPage("runners");
    const row = await screen.findByRole("row", { name: /00b1/ });
    expect(
      within(row).getByRole("button", { name: /^Delete runner / }),
    ).toBeTruthy();

    await click(screen.getByRole("link", { name: "Overview" }));
    await click(await screen.findByRole("button", { name: /Warm runners/ }));

    await screen.findByRole("heading", { level: 1, name: "Runners" });
    await waitFor(() => expect(reads.runners).toBe(2));
    await waitFor(() =>
      expect(
        screen.queryByRole("button", { name: /^Delete runner / }),
      ).toBeNull(),
    );
  });

  test("identifies the Busy and Warm runner KPI destinations as all runners", async () => {
    renderPage("");

    await click(await screen.findByRole("button", { name: /Busy runners/ }));
    await screen.findByRole("heading", { level: 1, name: "Runners" });
    expect(screen.getByRole("combobox", { name: "State" }).textContent).toBe(
      "All states",
    );
    expect(
      screen.getByRole("combobox", { name: "Runner profile" }).textContent,
    ).toBe("All profiles");

    await click(screen.getByRole("link", { name: "Overview" }));
    await click(await screen.findByRole("button", { name: /Warm runners/ }));
    await screen.findByRole("heading", { level: 1, name: "Runners" });
    expect(screen.getByRole("combobox", { name: "State" }).textContent).toBe(
      "All states",
    );
    expect(
      screen.getByRole("combobox", { name: "Runner profile" }).textContent,
    ).toBe("All profiles");
  });

  test("identifies the Waiting in queue KPI destination as all requests", async () => {
    renderPage("");

    await click(
      await screen.findByRole("button", { name: /Waiting in queue/ }),
    );
    await screen.findByRole("heading", { level: 1, name: "Requests" });
    expect(screen.getByRole("combobox", { name: "State" }).textContent).toBe(
      "All states",
    );
  });
});
