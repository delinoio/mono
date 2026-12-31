// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  GuestOs,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { PAGE_SIZE } from "./api.ts";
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
}

function renderRunners(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/runners`);
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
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
}

describe("runners summary cards", () => {
  test("labels counts as loaded rows until the last page loads", async () => {
    const mock = createMockTransport();
    const createdAt = timestampFromMs(Date.UTC(2026, 11, 31, 12, 0));
    const runner = (runnerId: string, state: RunnerState) => ({
      runnerId,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      guestOs: GuestOs.LINUX,
      state,
      createdAt,
    });
    const warm = Array.from({ length: PAGE_SIZE }, (_, index) =>
      runner(
        `0193b000-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
        RunnerState.WARM,
      ),
    );
    const pages = createRouterTransport((router) => {
      router.service(WorkService, {
        listRunners(request) {
          return request.pageToken === ""
            ? { runners: warm, nextPageToken: "page-2" }
            : {
                runners: [
                  runner(
                    "0193b000-0000-7000-8000-000000000051",
                    RunnerState.BUSY,
                  ),
                ],
              };
        },
      });
    });
    const transport: Transport = {
      ...mock,
      unary: (method, ...args) =>
        (method.name === WorkService.method.listRunners.name
          ? pages
          : mock
        ).unary(method, ...args),
    };
    renderRunners(transport);
    const cardValue = (label: string) =>
      screen
        .getByText(label)
        .closest(".dui-stat-card")
        ?.querySelector(".dui-stat-value")?.textContent;

    await screen.findByRole("table", { name: "Runners" });
    await waitFor(() => {
      expect(cardValue("Warm runners")).toBe("50");
      expect(cardValue("Busy runners")).toBe("0");
    });
    expect(screen.getAllByText("Loaded runners only")).toHaveLength(4);

    await click(screen.getByRole("button", { name: "Show more" }));
    await waitFor(() => {
      expect(cardValue("Busy runners")).toBe("1");
      expect(screen.queryByText("Loaded runners only")).toBeNull();
    });
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  });
});
