// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { createClient, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { GuestOs, RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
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
import {
  DEV_SESSION_READ_MODES,
  DEV_SESSION_REFRESH_CASES,
  devSessionRefreshFixture,
  type DevSessionRefreshMode,
} from "../e2e/dev-session-refresh-fixture.ts";
import { PAGE_SIZE } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const SESSION = new RegExp(DEV_SESSION_REFRESH_CASES[1].session);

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

async function renderConsole(
  transport: Transport,
  row: string | RegExp = SESSION,
  organizationId: string = MOCK_IDS.acme,
) {
  window.history.replaceState(null, "", `/orgs/${organizationId}/dev-sessions`);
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
  await screen.findByRole("row", { name: row });
  return client;
}

async function renderSessions(mode: DevSessionRefreshMode) {
  const { transport, control } = devSessionRefreshFixture(
    createMockTransport,
    mode,
  );
  const client = await renderConsole(transport);
  return { client, control };
}

const endedFilter = () =>
  screen.getByRole("checkbox", { name: "Show ended dev sessions" });

async function chooseFilter(label: string, option: string) {
  await click(await screen.findByRole("combobox", { name: label }));
  await click(await screen.findByRole("option", { name: option }));
}

async function confirmDelete() {
  const row = screen.getByRole("row", { name: SESSION });
  const opener = within(row).getByRole("button", { name: "Delete" });
  await act(async () => {
    opener.focus();
  });
  await click(opener);
  const dialog = await screen.findByRole("alertdialog", {
    name: "Delete this dev session?",
  });
  await click(
    within(dialog).getByRole("button", { name: "Delete dev session" }),
  );
  return dialog;
}

/** Loads the history list, then returns to the active list. */
async function primeHistory() {
  await click(endedFilter());
  await screen.findByRole("row", { name: /compiler check/ });
  await click(endedFilter());
}

async function expectEndedInHistory() {
  await click(endedFilter());
  await waitFor(() => {
    const row = within(screen.getByRole("row", { name: SESSION }));
    expect(row.getByRole("cell", { name: "Ended" })).toBeTruthy();
    expect(row.getByRole("cell", { name: "Session deleted" })).toBeTruthy();
    expect(row.queryByRole("button", { name: "Delete" })).toBeNull();
  });
}

const OWN_SESSION = "0193b000-0000-7000-8000-0000000000e9";
const OTHER_SESSION = "0193b000-0000-7000-8000-0000000000ea";
const at = timestampFromMs(Date.UTC(2026, 11, 24, 9, 30));

function filterFixture() {
  const common = {
    runnerProfileId: MOCK_IDS.devProfile,
    guestOs: GuestOs.LINUX,
    queuedAt: at,
    startedAt: at,
  };
  const mock = createMockTransport({
    workFixtures: [
      {
        organizationId: MOCK_IDS.globex,
        devSessions: [
          {
            ...common,
            devSessionId: OWN_SESSION,
            ownerUserId: MOCK_USER,
            label: "owned session",
            state: RequestState.RUNNING,
          },
          {
            ...common,
            devSessionId: OTHER_SESSION,
            ownerUserId: "another-member",
            label: "other session",
            state: RequestState.RUNNING,
          },
        ],
      },
    ],
  });
  const deletes: string[] = [];
  const reads: boolean[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      const input = args[3];
      if (
        method.name === DevSessionService.method.deleteDevSession.name &&
        typeof input === "object" &&
        input !== null &&
        "devSessionId" in input &&
        typeof input.devSessionId === "string"
      ) {
        deletes.push(input.devSessionId);
      }
      if (
        method.name === DevSessionService.method.listDevSessions.name &&
        typeof input === "object" &&
        input !== null &&
        "includeEnded" in input &&
        typeof input.includeEnded === "boolean"
      ) {
        reads.push(input.includeEnded);
      }
      return mock.unary(method, ...args);
    },
  };
  return { mock, transport, deletes, reads };
}

/** Confirms Delete for the row when the page offers it. */
async function confirmDeleteIfOffered(label: RegExp) {
  const row = screen.queryByRole("row", { name: label });
  const opener =
    row === null
      ? undefined
      : within(row).queryByRole("button", { name: "Delete" });
  if (opener == null) return false;
  await click(opener);
  const dialog = await screen.findByRole("alertdialog", {
    name: "Delete this dev session?",
  });
  await click(
    within(dialog).getByRole("button", { name: "Delete dev session" }),
  );
  return true;
}

describe("direct dev session deletion", () => {
  test.each(DEV_SESSION_READ_MODES)(
    "shows the confirmed result while the refresh is in %s",
    async (mode) => {
      await renderSessions(mode);
      await primeHistory();

      await confirmDelete();

      await waitFor(() =>
        expect(screen.queryByRole("row", { name: SESSION })).toBeNull(),
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.getByRole("row", { name: /msvc build/ })).toBeTruthy();
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByRole("heading", { level: 1 }),
        ),
      );
      await expectEndedInHistory();
    },
  );

  test("ignores a list read that started before the deletion", async () => {
    const { client, control } = await renderSessions("hold-read");
    await primeHistory();
    control.holdStaleReads();
    await act(async () => {
      void client.refetchQueries({ type: "active" });
      await new Promise((resolve) => setTimeout(resolve, 40));
    });
    expect(control.pendingReads().map((read) => read.key)).toContain(
      "stale-read",
    );

    await confirmDelete();
    await act(async () => {
      control.releaseStaleReads();
      await new Promise((resolve) => setTimeout(resolve, 40));
    });

    expect(screen.queryByRole("row", { name: SESSION })).toBeNull();
    await expectEndedInHistory();
  });

  test("keeps the row and shows the error after a rejected deletion", async () => {
    await renderSessions("fail-delete");

    const dialog = await confirmDelete();

    expect(
      await within(dialog).findByText("Fixture rejected deletion."),
    ).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    const row = within(screen.getByRole("row", { name: SESSION }));
    expect(row.getByRole("cell", { name: "Running" })).toBeTruthy();
    const opener = row.getByRole("button", { name: "Delete" });
    expect(opener).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(opener));
  });

  test("moves focus to the page heading after deleting the last active dev session", async () => {
    await renderConsole(createMockTransport(), /msvc build/);
    const row = screen.getByRole("row", { name: /msvc build/ });
    const opener = within(row).getByRole("button", { name: "Delete" });
    await act(async () => {
      opener.focus();
    });
    await click(opener);
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete this dev session?",
    });
    await click(
      within(dialog).getByRole("button", { name: "Delete dev session" }),
    );

    await waitFor(() =>
      expect(screen.queryByRole("row", { name: /msvc build/ })).toBeNull(),
    );
    expect(screen.getByText("No dev sessions")).toBeTruthy();
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("heading", { level: 1 }),
      ),
    );
  });

  test("keeps an ended session terminal or omitted in cached owner filters", async () => {
    const { mock, transport, deletes, reads } = filterFixture();
    await renderConsole(transport, /owned session/, MOCK_IDS.globex);
    expect(
      within(screen.getByRole("row", { name: /owned session/ })).getByRole(
        "button",
        { name: "Delete" },
      ),
    ).toBeTruthy();

    await click(endedFilter());
    await screen.findByRole("row", { name: /other session/ });
    await createClient(DevSessionService, mock).deleteDevSession({
      organizationId: MOCK_IDS.globex,
      devSessionId: OWN_SESSION,
    });

    await chooseFilter("Owner", "Only mine");
    await waitFor(() => {
      const ended = within(screen.getByRole("row", { name: /owned session/ }));
      expect(ended.getByRole("cell", { name: "Ended" })).toBeTruthy();
      expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
    });
    expect(screen.queryByRole("row", { name: /other session/ })).toBeNull();

    await chooseFilter("Owner", "Everyone");
    await waitFor(() => {
      const ended = within(screen.getByRole("row", { name: /owned session/ }));
      expect(ended.getByRole("cell", { name: "Ended" })).toBeTruthy();
      expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
      expect(
        within(screen.getByRole("row", { name: /other session/ })).getByRole(
          "cell",
          { name: "Running" },
        ),
      ).toBeTruthy();
    });

    await click(endedFilter());
    await waitFor(() => {
      expect(screen.queryByRole("row", { name: /owned session/ })).toBeNull();
      expect(screen.getByRole("row", { name: /other session/ })).toBeTruthy();
    });
    expect(reads).toEqual([false, true, true]);
    expect(await confirmDeleteIfOffered(/owned session/)).toBe(false);
    expect(deletes).toEqual([]);
  });

  test("rejects confirming the delete of a session another cached filter knows has ended", async () => {
    const { mock, transport, deletes } = filterFixture();
    const client = await renderConsole(
      transport,
      /owned session/,
      MOCK_IDS.globex,
    );
    const opener = within(
      screen.getByRole("row", { name: /owned session/ }),
    ).getByRole("button", { name: "Delete" });
    await click(opener);
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete this dev session?",
    });

    await createClient(DevSessionService, mock).deleteDevSession({
      organizationId: MOCK_IDS.globex,
      devSessionId: OWN_SESSION,
    });
    const ended = await createClient(
      DevSessionService,
      transport,
    ).listDevSessions({
      organizationId: MOCK_IDS.globex,
      pageSize: PAGE_SIZE,
      owner: { case: "ownedByCaller", value: true },
      includeEnded: true,
    });
    client.setQueryData(
      createConnectQueryKey({
        schema: DevSessionService.method.listDevSessions,
        input: {
          organizationId: MOCK_IDS.globex,
          pageSize: PAGE_SIZE,
          pageToken: "",
          owner: { case: "ownedByCaller", value: true },
          includeEnded: true,
        },
        transport,
        cardinality: "infinite",
      }),
      { pages: [ended], pageParams: [""] },
    );

    await click(
      within(dialog).getByRole("button", { name: "Delete dev session" }),
    );
    expect(deletes).toEqual([]);
  });
});
