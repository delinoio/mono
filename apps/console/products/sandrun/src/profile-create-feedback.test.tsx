// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { WorkloadKind } from "@delino/sandrun-protos/v1/common_pb";
import {
  type CreateRunnerProfileRequest,
  type ListRunnerProfilesResponse,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  type MockInstance,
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
import { click } from "./test-support.tsx";

let queryClient: QueryClient | undefined;
let success: MockInstance;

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

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

function renderProfiles(
  path = `/orgs/${MOCK_IDS.acme}/profiles`,
  transport: Transport = createMockTransport(),
) {
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: QUERY_STALE_TIME_MS },
      mutations: { retry: false },
    },
  });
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
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

async function createProfile(name: string) {
  await click(
    await screen.findByRole("button", { name: "Create runner profile" }),
  );
  const dialog = await screen.findByRole("dialog", {
    name: "Create a runner profile",
  });
  await type(within(dialog).getByRole("textbox", { name: "Name" }), name);
  await click(within(dialog).getByRole("button", { name: "Create profile" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
}

describe("runner profile creation feedback", () => {
  test("switches a hiding workload filter and confirms the new profile", async () => {
    const name = "a".repeat(40);
    renderProfiles();
    await screen.findByText("linux-build · GitHub job · Linux");
    await click(screen.getByRole("radio", { name: "Dev session" }));
    expect(screen.queryByText("linux-build · GitHub job · Linux")).toBeNull();

    // The Dev session filter starts the dialog on Dev session. Choose GitHub
    // job so that the created profile hides behind the current filter.
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "GitHub job" }));
    await type(form.getByRole("textbox", { name: "Name" }), name);
    await click(form.getByRole("button", { name: "Create profile" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    expect(success).toHaveBeenCalledWith(`Runner profile ${name} created.`);
    expect(
      screen
        .getByRole("radio", { name: "GitHub job" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      await screen.findByText(new RegExp(`^${name} · GitHub job`)),
    ).toBeTruthy();
    expect(window.location.search).toBe("?kind=1");
  });

  test("confirms a profile that the current filter already shows", async () => {
    renderProfiles();
    await screen.findByText("linux-build · GitHub job · Linux");

    await createProfile("visible-profile");

    expect(success).toHaveBeenCalledWith(
      "Runner profile visible-profile created.",
    );
    expect(
      screen.getByRole("radio", { name: "All" }).getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      await screen.findByText(/^visible-profile · GitHub job/),
    ).toBeTruthy();
    expect(window.location.search).toBe("");
  });

  test("defaults a profile created from the Dev session filter to Dev session", async () => {
    const name = "dev-from-filter";
    const mock = createMockTransport();
    const creates: CreateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.createRunnerProfile.name
        ) {
          creates.push(args[3] as CreateRunnerProfileRequest);
        }
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          // The reported fixture has one GitHub job profile, so the Dev
          // session filter starts empty.
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.filter(
            (profile) =>
              profile.name === "linux-build" || profile.name === name,
          );
        }
        return response;
      },
    };
    renderProfiles(`/orgs/${MOCK_IDS.acme}/profiles?kind=3`, transport);
    await screen.findByText("No matching runner profiles");
    await click(screen.getByRole("button", { name: "Create runner profile" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    expect(
      form.getByRole("combobox", { name: "Workload kind" }).textContent,
    ).toContain("Dev session");
    await type(form.getByRole("textbox", { name: "Name" }), name);
    await type(
      form.getByRole("textbox", { name: "Workspace path" }),
      "/home/dev/work",
    );
    await click(form.getByRole("button", { name: "Create profile" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    expect(creates).toHaveLength(1);
    expect(creates[0]?.profile?.workloadKind).toBe(WorkloadKind.DEV_SESSION);
    expect(creates[0]?.profile?.workspacePath).toBe("/home/dev/work");
    expect(success).toHaveBeenCalledWith(`Runner profile ${name} created.`);
    expect(
      await screen.findByText(new RegExp(`^${name} · Dev session`)),
    ).toBeTruthy();
    expect(window.location.search).toBe("?kind=3");
    expect(screen.queryByText(/^linux-build · GitHub job/)).toBeNull();

    await click(screen.getByRole("radio", { name: "All" }));
    expect(await screen.findByText(/^linux-build · GitHub job/)).toBeTruthy();
    expect(screen.getByText(new RegExp(`^${name} · Dev session`))).toBeTruthy();
    expect(window.location.search).toBe("");
  });
});
