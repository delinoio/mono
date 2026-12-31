// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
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
import {
  type CreateRunnerProfileRequest,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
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

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 60));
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
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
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
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

describe("runner profile warm count above-limit draft", () => {
  test("moves the draft down with Decrease and ArrowDown without Increase lowering it", async () => {
    const mock = createMockTransport();
    const saves: CreateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.createRunnerProfile.name
        ) {
          saves.push(args[3] as CreateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderProfiles(transport);

    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    await type(form.getByLabelText("Name"), "warm-count-controls");
    const warmCount = form.getByLabelText<HTMLInputElement>("Warm count");
    const submit = form.getByRole("button", { name: "Create profile" });
    const decrease = form.getByRole("button", { name: "Decrease" });
    const increase = form.getByRole("button", { name: "Increase" });
    expect(warmCount.value).toBe("0");

    // Place the caret before the initial 0 and type 2 to make the draft 20.
    warmCount.setSelectionRange(0, 0);
    await type(warmCount, "20");
    await click(submit);
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(form.getByText("Enter a warm count from 0 to 10.")).toBeTruthy();
    expect(decrease.getAttribute("aria-disabled")).not.toBe("true");
    expect(increase.getAttribute("aria-disabled")).toBe("true");

    // Increasing must not lower the above-limit draft.
    await act(async () => fireEvent.keyDown(warmCount, { key: "ArrowUp" }));
    expect(warmCount.value).toBe("20");

    // ArrowDown moves the above-limit draft into the allowed range.
    await act(async () => fireEvent.keyDown(warmCount, { key: "ArrowDown" }));
    expect(warmCount.value).toBe("10");
    expect(warmCount.getAttribute("aria-invalid")).not.toBe("true");
    expect(form.queryByText("Enter a warm count from 0 to 10.")).toBeNull();

    // Decrease moves the above-limit draft into the allowed range as well.
    await type(warmCount, "20");
    expect(decrease.getAttribute("aria-disabled")).not.toBe("true");
    expect(increase.getAttribute("aria-disabled")).toBe("true");
    await click(decrease);
    expect(warmCount.value).toBe("10");

    await click(submit);
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(saves).toHaveLength(1);
    expect(saves[0]).toMatchObject({ profile: { warmCount: 10 } });
  });
});
