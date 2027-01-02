// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createQueryClient } from "./api.ts";
import {
  ACCOUNT_PATH,
  BACKGROUND_FAILURE,
  BUSY,
  calls,
  click,
  holdAcceptance,
  openTab,
  pageTokens,
  refocus,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  addInvitations,
  addInvoices,
  addLedgerEntries,
  addLinkedOrganizations,
  addMembers,
  addUsageRows,
  createFakeApi,
  numbered,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { listItems } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

setupBillingTest();

/**
 * The test timeout of the tests that render a 200-row list with a select
 * control in every row and open a dialog over it. The dialog re-renders every
 * row; the tests take about 2 s on an idle machine and 5 s on a loaded CI
 * runner, which is the default timeout. The bound is explicit so that CI load
 * cannot flake them; a hang still fails after this time.
 */
const HEAVY_LIST_TEST_TIMEOUT_MS = 20_000;

/** The titles of the rows of a list, in order. */
function rowTitles(list: HTMLElement) {
  return listItems(list).map(
    (row) => row.querySelector(".list-title")?.textContent ?? "",
  );
}

const nonemptyPageToken = expect.stringMatching(/./);

describe("paged lists", () => {
  describe("billing accounts", () => {
    test("reads every page in server order", async () => {
      const api = createFakeApi();
      addBillingAccounts(api, 200);
      renderApp("/billing", { api });
      const list = await screen.findByRole("list", {
        name: "Billing accounts",
      });
      await settle(100);
      expect(rowTitles(list)).toEqual([
        "Acme Robotics",
        ...Array.from(
          { length: 200 },
          (_, index) => `Account ${numbered(index + 1)}`,
        ),
      ]);
      expect(pageTokens(api, "ListBillingAccounts")).toEqual([
        "",
        nonemptyPageToken,
      ]);
      expect(calls(api, "ListBillingAccounts")[1]).toMatchObject({
        pageSize: 200,
      });
    });

    test("an exact page and an empty token make no continuation request", async () => {
      const api = createFakeApi();
      addBillingAccounts(api, 199);
      renderApp("/billing", { api });
      const list = await screen.findByRole("list", {
        name: "Billing accounts",
      });
      await settle(100);
      expect(rowTitles(list)).toHaveLength(200);
      expect(pageTokens(api, "ListBillingAccounts")).toEqual([""]);
    });
  });

  describe("members", () => {
    test(
      "reads every page in server order with the controls of the last member",
      async () => {
        const api = createFakeApi();
        addMembers(api.accounts.get(ACCOUNT_ID)!, 198);
        await renderAccount(undefined, { api });
        await openTab("Members");
        const list = await screen.findByRole("list", { name: "Members" });
        await settle(100);
        expect(rowTitles(list)).toEqual([
          "Adam Admin",
          "Olivia Owner (you)",
          "Vera Viewer",
          ...Array.from(
            { length: 198 },
            (_, index) => `Member ${numbered(index + 1)}`,
          ),
        ]);
        expect(calls(api, "ListMembers")).toEqual([
          expect.objectContaining({
            billingAccountId: ACCOUNT_ID,
            pageToken: "",
          }),
          expect.objectContaining({
            billingAccountId: ACCOUNT_ID,
            pageToken: nonemptyPageToken,
          }),
        ]);
        const last = listItems(list)[200]!;
        expect(
          within(last).getByRole("button", { name: /^Make owner / }),
        ).toBeTruthy();
        expect(
          within(last).getByRole("combobox", {
            name: `Role of Member ${numbered(198)}`,
          }),
        ).toBeTruthy();
        await click(within(last).getByRole("button", { name: /^Remove / }));
        const dialog = await screen.findByRole("alertdialog");
        await click(
          within(dialog).getByRole("button", { name: "Remove member" }),
        );
        await settle(100);
        expect(calls(api, "RemoveMember")).toEqual([
          expect.objectContaining({
            billingAccountId: ACCOUNT_ID,
            userId: `user-${numbered(198)}`,
          }),
        ]);
      },
      HEAVY_LIST_TEST_TIMEOUT_MS,
    );

    test("a failed continuation retries without duplicates and a viewer stays read-only", async () => {
      const api = createFakeApi();
      addMembers(api.accounts.get(ACCOUNT_ID)!, 198);
      api.failContinuation.set(
        "ListMembers",
        new ConnectError("temporarily unavailable", Code.Unavailable),
      );
      await renderAccount(VIEWER, { api });
      await openTab("Members");
      const list = await screen.findByRole("list", { name: "Members" });
      await settle(100);
      expect(rowTitles(list)).toHaveLength(200);
      const requestsBeforeRetry = pageTokens(api, "ListMembers");
      // The first page holds 200 rows, so the continuation starts after row 200.
      expect(requestsBeforeRetry).toEqual(["", nonemptyPageToken]);
      const continuation = requestsBeforeRetry[1]!;
      await click(screen.getByRole("button", { name: "Try again" }));
      await settle(100);
      const titles = rowTitles(
        await screen.findByRole("list", { name: "Members" }),
      );
      expect(titles).toHaveLength(201);
      expect(new Set(titles).size).toBe(201);
      expect(pageTokens(api, "ListMembers")).toEqual([
        "",
        continuation,
        continuation,
      ]);
      const members = screen.getByRole("list", { name: "Members" });
      expect(within(members).queryByRole("button")).toBeNull();
      expect(within(members).queryByRole("combobox")).toBeNull();
    });
  });

  describe("organizations", () => {
    test("reads every page in server order, including the last row", async () => {
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      addLinkedOrganizations(account, 200);
      // The names of org-0002 and org-0003 differ from their link order.
      account.linked[2]!.organizationName = "Org 0003";
      account.linked[3]!.organizationName = "Org 0002";
      await renderAccount(undefined, { api });
      await openTab("Organizations");
      const list = await screen.findByRole("list", {
        name: "Linked organizations",
      });
      await settle(100);
      expect(rowTitles(list)).toEqual([
        "Acme sandboxes",
        "Org 0001",
        "Org 0003",
        "Org 0002",
        ...Array.from(
          { length: 197 },
          (_, index) => `Org ${numbered(index + 4)}`,
        ),
      ]);
      const last = listItems(list)[200]!;
      expect(last.textContent).toContain("OwnSand");
      expect(last.textContent).toContain("Active");
      expect(
        calls(api, "ListLinkedOrganizations").filter(
          (req) => req.pageSize === 200,
        ),
      ).toEqual([
        expect.objectContaining({
          billingAccountId: ACCOUNT_ID,
          pageToken: "",
        }),
        expect.objectContaining({
          billingAccountId: ACCOUNT_ID,
          pageToken: nonemptyPageToken,
        }),
      ]);
    });

    test("switching to another billing account shows only its organizations", async () => {
      const api = createFakeApi();
      const first = api.accounts.get(ACCOUNT_ID)!;
      addLinkedOrganizations(first, 200, "Alpha");
      addBillingAccounts(api, 1);
      const [secondId, second] = [...api.accounts].find(
        ([, account]) => account.name === `Account ${numbered(1)}`,
      )!;
      addLinkedOrganizations(second, 2, "Beta");
      await renderAccount(undefined, { api });
      await openTab("Organizations");
      const list = await screen.findByRole("list", {
        name: "Linked organizations",
      });
      await settle(100);
      expect(rowTitles(list)).toHaveLength(201);
      await act(async () => {
        window.history.pushState(null, "", `/billing/${secondId}`);
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
      await screen.findByRole("heading", {
        name: `Account ${numbered(1)}`,
        level: 1,
      });
      await openTab("Organizations");
      await settle(100);
      const titles = rowTitles(
        await screen.findByRole("list", { name: "Linked organizations" }),
      );
      expect(titles).toEqual([`Beta ${numbered(1)}`, `Beta ${numbered(2)}`]);
      expect(calls(api, "ListLinkedOrganizations").at(-1)).toMatchObject({
        billingAccountId: secondId,
        pageToken: "",
      });
    });
  });

  describe("invitations", () => {
    test("reads every page with a Revoke action for the last invitation", async () => {
      const api = createFakeApi();
      addInvitations(api.accounts.get(ACCOUNT_ID)!, 200);
      await renderAccount(undefined, { api });
      await openTab("Members");
      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      await settle(100);
      expect(rowTitles(list)).toEqual([
        ...Array.from(
          { length: 200 },
          (_, index) => `invitee-${numbered(200 - index)}@example.com`,
        ),
        "pending@example.com",
      ]);
      expect(
        within(list).getAllByRole("button", { name: /^Revoke / }),
      ).toHaveLength(201);
      expect(calls(api, "ListInvitations")).toEqual([
        expect.objectContaining({
          billingAccountId: ACCOUNT_ID,
          pageToken: "",
        }),
        expect.objectContaining({
          billingAccountId: ACCOUNT_ID,
          pageToken: nonemptyPageToken,
        }),
      ]);
      const last = listItems(list)[200]!;
      await click(
        within(last).getByRole("button", {
          name: "Revoke pending@example.com",
        }),
      );
      await settle(100);
      expect(calls(api, "RevokeInvitation")).toEqual([
        expect.objectContaining({
          billingAccountId: ACCOUNT_ID,
          invitationId: "0193a1b2-0000-7000-8000-0000000000a1",
        }),
      ]);
    });
  });
});

describe("failed background refetches", () => {
  test("a failed refetch of the account keeps the page, the tab and the typed input", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const amount = await screen.findByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    await type(amount, "75000");
    api.failNext.set("GetBillingAccount", BACKGROUND_FAILURE);
    await refocus();
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Settings", level: 1 }),
    ).toBeTruthy();
    expect(
      within(screen.getByRole("navigation", { name: "Accounts navigation" }))
        .getByRole("link", { name: "Settings" })
        .getAttribute("aria-current"),
    ).toBe("page");
    expect(
      (
        screen.getByRole("textbox", {
          name: "Top-up amount (credits)",
        }) as HTMLInputElement
      ).value,
    ).toBe("75000");

    // Try again reads the account again and clears the notice.
    const before = calls(api, "GetBillingAccount").length;
    await click(screen.getByRole("button", { name: "Try again" }));
    await settle(60);
    expect(calls(api, "GetBillingAccount").length).toBe(before + 1);
    expect(screen.queryByText(BUSY)).toBeNull();
    expect(
      (
        screen.getByRole("textbox", {
          name: "Top-up amount (credits)",
        }) as HTMLInputElement
      ).value,
    ).toBe("75000");
  });

  test("a failed refetch of the account keeps an open dialog and its input", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Members");
    await click(await screen.findByRole("button", { name: "Invite by email" }));
    await settle(60);
    await type(
      screen.getByRole("textbox", { name: "Email" }),
      "new@example.com",
    );
    api.failNext.set("GetBillingAccount", BACKGROUND_FAILURE);
    await refocus();
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(
      (screen.getByRole("textbox", { name: "Email" }) as HTMLInputElement)
        .value,
    ).toBe("new@example.com");
  });

  for (const code of [Code.NotFound, Code.PermissionDenied]) {
    test(`a ${Code[code]} refetch of the account replaces the page`, async () => {
      const { api } = await renderAccount(ADMIN);
      api.failNext.set(
        "GetBillingAccount",
        new ConnectError("the account is gone", code),
      );
      await refocus();
      expect(
        screen.getByText(
          code === Code.NotFound
            ? "This item was not found, or you no longer have access to it."
            : "the account is gone",
        ),
      ).toBeTruthy();
      expect(
        screen
          .getByRole("link", { name: "Go to your billing accounts" })
          .getAttribute("href"),
      ).toBe("/billing");
      expect(
        within(
          screen.getByRole("navigation", { name: "Accounts navigation" }),
        ).queryByRole("link", { name: "Settings" }),
      ).toBeNull();
    });
  }

  test("a failed first load shows only the notice", async () => {
    const api = createFakeApi();
    api.failNext.set("GetBillingAccount", BACKGROUND_FAILURE);
    renderApp(ACCOUNT_PATH, { api });
    expect(await screen.findByText(BUSY)).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Acme Robotics" })).toBeNull();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });

  test("a failed refetch of the billing accounts keeps the list", async () => {
    const api = createFakeApi();
    renderApp("/billing", { api });
    const list = await screen.findByRole("list", { name: "Billing accounts" });
    await settle();
    api.failNext.set("ListBillingAccounts", BACKGROUND_FAILURE);
    await refocus();
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(rowTitles(list)).toEqual(["Acme Robotics"]);
    expect(
      rowTitles(screen.getByRole("list", { name: "Billing accounts" })),
    ).toEqual(["Acme Robotics"]);
    await click(screen.getByRole("button", { name: "Try again" }));
    await settle(60);
    expect(screen.queryByText(BUSY)).toBeNull();
    expect(
      rowTitles(screen.getByRole("list", { name: "Billing accounts" })),
    ).toEqual(["Acme Robotics"]);
  });

  test("a failed refetch of a list with more than one page keeps every item", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 200);
    renderApp("/billing", { api });
    const list = await screen.findByRole("list", { name: "Billing accounts" });
    await settle(100);
    expect(rowTitles(list)).toHaveLength(201);
    api.failNext.set("ListBillingAccounts", BACKGROUND_FAILURE);
    await refocus();
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(
      rowTitles(screen.getByRole("list", { name: "Billing accounts" })),
    ).toHaveLength(201);
  });

  test("a failed refetch of the members keeps the members", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    const list = await screen.findByRole("list", { name: "Members" });
    await settle();
    const names = rowTitles(list);
    expect(names.length).toBeGreaterThan(0);
    api.failNext.set("ListMembers", BACKGROUND_FAILURE);
    await refocus();
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(rowTitles(screen.getByRole("list", { name: "Members" }))).toEqual(
      names,
    );
    await click(screen.getByRole("button", { name: "Try again" }));
    await settle(60);
    expect(screen.queryByText(BUSY)).toBeNull();
    expect(rowTitles(screen.getByRole("list", { name: "Members" }))).toEqual(
      names,
    );
  });

  test("a failed refetch of the balance keeps the balance", async () => {
    const { api } = await renderAccount();
    const balanceBefore = document.querySelector(".balance")?.textContent;
    expect(balanceBefore).toBeTruthy();
    api.failNext.set("GetBalance", BACKGROUND_FAILURE);
    await refocus();
    expect(screen.getAllByText(BUSY).length).toBeGreaterThan(0);
    expect(document.querySelector(".balance")?.textContent).toBe(balanceBefore);
  });

  test("a mutation whose follow-up refetch fails keeps the page and its state", async () => {
    const { api } = await renderAccount(OWNER);
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    await settle();
    // The role change succeeds; the account refetch that follows it fails.
    api.failNext.set("GetBillingAccount", BACKGROUND_FAILURE);
    const role = screen.getByRole("combobox", { name: "Role of Vera Viewer" });
    await click(role);
    await click(await screen.findByRole("option", { name: "Admin" }));
    await settle(100);
    expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Members", level: 1 }),
    ).toBeTruthy();
    expect(
      within(screen.getByRole("navigation", { name: "Accounts navigation" }))
        .getByRole("link", { name: "Members" })
        .getAttribute("aria-current"),
    ).toBe("page");
  });
});

describe("continuation of the billing history lists", () => {
  const usageSummary = {
    name: "usage summary",
    method: "ListUsageSummary",
    tab: "Usage",
    list: undefined,
    more: "Show more usage",
    total: 201,
    firstPage: 200,
    seed: (account: ReturnType<typeof accountOf>) =>
      addUsageRows(account, 201 - account.usage.length),
    shrink: (account: ReturnType<typeof accountOf>) => {
      account.usage.length = 10;
    },
  };

  /**
   * The three lists that read on with a button. `seed` gives the account more
   * rows than one page, so that the button shows after the first page; `rows`
   * and `shrink` read and cut the rows of the fake account.
   */
  const lists = [
    {
      name: "invoices",
      method: "ListInvoices",
      tab: "Invoices",
      list: "Invoices",
      more: "Show older invoices",
      // The page size is 200.
      total: 201,
      firstPage: 200,
      seed: (account: ReturnType<typeof accountOf>) =>
        addInvoices(account, 201 - account.invoices.length),
      shrink: (account: ReturnType<typeof accountOf>) => {
        account.invoices.length = 10;
      },
    },
    {
      name: "ledger",
      method: "ListLedgerEntries",
      tab: "Usage",
      list: "Ledger entries",
      more: "Show older entries",
      // The page size is 50.
      total: 61,
      firstPage: 50,
      seed: (account: ReturnType<typeof accountOf>) =>
        addLedgerEntries(account, 61 - account.ledger.length),
      shrink: (account: ReturnType<typeof accountOf>) => {
        account.ledger.length = 10;
      },
    },
    usageSummary,
  ];

  function accountOf(api: ReturnType<typeof createFakeApi>) {
    return api.accounts.get(ACCOUNT_ID)!;
  }

  /** The rendered rows of the list: list items, or usage table rows. */
  function rowCount(list: string | undefined) {
    return list === undefined
      ? within(screen.getByRole("table")).getAllByRole("row").length - 1
      : within(screen.getByRole("list", { name: list })).getAllByRole(
          "listitem",
        ).length;
  }

  /** Opens the list with its first page loaded. */
  async function openList(entry: (typeof lists)[number]) {
    const api = createFakeApi();
    entry.seed(accountOf(api));
    await renderAccount(OWNER, { api });
    await openTab(entry.tab);
    await waitFor(() => expect(readOnBlocked(moreButton(entry))).toBe(false));
    expect(rowCount(entry.list)).toBe(entry.firstPage);
    expect(pageTokens(api, entry.method)).toEqual([""]);
    return api;
  }

  const moreButton = (entry: (typeof lists)[number]) =>
    screen.getByRole("button", { name: entry.more }) as HTMLButtonElement;

  /** Whether the pagination button of a list is held back. */
  const readOnBlocked = (button: HTMLButtonElement) =>
    button.disabled || button.getAttribute("aria-disabled") === "true";

  async function holdUsageContinuation(api: ReturnType<typeof createFakeApi>) {
    const { method, more, list } = usageSummary;
    await openTab("Usage");
    const button = await screen.findByRole("button", { name: more });
    expect(rowCount(list)).toBe(200);
    const continuation = holdAcceptance();
    api.gates.set(method, continuation.promise);
    await click(button);
    await waitFor(() =>
      expect(pageTokens(api, method)).toEqual(["", nonemptyPageToken]),
    );
    api.gates.delete(method);
    return continuation.resolve;
  }

  for (const { linkFirst, changeCursor } of [
    { linkFirst: true, changeCursor: false },
    { linkFirst: true, changeCursor: true },
    { linkFirst: false, changeCursor: true },
  ]) {
    test(`keeps both usage pages when ${linkFirst ? "linking" : "page two"} finishes first and the cursor ${changeCursor ? "changes" : "stays the same"}`, async () => {
      const api = createFakeApi();
      const account = accountOf(api);
      account.linked = [];
      account.usage = [];
      addUsageRows(account, 201);
      const link = deferNextCall(api, "SetProductBilling");
      const { method, more, list } = usageSummary;
      try {
        await renderAccount(OWNER, { api });
        await openTab("Organizations");
        await type(
          await screen.findByRole("textbox", { name: "Organization slug" }),
          "studio",
        );
        await click(screen.getByRole("button", { name: "Link services" }));
        await waitFor(() =>
          expect(calls(api, "SetProductBilling")).toHaveLength(1),
        );
        const releasePage = await holdUsageContinuation(api);
        if (!linkFirst) {
          await act(async () => releasePage());
          await screen.findByText("usage-org-0201");
        }
        // Moving the last row to the front puts row 200 beyond the new cursor.
        if (changeCursor)
          account.usage.at(-1)!.organizationId = "usage-org-0000";
        await act(async () => link.release());
        await waitFor(() => expect(pageTokens(api, method)[2]).toBe(""));
        if (linkFirst) await act(async () => releasePage());
        await waitFor(() =>
          expect(pageTokens(api, method)).toEqual([
            "",
            nonemptyPageToken,
            "",
            nonemptyPageToken,
          ]),
        );
        const tokens = pageTokens(api, method);
        expect(tokens[3] === tokens[1]).toBe(!changeCursor);
        if (changeCursor) await screen.findByText("usage-org-0000");
        await screen.findByText(
          changeCursor ? "usage-org-0200" : "usage-org-0201",
        );
        expect(rowCount(list)).toBe(201);
        expect(screen.queryByRole("button", { name: more })).toBeNull();
      } finally {
        link.release();
      }
    });
  }

  test("resumes a pending usage page only after a failed refresh succeeds on retry", async () => {
    const api = createFakeApi();
    const { method, list } = usageSummary;
    const account = accountOf(api);
    addUsageRows(account, 401 - account.usage.length);
    const { queryClient } = await renderAccount(OWNER, { api });
    const releasePage = await holdUsageContinuation(api);
    api.failNext.set(method, BACKGROUND_FAILURE);
    await act(async () => {
      await queryClient.invalidateQueries();
      releasePage();
    });
    await screen.findByText(BUSY);
    expect(readOnBlocked(moreButton(usageSummary))).toBe(true);
    expect(pageTokens(api, method)).toEqual(["", nonemptyPageToken, ""]);

    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(rowCount(list)).toBe(400));
    expect(readOnBlocked(moreButton(usageSummary))).toBe(false);
    expect(pageTokens(api, method)).toEqual([
      "",
      nonemptyPageToken,
      "",
      "",
      nonemptyPageToken,
    ]);
  });

  describe("usage summary totals", () => {
    const entry = usageSummary;
    const usageTotal = () => screen.getByLabelText("Usage total").textContent;

    async function openUsageWithTwoPages() {
      const api = createFakeApi();
      const account = accountOf(api);
      account.usage.length = 0;
      addUsageRows(account, 201, 1_000_000n);
      await renderAccount(OWNER, { api });
      await openTab("Usage");
      await waitFor(() => expect(readOnBlocked(moreButton(entry))).toBe(false));
      expect(rowCount(entry.list)).toBe(200);
      expect(usageTotal()).toBe("201,000 credits");
      expect(pageTokens(api, entry.method)).toEqual([""]);
      return { account, api };
    }

    test("updates the full-month total when the final row costs more", async () => {
      const { account, api } = await openUsageWithTwoPages();
      account.usage.at(-1)!.amountUsdMicros = 3_000_000n;

      await click(moreButton(entry));

      await waitFor(() => expect(usageTotal()).toBe("203,000 credits"));
      expect(rowCount(entry.list)).toBe(201);
      expect(
        screen.getByText("usage-org-0201").closest("tr")?.textContent,
      ).toContain("3,000 credits");
      expect(pageTokens(api, entry.method)).toEqual(["", nonemptyPageToken]);
    });

    test("keeps the latest monthly total and the loaded rows when a refresh fails on page two", async () => {
      const now = Date.parse("2026-12-15T12:00:00Z");
      rs.useFakeTimers({ now, toFake: ["Date"] });
      const api = createFakeApi();
      const account = accountOf(api);
      account.ledger = [];
      account.linked = [];
      account.usage = [];
      addUsageRows(account, 2, 1_000n);
      // Serve one row per page so the first row determines the cursor.
      const unary = api.transport.unary.bind(api.transport);
      api.transport.unary = (
        method,
        signal,
        timeout,
        headers,
        input,
        context,
      ) =>
        unary(
          method,
          signal,
          timeout,
          headers,
          method.name === entry.method ? { ...input, pageSize: 1 } : input,
          context,
        );
      await renderAccount(OWNER, { api, queryClient: createQueryClient() });
      await openTab(entry.tab);
      await click(await screen.findByRole("button", { name: entry.more }));
      await screen.findByText("usage-org-0002");
      expect(usageTotal()).toBe("2 credits");

      account.usage[0]!.organizationId = "usage-org-0000";
      account.usage[0]!.amountUsdMicros = 4_000n;
      api.failContinuation.set(
        entry.method,
        new ConnectError("failed", Code.Internal),
      );
      rs.setSystemTime(now + 12_000);
      await refocus();

      const retry = await screen.findByRole("button", { name: "Try again" });
      const tokens = pageTokens(api, entry.method);
      expect(tokens).toEqual(["", nonemptyPageToken, "", nonemptyPageToken]);
      expect(tokens[3]).not.toBe(tokens[1]);
      expect(usageTotal()).toBe("5 credits");
      expect(rowCount(entry.list)).toBe(2);
      expect(screen.getByText("usage-org-0001")).toBeTruthy();
      expect(screen.getByText("usage-org-0002")).toBeTruthy();

      await click(retry);
      await screen.findByText("usage-org-0000");
      expect(pageTokens(api, entry.method)).toEqual([...tokens, "", tokens[3]]);
      expect(rowCount(entry.list)).toBe(2);
      expect(usageTotal()).toBe("5 credits");
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();

      await click(screen.getByRole("button", { name: "Previous month" }));
      await screen.findByText("No usage in this month");
      expect(usageTotal()).toBe("0 credits");
      await click(screen.getByRole("button", { name: "Next month" }));
      expect(usageTotal()).toBe("5 credits");
    });

    test("uses the total of an empty continuation", async () => {
      const { account, api } = await openUsageWithTwoPages();
      account.usage.pop();
      account.usage[0]!.amountUsdMicros = 4_000_000n;

      await click(moreButton(entry));

      await waitFor(() => expect(usageTotal()).toBe("203,000 credits"));
      expect(rowCount(entry.list)).toBe(200);
      expect(screen.queryByText(entry.more, { selector: "button" })).toBeNull();
      expect(pageTokens(api, entry.method)).toEqual(["", nonemptyPageToken]);
    });
  });

  for (const entry of lists) {
    describe(entry.name, () => {
      test("reads on with the next token, appends the rows once and ends with an empty token", async () => {
        const api = await openList(entry);
        expect(readOnBlocked(moreButton(entry))).toBe(false);
        await click(moreButton(entry));
        await waitFor(() => expect(rowCount(entry.list)).toBe(entry.total));
        expect(pageTokens(api, entry.method)).toEqual(["", nonemptyPageToken]);
        expect(screen.queryByRole("button", { name: entry.more })).toBeNull();
      });

      test("a continuation during a pending refresh neither cancels it nor uses the cached token", async () => {
        const api = await openList(entry);
        let release!: () => void;
        api.gates.set(
          entry.method,
          new Promise<void>((resolve) => {
            release = resolve;
          }),
        );
        try {
          await refocus();
          // The refresh holds the first page.
          await waitFor(() => {
            expect(pageTokens(api, entry.method)).toEqual(["", ""]);
            expect(readOnBlocked(moreButton(entry))).toBe(true);
          });
          await click(moreButton(entry));
          expect(pageTokens(api, entry.method)).toEqual(["", ""]);
        } finally {
          api.gates.delete(entry.method);
          release();
        }
        // The refresh finished and no request used the cached token.
        await waitFor(() =>
          expect(readOnBlocked(moreButton(entry))).toBe(false),
        );
        expect(pageTokens(api, entry.method)).toEqual(["", ""]);
        expect(rowCount(entry.list)).toBe(entry.firstPage);
        await click(moreButton(entry));
        await waitFor(() => expect(rowCount(entry.list)).toBe(entry.total));
        expect(pageTokens(api, entry.method)).toEqual([
          "",
          "",
          nonemptyPageToken,
        ]);
      });

      test("after a failed refresh the rows and the retry stay and the continuation waits for the retry", async () => {
        const api = await openList(entry);
        api.failNext.set(entry.method, BACKGROUND_FAILURE);
        await refocus();
        expect(await screen.findByText(BUSY)).toBeTruthy();
        expect(rowCount(entry.list)).toBe(entry.firstPage);
        expect(readOnBlocked(moreButton(entry))).toBe(true);
        await click(moreButton(entry));
        expect(pageTokens(api, entry.method)).toEqual(["", ""]);

        const retry = screen.getByRole("button", { name: "Try again" });
        let releaseRetry!: () => void;
        api.gates.set(
          entry.method,
          new Promise<void>((resolve) => {
            releaseRetry = resolve;
          }),
        );
        try {
          await click(retry);
          expect(retry.getAttribute("aria-busy")).toBe("true");
          await click(retry);
          expect(pageTokens(api, entry.method)).toEqual(["", "", ""]);
          expect(rowCount(entry.list)).toBe(entry.firstPage);
          expect(readOnBlocked(moreButton(entry))).toBe(true);
        } finally {
          api.gates.delete(entry.method);
          releaseRetry();
        }

        // A successful retry supplies the token again.
        await waitFor(() =>
          expect(readOnBlocked(moreButton(entry))).toBe(false),
        );
        expect(screen.queryByText(BUSY)).toBeNull();
        expect(pageTokens(api, entry.method)).toEqual(["", "", ""]);
        await click(moreButton(entry));
        await waitFor(() => expect(rowCount(entry.list)).toBe(entry.total));
        expect(pageTokens(api, entry.method)).toEqual([
          "",
          "",
          "",
          nonemptyPageToken,
        ]);
      });

      test("a retry that returns an empty token removes the continuation", async () => {
        const api = await openList(entry);
        api.failNext.set(entry.method, BACKGROUND_FAILURE);
        await refocus();
        const retry = await screen.findByRole("button", { name: "Try again" });
        expect(readOnBlocked(moreButton(entry))).toBe(true);
        // The list shrank to one page while the refresh failed.
        entry.shrink(accountOf(api));
        await click(retry);
        await waitFor(() =>
          expect(screen.queryByRole("button", { name: entry.more })).toBeNull(),
        );
        expect(pageTokens(api, entry.method)).toEqual(["", "", ""]);
      });
    });
  }
});
