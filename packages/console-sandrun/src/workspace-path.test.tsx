// SPDX-License-Identifier: Apache-2.0
import type { CreateRunnerProfileRequest } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

/**
 * The runner profile form against the mock API. It lives in its own file
 * because console.test.tsx is at the size at which the repository requires
 * Git LFS for a file.
 */

const queryClients: QueryClient[] = [];

afterEach(async () => {
  cleanup();
  for (const queryClient of queryClients.splice(0)) {
    await queryClient.cancelQueries();
    queryClient.clear();
  }
});

async function settle(ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

function renderProfiles(transport: ReturnType<typeof createMockTransport>) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/profiles`);
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: true,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.push(queryClient);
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

/**
 * `/System/Volumes/Data/private/tmp`, four 228-byte parents and the leaf. A
 * 10-byte leaf makes 959 UTF-8 bytes, the macOS limit: the guest looks a path
 * up in 1,024 bytes including the NUL, and sync adds up to 64 bytes.
 */
function macosWorkspace(leaf: string): string {
  return (
    "/System/Volumes/Data/private/tmp" +
    ["a", "b", "c", "d"].map((c) => "/" + c.repeat(228)).join("") +
    "/" +
    leaf
  );
}

describe("runner profile workspace path", () => {
  test("blocks a macOS workspace path over 959 bytes and keeps 959 bytes", async () => {
    const mock = createMockTransport();
    const creates: CreateRunnerProfileRequest[] = [];
    renderProfiles({
      ...mock,
      unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.createRunnerProfile.name
        ) {
          creates.push(args[3] as CreateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    });
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    await settle(60);
    const dialog = screen.getByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    await type(form.getByRole("textbox", { name: "Name" }), "macos-dev");
    await click(form.getByRole("combobox", { name: "Guest OS" }));
    await click(await screen.findByRole("option", { name: "macOS" }));
    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Dev session" }));
    const path = form.getByRole("textbox", { name: "Workspace path" });
    const save = form.getByRole("button", { name: "Create profile" });

    // Nine ASCII bytes and "é" are 960 bytes but only 959 UTF-16 code units.
    await type(path, macosWorkspace("l".repeat(9) + "é"));
    await click(save);
    expect(
      form.getByText("Use a workspace path of at most 959 UTF-8 bytes."),
    ).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(creates).toHaveLength(0);

    await type(path, macosWorkspace("l".repeat(10)));
    await click(save);
    expect(await screen.findByText(/macos-dev · Dev session/)).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(creates).toHaveLength(1);
    expect(creates[0]?.profile?.workspacePath).toBe(
      macosWorkspace("l".repeat(10)),
    );
  });

  test("keeps 1,024 bytes for a Linux workspace path", async () => {
    renderProfiles(createMockTransport());
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    await settle(60);
    const form = within(
      screen.getByRole("dialog", { name: "Create a runner profile" }),
    );
    await type(form.getByRole("textbox", { name: "Name" }), "linux-dev");
    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Dev session" }));
    const path = form.getByRole("textbox", { name: "Workspace path" });
    const save = form.getByRole("button", { name: "Create profile" });

    await type(path, macosWorkspace("l".repeat(76)));
    await click(save);
    expect(
      form.getByText("Use a workspace path of at most 1,024 UTF-8 bytes."),
    ).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
  });
});
