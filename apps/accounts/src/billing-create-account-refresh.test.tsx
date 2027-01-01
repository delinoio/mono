// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import { createQueryClient } from "./api.ts";
import {
  CreateResponseFault,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { holdFirstBillingAccountRead } from "./testing/first-billing-account-read.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * Creating a billing account closes the dialog and opens the new account as
 * soon as the create request succeeds. The refresh of the account list runs
 * in the background and must not keep the dialog open.
 */

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

async function type(element: Element, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

function calls(api: FakeApi, method: string) {
  return api.calls.filter((c) => c.method === method).map((c) => c.request);
}

/** Opens the create dialog of the billing list and returns its name field. */
async function openDialog() {
  await click(screen.getByRole("button", { name: "Create billing account" }));
  await settle(60);
  return screen.getByRole("textbox", { name: "Name" }) as HTMLInputElement;
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("billing account creation", () => {
  test("keeps the route selected through Back when an abandoned create succeeds", async () => {
    const api = createFakeApi();
    const { queryClient } = renderApp("/", { api, strict: true });
    await click(screen.getByRole("link", { name: "Billing accounts" }));
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const input = await openDialog();

    const listQuery = queryClient.getQueryCache().find({
      queryKey: createConnectQueryKey({
        schema: BillingAccountService.method.listBillingAccounts,
        cardinality: undefined,
      }),
      exact: false,
    });
    expect(listQuery?.state.isInvalidated).toBe(false);

    const held = deferNextCall(api, "CreateBillingAccount");
    try {
      await type(input, "Northwind");
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Create",
        }),
      );
      expect(calls(api, "CreateBillingAccount")).toEqual([
        expect.objectContaining({ name: "Northwind" }),
      ]);

      await act(async () => {
        window.history.replaceState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
      const historyLength = window.history.length;
      expect(
        screen.getByRole("heading", { name: "Delino Accounts" }),
      ).toBeTruthy();
      expect(screen.queryByRole("dialog")).toBeNull();

      held.release();
      await screen.findByRole("link", { name: /Northwind/ });
      expect(window.location.pathname).toBe("/");
      expect(window.history.length).toBe(historyLength);
      expect(
        screen.getByRole("heading", { name: "Delino Accounts" }),
      ).toBeTruthy();

      await click(screen.getByRole("link", { name: "Billing accounts" }));
      expect(
        await screen.findByRole("link", { name: /Northwind/ }),
      ).toBeTruthy();
      expect(calls(api, "CreateBillingAccount")).toHaveLength(1);
    } finally {
      held.release();
    }
  });

  test("opens the new account while the refresh of the list is still pending", async () => {
    const api = createFakeApi();
    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const input = await openDialog();
    // Hold every later read of the list until the test releases it.
    let release!: () => void;
    api.gates.set(
      "ListBillingAccounts",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    const listReadsBeforeCreate = calls(api, "ListBillingAccounts").length;
    try {
      await type(input, "Northwind");
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Create",
        }),
      );
      // The account opens although the list refresh did not finish.
      expect(
        await screen.findByRole("heading", { name: "Northwind", level: 1 }),
      ).toBeTruthy();
      expect(screen.queryByRole("dialog")).toBeNull();
      // Creation launched the refresh, and its request entered the gate that
      // is still held, so the refresh is pending rather than skipped.
      await waitFor(() =>
        expect(calls(api, "ListBillingAccounts").length).toBeGreaterThanOrEqual(
          listReadsBeforeCreate + 1,
        ),
      );
      expect(calls(api, "CreateBillingAccount")).toEqual([
        expect.objectContaining({ name: "Northwind" }),
      ]);
    } finally {
      api.gates.delete("ListBillingAccounts");
      release();
    }

    // After the list read succeeds, the list shows the new account.
    await click(screen.getByRole("link", { name: "Billing accounts" }));
    expect(await screen.findByRole("link", { name: /Northwind/ })).toBeTruthy();
    expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
    expect(calls(api, "CreateBillingAccount")).toHaveLength(1);
  });

  test.each([true, false])(
    "replaces the pending first billing list read only if creation succeeds (%s)",
    async (succeeds) => {
      const api = createFakeApi();
      const firstRead = holdFirstBillingAccountRead(api);
      const held = deferNextCall(api, "CreateBillingAccount");
      const queryClient = createQueryClient();
      renderApp("/billing", { api, queryClient });

      try {
        await firstRead.captured;
        expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
        const input = await openDialog();
        const dialog = screen.getByRole("dialog");
        await type(input, "Northwind");
        await click(within(dialog).getByRole("button", { name: "Create" }));
        expect(queryClient.isMutating()).toBe(1);
        const historyLength = window.history.length;
        const created = { name: /Northwind.*Owner/ };

        if (succeeds) {
          await act(async () => {
            fireEvent.keyDown(input, { key: "Escape" });
          });
          await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
          held.release();
          await screen.findByRole("link", created);
        } else {
          held.fail(new ConnectError("busy", Code.Unavailable));
          await within(dialog).findByRole("alert");
          expect(input.value).toBe("Northwind");
        }

        firstRead.release();
        await settle();
        await screen.findByText("Acme Robotics");
        if (succeeds) {
          expect(screen.getByRole("link", created)).toBeTruthy();
        } else {
          expect(screen.queryByRole("link", created)).toBeNull();
        }
        expect(calls(api, "ListBillingAccounts")).toHaveLength(
          succeeds ? 2 : 1,
        );
        expect(calls(api, "CreateBillingAccount")).toEqual([
          expect.objectContaining({ name: "Northwind" }),
        ]);
        expect(window.location.pathname).toBe("/billing");
        expect(window.history.length).toBe(historyLength);
      } finally {
        held.release();
        firstRead.release();
      }
    },
  );

  test.each([true, false])(
    "keeps the submitted name read-only until creation settles (success: %s)",
    async (succeeds) => {
      const api = createFakeApi();
      renderApp("/billing", { api });
      await screen.findByRole("link", { name: /Acme Robotics/ });
      const input = await openDialog();
      const dialog = screen.getByRole("dialog");
      const create = within(dialog).getByRole("button", {
        name: "Create",
      }) as HTMLButtonElement;
      const held = deferNextCall(api, "CreateBillingAccount");

      try {
        expect(input.readOnly).toBe(false);
        await type(input, "New account");
        await click(create);
        expect(calls(api, "CreateBillingAccount")).toEqual([
          expect.objectContaining({ name: "New account" }),
        ]);
        expect(create.disabled).toBe(true);
        expect(input.readOnly).toBe(true);
        expect(input.value).toBe("New account");

        if (succeeds) {
          held.release();
          expect(
            await screen.findByRole("heading", {
              name: "New account",
              level: 1,
            }),
          ).toBeTruthy();
          expect(screen.queryByRole("dialog")).toBeNull();
          return;
        }

        held.fail(new ConnectError("create failed", Code.Internal));
        await within(dialog).findByRole("alert");
        expect(input.readOnly).toBe(false);
        expect(input.value).toBe("New account");
        expect(create.disabled).toBe(false);
        expect(window.location.pathname).toBe("/billing");

        await type(input, "Updated name");
        await click(create);
        expect(
          await screen.findByRole("heading", {
            name: "Updated name",
            level: 1,
          }),
        ).toBeTruthy();
        expect(calls(api, "CreateBillingAccount")).toEqual([
          expect.objectContaining({ name: "New account" }),
          expect.objectContaining({ name: "Updated name" }),
        ]);
      } finally {
        held.release();
      }
    },
  );

  test.each([
    CreateResponseFault.NoAccount,
    CreateResponseFault.EmptyAccountId,
    CreateResponseFault.WhitespaceAccountId,
  ])(
    "refreshes the list and shows a notice when the create response has no usable account (%s)",
    async (fault) => {
      const api = createFakeApi();
      renderApp("/billing", { api });
      await screen.findByRole("link", { name: /Acme Robotics/ });
      const input = await openDialog();
      api.nextCreateResponseFault = fault;
      await type(input, "Northwind");
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Create",
        }),
      );
      await settle(60);

      // The dialog stays open with the notice; nothing navigates.
      const dialog = screen.getByRole("dialog");
      expect(within(dialog).getByText(/could not confirm/)).toBeTruthy();
      expect(window.location.pathname).toBe("/billing");
      // The list refresh ran in the background and no second create was sent.
      expect(calls(api, "ListBillingAccounts")).toHaveLength(2);
      expect(calls(api, "CreateBillingAccount")).toHaveLength(1);
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(
        await screen.findByRole("link", { name: /Northwind/ }),
      ).toBeTruthy();
    },
  );

  test("keeps the unconfirmed notice separate from the name field after a refreshed list", async () => {
    const api = createFakeApi();
    const firstRead = holdFirstBillingAccountRead(api);
    renderApp("/billing", { api });
    try {
      await firstRead.captured;
      expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
      const input = await openDialog();
      api.nextCreateResponseFault = CreateResponseFault.WhitespaceAccountId;
      await type(input, "After creation");
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Create",
        }),
      );

      const dialog = screen.getByRole("dialog");
      expect(within(dialog).getByRole("alert").textContent).toContain(
        "could not confirm",
      );
      expect(input.getAttribute("aria-invalid")).not.toBe("true");
      expect(
        await screen.findByRole("link", { name: /After creation/ }),
      ).toBeTruthy();

      firstRead.release();
      await settle(60);
      expect(screen.getByRole("link", { name: /After creation/ })).toBeTruthy();
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(within(dialog).getByRole("alert").textContent).toContain(
        "could not confirm",
      );
      expect(input.getAttribute("aria-invalid")).not.toBe("true");

      await type(input, "Another valid account");
      expect(input.value).toBe("Another valid account");
      expect(input.getAttribute("aria-invalid")).not.toBe("true");
      expect(within(dialog).getByRole("alert").textContent).toContain(
        "could not confirm",
      );
      expect(calls(api, "CreateBillingAccount")).toHaveLength(1);
    } finally {
      firstRead.release();
    }
  });

  test("shows no notice and does not navigate when an unusable response arrives for a departed opening", async () => {
    const api = createFakeApi();
    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const input = await openDialog();
    const held = deferNextCall(api, "CreateBillingAccount");
    api.nextCreateResponseFault = CreateResponseFault.NoAccount;
    try {
      await type(input, "Northwind");
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Create",
        }),
      );
      await act(async () => {
        fireEvent.keyDown(input, { key: "Escape" });
      });
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      held.release();
      await settle(60);
      expect(window.location.pathname).toBe("/billing");
      const reopened = await openDialog();
      expect(reopened.value).toBe("");
      expect(
        within(screen.getByRole("dialog")).queryByText(/could not confirm/),
      ).toBeNull();
    } finally {
      held.release();
    }
  });
});
