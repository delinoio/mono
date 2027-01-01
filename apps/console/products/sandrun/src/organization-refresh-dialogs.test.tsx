// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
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

const ORGANIZATION_ID = MOCK_IDS.acme;
const MOUNT = {
  organizationPath: "/orgs/studio",
  organizationId: ORGANIZATION_ID,
};
const ACTION = "Revoke claude-on-laptop (sandrun_k3Jd…)";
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

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  for (const mutation of queryClient?.getMutationCache().getAll() ?? []) {
    mutation.destroy();
  }
  queryClient?.clear();
  queryClient = undefined;
  window.localStorage.clear();
  window.sessionStorage.clear();
});

function renderMountedApiKeys(transport: Transport) {
  window.history.replaceState(null, "", "/orgs/studio/sandrun/api-keys");
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        mount={MOUNT}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

function organizationReadControl(mock = createMockTransport()) {
  let failNext = false;
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "GetOrganization" && failNext) {
        failNext = false;
        throw new ConnectError("Request failed", Code.Internal);
      }
      return mock.unary(method, ...args);
    },
  };
  return {
    transport,
    failNext() {
      failNext = true;
    },
  };
}

async function refetchOrganization() {
  await act(async () => {
    await queryClient!.refetchQueries({
      predicate: (query) =>
        (query.queryKey[1] as { methodName?: string } | undefined)
          ?.methodName === "GetOrganization",
    });
  });
}

function expectHidden(element: Element | null) {
  expect(element).not.toBeNull();
  expect(element!.closest("[hidden]")).not.toBeNull();
}

test("hides an open create form and restores its draft after retrying the organization", async () => {
  const control = organizationReadControl();
  renderMountedApiKeys(control.transport);
  await screen.findByRole("button", { name: ACTION });

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
  });
  const dialog = screen.getByRole("dialog");
  const input = within(dialog).getByRole<HTMLInputElement>("textbox", {
    name: "Name",
  });
  await act(async () => {
    fireEvent.input(input, { target: { value: "deploy-bot" } });
  });
  const backdrop = document.querySelector(".dui-dialog-backdrop");
  expect(backdrop).not.toBeNull();

  control.failNext();
  await refetchOrganization();
  const tryAgain = await screen.findByRole("button", { name: "Try again" });
  await waitFor(() => {
    expectHidden(dialog);
    expectHidden(document.querySelector(".dui-dialog-backdrop"));
  });
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(tryAgain.closest("[inert]")).toBeNull();

  await act(async () => {
    fireEvent.click(tryAgain);
  });
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
  );
  const restored = screen.getByRole("dialog");
  expect(restored).toBe(dialog);
  expect(
    within(restored).getByRole<HTMLInputElement>("textbox", { name: "Name" })
      .value,
  ).toBe("deploy-bot");
  expect(
    document.querySelector(".dui-dialog-backdrop")?.closest("[hidden]"),
  ).toBeNull();
});

test("hides an open one-time secret dialog and restores it after retrying the organization", async () => {
  const control = organizationReadControl();
  renderMountedApiKeys(control.transport);
  await screen.findByRole("button", { name: ACTION });

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
  });
  await act(async () => {
    fireEvent.input(
      within(screen.getByRole("dialog")).getByRole<HTMLInputElement>(
        "textbox",
        { name: "Name" },
      ),
      { target: { value: "deploy-bot" } },
    );
  });
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Create key" }));
  });
  const dialog = await screen.findByRole("dialog", {
    name: "Your new personal API key",
  });
  const secret = (
    dialog.querySelector("textarea") as HTMLTextAreaElement | null
  )?.value;
  expect(secret).toMatch(/^sandrun_/);

  control.failNext();
  await refetchOrganization();
  const tryAgain = await screen.findByRole("button", { name: "Try again" });
  expect(
    screen.queryByRole("dialog", { name: "Your new personal API key" }),
  ).toBeNull();
  expect(tryAgain.closest("[inert]")).toBeNull();

  await act(async () => {
    fireEvent.click(tryAgain);
  });
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
  );
  const restored = await screen.findByRole("dialog", {
    name: "Your new personal API key",
  });
  expect(
    (restored.querySelector("textarea") as HTMLTextAreaElement | null)?.value,
  ).toBe(secret);
});

test("hides an open revoke confirmation and restores it after retrying the organization", async () => {
  const control = organizationReadControl();
  renderMountedApiKeys(control.transport);
  await screen.findByRole("button", { name: ACTION });

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: ACTION }));
  });
  const dialog = screen.getByRole("alertdialog");
  expect(document.querySelector(".dui-dialog-backdrop")).not.toBeNull();

  control.failNext();
  await refetchOrganization();
  const tryAgain = await screen.findByRole("button", { name: "Try again" });
  await waitFor(() => {
    expectHidden(dialog);
    expectHidden(document.querySelector(".dui-dialog-backdrop"));
  });
  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(tryAgain.closest("[inert]")).toBeNull();

  await act(async () => {
    fireEvent.click(tryAgain);
  });
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
  );
  const restored = screen.getByRole("alertdialog");
  expect(restored).toBe(dialog);
  expect(
    within(restored).getByRole("button", { name: "Revoke key" }),
  ).toBeTruthy();
  expect(
    document.querySelector(".dui-dialog-backdrop")?.closest("[hidden]"),
  ).toBeNull();
});
