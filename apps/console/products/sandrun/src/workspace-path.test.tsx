// SPDX-License-Identifier: Apache-2.0
import type {
  CreateRunnerProfileRequest,
  UpdateRunnerProfileRequest,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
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
import { click } from "./test-support.tsx";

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

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

/**
 * Inserts text once, as a browser text insertion does: a cancelable
 * `beforeinput` with the raw text, then the `input` event that a single-line
 * input receives after it turns line feeds into spaces.
 */
async function insertText(element: HTMLElement, text: string) {
  let prevented = false;
  await act(async () => {
    const event = new InputEvent("beforeinput", {
      data: text,
      inputType: "insertText",
      bubbles: true,
      cancelable: true,
    });
    element.dispatchEvent(event);
    prevented = event.defaultPrevented;
  });
  if (!prevented) {
    await type(element, text.replace(/\r\n|\r|\n/g, " "));
  }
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

  test("rejects a line feed in a workspace path without creating a profile", async () => {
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
    const form = within(
      screen.getByRole("dialog", { name: "Create a runner profile" }),
    );
    await type(form.getByRole("textbox", { name: "Name" }), "multiline-dev");
    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Dev session" }));
    await click(form.getByRole("combobox", { name: "Source" }));
    await click(
      await screen.findByRole("option", { name: "OwnSand template" }),
    );
    await type(
      form.getByRole("textbox", { name: "Template ID" }),
      "0193a000-0000-7000-8000-0000000000c9",
    );
    const path = form.getByRole("textbox", {
      name: "Workspace path",
    }) as HTMLInputElement;
    const save = form.getByRole("button", { name: "Create profile" });
    const invalid =
      "Use valid Unicode and remove control characters from the workspace path.";

    await insertText(path, "/home/build\noutputs");
    expect(form.getByText(invalid)).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(path.value).toBe("");
    await click(save);
    expect(form.getByText(invalid)).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(creates).toHaveLength(0);

    await type(path, "/home/build outputs");
    await click(save);
    expect(await screen.findByText(/multiline-dev · Dev session/)).toBeTruthy();
    expect(creates).toHaveLength(1);
    expect(creates[0]?.profile?.workspacePath).toBe("/home/build outputs");
  });

  test("blocks saving a valid workspace path after rejecting a line feed insertion", async () => {
    const mock = createMockTransport();
    const updates: UpdateRunnerProfileRequest[] = [];
    renderProfiles({
      ...mock,
      unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          updates.push(args[3] as UpdateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    });
    const row = (await screen.findByText(/^linux-check ·/)).closest("li")!;
    await click(within(row).getByRole("button", { name: "Edit linux-check" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-check",
    });
    const form = within(dialog);
    const path = form.getByRole("textbox", {
      name: "Workspace path",
    }) as HTMLInputElement;
    const save = form.getByRole("button", { name: "Save changes" });
    const invalid =
      "Use valid Unicode and remove control characters from the workspace path.";
    expect(path.value).toBe("/work");

    await insertText(path, "/home/build\noutputs");
    expect(path.value).toBe("/work");
    await click(save);
    expect(form.getByText(invalid)).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(updates).toHaveLength(0);
    expect(screen.getByRole("dialog")).toBe(dialog);

    await type(path, "/home/build outputs");
    await click(save);
    expect(await screen.findByText(/linux-check · Dev session/)).toBeTruthy();
    expect(updates).toHaveLength(1);
    expect(updates[0]?.profile?.workspacePath).toBe("/home/build outputs");
  });
});
