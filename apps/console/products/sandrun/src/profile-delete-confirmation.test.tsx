// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { GuestOs } from "@delino/sandrun-protos/v1/common_pb";
import {
  type ListRunnerProfilesResponse,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { QUERY_STALE_TIME_MS } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { gatedTransport } from "./test-support.tsx";

let queryClient: QueryClient | undefined;
let success: ReturnType<typeof rs.spyOn>;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  success.mockRestore();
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

function renderProfiles(transport: Transport) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: QUERY_STALE_TIME_MS },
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
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/profiles`);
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
  return client;
}

/**
 * Renders the Runner profiles page. The second client stands for another
 * browser tab that changes profiles without this console's cache.
 */
async function openDeleteConfirmation() {
  const mock = createMockTransport();
  const deleted: string[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "DeleteRunnerProfile") {
        const input = args[3] as { runnerProfileId?: string };
        deleted.push(input.runnerProfileId ?? "");
      }
      return mock.unary(method, ...args);
    },
  };
  const client = renderProfiles(transport);
  const otherTab = createClient(RunnerProfileService, mock);
  const { profiles } = await otherTab.listRunnerProfiles({
    organizationId: MOCK_IDS.acme,
  });
  const target = profiles.find((profile) => profile.name === "linux-build")!;
  const label = await screen.findByLabelText("runs-on label of linux-build");
  await click(
    within(label.closest("li")!).getByRole("button", {
      name: "Delete linux-build",
    }),
  );
  await screen.findByRole("alertdialog", { name: "Delete linux-build?" });
  return {
    deleted,
    profileId: target.runnerProfileId,
    otherTab,
    refresh: () =>
      act(async () => {
        await client.refetchQueries({ type: "active" });
      }),
  };
}

describe("runner profile deletion confirmation", () => {
  test("names each profile action for its profile", async () => {
    await openDeleteConfirmation();

    const profiles = screen.getByRole("list", { name: "Runner profiles" });
    for (const [action, name] of [
      ["Copy ID for linux-build", "linux-build"],
      ["Edit linux-build", "linux-build"],
      ["Delete linux-build", "linux-build"],
      ["Copy ID for linux-check", "linux-check"],
      ["Edit linux-check", "linux-check"],
      ["Delete linux-check", "linux-check"],
    ]) {
      expect(
        within(profiles).getByRole("button", { name: action }),
        `expected the action to identify ${name}`,
      ).toBeTruthy();
    }
  });

  test("names the profile as the refreshed list has it", async () => {
    const fixture = await openDeleteConfirmation();
    await fixture.otherTab.updateRunnerProfile({
      organizationId: MOCK_IDS.acme,
      runnerProfileId: fixture.profileId,
      profile: { name: "linux-renamed" },
      updateMask: { paths: ["name"] },
    });

    await fixture.refresh();

    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete linux-renamed?",
    });
    expect(
      screen.queryByRole("alertdialog", { name: "Delete linux-build?" }),
    ).toBeNull();
    expect(fixture.deleted).toEqual([]);

    await click(within(dialog).getByRole("button", { name: "Delete profile" }));
    expect(fixture.deleted).toEqual([fixture.profileId]);
  });

  test("keeps a reopened delete confirmation disabled while deletion is pending", async () => {
    const { transport, calls } = gatedTransport("DeleteRunnerProfile");
    renderProfiles(transport);
    const row = (
      await screen.findByLabelText("runs-on label of linux-build")
    ).closest("li")!;
    const openDelete = () =>
      click(within(row).getByRole("button", { name: "Delete linux-build" }));
    await openDelete();
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete linux-build?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete profile" }));
    expect(calls).toHaveLength(1);

    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await openDelete();
    const reopened = await screen.findByRole("alertdialog", {
      name: "Delete linux-build?",
    });
    const confirm = within(reopened).getByRole<HTMLButtonElement>("button", {
      name: "Delete profile",
    });
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    expect(calls).toHaveLength(1);

    await act(async () => calls[0].settle());
    await waitFor(() =>
      expect(screen.queryByText(/^linux-build · /)).toBeNull(),
    );
    expect(calls).toHaveLength(1);
  });

  test("keeps the delete confirmation disabled after Audit and Back while deletion is pending", async () => {
    const { transport, calls } = gatedTransport("DeleteRunnerProfile");
    renderProfiles(transport);
    const open = async () => {
      await click(
        await screen.findByRole("button", { name: "Delete linux-build" }),
      );
      return screen.findByRole("alertdialog", { name: "Delete linux-build?" });
    };
    const dialog = await open();
    await click(within(dialog).getByRole("button", { name: "Delete profile" }));
    expect(calls).toHaveLength(1);

    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await click(screen.getByRole("link", { name: /Audit/ }));
    await screen.findByRole("table", { name: "Audit events" });
    await act(async () => window.history.back());

    const reopened = await open();
    const confirm = within(reopened).getByRole<HTMLButtonElement>("button", {
      name: "Delete profile",
    });
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    expect(calls).toHaveLength(1);

    await act(async () =>
      calls[0].settle(new ConnectError("Unavailable", Code.Unavailable)),
    );
    await waitFor(() => expect(confirm.disabled).toBe(false));
    await click(confirm);
    expect(calls).toHaveLength(2);
    await act(async () => calls[1].settle());
  });

  test("closes when the refreshed list no longer has the profile", async () => {
    const fixture = await openDeleteConfirmation();
    await fixture.otherTab.deleteRunnerProfile({
      organizationId: MOCK_IDS.acme,
      runnerProfileId: fixture.profileId,
    });

    await fixture.refresh();

    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(fixture.deleted).toEqual([]);
  });

  test("retires the deleted profile when the follow-up list refresh fails", async () => {
    const mock = createMockTransport();
    const deleted: string[] = [];
    let failing = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "ListRunnerProfiles" && failing) {
          throw new ConnectError("the list is unavailable", Code.Internal);
        }
        if (method.name === "DeleteRunnerProfile") {
          const input = args[3] as { runnerProfileId?: string };
          deleted.push(input.runnerProfileId ?? "");
        }
        const response = await mock.unary(method, ...args);
        if (method.name === "ListRunnerProfiles") {
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.filter(
            (profile) => profile.guestOs === GuestOs.LINUX,
          );
        }
        if (method.name === "DeleteRunnerProfile") failing = true;
        return response;
      },
    };
    renderProfiles(transport);
    const buildLabel = await screen.findByLabelText(
      "runs-on label of linux-build",
    );
    await click(
      within(buildLabel.closest("li")!).getByRole("button", {
        name: "Delete linux-build",
      }),
    );
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete linux-build?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete profile" }));

    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(deleted).toEqual([MOCK_IDS.linuxProfile]);
    expect(screen.queryByLabelText("runs-on label of linux-build")).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Delete linux-build" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Edit linux-build" }),
    ).toBeNull();

    const survivor = screen
      .getByText("linux-check · Dev session · Linux")
      .closest("li")!;
    expect(
      within(survivor).getByRole("button", { name: "Edit linux-check" }),
    ).toBeTruthy();
    expect(
      within(survivor).getByRole("button", { name: "Delete linux-check" }),
    ).toBeTruthy();

    failing = false;
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(screen.getByText("linux-check · Dev session · Linux")).toBeTruthy();
    expect(screen.queryByLabelText("runs-on label of linux-build")).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(deleted).toEqual([MOCK_IDS.linuxProfile]);
  });
});
