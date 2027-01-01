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
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  addInvoices,
  createFakeApi,
  OWNER,
  type FakeApi,
} from "./testing/fake-api.ts";
import { calls, openTab, pageTokens } from "./testing/billing-harness.ts";
import {
  createDeferralRegistry,
  type FormSubmitDeferral,
} from "./testing/form-submit-deferral.ts";
import { HEAVY_LIST_WAIT_MS, listRows } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

const SHOW_OLDER = "Show older invoices";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

const deferrals = createDeferralRegistry();

afterEach(() => {
  cleanup();
  deferrals.releaseAll();
});

async function uiClick(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(30);
}

function moreButton() {
  return screen.queryByText(SHOW_OLDER, {
    selector: "button",
  }) as HTMLButtonElement | null;
}

/**
 * An owner starts a top-up on the active first account and dismisses the
 * dialog while its request is held. The user switches to a second account
 * where they are an admin and starts its older invoice continuation, then
 * the first account's top-up settles.
 */
async function settleTopUpWhileSecondAccountReadsOlderInvoices(
  settleTopUp: (api: FakeApi, held: FormSubmitDeferral) => Promise<void>,
) {
  const api = createFakeApi();
  addBillingAccounts(api, 1);
  const second = [...api.accounts.values()].at(-1)!;
  second.members[0]!.role = BillingAccountRole.ADMIN;
  addInvoices(second, 201 - second.invoices.length);
  api.userId = OWNER;

  renderApp(`/billing/${ACCOUNT_ID}`, { api });
  const open = await screen.findByRole("button", { name: "Top up" });
  await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
  await uiClick(open);
  const dialog = screen.getByRole("dialog");
  const held = deferrals.deferNextCall(api, "CreateTopUp");
  await uiClick(within(dialog).getByRole("button", { name: "Top up" }));
  expect(calls(api, "CreateTopUp")).toHaveLength(1);

  await act(async () => {
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
  });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  await uiClick(
    screen.getByRole("button", { name: /, Switch billing account$/ }),
  );
  await uiClick(
    await screen.findByText(second.name, { selector: '[role="menuitem"]' }),
  );
  await waitFor(() =>
    expect(window.location.pathname).toBe(`/billing/${second.id}`),
  );
  await screen.findByRole("heading", { name: second.name, level: 1 });
  await settle();

  await openTab("Invoices");
  await waitFor(() => expect(listRows("Invoices")).toHaveLength(200), {
    timeout: HEAVY_LIST_WAIT_MS,
  });
  await waitFor(() => expect(moreButton()).not.toBeNull());
  expect(moreButton()!.disabled).toBe(false);

  let releasePage!: () => void;
  const pageGate = new Promise<void>((resolve) => {
    releasePage = resolve;
  });
  api.gates.set("ListInvoices", pageGate);
  await uiClick(moreButton()!);
  await waitFor(() =>
    expect(pageTokens(api, "ListInvoices")).toEqual([
      "",
      expect.stringMatching(/./),
    ]),
  );

  await settleTopUp(api, held);
  await act(async () => {
    releasePage();
  });
  await waitFor(() => expect(listRows("Invoices")).toHaveLength(201), {
    timeout: HEAVY_LIST_WAIT_MS,
  });
  return { api, second };
}

describe("a delayed top-up on another account", () => {
  test("keeps the active invoice continuation of the second account", async () => {
    const { api, second } =
      await settleTopUpWhileSecondAccountReadsOlderInvoices(
        async (_api, held) => {
          await act(async () => {
            held.release();
          });
          await settle(60);
        },
      );

    expect(pageTokens(api, "ListInvoices")).toEqual([
      "",
      expect.stringMatching(/./),
    ]);
    expect(
      calls(api, "ListInvoices").every(
        (call) => call.billingAccountId === second.id,
      ),
    ).toBe(true);
    const rows = listRows("Invoices");
    expect(new Set(rows.map((row) => row.textContent)).size).toBe(201);
    expect(moreButton()).toBeNull();
  });

  test("keeps the invoice continuation after a definitive rejection", async () => {
    const { api } = await settleTopUpWhileSecondAccountReadsOlderInvoices(
      async (_api, held) => {
        await act(async () => {
          held.fail(
            new ConnectError("No payment method", Code.FailedPrecondition),
          );
        });
        await settle(60);
      },
    );

    expect(pageTokens(api, "ListInvoices")).toEqual([
      "",
      expect.stringMatching(/./),
    ]);
    const rows = listRows("Invoices");
    expect(new Set(rows.map((row) => row.textContent)).size).toBe(201);
    expect(moreButton()).toBeNull();
  });
});
