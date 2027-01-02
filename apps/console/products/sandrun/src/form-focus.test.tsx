// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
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

const ORGANIZATION_ID = MOCK_IDS.acme;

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

/** Lets pending requests and the focus restore of a closed dialog finish. */
async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

/** Presses a control as a keyboard user does: it holds focus first. */
async function press(element: HTMLElement) {
  await act(async () => {
    element.focus();
    fireEvent.click(element);
  });
  await settle();
}

async function escape(dialog: HTMLElement) {
  await act(async () => {
    fireEvent.keyDown(dialog, { key: "Escape" });
  });
  await settle();
}

function renderPage(page: "profiles") {
  const transport = createMockTransport();
  window.history.replaceState(null, "", `/orgs/${ORGANIZATION_ID}/${page}`);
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
  return { client, transport };
}

interface FormPage {
  page: "profiles";
  list: string;
  createButton: string;
  createTitle: string;
  createSubmit: string;
  nameLabel: string;
  /** Removes the record that the first row of the list shows. */
  removeFirst: (transport: Transport) => Promise<unknown>;
}

const PAGES: FormPage[] = [
  {
    page: "profiles",
    list: "Runner profiles",
    createButton: "Create runner profile",
    createTitle: "Create a runner profile",
    createSubmit: "Create profile",
    nameLabel: "Name",
    removeFirst: async (transport) => {
      const client = createClient(RunnerProfileService, transport);
      const { profiles } = await client.listRunnerProfiles({
        organizationId: ORGANIZATION_ID,
      });
      await client.deleteRunnerProfile({
        organizationId: ORGANIZATION_ID,
        runnerProfileId: profiles[0]!.runnerProfileId,
      });
    },
  },
];

async function firstEditButton(list: string) {
  const rows = await screen.findByRole("list", { name: list });
  return within(rows).getAllByRole("button", { name: /^Edit / })[0]!;
}

describe.each(PAGES)("$page form focus", (form) => {
  test.each(["Cancel", "Escape"])(
    "returns focus to the create button after %s and starts a clean draft",
    async (closeWith) => {
      renderPage(form.page);
      const opener = await screen.findByRole("button", {
        name: form.createButton,
      });
      for (let opening = 0; opening < 2; opening += 1) {
        await press(opener);
        const dialog = screen.getByRole("dialog", { name: form.createTitle });
        const name = within(dialog).getByRole<HTMLInputElement>("textbox", {
          name: form.nameLabel,
        });
        expect(name.value).toBe("");
        fireEvent.input(name, { target: { value: "draft" } });
        if (closeWith === "Cancel") {
          await press(within(dialog).getByRole("button", { name: "Cancel" }));
        } else {
          await escape(dialog);
        }
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(document.activeElement).toBe(opener);
      }
    },
  );

  test.each(["Cancel", "Escape"])(
    "returns focus to the edit button after %s",
    async (closeWith) => {
      renderPage(form.page);
      const opener = await firstEditButton(form.list);
      await press(opener);
      const dialog = screen.getByRole("dialog");
      if (closeWith === "Cancel") {
        await press(within(dialog).getByRole("button", { name: "Cancel" }));
      } else {
        await escape(dialog);
      }
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(opener);
    },
  );

  test("returns focus to the edit button after a successful save", async () => {
    renderPage(form.page);
    const opener = await firstEditButton(form.list);
    await press(opener);
    const dialog = screen.getByRole("dialog");
    fireEvent.input(
      within(dialog).getByRole("textbox", { name: form.nameLabel }),
      { target: { value: "renamed" } },
    );
    await press(within(dialog).getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await settle();
    expect(document.activeElement).toBe(opener);
  });

  test("moves focus to the first invalid field on each failed submit", async () => {
    renderPage(form.page);
    await press(await screen.findByRole("button", { name: form.createButton }));
    const dialog = screen.getByRole("dialog", { name: form.createTitle });
    const name = within(dialog).getByRole("textbox", { name: form.nameLabel });
    const submit = within(dialog).getByRole("button", {
      name: form.createSubmit,
    });
    for (let attempt = 0; attempt < 2; attempt += 1) {
      await press(submit);
      expect(name.getAttribute("aria-invalid")).toBe("true");
      expect(document.activeElement).toBe(name);
    }
    await act(async () => {
      fireEvent.input(name, { target: { value: "corrected" } });
    });
    expect(name.getAttribute("aria-invalid")).toBeNull();
  });

  test("focuses and reveals the page heading when a refresh removes the edited record", async () => {
    const { client, transport } = renderPage(form.page);
    const opener = await firstEditButton(form.list);
    const heading = screen.getByRole("heading", { level: 1 });
    let scrollOptions: boolean | ScrollIntoViewOptions | undefined;
    heading.scrollIntoView = (options) => {
      scrollOptions = options;
    };
    await press(opener);
    screen.getByRole("dialog");
    await act(async () => {
      await form.removeFirst(transport);
      await client.invalidateQueries();
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await settle();
    expect(opener.isConnected).toBe(false);
    expect(document.activeElement).toBe(heading);
    expect(scrollOptions).toEqual({ block: "nearest" });
  });

  test("focuses and reveals the page heading after a deleted record removes its delete button", async () => {
    renderPage(form.page);
    const rows = await screen.findByRole("list", { name: form.list });
    const opener = within(rows).getAllByRole("button", {
      name: /^Delete /,
    })[0]!;
    const heading = screen.getByRole("heading", { level: 1 });
    let scrollOptions: boolean | ScrollIntoViewOptions | undefined;
    heading.scrollIntoView = (options) => {
      scrollOptions = options;
    };
    await press(opener);
    const dialog = await screen.findByRole("alertdialog");
    await press(within(dialog).getByRole("button", { name: "Delete profile" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await settle();
    expect(opener.isConnected).toBe(false);
    expect(document.activeElement).toBe(heading);
    expect(scrollOptions).toEqual({ block: "nearest" });
  });
});
