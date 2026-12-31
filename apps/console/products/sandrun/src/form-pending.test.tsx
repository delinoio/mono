// SPDX-License-Identifier: Apache-2.0
// A dialog form sends the values that it holds at the submit. These tests check
// that no later edit is accepted while that request is pending. They are not in
// `console.test.tsx`, which is at the size limit of a file without Git LFS.
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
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

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  // `MutationCache.clear` drops mutations without cancelling their gc timers.
  for (const mutation of queryClient?.getMutationCache().getAll() ?? []) {
    mutation.destroy();
  }
  queryClient?.clear();
  queryClient = undefined;
});

function renderConsole(path: string, transport: Transport) {
  window.history.replaceState(null, "", path);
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
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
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

/** Holds each request of `methodName` until the test settles it. */
function gatedTransport(methodName: string, mock = createMockTransport()) {
  const calls: {
    input: unknown;
    settle(error?: ConnectError): void;
  }[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === methodName) {
        const error = await new Promise<ConnectError | undefined>((settle) => {
          calls.push({ input: args[3], settle });
        });
        if (error) throw error;
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, calls };
}

/**
 * Whether a field is blocked by its own `disabled` attribute or by a disabled
 * ancestor fieldset. happy-dom does not apply the fieldset rule to `:disabled`,
 * so the helper reads the attributes that a browser applies the rule to.
 */
function isDisabled(element: Element): boolean {
  return (
    element.hasAttribute("disabled") ||
    element.closest("fieldset[disabled]") !== null
  );
}

describe("form dialogs with a pending request", () => {
  async function dismiss(dialog: HTMLElement) {
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  }

  function button(dialog: HTMLElement, name: string) {
    return within(dialog).getByRole<HTMLButtonElement>("button", { name });
  }

  test.each([
    {
      mode: "create",
      method: "CreateRunnerProfile",
      submit: "Create profile",
      title: "Create a runner profile",
    },
    {
      mode: "edit",
      method: "UpdateRunnerProfile",
      submit: "Save changes",
      title: "Edit linux-build",
    },
  ])(
    "locks the $mode profile fields until the request settles",
    async (form) => {
      const { transport, calls } = gatedTransport(form.method);
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, transport);
      const open = async () => {
        if (form.mode === "create") {
          await click(
            await screen.findByRole("button", {
              name: "Create runner profile",
            }),
          );
        } else {
          const label = await screen.findByLabelText(
            "runs-on label of linux-build",
          );
          await click(button(label.closest("li")!, "Edit linux-build"));
        }
        return screen.findByRole("dialog", { name: form.title });
      };
      const fields = (dialog: HTMLElement) => [
        within(dialog).getByRole("textbox", { name: "Name" }),
        within(dialog).getByRole("combobox", { name: "Priority" }),
        within(dialog).getByRole("spinbutton", { name: "vCPUs" }),
      ];

      const first = await open();
      const name = within(first).getByRole<HTMLInputElement>("textbox", {
        name: "Name",
      });
      await type(name, "submitted-name");
      expect(fields(first).map(isDisabled)).toEqual([false, false, false]);
      await click(button(first, form.submit));

      expect(fields(first).map(isDisabled)).toEqual([true, true, true]);
      expect(isDisabled(button(first, "Cancel"))).toBe(false);
      expect(calls).toHaveLength(1);
      expect(calls[0].input).toMatchObject({
        profile: { name: "submitted-name" },
      });

      // A failure unlocks the fields and keeps the draft for a retry.
      await act(async () =>
        calls[0].settle(
          new ConnectError("Save failed", Code.FailedPrecondition),
        ),
      );
      expect(await within(first).findByText("Save failed")).toBeTruthy();
      expect(fields(first).map(isDisabled)).toEqual([false, false, false]);
      expect(name.value).toBe("submitted-name");

      // A dismissed opening cannot lock, close or error the next one.
      await click(button(first, form.submit));
      await dismiss(first);
      const second = await open();
      expect(fields(second).map(isDisabled)).toEqual([false, false, false]);
      const draft = within(second).getByRole<HTMLInputElement>("textbox", {
        name: "Name",
      });
      await type(draft, "newer-draft");
      await act(async () => calls[1].settle());
      expect(
        await screen.findByLabelText("runs-on label of submitted-name"),
      ).toBeTruthy();
      expect(screen.getByRole("dialog", { name: form.title })).toBe(second);
      expect(within(second).queryByRole("alert")).toBeNull();
      expect(draft.value).toBe("newer-draft");
    },
  );

  test("announces saving and refresh progress for an edited profile", async () => {
    const mock = createMockTransport();
    const writes: (() => void)[] = [];
    const reads: (() => void)[] = [];
    let updated = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "UpdateRunnerProfile") {
          await new Promise<void>((resolve) => writes.push(resolve));
          updated = true;
        }
        if (method.name === "ListRunnerProfiles" && updated) {
          await new Promise<void>((resolve) => reads.push(resolve));
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, transport);
    const label = await screen.findByLabelText("runs-on label of linux-build");
    await click(button(label.closest("li")!, "Edit linux-build"));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const name = form.getByRole<HTMLInputElement>("textbox", { name: "Name" });
    const save = form.getByRole<HTMLButtonElement>("button", {
      name: "Save changes",
    });
    const cancel = form.getByRole<HTMLButtonElement>("button", {
      name: "Cancel",
    });
    const htmlForm = name.closest("form")!;
    const fields = name.closest("fieldset")!;
    await type(name, "linux-saved");
    await click(save);
    await waitFor(() => expect(writes).toHaveLength(1));

    const savingStatus = form.getByRole("status");
    expect(savingStatus.textContent).toBe(
      "Saving… Cancel only closes this form; it does not undo the change.",
    );
    expect(savingStatus.closest('[aria-busy="true"]')).toBeNull();
    expect(htmlForm.contains(savingStatus)).toBe(false);
    expect(htmlForm.getAttribute("aria-busy")).toBe("true");
    expect(fields.getAttribute("aria-busy")).toBe("true");
    expect(isDisabled(name)).toBe(true);
    expect(isDisabled(save)).toBe(true);
    expect(isDisabled(cancel)).toBe(false);

    await act(async () => writes[0]());
    await waitFor(() => expect(reads).toHaveLength(1));
    const refreshingStatus = form.getByRole("status");
    expect(refreshingStatus.textContent).toBe(
      "Saved. Refreshing… Cancel can no longer undo this change.",
    );
    expect(refreshingStatus.closest('[aria-busy="true"]')).toBeNull();
    expect(htmlForm.contains(refreshingStatus)).toBe(false);
    expect(htmlForm.getAttribute("aria-busy")).toBe("true");
    expect(fields.getAttribute("aria-busy")).toBe("true");
    expect(isDisabled(name)).toBe(true);
    expect(isDisabled(save)).toBe(true);
    expect(isDisabled(cancel)).toBe(true);

    await act(async () => reads[0]());
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      await screen.findByLabelText("runs-on label of linux-saved"),
    ).toBeTruthy();
  });

  // happy-dom keeps the focus of a control in a disabled fieldset, so the test
  // drops it as a browser does.
  test("gives the focus back to the field after a failed request", async () => {
    const { transport, calls } = gatedTransport("CreateRunnerProfile");
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, transport);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await type(name, "focus-check");
    await act(async () => {
      name.focus();
      fireEvent.submit(name.closest("form")!);
    });
    await settle();
    name.blur();
    expect(document.activeElement).toBe(document.body);

    await act(async () =>
      calls[0].settle(new ConnectError("Save failed", Code.FailedPrecondition)),
    );
    await waitFor(() => expect(document.activeElement).toBe(name));
  });

  test.each([
    {
      mode: "link",
      path: `/orgs/${MOCK_IDS.globex}/integrations`,
      opener: "Link OwnSand",
      title: "Link OwnSand",
      submit: "Link",
      org: "0193a000-0000-7000-8000-00000000aaaa",
    },
    {
      mode: "replacement",
      path: `/orgs/${MOCK_IDS.acme}/integrations`,
      opener: "Replace API key",
      title: "Replace the API key",
      submit: "Replace key",
      org: undefined,
    },
  ])(
    "locks the OwnSand $mode fields until the request settles",
    async (form) => {
      const mock = createMockTransport();
      let reads = 0;
      const { transport, calls } = gatedTransport("SetOwnSandLink", {
        ...mock,
        unary(method, ...args) {
          if (method.name === "GetOwnSandLink") reads += 1;
          return mock.unary(method, ...args);
        },
      });
      renderConsole(form.path, transport);
      const open = async () => {
        await click(await screen.findByRole("button", { name: form.opener }));
        return screen.findByRole("dialog", { name: form.title });
      };
      const fields = (dialog: HTMLElement) => [
        ...(form.org === undefined
          ? []
          : [
              within(dialog).getByRole<HTMLInputElement>("textbox", {
                name: "OwnSand organization ID",
              }),
            ]),
        within(dialog).getByLabelText<HTMLInputElement>("OwnSand API key"),
      ];
      const fill = async (dialog: HTMLElement, key: string) => {
        const inputs = fields(dialog);
        if (form.org !== undefined) await type(inputs[0], form.org);
        await type(inputs.at(-1)!, key);
      };

      const first = await open();
      await fill(first, "osk_first");
      await click(button(first, form.submit));

      // The key leaves the input at once, and no newer draft is accepted.
      expect(fields(first).map(isDisabled)).not.toContain(false);
      expect(fields(first).at(-1)!.value).toBe("");
      expect(isDisabled(button(first, "Cancel"))).toBe(false);
      expect(calls).toHaveLength(1);
      expect(calls[0].input).toMatchObject({ ownsandApiKey: "osk_first" });

      await act(async () =>
        calls[0].settle(new ConnectError("Link failed", Code.Unavailable)),
      );
      expect(await within(first).findByRole("alert")).toBeTruthy();
      expect(fields(first).map(isDisabled)).not.toContain(true);
      if (form.org !== undefined) {
        expect(fields(first)[0].value).toBe(form.org);
      }

      // A dismissed opening cannot lock, close or error the next one.
      await fill(first, "osk_second");
      await click(button(first, form.submit));
      await dismiss(first);
      const second = await open();
      expect(fields(second).map(isDisabled)).not.toContain(true);
      await fill(second, "osk_newer_draft");
      const readsBeforeSuccess = reads;
      await act(async () => calls[1].settle());
      await waitFor(() => expect(reads).toBeGreaterThan(readsBeforeSuccess));
      await settle();
      expect(screen.getByRole("dialog")).toBe(second);
      expect(within(second).queryByRole("alert")).toBeNull();
    },
  );
});
