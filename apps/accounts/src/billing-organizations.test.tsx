// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { onlineManager } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  BillingStatus,
  ProductBillingAction,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import {
  ACCOUNT_PATH,
  calls,
  changeRoleAndRefetch,
  click,
  holdAcceptance,
  openTab,
  pageTokens,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  createFakeApi,
  type FakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { HEAVY_LIST_WAIT_MS, listRows } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

setupBillingTest();

/**
 * Intercepts `SetProductBilling` like the directory-backed server: only
 * `acme-labs` exists, overlong slugs are `invalid_argument`, and every other
 * syntactically valid slug is `not_found`.
 */
function interceptProductBilling(api: FakeApi) {
  const sent: Array<{
    organizationSlug: string;
    action: ProductBillingAction;
  }> = [];
  const unary = api.transport.unary.bind(api.transport);
  api.transport.unary = async (method, ...args) => {
    if (method.name === "SetProductBilling") {
      const request = args[3] as {
        organizationSlug: string;
        action: ProductBillingAction;
      };
      sent.push({
        organizationSlug: request.organizationSlug,
        action: request.action,
      });
      if (request.organizationSlug.length > 63) {
        throw new ConnectError(
          "organization slug required",
          Code.InvalidArgument,
        );
      }
      if (request.organizationSlug !== "acme-labs") {
        throw new ConnectError("organization not found", Code.NotFound);
      }
    }
    return unary(method, ...args);
  };
  return sent;
}

describe("organizations", () => {
  test("explains the shared payer before linking the organization", async () => {
    await renderAccount();
    await openTab("Organizations");
    expect(
      await screen.findByText(
        /One link lets OwnSand, SandRun, SandFlow and Gateway Cloud/,
      ),
    ).toBeTruthy();
    expect(
      screen.getByRole("textbox", { name: "Organization slug" }),
    ).toBeTruthy();
    expect(
      screen.queryByText(/open its billing settings in OwnSand/),
    ).toBeNull();
  });

  test("blocks offline product billing changes and does not replay them after reconnecting elsewhere", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [];
    await renderAccount(undefined, { api });
    await openTab("Organizations");
    await screen.findByText("No linked organizations");
    await type(
      screen.getByRole("textbox", { name: "Organization slug" }),
      "studio",
    );
    const link = screen.getByRole("button", {
      name: "Link services",
    }) as HTMLButtonElement;
    const unlink = screen.getByRole("button", {
      name: "Unlink services",
    }) as HTMLButtonElement;
    expect(link.disabled).toBe(false);

    try {
      await act(async () => {
        onlineManager.setOnline(false);
      });
      const notice = screen.getByText(
        "You are offline. Reconnect to link or unlink services.",
      );
      expect(notice.getAttribute("role")).toBe("status");
      expect(link.disabled).toBe(true);
      expect(unlink.disabled).toBe(true);
      await click(link);

      await openTab("Members");
      await screen.findByRole("heading", { name: "Members" });
      await act(async () => {
        onlineManager.setOnline(true);
      });
      await settle();
      expect(calls(api, "SetProductBilling")).toHaveLength(0);
    } finally {
      await act(async () => {
        onlineManager.setOnline(true);
      });
    }

    await openTab("Organizations");
    expect(await screen.findByText("No linked organizations")).toBeTruthy();
    expect(calls(api, "SetProductBilling")).toHaveLength(0);

    await type(
      screen.getByRole("textbox", { name: "Organization slug" }),
      "studio",
    );
    const retry = screen.getByRole("button", {
      name: "Link services",
    }) as HTMLButtonElement;
    expect(retry.disabled).toBe(false);
    expect(
      screen.queryByText(
        "You are offline. Reconnect to link or unlink services.",
      ),
    ).toBeNull();
    await click(retry);
    await waitFor(() =>
      expect(calls(api, "SetProductBilling")).toMatchObject([
        {
          billingAccountId: ACCOUNT_ID,
          organizationSlug: "studio",
          action: ProductBillingAction.LINK,
        },
      ]),
    );
  });

  test("keeps both product billing actions disabled for a slug whose request is still pending after leaving Organizations", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [];
    const held = deferNextCall(api, "SetProductBilling");
    try {
      await renderAccount(undefined, { api });
      await openTab("Organizations");
      await screen.findByText("No linked organizations");
      await type(
        screen.getByRole("textbox", { name: "Organization slug" }),
        "studio",
      );
      await click(screen.getByRole("button", { name: "Link services" }));
      await waitFor(() =>
        expect(calls(api, "SetProductBilling")).toMatchObject([
          {
            billingAccountId: ACCOUNT_ID,
            organizationSlug: "studio",
            action: ProductBillingAction.LINK,
          },
        ]),
      );

      await openTab("Members");
      await screen.findByRole("heading", { name: "Members" });
      await openTab("Organizations");
      const slugField = await screen.findByRole("textbox", {
        name: "Organization slug",
      });
      const link = () =>
        screen.getByRole<HTMLButtonElement>("button", {
          name: "Link services",
        });
      const unlink = () =>
        screen.getByRole<HTMLButtonElement>("button", {
          name: "Unlink services",
        });

      await type(slugField, "other");
      expect(link().disabled).toBe(false);
      expect(unlink().disabled).toBe(false);

      await type(slugField, "studio");
      expect(link().disabled).toBe(true);
      expect(unlink().disabled).toBe(true);
      await click(unlink());
      expect(calls(api, "SetProductBilling")).toHaveLength(1);

      held.release();
      const list = await screen.findByRole("list", {
        name: "Linked organizations",
      });
      await waitFor(() =>
        expect(within(list).getAllByRole("listitem")).toHaveLength(4),
      );
      expect(calls(api, "SetProductBilling")).toMatchObject([
        {
          billingAccountId: ACCOUNT_ID,
          organizationSlug: "studio",
          action: ProductBillingAction.LINK,
        },
      ]);
    } finally {
      held.release();
    }
  });

  test.each([
    { button: "Link services", action: ProductBillingAction.LINK, links: 3 },
    { button: "Link services", action: ProductBillingAction.LINK, links: 4 },
    {
      button: "Unlink services",
      action: ProductBillingAction.UNLINK,
      links: 3,
    },
  ])(
    "$button replaces a pending first organization list read ($links links)",
    async ({ button, action, links }) => {
      const api = createFakeApi();
      api.userId = OWNER;
      const account = api.accounts.get(ACCOUNT_ID)!;
      const slug = "studio";
      account.linked =
        action === ProductBillingAction.LINK
          ? []
          : [ServiceId.OWNSAND, ServiceId.SANDRUN, ServiceId.SANDFLOW].map(
              (service) => ({
                service,
                organizationId: "directory-studio",
                organizationName: slug,
                organizationSlug: slug,
              }),
            );

      const first = holdAcceptance();
      const transport = api.transport;
      let captured = false;
      api.transport = {
        ...transport,
        async unary(...args) {
          const response = await transport.unary(...args);
          // Model a three-service response as well as the current four services.
          if (args[0].name === "SetProductBilling" && links === 3) {
            account.linked = account.linked.filter(
              (org) => org.service !== ServiceId.GATEWAY,
            );
          }
          if (!captured && args[0].name === "ListLinkedOrganizations") {
            // Deliver the pre-mutation snapshot last, even after cancellation.
            captured = true;
            await first.promise;
          }
          return response;
        },
      };
      renderApp(`${ACCOUNT_PATH}/organizations`, { api });
      await waitFor(() => expect(captured).toBe(true));
      await type(
        screen.getByRole("textbox", { name: "Organization slug" }),
        slug,
      );
      await click(screen.getByRole("button", { name: button }));

      await waitFor(() =>
        expect(calls(api, "ListLinkedOrganizations")).toHaveLength(2),
      );
      expect(calls(api, "SetProductBilling")).toMatchObject([
        { billingAccountId: ACCOUNT_ID, organizationSlug: slug, action },
      ]);
      const expectUpdatedList = () => {
        if (action === ProductBillingAction.LINK) {
          const list = screen.getByRole("list", {
            name: "Linked organizations",
          });
          expect(within(list).getAllByRole("listitem")).toHaveLength(links);
        } else {
          expect(screen.getByText("No linked organizations")).toBeTruthy();
        }
      };
      await waitFor(expectUpdatedList);
      first.resolve();
      await settle();
      expectUpdatedList();
    },
  );

  test("explains the directory slug and rejects malformed values before sending a product billing change", async () => {
    const api = createFakeApi();
    const sent = interceptProductBilling(api);
    await renderAccount(ADMIN, { api });
    await openTab("Organizations");
    const slug = await screen.findByRole("textbox", {
      name: "Organization slug",
      description:
        /3 to 63 lowercase letters, numbers, or hyphens, starting and ending with a letter or number/,
    });
    const link = screen.getByRole<HTMLButtonElement>("button", {
      name: "Link services",
    });
    const unlink = screen.getByRole<HTMLButtonElement>("button", {
      name: "Unlink services",
    });
    const invalidSlug =
      "Enter a valid directory slug: 3 to 63 lowercase letters, numbers, or hyphens, starting and ending with a letter or number.";

    await type(slug, "   ");
    expect(link.disabled).toBe(true);
    expect(unlink.disabled).toBe(true);
    expect(slug.getAttribute("aria-invalid")).not.toBe("true");

    for (const value of [
      "ab",
      "bad_slug",
      "Upper Name",
      "-leading",
      "a".repeat(64),
      "\u0085",
    ]) {
      await type(slug, value);
      expect(link.disabled).toBe(false);
      await click(link);
      expect(slug.getAttribute("aria-invalid")).toBe("true");
      expect(screen.getByText(invalidSlug)).toBeTruthy();
      expect(sent).toEqual([]);
    }

    await type(slug, "  acme-labs  ");
    expect(slug.getAttribute("aria-invalid")).not.toBe("true");
    expect(screen.queryByText(invalidSlug)).toBeNull();
    expect(link.disabled).toBe(false);
    expect(unlink.disabled).toBe(false);
    await click(link);
    await waitFor(() =>
      expect(sent).toEqual([
        {
          organizationSlug: "acme-labs",
          action: ProductBillingAction.LINK,
        },
      ]),
    );
    expect(calls(api, "SetProductBilling")).toEqual([
      expect.objectContaining({
        organizationSlug: "acme-labs",
        action: ProductBillingAction.LINK,
      }),
    ]);
  });

  test("shows a not-found failure for a well-formed slug that is not in the directory", async () => {
    const api = createFakeApi();
    const sent = interceptProductBilling(api);
    await renderAccount(ADMIN, { api });
    await openTab("Organizations");
    const slug = screen.getByRole("textbox", { name: "Organization slug" });
    await type(slug, "missing-org");
    expect(slug.getAttribute("aria-invalid")).not.toBe("true");

    const notFound =
      "This item was not found, or you no longer have access to it.";
    const before = new Set(
      document.querySelectorAll('[data-slot="toast-title"]'),
    );
    await click(screen.getByRole("button", { name: "Link services" }));

    expect(sent).toEqual([
      { organizationSlug: "missing-org", action: ProductBillingAction.LINK },
    ]);
    await waitFor(() =>
      expect(
        Array.from(document.querySelectorAll('[data-slot="toast-title"]')).some(
          (element) => !before.has(element) && element.textContent === notFound,
        ),
      ).toBe(true),
    );
  });

  test("shows organization IDs for linked organizations with duplicate names", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const organization = account.linked[0]!;
    account.linked = [
      organization,
      {
        ...organization,
        organizationId: "org-2",
        status: { ...organization.status!, organizationId: "org-2" },
      },
    ];

    await renderAccount(VIEWER, { api });
    await openTab("Organizations");
    const list = await screen.findByRole("list", {
      name: "Linked organizations",
    });
    const rows = within(list).getAllByRole("listitem");

    expect(rows).toHaveLength(2);
    for (const [index, id] of ["org-1", "org-2"].entries()) {
      expect(within(rows[index]!).getByText("Acme sandboxes")).toBeTruthy();
      expect(within(rows[index]!).getByText(id)).toBeTruthy();
      expect(
        within(rows[index]!)
          .getByRole("link", { name: `Open in OwnSand ${id}` })
          .getAttribute("href"),
      ).toContain(`/orgs/${id}/ownsand/settings`);
    }
  });
  test("names OwnSand links by organization ID across failed pages", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const seeded = account.linked[0]!;
    const services = [ServiceId.SANDRUN, ServiceId.SANDFLOW, ServiceId.GATEWAY];
    const firstPage = Array.from({ length: 200 }, (_, index) => {
      const service = services[index % services.length]!;
      const organizationId = `shared-${String(index + 1).padStart(4, "0")}`;
      return {
        ...seeded,
        service,
        organizationId,
        organizationName: `Shared organization ${index + 1}`,
        linkTime: timestampFromMs(Date.UTC(2026, 11, 1, 0, 0, 0, index)),
        status: { ...seeded.status!, service, organizationId },
      };
    });
    const linkTime = timestampFromMs(Date.UTC(2026, 11, 2));
    const ownSand = ["org-1", "org-2"].map((organizationId) => ({
      ...seeded,
      organizationId,
      organizationName: "Acme sandboxes",
      linkTime,
      status: { ...seeded.status!, organizationId },
    }));
    account.linked = [...firstPage, ...ownSand];
    const failure = new ConnectError("unavailable", Code.Unavailable);
    api.failNext.set("ListLinkedOrganizations", failure);
    api.failContinuation.set("ListLinkedOrganizations", failure);

    renderApp(`${ACCOUNT_PATH}/organizations`, { api });
    const firstNotice = (
      await screen.findByText(
        /Delino Accounts is not available right now/,
        {},
        { timeout: HEAVY_LIST_WAIT_MS },
      )
    ).closest('[role="alert"]') as HTMLElement;
    await click(within(firstNotice).getByRole("button", { name: "Try again" }));

    const continuationNotice = (
      await screen.findByText(
        /Some items did not load/,
        {},
        { timeout: HEAVY_LIST_WAIT_MS },
      )
    ).closest('[role="alert"]') as HTMLElement;
    expect(listRows("Linked organizations")).toHaveLength(200);
    await click(
      within(continuationNotice).getByRole("button", { name: "Try again" }),
    );
    await waitFor(
      () => expect(listRows("Linked organizations")).toHaveLength(202),
      { timeout: HEAVY_LIST_WAIT_MS },
    );

    const rows = listRows("Linked organizations").slice(-2);
    expect(pageTokens(api, "ListLinkedOrganizations")).toHaveLength(4);
    for (const [index, id] of ["org-1", "org-2"].entries()) {
      const row = rows[index]!;
      expect(within(row).getByText("Acme sandboxes")).toBeTruthy();
      expect(within(row).getByText(id)).toBeTruthy();
      const link = within(row).getByRole("link", {
        name: `Open in OwnSand ${id}`,
      });
      expect(link.getAttribute("href")).toContain(
        `/orgs/${id}/ownsand/settings`,
      );
    }
  });

  test.each([
    { change: "unlinked", remainsLinked: false },
    { change: "reactivated", remainsLinked: true },
  ])(
    "refreshes the Overview preview after an organization is $change",
    async ({ remainsLinked }) => {
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      const organization = account.linked[0]!;
      const status = organization.status!;
      account.linked = [
        {
          ...organization,
          status: { ...status, status: BillingStatus.SUSPENDED },
        },
      ];
      await renderAccount(undefined, { api });

      const title = "Linked organizations";
      const preview = screen.getByRole("region", { name: title });
      expect(within(preview).getByText("Suspended")).toBeTruthy();
      account.linked = remainsLinked ? [organization] : [];

      await click(within(preview).getByRole("link", { name: /Manage/ }));
      if (remainsLinked) {
        const list = await screen.findByRole("list", { name: title });
        expect(within(list).getByText("Active")).toBeTruthy();
      } else {
        await screen.findByText("No linked organizations");
      }

      // Return within the preview's freshness window, after the newer full read.
      await click(screen.getByRole("link", { name: "Acme Robotics" }));
      await waitFor(() => {
        const updated = screen.queryByRole("region", { name: title });
        if (remainsLinked) {
          expect(updated).toBeTruthy();
          expect(within(updated!).getByText("Active")).toBeTruthy();
          expect(within(updated!).queryByText("Suspended")).toBeNull();
        } else {
          expect(updated).toBeNull();
        }
      });
      expect(calls(api, "ListLinkedOrganizations")).toMatchObject(
        [3, 200, 3].map((pageSize) => ({
          billingAccountId: ACCOUNT_ID,
          pageSize,
          pageToken: "",
        })),
      );
    },
  );

  test("lists linked organizations read-only", async () => {
    await renderAccount(VIEWER);
    await openTab("Organizations");
    const list = await screen.findByRole("list", {
      name: "Linked organizations",
    });
    expect(list.textContent).toContain("Acme sandboxes");
    expect(list.textContent).toContain("OwnSand");
    expect(list.textContent).toContain("Active");
    expect(within(list).queryByRole("button")).toBeNull();
  });
});

type FakeTab = {
  opener: unknown;
  closed: boolean;
  replaced: string[];
  closeCalls: number;
  location: { replace(url: string): void };
  close(): void;
};

describe("invoices", () => {
  function invoiceButtonName(transactionId: string) {
    const date = new Date("2026-11-01T00:00:00Z").toLocaleDateString("en", {
      dateStyle: "medium",
    });
    return `Open invoice dated ${date} for $25.00 (transaction ${transactionId})`;
  }

  /** Stands in for the blank tab that the click reserves. */
  function fakeTab(): FakeTab {
    const tab = {
      opener: "app" as unknown,
      closed: false,
      replaced: [] as string[],
      closeCalls: 0,
      location: {
        replace(url: string) {
          tab.replaced.push(url);
        },
      },
      close() {
        tab.closeCalls += 1;
        tab.closed = true;
      },
    };
    return tab;
  }

  test("a viewer has no invoices section", async () => {
    await renderAccount(VIEWER);
    const nav = screen.getByRole("navigation", {
      name: "Billing account sections",
    });
    expect(within(nav).queryByRole("link", { name: "Invoices" })).toBeNull();
    expect(
      within(nav)
        .getByRole("link", { name: "Overview" })
        .getAttribute("aria-current"),
    ).toBe("page");
  });

  test("Overview stays selected after invoice access returns", async () => {
    const api = createFakeApi();
    await renderAccount(ADMIN, { api });
    await openTab("Invoices");
    const nav = () =>
      screen.getByRole("navigation", { name: "Billing account sections" });
    expect(
      within(nav())
        .getByRole("link", { name: "Invoices" })
        .getAttribute("aria-current"),
    ).toBe("page");

    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.VIEWER);

    expect(within(nav()).queryByRole("link", { name: "Invoices" })).toBeNull();
    expect(
      within(nav())
        .getByRole("link", { name: "Overview" })
        .getAttribute("aria-current"),
    ).toBe("page");

    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.ADMIN);

    expect(
      within(nav())
        .getByRole("link", { name: "Invoices" })
        .getAttribute("aria-current"),
    ).toBeNull();
    expect(
      within(nav())
        .getByRole("link", { name: "Overview" })
        .getAttribute("aria-current"),
    ).toBe("page");
    expect(screen.getByRole("region", { name: "Balance" })).toBeTruthy();

    await openTab("Invoices");

    expect(
      within(nav())
        .getByRole("link", { name: "Invoices" })
        .getAttribute("aria-current"),
    ).toBe("page");
  });

  test("a role change that keeps access keeps the Invoices section selected", async () => {
    const api = createFakeApi();
    await renderAccount(undefined, { api });
    await openTab("Invoices");

    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.ADMIN);

    const nav = screen.getByRole("navigation", {
      name: "Billing account sections",
    });
    expect(
      within(nav)
        .getByRole("link", { name: "Invoices" })
        .getAttribute("aria-current"),
    ).toBe("page");
  });

  test("opens the invoice link that GetInvoiceUrl returns without storing it", async () => {
    const opened = fakeTab();
    const originalOpen = window.open;
    window.open = (() => opened) as unknown as typeof window.open;
    try {
      const { api } = await renderAccount(ADMIN);
      await openTab("Invoices");
      const list = await screen.findByRole("list", { name: "Invoices" });
      expect(list.textContent).toContain("Top-up · $25.00");
      const button = within(list).getByRole("button", {
        name: invoiceButtonName("txn_top1"),
      });
      expect(button.textContent).toBe("Open invoice");
      await click(button);
      await settle(60);
      expect(calls(api, "GetInvoiceUrl")).toEqual([
        expect.objectContaining({ paddleTransactionId: "txn_top1" }),
      ]);
      expect(opened.replaced).toEqual([
        "https://sandbox-invoice.paddle.test/txn_top1.pdf",
      ]);
      expect(opened.opener).toBeNull();
      const stored = JSON.stringify({
        ...window.sessionStorage,
        ...window.localStorage,
      });
      expect(stored).not.toContain("sandbox-invoice");
    } finally {
      window.open = originalOpen;
    }
  });

  test("names and opens each invoice when dates and amounts match", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const [topUp] = account.invoices;
    const transactionIds = ["txn_fixture_a", "txn_fixture_b"];
    account.invoices = transactionIds.map((paddleTransactionId) => ({
      ...topUp!,
      paddleTransactionId,
    }));

    const tabs: FakeTab[] = [];
    const originalOpen = window.open;
    window.open = (() => {
      const tab = fakeTab();
      tabs.push(tab);
      return tab;
    }) as unknown as typeof window.open;
    try {
      await renderAccount(ADMIN, { api });
      await openTab("Invoices");
      const list = await screen.findByRole("list", { name: "Invoices" });

      for (const id of transactionIds) {
        const buttons = within(list).getAllByRole("button", {
          name: invoiceButtonName(id),
        });
        expect(buttons).toHaveLength(1);
        expect(buttons[0]!.textContent).toBe("Open invoice");
        await click(buttons[0]!);
      }
      expect(calls(api, "GetInvoiceUrl")).toEqual(
        transactionIds.map((paddleTransactionId) =>
          expect.objectContaining({ paddleTransactionId }),
        ),
      );
      await waitFor(() =>
        expect(tabs.map((tab) => tab.replaced)).toEqual(
          transactionIds.map((id) => [
            `https://sandbox-invoice.paddle.test/${id}.pdf`,
          ]),
        ),
      );
    } finally {
      window.open = originalOpen;
    }
  });

  describe("while the link is in flight", () => {
    const INVOICE_URL = "https://sandbox-invoice.paddle.test/txn_top1.pdf";

    /**
     * Opens the invoice with the given `window.open` result and holds the
     * GetInvoiceUrl answer until `respond` runs. The location assignment
     * that a blocked pop-up falls back to is recorded and not performed.
     * The stubs stay installed until the caller runs `restore()`; when the
     * setup itself fails, they are restored here and the failure propagates
     * because the caller never receives a harness to restore.
     */
    async function openInvoiceWith(
      opened: FakeTab | null,
      failure?: ConnectError,
      api = createFakeApi(),
    ) {
      const originalOpen = window.open;
      const originalAssign = window.location.assign;
      const restore = () => {
        window.open = originalOpen;
        window.location.assign = originalAssign;
      };
      const assigned: string[] = [];
      window.open = (() => opened) as unknown as typeof window.open;
      window.location.assign = (url: string | URL) => {
        assigned.push(String(url));
      };
      try {
        let respond!: () => void;
        api.gates.set(
          "GetInvoiceUrl",
          new Promise<void>((resolve, reject) => {
            respond = () => {
              if (failure === undefined) {
                resolve();
              } else {
                reject(failure);
              }
            };
          }),
        );
        await renderAccount(ADMIN, { api });
        await openTab("Invoices");
        const list = await screen.findByRole("list", { name: "Invoices" });
        await click(
          within(list).getByRole("button", {
            name: invoiceButtonName("txn_top1"),
          }),
        );
        await settle(60);
        expect(calls(api, "GetInvoiceUrl")).toHaveLength(1);
        return {
          api,
          assigned,
          respond: async () => {
            respond();
            await settle(60);
          },
          restore,
        };
      } catch (error) {
        restore();
        throw error;
      }
    }

    test("a tab the user closed discards the link and leaves the billing page alone", async () => {
      const tab = fakeTab();
      const harness = await openInvoiceWith(tab);
      try {
        const pathBefore = window.location.pathname;
        tab.closed = true;
        await harness.respond();
        expect(tab.replaced).toEqual([]);
        expect(harness.assigned).toEqual([]);
        expect(window.location.pathname).toBe(pathBefore);
        expect(screen.getByRole("heading", { name: "Invoices" })).toBeTruthy();
      } finally {
        harness.restore();
      }
    });

    test("a tab that stays open receives the invoice", async () => {
      const tab = fakeTab();
      const harness = await openInvoiceWith(tab);
      try {
        await harness.respond();
        expect(tab.replaced).toEqual([INVOICE_URL]);
        expect(tab.opener).toBeNull();
        expect(harness.assigned).toEqual([]);
      } finally {
        harness.restore();
      }
    });

    test("a blocked pop-up opens the invoice in the billing tab", async () => {
      const harness = await openInvoiceWith(null);
      try {
        expect(harness.assigned).toEqual([]);
        await harness.respond();
        expect(harness.assigned).toEqual([INVOICE_URL]);
      } finally {
        harness.restore();
      }
    });

    test("only the latest blocked pop-up selection navigates the billing tab", async () => {
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      const [topUp] = account.invoices;
      const transactionIds = ["txn_fixture_a", "txn_fixture_b"];
      account.invoices = transactionIds.map((paddleTransactionId) => ({
        ...topUp!,
        paddleTransactionId,
      }));

      const originalOpen = window.open;
      const originalAssign = window.location.assign;
      const restore = () => {
        window.open = originalOpen;
        window.location.assign = originalAssign;
      };
      const assigned: string[] = [];
      window.open = (() => null) as unknown as typeof window.open;
      window.location.assign = (url: string | URL) => {
        assigned.push(String(url));
      };
      const held = deferNextCall(api, "GetInvoiceUrl");
      try {
        await renderAccount(ADMIN, { api });
        await openTab("Invoices");
        const list = await screen.findByRole("list", { name: "Invoices" });
        await click(
          within(list).getByRole("button", {
            name: invoiceButtonName("txn_fixture_a"),
          }),
        );
        await settle(60);
        await click(
          within(list).getByRole("button", {
            name: invoiceButtonName("txn_fixture_b"),
          }),
        );
        await settle(60);

        // B answers first and starts loading in the billing tab; A answers
        // later and must not replace it.
        expect(calls(api, "GetInvoiceUrl")).toEqual(
          transactionIds.map((paddleTransactionId) =>
            expect.objectContaining({ paddleTransactionId }),
          ),
        );
        expect(assigned).toEqual([
          "https://sandbox-invoice.paddle.test/txn_fixture_b.pdf",
        ]);

        held.release();
        await settle(60);

        expect(assigned).toEqual([
          "https://sandbox-invoice.paddle.test/txn_fixture_b.pdf",
        ]);
      } finally {
        held.release();
        restore();
      }
    });

    test("an older successful pop-up still receives its invoice", async () => {
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      const [topUp] = account.invoices;
      const transactionIds = ["txn_fixture_a", "txn_fixture_b"];
      account.invoices = transactionIds.map((paddleTransactionId) => ({
        ...topUp!,
        paddleTransactionId,
      }));

      const tabs: FakeTab[] = [];
      const originalOpen = window.open;
      window.open = (() => {
        const tab = fakeTab();
        tabs.push(tab);
        return tab;
      }) as unknown as typeof window.open;
      const held = deferNextCall(api, "GetInvoiceUrl");
      try {
        await renderAccount(ADMIN, { api });
        await openTab("Invoices");
        const list = await screen.findByRole("list", { name: "Invoices" });
        await click(
          within(list).getByRole("button", {
            name: invoiceButtonName("txn_fixture_a"),
          }),
        );
        await settle(60);
        await click(
          within(list).getByRole("button", {
            name: invoiceButtonName("txn_fixture_b"),
          }),
        );
        await settle(60);
        expect(tabs.map((tab) => tab.replaced)).toEqual([
          [],
          ["https://sandbox-invoice.paddle.test/txn_fixture_b.pdf"],
        ]);

        held.release();
        await waitFor(() =>
          expect(tabs.map((tab) => tab.replaced)).toEqual([
            ["https://sandbox-invoice.paddle.test/txn_fixture_a.pdf"],
            ["https://sandbox-invoice.paddle.test/txn_fixture_b.pdf"],
          ]),
        );
      } finally {
        held.release();
        window.open = originalOpen;
      }
    });

    test.each([false, true])(
      "a blocked pop-up cannot redirect after leaving the account (reopen: %s)",
      async (reopen) => {
        const harness = await openInvoiceWith(null);
        try {
          await click(screen.getByRole("link", { name: "Billing accounts" }));
          const account = await screen.findByRole("link", {
            name: /Acme Robotics/,
          });
          if (reopen) {
            await click(account);
            await openTab("Invoices");
          }

          await harness.respond();

          expect(harness.assigned).toEqual([]);
          expect(window.location.pathname).toBe(
            reopen ? `${ACCOUNT_PATH}/invoices` : "/billing",
          );
          const heading = reopen ? "Invoices" : "Billing accounts";
          expect(screen.getByRole("heading", { name: heading })).toBeTruthy();
        } finally {
          harness.restore();
        }
      },
    );

    test("a blocked pop-up cannot redirect after switching to another panel", async () => {
      const harness = await openInvoiceWith(null);
      try {
        await openTab("Members");
        await screen.findByRole("heading", { name: "Members" });
        await harness.respond();

        expect(harness.assigned).toEqual([]);
        expect(screen.getByRole("heading", { name: "Members" })).toBeTruthy();
      } finally {
        harness.restore();
      }
    });

    test("a blocked pop-up cannot redirect after the caller loses invoice access", async () => {
      const harness = await openInvoiceWith(null);
      try {
        await changeRoleAndRefetch(
          harness.api,
          ADMIN,
          BillingAccountRole.VIEWER,
        );
        expect(
          within(
            screen.getByRole("navigation", {
              name: "Billing account sections",
            }),
          ).queryByRole("link", { name: "Invoices" }),
        ).toBeNull();
        await harness.respond();

        expect(harness.assigned).toEqual([]);
        expect(screen.getByText("Your role: Viewer")).toBeTruthy();
      } finally {
        harness.restore();
      }
    });

    test("a blocked pop-up cannot redirect after another account replaces the page", async () => {
      const api = createFakeApi();
      api.userId = ADMIN;
      addBillingAccounts(api, 1);
      const replacement = [...api.accounts.values()].find(
        (account) => account.id !== ACCOUNT_ID,
      )!;
      const harness = await openInvoiceWith(null, undefined, api);
      try {
        await act(async () => {
          window.history.pushState(null, "", `/billing/${replacement.id}`);
          window.dispatchEvent(new PopStateEvent("popstate"));
        });
        await screen.findByRole("heading", { name: replacement.name });
        await openTab("Invoices");
        await harness.respond();

        expect(harness.assigned).toEqual([]);
        expect(window.location.pathname).toBe(
          `/billing/${replacement.id}/invoices`,
        );
        expect(screen.getByRole("heading", { name: "Invoices" })).toBeTruthy();
      } finally {
        harness.restore();
      }
    });

    test("an open pop-up receives the invoice after the user leaves the account", async () => {
      const tab = fakeTab();
      const harness = await openInvoiceWith(tab);
      try {
        await click(screen.getByRole("link", { name: "Billing accounts" }));
        await screen.findByRole("heading", { name: "Billing accounts" });
        await harness.respond();

        expect(tab.replaced).toEqual([INVOICE_URL]);
        expect(harness.assigned).toEqual([]);
      } finally {
        harness.restore();
      }
    });

    test("the reserved tab stays open until the request fails", async () => {
      const unavailableMessage =
        "Delino Accounts is not available right now. Try again in a moment.";
      const tab = fakeTab();
      const harness = await openInvoiceWith(
        tab,
        new ConnectError("unavailable", Code.Unavailable),
      );
      try {
        expect(tab.closed).toBe(false);
        expect(tab.closeCalls).toBe(0);
        expect(screen.queryByText(unavailableMessage)).toBeNull();

        await harness.respond();

        expect(tab.closed).toBe(true);
        expect(tab.closeCalls).toBe(1);
        expect(tab.replaced).toEqual([]);
        expect(harness.assigned).toEqual([]);
        expect(await screen.findByText(unavailableMessage)).toBeTruthy();
        const stored = JSON.stringify({
          ...window.sessionStorage,
          ...window.localStorage,
        });
        expect(stored).not.toContain("sandbox-invoice");
      } finally {
        harness.restore();
      }
    });
  });
});
