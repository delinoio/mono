// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const CONFLICT = "a runner profile with this name already exists";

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

async function rename(dialog: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value },
    });
  });
}

function renderProfiles(transport: Transport = createMockTransport()) {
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

const DIALOGS = [
  {
    kind: "create",
    title: "Create a runner profile",
    submit: "Create profile",
    async open() {
      await click(
        await screen.findByRole("button", { name: "Create runner profile" }),
      );
    },
  },
  {
    kind: "edit",
    title: "Edit linux-build",
    submit: "Save changes",
    async open() {
      const label = await screen.findByLabelText(
        "runs-on label of linux-build",
      );
      await click(
        within(label.closest("li")!).getByRole("button", {
          name: "Edit linux-build",
        }),
      );
    },
  },
];

describe.each(DIALOGS)("$kind dialog name conflict", (form) => {
  test("shows the conflict on the Name field after a keyboard submit", async () => {
    renderProfiles();
    await form.open();
    const dialog = screen.getByRole("dialog", { name: form.title });
    const name = within(dialog).getByRole<HTMLInputElement>("textbox", {
      name: "Name",
    });

    await act(async () => {
      name.focus();
      fireEvent.input(name, { target: { value: "linux-check" } });
    });
    // Simulate a keyboard submit of the form with focus still in Name.
    await act(async () => {
      fireEvent.submit(name.form!);
    });
    await settle();

    expect(screen.getByRole("dialog", { name: form.title })).toBe(dialog);
    expect(document.activeElement).toBe(name);
    expect(name.getAttribute("aria-invalid")).toBe("true");
    const message = within(dialog).getByText(CONFLICT);
    expect(message.id).not.toBe("");
    expect(name.getAttribute("aria-describedby")?.split(" ")).toContain(
      message.id,
    );
    expect(name.closest(".dui-text-field")?.contains(message)).toBe(true);
  });

  test("removes the conflict message when the name changes", async () => {
    renderProfiles();
    await form.open();
    const dialog = screen.getByRole("dialog", { name: form.title });
    const submit = within(dialog).getByRole("button", { name: form.submit });

    await rename(dialog, "linux-check");
    await click(submit);
    expect(within(dialog).getByText(CONFLICT)).toBeTruthy();

    await rename(dialog, "unused-name");
    expect(within(dialog).queryByText(CONFLICT)).toBeNull();

    await rename(dialog, "linux-check");
    await click(submit);
    expect(within(dialog).getByText(CONFLICT)).toBeTruthy();
  });

  test("keeps another server error when the name changes", async () => {
    const mock = createMockTransport();
    renderProfiles({
      ...mock,
      async unary(method, ...args) {
        if (/^(Create|Update)RunnerProfile$/.test(method.name)) {
          throw new ConnectError("the save failed", Code.ResourceExhausted);
        }
        return mock.unary(method, ...args);
      },
    });
    await form.open();
    const dialog = screen.getByRole("dialog", { name: form.title });

    await rename(dialog, "first-name");
    await click(within(dialog).getByRole("button", { name: form.submit }));
    expect(within(dialog).getByText("the save failed")).toBeTruthy();

    await rename(dialog, "second-name");
    expect(within(dialog).getByText("the save failed")).toBeTruthy();
  });
});
