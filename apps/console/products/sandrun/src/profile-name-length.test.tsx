// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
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

function renderProfiles(transport: Transport) {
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

describe("runner profile name length", () => {
  test("keeps a long name in the field, exposes the limit, and rejects the save", async () => {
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
    const name = form.getByRole("textbox", { name: "Name" });
    // A maxlength attribute would silently truncate a paste and drop the
    // distinguishing suffix of an overlong name.
    expect(name.getAttribute("maxlength")).toBeNull();
    expect(
      form.getByText(
        "Lowercase kebab-case, 1 to 40 characters. A GitHub job profile gets the runs-on label sandrun-<name>.",
      ),
    ).toBeTruthy();

    const intended = "a".repeat(43) + "-suffix";
    expect(intended).toHaveLength(50);
    await type(name, intended);
    expect((name as HTMLInputElement).value).toBe(intended);

    await click(form.getByRole("button", { name: "Create profile" }));
    expect(
      form.getByText(
        "Use 1 to 40 lowercase letters (a–z), digits and single hyphens. The name must start and end with a letter or digit, for example linux-build.",
      ),
    ).toBeTruthy();
    expect(name.getAttribute("aria-invalid")).toBe("true");
    expect(creates).toHaveLength(0);
  });
});
