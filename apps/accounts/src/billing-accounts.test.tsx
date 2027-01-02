// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { formatTime } from "./format.ts";
import {
  ACCOUNT_PATH,
  BACKGROUND_FAILURE,
  BUSY,
  calls,
  changeRoleAndRefetch,
  click,
  openTab,
  refetchOnVisibilityChange,
  refocus,
  renderAccount,
  setMemberRole,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  deferNextCall,
  deferNextReply,
} from "./testing/form-submit-deferral.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  createFakeApi,
  OUTSIDER,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { renderApp, renderAppWithI18n, settle } from "./testing/render.tsx";

setupBillingTest();

describe("billing accounts", () => {
  test("lists the caller's billing accounts with the caller's role", async () => {
    renderApp("/billing");
    const link = await screen.findByRole("link", { name: /Acme Robotics/ });
    expect(link.textContent).toContain("Owner");
    expect(link.getAttribute("href")).toBe(ACCOUNT_PATH);
  });

  test("searches equivalent Unicode names and collapsed white space", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.name = "Café   Roasters";
    addBillingAccounts(api, 1);
    renderApp("/billing", { api });

    expect(await screen.findByRole("link", { name: /Café/ })).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Search billing accounts"), {
      target: { value: "  Cafe\u0301 Roasters  " },
    });

    expect(screen.getByRole("link", { name: /Café/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /Account 0001/ })).toBeNull();
  });

  test("an outsider sees the empty state", async () => {
    const api = createFakeApi();
    api.userId = OUTSIDER;
    renderApp("/billing", { api });
    expect(await screen.findByText("No billing accounts yet")).toBeTruthy();
  });

  test("clears the create dialog name error when the name becomes valid", async () => {
    const { api } = renderApp("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await click(screen.getByRole("button", { name: "Create billing account" }));
    const input = screen.getByRole("textbox", { name: "Name" });
    await click(screen.getByRole("button", { name: "Create" }));
    expect(screen.getByText("Enter a name.")).toBeTruthy();
    await type(input, "Northwind");
    expect(input.getAttribute("aria-invalid")).not.toBe("true");
    expect(screen.queryByText("Enter a name.")).toBeNull();
    expect(calls(api, "CreateBillingAccount")).toHaveLength(0);
  });

  test("creates a billing account: focuses the name, checks it and opens the new account", async () => {
    const { api } = renderApp("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await click(screen.getByRole("button", { name: "Create billing account" }));
    await settle(60);
    const input = screen.getByRole("textbox", { name: "Name" });
    expect(document.activeElement).toBe(input);
    await type(input, "   ");
    await click(screen.getByRole("button", { name: "Create" }));
    expect(screen.getByText("Enter a name.")).toBeTruthy();
    await type(input, "x".repeat(101));
    await click(screen.getByRole("button", { name: "Create" }));
    expect(screen.getByText("Use at most 100 characters.")).toBeTruthy();
    expect(calls(api, "CreateBillingAccount")).toHaveLength(0);
    await type(input, "  Northwind  ");
    await click(screen.getByRole("button", { name: "Create" }));
    await settle(60);
    expect(calls(api, "CreateBillingAccount")).toEqual([
      expect.objectContaining({ name: "Northwind" }),
    ]);
    expect(
      await screen.findByRole("heading", { name: "Northwind", level: 1 }),
    ).toBeTruthy();
  });

  test("the create dialog closes with Escape", async () => {
    renderApp("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await click(screen.getByRole("button", { name: "Create billing account" }));
    const dialog = await screen.findByRole("dialog");
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test("only the owner can delete; a failure shows in the dialog", async () => {
    const { api } = await renderAccount();
    await openTab("Settings");
    // The owner reads all three conditions before the confirmation opens.
    const requirements = screen.getByText(/You can delete the billing account/);
    expect(requirements.textContent).toContain("it owes less than 10 credits");
    expect(requirements.textContent).toContain("no organization is linked");
    expect(requirements.textContent).toContain(
      "no top-up payment is awaiting confirmation",
    );
    expect(requirements.textContent).toContain(
      "Deletion cancels the subscription at once, and the remaining credit is not refunded.",
    );
    await click(screen.getByRole("button", { name: "Delete billing account" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(document.activeElement?.textContent).toBe("Cancel");
    await click(
      within(dialog).getByRole("button", { name: "Delete billing account" }),
    );
    await settle(60);
    expect(within(dialog).getByRole("alert").textContent).toContain(
      "linked organizations",
    );
    api.accounts.get(ACCOUNT_ID)!.linked = [];
    await click(
      within(dialog).getByRole("button", { name: "Delete billing account" }),
    );
    await settle(60);
    expect(window.location.pathname).toBe("/billing");
    expect(await screen.findByText("No billing accounts yet")).toBeTruthy();
  });

  test("deletes an account that owes less than the debt limit", async () => {
    const { api } = await renderAccount();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [];
    account.balance = -13n;
    await openTab("Settings");
    await click(screen.getByRole("button", { name: "Delete billing account" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Delete billing account" }),
    );
    await settle(60);
    expect(window.location.pathname).toBe("/billing");
    expect(await screen.findByText("No billing accounts yet")).toBeTruthy();
    expect(account.deleted).toBe(true);
    expect(account.balance).toBe(-13n);
  });

  test("keeps an account that owes the debt limit or more", async () => {
    const { api } = await renderAccount();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [];
    account.balance = -10_000n;
    await openTab("Settings");
    await click(screen.getByRole("button", { name: "Delete billing account" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Delete billing account" }),
    );
    await settle(60);
    expect(within(dialog).getByRole("alert").textContent).toContain(
      "owes $0.01 or more",
    );
    expect(account.deleted).toBeFalsy();
  });

  test("an admin does not see the delete action", async () => {
    await renderAccount(ADMIN);
    await openTab("Settings");
    await screen.findByRole("heading", { name: "Automatic top-up" });
    expect(
      screen.queryByRole("button", { name: "Delete billing account" }),
    ).toBeNull();
  });

  test("renames the billing account", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const name = screen.getByRole("textbox", { name: "Billing account name" });
    await type(name, "Acme Labs");
    const form = name.closest("form")!;
    await click(within(form).getByRole("button", { name: "Save Name" }));
    await settle(60);
    expect(calls(api, "UpdateBillingAccount")).toEqual([
      expect.objectContaining({ name: "Acme Labs" }),
    ]);
  });

  /** Renames the account in the fake API, like another member would. */
  function renameElsewhere(api: ReturnType<typeof createFakeApi>, to: string) {
    api.accounts.get(ACCOUNT_ID)!.name = to;
  }

  /** The Billing account name field of the Settings tab. */
  function nameField() {
    return screen.getByRole("textbox", {
      name: "Billing account name",
    }) as HTMLInputElement;
  }

  function saveNameButton() {
    return within(nameField().closest("form")!).getByRole("button", {
      name: "Save Name",
    }) as HTMLButtonElement;
  }

  function accountNameBreadcrumb(name: string) {
    return screen.findByRole("link", { name });
  }

  test("an unedited name field and the header follow a refetched account name", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    expect(nameField().value).toBe("Acme Robotics");

    renameElsewhere(api, "Beta");
    await refocus();

    expect(await accountNameBreadcrumb("Beta")).toBeTruthy();
    expect(nameField().value).toBe("Beta");
    await click(
      within(nameField().closest("form")!).getByRole("button", {
        name: "Save Name",
      }),
    );
    await settle(60);
    expect(calls(api, "UpdateBillingAccount")).toEqual([
      expect.objectContaining({ name: "Beta" }),
    ]);
  });

  test("the read-only name field of a viewer follows a refetched account name", async () => {
    const { api } = await renderAccount(VIEWER);
    await openTab("Settings");
    expect(nameField().disabled).toBe(true);

    renameElsewhere(api, "Beta");
    await refocus();

    expect(nameField().value).toBe("Beta");
    expect(nameField().disabled).toBe(true);
  });

  test("a caller who becomes a viewer sees the saved name, and a returning editor gets the draft back", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await type(nameField(), "Unsaved draft");

    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.VIEWER);

    expect(screen.getByText("Your role: Viewer")).toBeTruthy();
    expect(nameField().disabled).toBe(true);
    expect(nameField().value).toBe("Acme Robotics");
    expect(
      within(nameField().closest("form")!).queryByRole("button", {
        name: "Save Name",
      }),
    ).toBeNull();

    // The read-only field still follows the saved name.
    renameElsewhere(api, "Beta");
    await refocus();
    expect(nameField().value).toBe("Beta");

    // The unsaved draft is kept, not discarded, while the role is missing.
    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.ADMIN);
    expect(nameField().disabled).toBe(false);
    expect(nameField().value).toBe("Unsaved draft");
    expect(calls(api, "UpdateBillingAccount")).toEqual([]);
  });

  test("a caller who becomes a viewer sees the saved alert threshold and automatic top-up", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const alert = await screen.findByRole("textbox", {
      name: "Alert threshold (credits)",
    });
    await type(alert, "42000");
    const topUp = screen.getByRole("switch", { name: "Automatic top-up" });
    await click(topUp);
    await type(
      screen.getByRole("textbox", { name: "Threshold (credits)" }),
      "20000",
    );
    await type(
      screen.getByRole("textbox", { name: "Top-up amount (credits)" }),
      "50000",
    );
    await type(
      screen.getByRole("textbox", { name: "Monthly cap (credits)" }),
      "500000",
    );

    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.VIEWER);

    const field = (name: string) =>
      screen.getByRole("textbox", { name }) as HTMLInputElement;
    expect(screen.getByText("Your role: Viewer")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Save / })).toBeNull();
    expect(field("Alert threshold (credits)").disabled).toBe(true);
    expect(field("Alert threshold (credits)").value).toBe("10000");
    expect(field("Threshold (credits)").disabled).toBe(true);
    expect(field("Threshold (credits)").value).toBe("");
    expect(field("Top-up amount (credits)").value).toBe("");
    expect(field("Monthly cap (credits)").value).toBe("");
    const readOnlySwitch = screen.getByRole("switch", {
      name: "Automatic top-up",
    });
    expect(readOnlySwitch.getAttribute("aria-checked")).toBe("false");
    expect((readOnlySwitch as HTMLButtonElement).disabled).toBe(true);

    // The drafts come back when the editor role returns.
    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.ADMIN);
    expect(field("Alert threshold (credits)").value).toBe("42000");
    expect(field("Threshold (credits)").value).toBe("20000");
    expect(field("Top-up amount (credits)").value).toBe("50000");
    expect(field("Monthly cap (credits)").value).toBe("500000");
    expect(
      screen
        .getByRole("switch", { name: "Automatic top-up" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(calls(api, "UpdateAlertSettings")).toEqual([]);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([]);
  });

  test("a refetch keeps an unsaved name edit and a later save sends it", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await type(nameField(), "Draft");

    renameElsewhere(api, "Beta");
    await refocus();

    expect(await accountNameBreadcrumb("Beta")).toBeTruthy();
    expect(nameField().value).toBe("Draft");
    await click(
      within(nameField().closest("form")!).getByRole("button", {
        name: "Save Name",
      }),
    );
    await settle(60);
    expect(calls(api, "UpdateBillingAccount")).toEqual([
      expect.objectContaining({ name: "Draft" }),
    ]);
  });

  for (const [draft, nextName] of [
    ["  Beta  ", "Beta"],
    ["Acme Robotics", "Acme Robotics"],
  ]) {
    test(`keeps the newer name draft "${draft}" through a successful save and refetch`, async () => {
      const { api } = await renderAccount(ADMIN);
      await openTab("Settings");
      const pending = deferNextCall(api, "UpdateBillingAccount");
      await type(nameField(), "  Alpha  ");
      await click(saveNameButton());
      expect(calls(api, "UpdateBillingAccount")).toEqual([
        expect.objectContaining({ name: "Alpha" }),
      ]);
      expect(saveNameButton().disabled).toBe(true);
      expect(nameField().disabled).toBe(false);
      await type(nameField(), draft);

      pending.release();
      await accountNameBreadcrumb("Alpha");
      expect(nameField().value).toBe(draft);
      await waitFor(() => expect(saveNameButton().disabled).toBe(false));
      await click(saveNameButton());
      await accountNameBreadcrumb(nextName);
      expect(calls(api, "UpdateBillingAccount")).toEqual([
        expect.objectContaining({ name: "Alpha" }),
        expect.objectContaining({ name: nextName }),
      ]);
    });
  }

  test("a failed name save keeps the latest edit for a retry", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const pending = deferNextCall(api, "UpdateBillingAccount");
    await type(nameField(), "Alpha");
    await click(saveNameButton());
    await type(nameField(), "  Gamma  ");
    pending.fail(BACKGROUND_FAILURE);
    await screen.findByText(BUSY);
    expect(nameField().value).toBe("  Gamma  ");

    await click(saveNameButton());
    await accountNameBreadcrumb("Gamma");
    expect(calls(api, "UpdateBillingAccount")).toEqual([
      expect.objectContaining({ name: "Alpha" }),
      expect.objectContaining({ name: "Gamma" }),
    ]);
    expect(nameField().value).toBe("Gamma");
  });

  test("shows the normalized saved name during and after a failed refetch", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const refetch = deferNextCall(api, "GetBillingAccount");
    await type(nameField(), "  Gamma  ");
    await click(saveNameButton());
    await waitFor(() => expect(nameField().value).toBe("Gamma"));
    expect(screen.getByRole("link", { name: "Acme Robotics" })).toBeTruthy();
    expect(saveNameButton().disabled).toBe(true);

    refetch.fail(BACKGROUND_FAILURE);
    await screen.findByText(BUSY);
    expect(nameField().value).toBe("Gamma");

    await click(screen.getByRole("button", { name: "Try again" }));
    await accountNameBreadcrumb("Gamma");
    renameElsewhere(api, "Beta");
    await refocus();
    expect(nameField().value).toBe("Beta");
  });

  test("a rename discards a pending account list response from before the save", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.name = "Original";
    addBillingAccounts(api, 1);
    const other = [...api.accounts.values()].at(-1)!;
    other.name = "Other";
    renderApp(`${ACCOUNT_PATH}/settings`, { api });
    await accountNameBreadcrumb("Original");
    await settle();

    const trigger = () =>
      screen.getByRole("button", { name: /, Switch billing account$/ });
    const heldList = deferNextReply<{
      billingAccounts: { name: string }[];
    }>(api, "ListBillingAccounts");
    await click(trigger());
    expect(
      (await heldList.captured).billingAccounts.map((b) => b.name),
    ).toEqual(["Original", "Other"]);
    await click(trigger());

    try {
      await type(nameField(), "New name");
      await click(saveNameButton());
      expect(await accountNameBreadcrumb("New name")).toBeTruthy();

      heldList.release();
      await settle(60);

      await click(trigger());
      expect(
        await screen.findByText("New name", {
          selector: '[role="menuitem"]',
        }),
      ).toBeTruthy();
      expect(
        screen.queryByText("Original", { selector: '[role="menuitem"]' }),
      ).toBeNull();

      await click(trigger());
      const nav = screen.getByRole("navigation", {
        name: "Accounts navigation",
      });
      await click(within(nav).getByRole("link", { name: "Billing accounts" }));
      expect(
        await screen.findByRole("link", { name: /New name/ }),
      ).toBeTruthy();
      expect(screen.queryByRole("link", { name: /Original/ })).toBeNull();
    } finally {
      heldList.release();
    }
  });

  test("waits for the post-save read even if a pre-save read returns first", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const preSaveRead = deferNextReply<{ billingAccount: { name: string } }>(
      api,
      "GetBillingAccount",
    );
    await refocus();
    expect(calls(api, "GetBillingAccount")).toHaveLength(2);
    // The held reply was built before the save, so it carries the old name.
    expect((await preSaveRead.captured).billingAccount.name).toBe(
      "Acme Robotics",
    );

    const postSaveRead = deferNextCall(api, "GetBillingAccount");
    try {
      await type(nameField(), "  Alpha  ");
      await click(saveNameButton());
      await waitFor(() =>
        expect(calls(api, "GetBillingAccount")).toHaveLength(3),
      );
      renameElsewhere(api, "Beta");
      preSaveRead.release();
      await settle();
      expect(nameField().value).toBe("Alpha");
      expect(saveNameButton().disabled).toBe(true);
      expect(screen.getByRole("link", { name: "Acme Robotics" })).toBeTruthy();

      postSaveRead.release();
      await accountNameBreadcrumb("Beta");
      expect(nameField().value).toBe("Beta");

      renameElsewhere(api, "Gamma");
      await refocus();
      await accountNameBreadcrumb("Gamma");
      expect(nameField().value).toBe("Gamma");
    } finally {
      preSaveRead.release();
      postSaveRead.release();
    }
  });
});

async function balanceText() {
  const region = await screen.findByRole("region", { name: "Balance" });
  return region.querySelector(".balance")?.textContent;
}

describe("overview", () => {
  test("shows the balance, the credit grants and their expiry", async () => {
    await renderAccount();
    expect(await balanceText()).toBe("12,345.678 credits");
    const grants = await screen.findByRole("list", { name: "Credit grants" });
    expect(grants.textContent).toContain("2,345.678 credits of 10,000 credits");
    expect(grants.textContent).toContain("Expires Nov 1, 2027");
    expect(grants.textContent).toContain("10,000 credits of 25,000 credits");
  });

  test("labels the first credit grant date as the date the credit was added", async () => {
    const api = createFakeApi();
    // A payment captured on Oct 1 can be processed on Oct 3. The grant keeps
    // the processing time as its creation time, so the label must not call
    // that date the purchase date.
    const [grant] = api.accounts.get(ACCOUNT_ID)!.grants;
    grant!.createTime = timestampFromDate(new Date("2026-10-03T00:00:00Z"));
    grant!.expireTime = timestampFromDate(new Date("2027-10-01T00:00:00Z"));
    await renderAccount(undefined, { api });
    const grants = await screen.findByRole("list", { name: "Credit grants" });
    const rows = within(grants).getAllByRole("listitem");
    expect(rows[0]!.textContent).toContain(
      `Credit added ${formatTime(grant!.createTime)} · Expires ${formatTime(grant!.expireTime)}`,
    );
    expect(grants.textContent).not.toContain("Bought");
  });

  test("shows a negative balance as debt", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.balance = -1_500_000n;
    await renderAccount(undefined, { api });
    expect(await balanceText()).toBe("-1,500 credits");
    expect(screen.getByText(/The balance is negative/)).toBeTruthy();
  });
});

describe("same-named billing accounts", () => {
  test("distinguishes same-named accounts in the Home preview and Billing accounts list", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 2);
    const twins = [...api.accounts.values()].filter(
      (account) => account.id !== ACCOUNT_ID,
    );
    const createdAt = Date.UTC(2026, 11, 28, 12);
    twins.forEach((account, index) => {
      account.name = "Atlas Team";
      account.createTime = timestampFromDate(
        new Date(createdAt + index * 1000),
      );
    });
    renderApp("/", { api });

    async function expectDistinguishableLinks(listName: string) {
      const rows = within(await screen.findByRole("list", { name: listName }));
      expect(rows.getAllByRole("link", { name: /Atlas Team/ })).toHaveLength(2);
      for (const { id } of twins) {
        const link = rows.getByRole("link", {
          name: new RegExp(`Atlas Team.*Account ID: ${id}`),
        });
        expect(within(link).getByText(`Account ID: ${id}`)).toBeTruthy();
        expect(link.getAttribute("href")).toBe(`/billing/${id}`);
      }
      const unique = rows.getByRole("link", { name: /Acme Robotics/ });
      expect(within(unique).queryByText(/Account ID:/)).toBeNull();
    }

    await expectDistinguishableLinks("Your billing accounts");
    const preview = within(
      screen.getByRole("region", { name: "Your billing accounts" }),
    );
    await click(preview.getByRole("link", { name: "Manage billing" }));
    await expectDistinguishableLinks("Billing accounts");
  });

  test("shows the ID of each in the list, also while a search hides one", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 2);
    const [twinId, twin] = [...api.accounts.entries()].at(-2)!;
    const [uniqueId] = [...api.accounts.entries()].at(-1)!;
    twin.name = api.accounts.get(ACCOUNT_ID)!.name;
    renderApp("/billing", { api });

    expect(await screen.findByText(`Account ID: ${ACCOUNT_ID}`)).toBeTruthy();
    expect(screen.getByText(`Account ID: ${twinId}`)).toBeTruthy();
    expect(screen.queryByText(`Account ID: ${uniqueId}`)).toBeNull();

    fireEvent.change(screen.getByLabelText("Search billing accounts"), {
      target: { value: "Acme" },
    });
    expect(screen.getByText(`Account ID: ${twinId}`)).toBeTruthy();
  });
});

describe("list semantics", () => {
  /**
   * WebKit drops the implicit list role of a `list-style: none` list, so each
   * populated list keeps an explicit `role="list"`. Check the attribute and
   * that the named list still exposes its items as list items.
   */
  function expectExplicitList(list: HTMLElement) {
    expect(list.tagName).toBe("UL");
    expect(list.getAttribute("role")).toBe("list");
    const items = within(list).getAllByRole("listitem");
    expect(items.length).toBeGreaterThan(0);
  }

  test("billing accounts", async () => {
    renderApp("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    expectExplicitList(screen.getByRole("list", { name: "Billing accounts" }));
  });

  test("credit grants", async () => {
    await renderAccount();
    expectExplicitList(
      await screen.findByRole("list", { name: "Credit grants" }),
    );
  });

  test("ledger entries", async () => {
    await renderAccount(VIEWER);
    await openTab("Usage");
    await screen.findByRole("table");
    expectExplicitList(screen.getByRole("list", { name: "Ledger entries" }));
  });

  test("invoices", async () => {
    await renderAccount(ADMIN);
    await openTab("Invoices");
    expectExplicitList(await screen.findByRole("list", { name: "Invoices" }));
  });

  test("members and pending invitations", async () => {
    await renderAccount();
    await openTab("Members");
    expectExplicitList(await screen.findByRole("list", { name: "Members" }));
    expectExplicitList(
      await screen.findByRole("list", { name: "Pending invitations" }),
    );
  });

  test("linked organizations", async () => {
    await renderAccount(VIEWER);
    await openTab("Organizations");
    expectExplicitList(
      await screen.findByRole("list", { name: "Linked organizations" }),
    );
  });

  test.each([
    { language: "en", name: "Linked organizations" },
    { language: "ko", name: "연결된 조직" },
  ])(
    "linked organizations preview on Overview ($language)",
    async ({ language, name }) => {
      window.localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang: language, generation: 1 }),
      );
      const api = createFakeApi();
      api.accountPreferences.language = language;
      await renderAppWithI18n(ACCOUNT_PATH, { api });
      expectExplicitList(await screen.findByRole("list", { name }));
    },
  );
});

describe("billing confirmations after a role refresh", () => {
  test.each([
    {
      tab: "Overview",
      launch: "Cancel subscription",
      rpc: "CancelSubscription",
    },
    { tab: "Members", launch: /^Remove /, rpc: "RemoveMember" },
  ])(
    "dismisses $rpc on demotion and requires a new opening after restoration",
    async ({ tab, launch, rpc }) => {
      const { api } = await renderAccount(ADMIN);
      await openTab(tab);
      await click((await screen.findAllByRole("button", { name: launch }))[0]);
      await screen.findByRole("alertdialog");

      await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.VIEWER);

      expect(screen.getByText("Your role: Viewer")).toBeTruthy();
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.queryByRole("button", { name: launch })).toBeNull();
      expect(calls(api, rpc)).toEqual([]);

      await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.ADMIN);

      expect(screen.getByText("Your role: Admin")).toBeTruthy();
      expect(screen.queryByRole("alertdialog")).toBeNull();
      await click((await screen.findAllByRole("button", { name: launch }))[0]);
      const dialog = await screen.findByRole("alertdialog");
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(calls(api, rpc)).toEqual([]);
    },
  );

  test("dismisses an ownership transfer when the caller becomes an admin", async () => {
    const { api } = await renderAccount(OWNER);
    await openTab("Members");
    await click(
      (await screen.findAllByRole("button", { name: /^Make owner / })).at(-1)!,
    );
    await screen.findByRole("alertdialog", {
      name: "Make Vera Viewer the owner?",
    });

    setMemberRole(api, ADMIN, BillingAccountRole.OWNER);
    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.ADMIN);

    expect(screen.getByText("Your role: Admin")).toBeTruthy();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.queryByRole("button", { name: /^Make owner / })).toBeNull();
    expect(calls(api, "TransferOwnership")).toEqual([]);

    setMemberRole(api, ADMIN, BillingAccountRole.ADMIN);
    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.OWNER);
    expect(
      screen.getAllByRole("button", { name: /^Make owner / }),
    ).toHaveLength(2);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test("dismisses removal when the selected member becomes the owner", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Members");
    await click(await screen.findByRole("button", { name: /^Remove / }));
    await screen.findByRole("alertdialog", { name: "Remove Vera Viewer?" });

    setMemberRole(api, OWNER, BillingAccountRole.ADMIN);
    await changeRoleAndRefetch(api, VIEWER, BillingAccountRole.OWNER);

    expect(screen.getByText("Your role: Admin")).toBeTruthy();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(calls(api, "RemoveMember")).toEqual([]);
  });

  test("keeps cancellation open across a transient error and a role change that still permits it", async () => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 10, 24, 12) });
    const { api } = await renderAccount(OWNER);
    await click(
      await screen.findByRole("button", { name: "Cancel subscription" }),
    );
    await screen.findByRole("alertdialog");

    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("down", Code.Unavailable),
    );
    await refetchOnVisibilityChange();

    expect(screen.getByText("Your role: Owner")).toBeTruthy();
    expect(screen.getByText(/Delino Accounts is not available/)).toBeTruthy();
    expect(screen.getByRole("alertdialog")).toBeTruthy();

    setMemberRole(api, ADMIN, BillingAccountRole.OWNER);
    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.ADMIN);

    expect(screen.getByText("Your role: Admin")).toBeTruthy();
    await click(
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: "Cancel subscription",
      }),
    );
    expect(calls(api, "CancelSubscription")).toEqual([
      expect.objectContaining({ billingAccountId: ACCOUNT_ID }),
    ]);
    expect(await screen.findByText(/Ends on Dec 1, 2026/)).toBeTruthy();
  });
});
