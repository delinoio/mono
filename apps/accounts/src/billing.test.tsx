// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BillingAccountRole,
  BillingAccountService,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { SubscriptionStatus } from "@delino/accounts-protos/v1/credit_pb";
import { BillingStatus } from "@delino/accounts-protos/v1/usage_pb";
import { createQueryClient } from "./api.ts";
import { pendingInvitation } from "./invitation.ts";
import { afterSignInPath } from "./pages/callback.tsx";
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
  checkoutUrl,
  createFakeApi,
  INVITATION_TOKEN,
  numbered,
  OUTSIDER,
  OUTSIDER_EMAIL,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { holdFirstBillingAccountRead } from "./testing/first-billing-account-read.ts";
import {
  deferNextCall,
  deferNextReply,
} from "./testing/form-submit-deferral.ts";
import { listItems } from "./testing/list-rows.ts";
import {
  fakeCheckout,
  renderApp,
  renderAppWithI18n,
  settle,
} from "./testing/render.tsx";

/** A token of an earlier link that waits in `sessionStorage`. */
const EARLIER_INVITATION_TOKEN = "bai_earlier-token";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const INVITATION_PATH = "/billing/invitations/accept";
const UUID_V7 =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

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

async function openTab(name: string) {
  const nav = await screen.findByRole("navigation", {
    name: "Billing account sections",
  });
  await click(await within(nav).findByRole("link", { name }));
}

/** Renders the account page as `userId` and waits for it. */
async function renderAccount(
  userId: string | undefined = undefined,
  options: Parameters<typeof renderApp>[1] = {},
) {
  const api = options.api ?? createFakeApi();
  if (userId !== undefined) api.userId = userId;
  const result = renderApp(ACCOUNT_PATH, { ...options, api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await settle();
  return result;
}

function calls(api: ReturnType<typeof createFakeApi>, method: string) {
  return api.calls.filter((c) => c.method === method).map((c) => c.request);
}

// Releases of the gates that tests hold with holdAcceptance. The file-level
// afterEach settles every gate that is still held, so a fake RPC that already
// reached its gate does not stay pending when a test exits early.
const heldGateReleases = new Set<() => void>();

// Creates a gate that a fake RPC awaits. resolve is idempotent: a test can
// release the gate at the moment that fixes its response order, and the
// teardown releases it again without effect.
function holdAcceptance() {
  let resolve!: () => void;
  const promise = new Promise<void>((release) => {
    resolve = release;
  });
  heldGateReleases.add(resolve);
  return { promise, resolve };
}

function setMemberRole(
  api: ReturnType<typeof createFakeApi>,
  userId: string,
  role: BillingAccountRole,
) {
  const member = api.accounts
    .get(ACCOUNT_ID)
    ?.members.find((m) => m.userId === userId);
  if (member === undefined) throw new Error("member missing");
  member.role = role;
}

async function refetchOnVisibilityChange() {
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await settle();
}

async function changeRoleAndRefetch(
  api: ReturnType<typeof createFakeApi>,
  userId: string,
  role: BillingAccountRole,
) {
  setMemberRole(api, userId, role);
  await refetchOnVisibilityChange();
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
  for (const release of heldGateReleases) release();
  heldGateReleases.clear();
});

describe("sign-in", () => {
  test.each(["/", "/billing", "/billing/account"])(
    "starts sign-in once on entry to %s",
    async (path) => {
      const { signIns } = renderApp(path, { signedIn: false, strict: true });
      await screen.findByRole("button", { name: "Sign in with Delino" });
      expect(signIns).toHaveLength(1);
    },
  );

  test("a build without Logto shows that sign-in is not configured", async () => {
    renderApp("/billing", {
      signedIn: false,
      config: {
        apiOrigin: "https://accounts.api.test",
        logto: undefined,
      },
    });
    expect(
      await screen.findByText("Sign-in is not configured for this build."),
    ).toBeTruthy();
  });

  test("the home page keeps the billing link while signed out", async () => {
    renderApp("/", { signedIn: false });
    expect(
      await screen.findByRole("heading", { name: "Delino Accounts", level: 1 }),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Manage billing" }).getAttribute("href"),
    ).toBe("/billing");
    expect(
      screen.getByRole("link", { name: /Manage account/ }).getAttribute("href"),
    ).toBe("/account");
    expect(
      screen
        .getByRole("link", { name: "Manage passkeys" })
        .getAttribute("href"),
    ).toBe("/account/security");
  });

  test("an unknown path shows the not-found page", async () => {
    renderApp("/billing/a/b");
    expect(
      await screen.findByRole("heading", { name: "Page not found" }),
    ).toBeTruthy();
  });
});

describe("ended session", () => {
  const SESSION_ENDED = "Your session ended. Sign in again.";

  test("an Unauthenticated answer offers the sign-in redirect and no retry", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("token expired", Code.Unauthenticated),
    );
    const { signIns } = renderApp("/billing", { api });
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(signIns).toHaveLength(0);
    await click(screen.getByRole("button", { name: "Sign in with Delino" }));
    expect(signIns).toHaveLength(1);
  });

  test("a token source without a token offers the sign-in redirect", async () => {
    // The Logto SDK keeps isAuthenticated true after a failed refresh, and
    // the app's own transport then throws Unauthenticated before any request.
    const { signIns } = renderApp("/billing", {
      appTransport: true,
      getAccessToken: async () => undefined,
    });
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    await click(screen.getByRole("button", { name: "Sign in with Delino" }));
    expect(signIns).toHaveLength(1);
  });

  test("an Unavailable answer keeps the retry button and offers no sign-in", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("down", Code.Unavailable),
    );
    const { signIns } = renderApp("/billing", { api });
    expect(
      await screen.findByText(/Delino Accounts is not available/),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Sign in with Delino" })).toBe(
      null,
    );
    await click(screen.getByRole("button", { name: "Try again" }));
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    expect(signIns).toHaveLength(0);
  });
});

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
    await click(within(form).getByRole("button", { name: "Save" }));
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
      name: "Save",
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
        name: "Save",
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
        name: "Save",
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
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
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
        name: "Save",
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
      "Credit added Oct 3, 2026 · Expires Oct 1, 2027",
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
      await renderAppWithI18n(ACCOUNT_PATH);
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
    { tab: "Members", launch: "Remove", rpc: "RemoveMember" },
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
      (await screen.findAllByRole("button", { name: "Make owner" })).at(-1)!,
    );
    await screen.findByRole("alertdialog", {
      name: "Make Vera Viewer the owner?",
    });

    setMemberRole(api, ADMIN, BillingAccountRole.OWNER);
    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.ADMIN);

    expect(screen.getByText("Your role: Admin")).toBeTruthy();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.queryByRole("button", { name: "Make owner" })).toBeNull();
    expect(calls(api, "TransferOwnership")).toEqual([]);

    setMemberRole(api, ADMIN, BillingAccountRole.ADMIN);
    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.OWNER);
    expect(screen.getAllByRole("button", { name: "Make owner" })).toHaveLength(
      2,
    );
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test("dismisses removal when the selected member becomes the owner", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Members");
    await click(await screen.findByRole("button", { name: "Remove" }));
    await screen.findByRole("alertdialog", { name: "Remove Vera Viewer?" });

    setMemberRole(api, OWNER, BillingAccountRole.ADMIN);
    await changeRoleAndRefetch(api, VIEWER, BillingAccountRole.OWNER);

    expect(screen.getByText("Your role: Admin")).toBeTruthy();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(calls(api, "RemoveMember")).toEqual([]);
  });

  test("keeps cancellation open across a transient error and a role change that still permits it", async () => {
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

describe("subscription", () => {
  test.each([
    {
      scenario: "the default active subscription",
      price: "$10.00",
    },
    {
      scenario: "a different API plan price",
      subscriptionResponse: {
        subscription: {
          status: SubscriptionStatus.ACTIVE,
          priceUsdMicros: 12_000_000n,
        },
      },
      price: "$12.00",
    },
    {
      scenario: "no subscription",
      subscriptionResponse: {},
      price: "$10.00",
    },
  ])(
    "explains the credit cap with $scenario",
    async ({ price, subscriptionResponse }) => {
      const api = createFakeApi({ subscriptionResponse });
      await renderAccount(undefined, { api });
      const card = await screen.findByRole("region", { name: "Subscription" });
      expect(
        await within(card).findByText(
          `${price} per month. Each payment adds up to 10,000 credits, based on the amount paid after discounts and before tax. Services need an active subscription.`,
        ),
      ).toBeTruthy();
    },
  );

  test("opens the checkout page from StartSubscription and shows the pending state", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.NONE,
      cancelAtPeriodEnd: false,
    };
    const checkout = fakeCheckout();
    await renderAccount(undefined, { api, checkout });
    await click(
      await screen.findByRole("button", { name: "Start subscription" }),
    );
    await settle(60);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Continue checkout" }),
    ).toBeTruthy();
    // Top-ups need an active subscription.
    expect(
      (screen.getByRole("button", { name: "Top up" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  test("cancels at the period end and resumes", async () => {
    const { api } = await renderAccount(ADMIN);
    expect(await screen.findByText(/Renews on Dec 1, 2026/)).toBeTruthy();
    await click(screen.getByRole("button", { name: "Cancel subscription" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Cancel subscription" }),
    );
    await settle(60);
    expect(calls(api, "CancelSubscription")).toHaveLength(1);
    expect(await screen.findByText(/Ends on Dec 1, 2026/)).toBeTruthy();
    await click(screen.getByRole("button", { name: "Resume subscription" }));
    await settle(60);
    expect(calls(api, "ResumeSubscription")).toHaveLength(1);
    expect(await screen.findByText(/Renews on Dec 1, 2026/)).toBeTruthy();
  });

  test.each([
    {
      scenario: "reports when the paid period ended",
      periodEnd: new Date(2026, 6, 7, 12),
      cancelAtPeriodEnd: false,
      message: "The paid period ended on Jul 7, 2026.",
    },
    {
      scenario: "reports the completed period with cancellation scheduled",
      periodEnd: new Date(2026, 11, 27, 12),
      cancelAtPeriodEnd: true,
      message: "The paid period ended on Dec 27, 2026.",
    },
    {
      scenario: "shows the scheduled end of a period still in progress",
      periodEnd: new Date(2026, 11, 28, 12),
      cancelAtPeriodEnd: true,
      message: "Ends on Dec 28, 2026.",
    },
  ])("$scenario for a past-due subscription", async (scenario) => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 11, 27, 12) });
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: scenario.periodEnd,
      cancelAtPeriodEnd: scenario.cancelAtPeriodEnd,
    };

    await renderAccount(ADMIN, { api });

    const card = await screen.findByRole("region", { name: "Subscription" });
    await within(card).findByText(
      "Your subscription is paused or a renewal payment is overdue.",
    );
    expect(within(card).getByText(scenario.message)).toBeTruthy();
    expect(within(card).queryByText(/^Renews on /)).toBeNull();
  });

  test.each([
    {
      scenario: "an active subscription with a period end",
      status: SubscriptionStatus.ACTIVE,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
      description:
        "It stays active until Dec 1, 2026. After that, linked organizations cannot use paid features. You can resume it before then.",
    },
    {
      scenario: "an active subscription without a period end",
      status: SubscriptionStatus.ACTIVE,
      periodEnd: undefined,
      description:
        "It stays active until the end of the paid period. After that, linked organizations cannot use paid features.",
    },
    {
      scenario: "a past-due subscription with a period end",
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
      description:
        "This sends a request to cancel the subscription at the end of the paid period. After that, linked organizations cannot use paid features.",
    },
    {
      scenario: "a past-due subscription without a period end",
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: undefined,
      description:
        "This sends a request to cancel the subscription at the end of the paid period. After that, linked organizations cannot use paid features.",
    },
  ])(
    "describes the cancellation of $scenario",
    async ({ status, periodEnd, description }) => {
      const api = createFakeApi();
      api.accounts.get(ACCOUNT_ID)!.subscription = {
        status,
        cancelAtPeriodEnd: false,
        periodEnd,
      };
      await renderAccount(ADMIN, { api });
      await click(
        await screen.findByRole("button", { name: "Cancel subscription" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      expect(dialog.textContent).toContain(description);
      // A past-due subscription lacks active standing, so only an active
      // subscription may promise that it stays active.
      expect(dialog.textContent?.includes("stays active")).toBe(
        status === SubscriptionStatus.ACTIVE,
      );
    },
  );

  test("a viewer sees the subscription without actions", async () => {
    await renderAccount(VIEWER);
    expect(await screen.findByText(/Renews on/)).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Cancel subscription" }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: "Top up" })).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Start subscription" }),
    ).toBeNull();
  });
});

describe("pending subscription polling", () => {
  /** The subscription poll interval of the overview. */
  const POLL_MS = 2000;
  /** How long the overview reads the balance after an activation. */
  const CREDIT_WAIT_MS = 2 * 60 * 1000;
  /** Enough fake time for the loading skeleton delay and the first reads. */
  const SETTLE_MS = 100;

  /** Runs the fake clock forward inside `act`, flushing pending requests. */
  async function advance(ms: number) {
    await act(async () => {
      await rs.advanceTimersByTimeAsync(ms);
      await new Promise((resolve) =>
        rs.getRealTimers().setTimeout(resolve, 20),
      );
    });
  }

  /** Renders the overview under fake timers and lets the first reads finish. */
  async function renderPending(
    status: SubscriptionStatus,
    options: {
      userId?: string;
      checkout?: ReturnType<typeof fakeCheckout>;
    } = {},
  ) {
    const api = createFakeApi();
    api.userId = options.userId ?? OWNER;
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status,
      cancelAtPeriodEnd: false,
    };
    rs.useFakeTimers({
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
      ],
    });
    renderApp(ACCOUNT_PATH, { api, checkout: options.checkout });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    return api;
  }

  /** Activates the subscription like `subscription.created` does. */
  function activate(api: ReturnType<typeof createFakeApi>) {
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.ACTIVE,
      cancelAtPeriodEnd: false,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
    };
  }

  /** Posts the payment credit like `transaction.completed` does. */
  function postCredit(api: ReturnType<typeof createFakeApi>) {
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.balance += 10_000_000n;
    account.grants = [
      ...account.grants,
      {
        ...account.grants[0]!,
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000g3",
        originalUsdMicros: 10_000_000n,
        remainingUsdMicros: 10_000_000n,
        paddleTransactionId: "txn_sub2",
      },
    ];
  }

  /** Confirms the payment on the server like the verified webhooks do. */
  function confirm(api: ReturnType<typeof createFakeApi>) {
    activate(api);
    postCredit(api);
  }

  const grantCount = () =>
    screen.getByRole("list", { name: "Credit grants" }).children.length;

  /** The balance text without `waitFor`, which cannot run on fake timers. */
  const balanceNow = () =>
    screen.getByRole("region", { name: "Balance" }).querySelector(".balance")
      ?.textContent;

  const topUpDisabled = () =>
    (screen.getByRole("button", { name: "Top up" }) as HTMLButtonElement)
      .disabled;

  test("a delayed confirmation updates the page without a reload and then stops polling", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    expect(topUpDisabled()).toBe(true);
    expect(balanceNow()).toBe("12,345.678 credits");

    // Still PENDING: the page reads the subscription every 2 s and nothing else.
    api.calls.length = 0;
    await advance(POLL_MS);
    await advance(POLL_MS);
    expect(calls(api, "GetSubscription")).toHaveLength(2);
    // Every read stays on the account of the page.
    expect(
      calls(api, "GetSubscription").map((r) => r.billingAccountId),
    ).toEqual([ACCOUNT_ID, ACCOUNT_ID]);
    expect(calls(api, "GetBalance")).toHaveLength(0);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();

    // The webhook confirms the payment between two polls.
    confirm(api);
    api.calls.length = 0;
    await advance(POLL_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(topUpDisabled()).toBe(false);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(calls(api, "GetBalance").length).toBeGreaterThan(0);

    // The wait for late credit ends, and no timer remains.
    await advance(CREDIT_WAIT_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("credit posted after the activation appears without a reload", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    activate(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(balanceNow()).toBe("12,345.678 credits");
    expect(grantCount()).toBe(2);

    // The page keeps reading the balance of this account only.
    api.calls.length = 0;
    await advance(POLL_MS * 3);
    expect(api.calls.map((call) => call.method)).toContain("GetBalance");
    for (const call of api.calls) {
      expect(call.method).toBe("GetBalance");
      expect(call.request.billingAccountId).toBe(ACCOUNT_ID);
    }
    expect(balanceNow()).toBe("12,345.678 credits");

    postCredit(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(grantCount()).toBe(3);
  });

  test("the wait for credit ends when a payment adds none", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    activate(api);
    await advance(POLL_MS);
    await advance(CREDIT_WAIT_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
    expect(balanceNow()).toBe("12,345.678 credits");
  });

  test("the wait for credit does not follow the user to another account", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    addBillingAccounts(api, 1);
    const secondId = [...api.accounts.keys()].find((id) => id !== ACCOUNT_ID)!;
    activate(api);
    await advance(POLL_MS);
    await act(async () => {
      window.history.pushState(null, "", `/billing/${secondId}`);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("unmounting stops the wait for credit", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    activate(api);
    await advance(POLL_MS);
    cleanup();
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("a first balance read from before the confirmation cannot satisfy the refresh", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.PENDING,
      cancelAtPeriodEnd: false,
    };
    // Hold the first GetBalance of the page: its response is computed before
    // the payment, and no balance is cached while it is held.
    const unary = api.transport.unary.bind(api.transport);
    let releaseFirst!: () => void;
    const gate = new Promise<void>((resolve) => {
      releaseFirst = resolve;
    });
    let held = false;
    api.transport.unary = async (method, ...args) => {
      const response = await unary(method, ...args);
      if (method.name === "GetBalance" && !held) {
        held = true;
        await gate;
      }
      return response;
    };
    rs.useFakeTimers({
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
      ],
    });
    renderApp(ACCOUNT_PATH, { api });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(calls(api, "GetBalance")).toHaveLength(1);
    expect(balanceNow()).toBeUndefined();

    confirm(api);
    api.calls.length = 0;
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    // The transition started a new read instead of reusing the held one.
    expect(calls(api, "GetBalance").length).toBeGreaterThan(0);
    expect(balanceNow()).toBe("22,345.678 credits");

    // The old response arrives late and does not replace the fresh balance.
    releaseFirst();
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
  });

  test("an admin can top up after the confirmation", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING, {
      userId: ADMIN,
    });
    expect(topUpDisabled()).toBe(true);
    confirm(api);
    await advance(POLL_MS);
    expect(topUpDisabled()).toBe(false);
  });

  test("a reload while PENDING polls from the initial load", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    expect(calls(api, "GetSubscription")).toHaveLength(1);
    await advance(POLL_MS);
    expect(calls(api, "GetSubscription")).toHaveLength(2);
    confirm(api);
    await advance(POLL_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
  });

  test("no timer is scheduled for a subscription that is not PENDING", async () => {
    for (const status of [
      SubscriptionStatus.ACTIVE,
      SubscriptionStatus.NONE,
      SubscriptionStatus.CANCELED,
    ]) {
      const api = await renderPending(status);
      api.calls.length = 0;
      await advance(POLL_MS * 5);
      expect(api.calls).toEqual([]);
      cleanup();
      rs.useRealTimers();
    }
  });

  test("a return from the hosted checkout to an ACTIVE subscription waits for late credit once", async () => {
    // The checkout leaves the app, so the return is a new first load.
    const checkout = fakeCheckout();
    await renderPending(SubscriptionStatus.NONE, { checkout });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Start subscription" }),
      );
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
    cleanup();
    rs.useRealTimers();

    const api = await renderPending(SubscriptionStatus.ACTIVE);
    expect(balanceNow()).toBe("12,345.678 credits");
    postCredit(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(grantCount()).toBe(3);
    await advance(CREDIT_WAIT_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
    cleanup();
    rs.useRealTimers();

    // The return is settled: another load of the page starts no wait.
    const later = await renderPending(SubscriptionStatus.ACTIVE);
    later.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(later.calls).toEqual([]);
  });

  test("a payment in the open checkout updates the page that started it", async () => {
    const checkout = fakeCheckout();
    const api = await renderPending(SubscriptionStatus.NONE, { checkout });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Start subscription" }),
      );
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    confirm(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(topUpDisabled()).toBe(false);
    expect(balanceNow()).toBe("22,345.678 credits");
    await advance(CREDIT_WAIT_MS);
    const settledOffset = api.calls.length;
    await advance(POLL_MS * 5);
    expect(api.calls.slice(settledOffset)).toEqual([]);
  });

  test("an unpaid checkout stays pending with reads only", async () => {
    const checkout = fakeCheckout();
    const api = await renderPending(SubscriptionStatus.NONE, { checkout });
    const startingBalance = balanceNow();
    expect(startingBalance).toBe("12,345.678 credits");

    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Start subscription" }),
      );
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(calls(api, "StartSubscription")).toEqual([
      expect.objectContaining({ billingAccountId: ACCOUNT_ID }),
    ]);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);

    api.calls.length = 0;
    for (let interval = 0; interval < 5; interval++) {
      await advance(POLL_MS);
      expect(api.calls).toHaveLength(interval + 1);
      expect(api.calls[interval]).toEqual({
        method: "GetSubscription",
        request: expect.objectContaining({ billingAccountId: ACCOUNT_ID }),
      });
    }
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    expect(topUpDisabled()).toBe(true);
    expect(balanceNow()).toBe(startingBalance);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
  });

  test("unmounting stops the polling", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    await advance(POLL_MS);
    cleanup();
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("a transient Unavailable during polling does not stop it", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    api.failNext.set(
      "GetSubscription",
      new ConnectError("try again", Code.Unavailable),
    );
    await advance(POLL_MS);
    // The next poll succeeds and sees the confirmation.
    confirm(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(topUpDisabled()).toBe(false);
    expect(balanceNow()).toBe("22,345.678 credits");
  });
});

describe("top-up", () => {
  async function openTopUp() {
    await click(await screen.findByRole("button", { name: "Top up" }));
    await settle(60);
    return screen.getByRole("textbox", { name: "Amount (credits)" });
  }

  test("tells the accepted amount syntax with an example the field accepts", async () => {
    await renderAccount();
    const input = await openTopUp();
    const dialog = screen.getByRole("dialog");
    const guidance = /Enter credits in multiples of 10, for example 25,000\./;
    expect(within(dialog).getByText(guidance)).toBeTruthy();
    await type(input, "25,000");
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await settle(60);
    expect(screen.queryByText(/Enter at (least|most)/)).toBeNull();
  });

  test("focuses the amount and checks the minimum, maximum and whole cents before sending", async () => {
    const { api } = await renderAccount();
    const input = await openTopUp();
    expect(document.activeElement).toBe(input);
    for (const [value, message] of [
      ["24990", "Enter at least 25,000."],
      ["10000010", "Enter at most 10,000,000."],
      ["25001", "Enter a multiple of 10 credits."],
      ["abc", "Enter a credit amount, for example 25,000."],
    ] as const) {
      await type(input, value);
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Top up",
        }),
      );
      expect(screen.getByText(message)).toBeTruthy();
    }
    expect(calls(api, "CreateTopUp")).toHaveLength(0);
  });

  test("sends bigint micro-USD and reuses the idempotency key for retries of one top-up", async () => {
    const { api } = await renderAccount();
    const input = await openTopUp();
    await type(input, "25500");
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("Paddle is unavailable", Code.Unavailable),
    );
    const dialog = screen.getByRole("dialog");
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await settle(60);
    expect(within(dialog).getByRole("alert")).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Retry top-up" }));
    await settle(60);
    const requests = calls(api, "CreateTopUp");
    expect(requests).toHaveLength(2);
    expect(requests[0]).toEqual(
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        amountUsdMicros: 25_500_000n,
        idempotencyKey: expect.stringMatching(UUID_V7),
      }),
    );
    // The API rejects a reused key with another payload, so a retry must send
    // the same account, amount and key.
    expect({
      billingAccountId: requests[1]!.billingAccountId,
      amountUsdMicros: requests[1]!.amountUsdMicros,
      idempotencyKey: requests[1]!.idempotencyKey,
    }).toEqual({
      billingAccountId: requests[0]!.billingAccountId,
      amountUsdMicros: requests[0]!.amountUsdMicros,
      idempotencyKey: requests[0]!.idempotencyKey,
    });
    expect(screen.queryByRole("dialog")).toBeNull();
    // A new top-up of the same amount gets a new key.
    await type(await openTopUp(), "25500");
    await click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Top up",
      }),
    );
    await settle(60);
    const third = calls(api, "CreateTopUp")[2]!;
    expect(third.amountUsdMicros).toBe(25_500_000n);
    expect(third.idempotencyKey).toMatch(UUID_V7);
    expect(third.idempotencyKey).not.toBe(requests[0]!.idempotencyKey);
  });

  test("a payment that the bank must confirm links to its page and stays open until a retry", async () => {
    const { api } = await renderAccount();
    const input = await openTopUp();
    await type(input, "26750");
    api.topUpPaymentUrls = [
      "https://payments.test/pay/first",
      "https://payments.test/pay/second",
    ];
    const dialog = screen.getByRole("dialog");
    const link = () =>
      within(dialog).queryByRole("link", { name: "Confirm payment" });
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await settle(60);
    expect(within(dialog).getByRole("status").textContent).toContain(
      "Your bank wants you to confirm the $26.75 payment.",
    );
    expect(link()?.getAttribute("href")).toBe(
      "https://payments.test/pay/first",
    );
    expect(link()?.getAttribute("target")).toBe("_blank");
    expect(link()?.getAttribute("rel")).toBe("noopener noreferrer");
    expect(screen.queryByText(/Paddle accepted the 26,750 credits/)).toBeNull();

    // The link expires. A retry of the same top-up returns a new one.
    const retry = () =>
      click(within(dialog).getByRole("button", { name: "Retry top-up" }));
    await retry();
    await settle(60);
    expect(link()?.getAttribute("href")).toBe(
      "https://payments.test/pay/second",
    );

    // The customer confirmed the payment, so the next retry is accepted.
    await retry();
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      screen.getByText(/Paddle accepted the 26,750 credits top-up/),
    ).toBeTruthy();
    const keys = calls(api, "CreateTopUp").map((r) => r.idempotencyKey);
    expect(keys).toHaveLength(3);
    expect(new Set(keys).size).toBe(1);
  });
});

describe("usage", () => {
  test("shows the monthly summary with sub-cent costs and the ledger", async () => {
    // Pin only the clock, at the first day of a UTC month that follows a
    // different year, so the component, the fake API and the assertions agree
    // on the month. Timers stay real so requests and effects settle normally;
    // the file-level afterEach restores the real clock, also on a failure.
    rs.useFakeTimers({
      now: new Date("2027-01-01T12:00:00Z"),
      toFake: ["Date"],
    });
    const { api } = await renderAccount(VIEWER);
    await openTab("Usage");
    expect((await screen.findByLabelText("Usage total")).textContent).toBe(
      "1,254.567 credits",
    );
    const table = screen.getByRole("table");
    expect(table.textContent).toContain("Relay egress");
    expect(table.textContent).toContain("1,048,576 bytes");
    expect(table.textContent).toContain("4.567 credits");
    expect(table.textContent).toContain("12,000 calls");
    const ledger = screen.getByRole("list", { name: "Ledger entries" });
    expect(ledger.textContent).toContain("-0.123 credits");
    expect(ledger.textContent).toContain("OwnSand · org-1 · Relay egress");
    expect(ledger.textContent).toContain("+10,000 credits");
    // An earlier month.
    expect(
      (screen.getByRole("button", { name: "Next month" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    await click(screen.getByRole("button", { name: "Previous month" }));
    await settle(60);
    expect(await screen.findByText("No usage in this month")).toBeTruthy();
    expect(screen.getByLabelText("Usage total").textContent).toBe("0 credits");
    expect(pageTokens(api, "ListUsageSummary")).toEqual(["", ""]);
    const months = calls(api, "ListUsageSummary");
    expect(months[0]).toEqual(
      expect.objectContaining({ year: 2027, month: 1 }),
    );
    expect(months.at(-1)).toEqual(
      expect.objectContaining({ year: 2026, month: 12 }),
    );
  });
});

describe("organizations", () => {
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
          .getByRole("link", { name: /Open in OwnSand/ })
          .getAttribute("href"),
      ).toContain(`/orgs/${id}/ownsand/settings`);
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

describe("invoices", () => {
  function invoiceButtonName(transactionId: string) {
    const date = new Date("2026-11-01T00:00:00Z").toLocaleDateString("en", {
      dateStyle: "medium",
    });
    return `Open invoice dated ${date} for $25.00 (transaction ${transactionId})`;
  }

  /** Stands in for the blank tab that the click reserves. */
  function fakeTab() {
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

    const tabs: ReturnType<typeof fakeTab>[] = [];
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
      opened: ReturnType<typeof fakeTab> | null,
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

describe("members", () => {
  test("the owner manages admins and viewers but not the owner row", async () => {
    await renderAccount();
    await openTab("Members");
    const list = await screen.findByRole("list", { name: "Members" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[1]!.textContent).toContain("Olivia Owner");
    expect(within(rows[1]!).queryByRole("button")).toBeNull();
    expect(
      within(rows[0]!).getByRole("button", { name: "Make owner" }),
    ).toBeTruthy();
    expect(
      within(rows[2]!).getByRole("button", { name: "Remove" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("combobox", { name: "Role of Vera Viewer" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Leave billing account" }),
    ).toBeNull();
  });

  test("an admin cannot transfer ownership but can leave", async () => {
    await renderAccount(ADMIN);
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    expect(screen.queryByRole("button", { name: "Make owner" })).toBeNull();
    expect(
      screen.getByRole("button", { name: "Leave billing account" }),
    ).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Invitations" })).toBeTruthy();
  });

  test("a viewer sees members read-only and can leave", async () => {
    const { api } = await renderAccount(VIEWER);
    await openTab("Members");
    const list = await screen.findByRole("list", { name: "Members" });
    expect(within(list).queryByRole("button")).toBeNull();
    expect(within(list).queryByRole("combobox")).toBeNull();
    expect(screen.queryByRole("heading", { name: "Invitations" })).toBeNull();
    expect(calls(api, "ListInvitations")).toHaveLength(0);
    await click(screen.getByRole("button", { name: "Leave billing account" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Leave billing account" }),
    );
    await settle(60);
    expect(calls(api, "RemoveMember")).toEqual([
      expect.objectContaining({ userId: VIEWER }),
    ]);
    expect(window.location.pathname).toBe("/billing");
  });

  test.each([
    ["a viewer", VIEWER],
    ["an admin", ADMIN],
  ])(
    "%s who leaves never sees the not-found notice and the account is gone from the list",
    async (_role, userId) => {
      const { api } = await renderAccount(userId);
      await openTab("Members");
      await screen.findByRole("list", { name: "Members" });
      // Record the not-found text at every DOM change and at the navigation
      // itself, so that a flash between the removal and the navigation counts.
      const notFound =
        "This item was not found, or you no longer have access to it.";
      const seen: string[] = [];
      const record = (where: string) => {
        if (document.body.textContent?.includes(notFound)) seen.push(where);
      };
      const observer = new MutationObserver(() => record("mutation"));
      observer.observe(document.body, {
        childList: true,
        subtree: true,
        characterData: true,
      });
      const pushState = window.history.pushState.bind(window.history);
      window.history.pushState = (...args) => {
        record("navigation");
        pushState(...args);
      };
      // Hold the account request that a refresh would send. The page must not
      // wait for it: the user cannot read the account any more, so the request
      // can only fail with the not-found notice.
      const held = holdAcceptance();
      api.gates.set("GetBillingAccount", held.promise);
      try {
        await click(
          screen.getByRole("button", { name: "Leave billing account" }),
        );
        const dialog = await screen.findByRole("alertdialog");
        await click(
          within(dialog).getByRole("button", { name: "Leave billing account" }),
        );
        await settle(100);
        expect(calls(api, "RemoveMember")).toHaveLength(1);
        expect(window.location.pathname).toBe("/billing");
        held.resolve();
        await settle(100);
        expect(await screen.findByText("No billing accounts yet")).toBeTruthy();
        expect(
          screen.queryByRole("link", { name: /Acme Robotics/ }),
        ).toBeNull();
        expect(seen).toEqual([]);
      } finally {
        observer.disconnect();
        window.history.pushState = pushState;
      }
      expect(calls(api, "RemoveMember")).toEqual([
        expect.objectContaining({ userId }),
      ]);
    },
  );

  test("a failed leave shows its error in the dialog and does not navigate", async () => {
    const { api } = await renderAccount(VIEWER);
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    api.failNext.set(
      "RemoveMember",
      new ConnectError("the owner cannot leave", Code.FailedPrecondition),
    );
    await click(screen.getByRole("button", { name: "Leave billing account" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Leave billing account" }),
    );
    await settle(60);
    expect(within(dialog).getByRole("alert")).toBeTruthy();
    expect(window.location.pathname).toBe(`${ACCOUNT_PATH}/members`);
    expect(screen.getByRole("alertdialog")).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Members", level: 1 }),
    ).toBeTruthy();
  });

  test("changes a role between admin and viewer", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    const listed = calls(api, "ListMembers").length;
    await click(
      await screen.findByRole("combobox", { name: "Role of Vera Viewer" }),
    );
    await click(screen.getByRole("option", { name: "Admin" }));
    await settle(60);
    expect(calls(api, "UpdateMemberRole")).toEqual([
      expect.objectContaining({ userId: VIEWER, role: 2 }),
    ]);
    expect(calls(api, "ListMembers").length).toBeGreaterThan(listed);
  });

  test("removes a member and transfers ownership after confirmation", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    const list = await screen.findByRole("list", { name: "Members" });
    const listed = () => calls(api, "ListMembers").length;
    let before = listed();
    await click(within(list).getAllByRole("button", { name: "Remove" })[1]!);
    let dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Remove member" }));
    await settle(60);
    expect(calls(api, "RemoveMember")).toEqual([
      expect.objectContaining({ userId: VIEWER }),
    ]);
    // The member list is refreshed and no longer shows the removed member.
    expect(listed()).toBeGreaterThan(before);
    expect(
      within(await screen.findByRole("list", { name: "Members" })).queryByText(
        /Vera Viewer/,
      ),
    ).toBeNull();
    before = listed();
    await click(screen.getByRole("button", { name: "Make owner" }));
    dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Transfer ownership" }),
    );
    await settle(60);
    expect(calls(api, "TransferOwnership")).toEqual([
      expect.objectContaining({ userId: ADMIN }),
    ]);
    expect(listed()).toBeGreaterThan(before);
  });

  test("invites by email: focuses the email, checks it and sends the role", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    const pending = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(pending.textContent).toContain("pending@example.com");
    await click(screen.getByRole("button", { name: "Invite by email" }));
    await settle(60);
    const dialog = screen.getByRole("dialog", { name: "Invite by email" });
    const email = within(dialog).getByRole("textbox", { name: "Email" });
    const send = within(dialog).getByRole("button", {
      name: "Send invitation",
    });
    expect(document.activeElement).toBe(email);
    for (const malformed of [
      "not-an-email",
      "a..b@example.test",
      "<a@b>",
      "‹a@b›",
    ]) {
      await type(email, malformed);
      await click(send);
      expect(
        within(dialog).getByText(
          "Enter an email address like name@example.com.",
        ),
      ).toBeTruthy();
      expect(email.getAttribute("aria-invalid")).toBe("true");
      expect(calls(api, "CreateInvitation")).toHaveLength(0);
    }
    await type(email, " a.b@example.test ");
    await click(send);
    await settle(60);
    expect(calls(api, "CreateInvitation")).toEqual([
      expect.objectContaining({ email: "a.b@example.test", role: 3 }),
    ]);
    expect(
      (await screen.findByRole("list", { name: "Pending invitations" }))
        .textContent,
    ).toContain("a.b@example.test");
  });

  test("revokes a pending invitation", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Pending invitations" });
    await click(screen.getByRole("button", { name: "Revoke" }));
    await settle(60);
    expect(calls(api, "RevokeInvitation")).toHaveLength(1);
    expect(await screen.findByText("No pending invitations")).toBeTruthy();
  });
});

describe("invitation acceptance", () => {
  test("removes the token from the address and keeps it only for the sign-in redirect", async () => {
    const { signIns } = renderApp(
      `/billing/invitations/accept#token=${INVITATION_TOKEN}`,
      { signedIn: false },
    );
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();
    await click(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    );
    expect(signIns).toHaveLength(1);
    expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
  });

  test("accepts the pending token after sign-in, deletes it and opens the account", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    const api = createFakeApi();
    api.userId = OUTSIDER;
    renderApp("/billing/invitations/accept", { api });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    await settle(60);
    expect(calls(api, "AcceptInvitation")).toEqual([
      expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
    ]);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.location.pathname).toBe(ACCOUNT_PATH);
    expect(
      await screen.findByRole("heading", { name: "Acme Robotics", level: 1 }),
    ).toBeTruthy();
  });

  test("a failure shows the error and still deletes the stored token", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    // The owner is a member already; give them the invited address so that the
    // recipient check passes and the membership check fails.
    const api = createFakeApi();
    api.userEmails.set(OWNER, OUTSIDER_EMAIL);
    renderApp("/billing/invitations/accept", { api });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    await settle(60);
    expect(await screen.findByText(/already a member/)).toBeTruthy();
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("a replacement invitation survives the sign-in redirect after an ended session", async () => {
    pendingInvitation.save(EARLIER_INVITATION_TOKEN);
    const api = createFakeApi();
    api.userId = OUTSIDER;
    api.failNext.set(
      "AcceptInvitation",
      new ConnectError("token expired", Code.Unauthenticated),
    );
    const { signIns } = renderApp("/billing/invitations/accept", { api });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    await settle(60);
    // The failed attempt deleted the stored token.
    expect(pendingInvitation.read()).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    await click(screen.getByRole("button", { name: "Sign in with Delino" }));
    expect(signIns).toHaveLength(1);
    expect(pendingInvitation.read()).toBe(EARLIER_INVITATION_TOKEN);

    await act(async () => {
      window.location.hash = `token=${INVITATION_TOKEN}`;
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
    expect(afterSignInPath()).toBe("/billing/invitations/accept");
    expect(calls(api, "AcceptInvitation")).toEqual([
      expect.objectContaining({ invitationToken: EARLIER_INVITATION_TOKEN }),
    ]);
    cleanup();
    renderApp("/billing/invitations/accept", { api });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    await settle(60);
    expect(calls(api, "AcceptInvitation")).toEqual([
      expect.objectContaining({ invitationToken: EARLIER_INVITATION_TOKEN }),
      expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
    ]);
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("an ended session shows a sign-in failure and keeps the token for a retry", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    const api = createFakeApi();
    api.userId = OUTSIDER;
    api.failNext.set(
      "AcceptInvitation",
      new ConnectError("token expired", Code.Unauthenticated),
    );
    const { signIns } = renderApp("/billing/invitations/accept", {
      api,
      signInFailed: true,
    });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    await settle(60);
    expect(
      screen
        .getByText(
          "Sign-in did not start. Check your connection and try again.",
        )
        .getAttribute("role"),
    ).toBe("alert");
    const signIn = screen.getByRole("button", {
      name: "Sign in with Delino",
    }) as HTMLButtonElement;
    expect(signIn.disabled).toBe(false);
    await click(signIn);
    expect(signIns).toHaveLength(1);
    expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
  });

  test("a new link drops the stored token of an earlier link", async () => {
    pendingInvitation.save(EARLIER_INVITATION_TOKEN);
    renderApp(`/billing/invitations/accept#token=${INVITATION_TOKEN}`);
    expect(
      await screen.findByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();
    cleanup();
    renderApp("/billing/invitations/accept");
    expect(await screen.findByText(/needs the link/)).toBeTruthy();
  });

  test("accepts the new link and not the stored token of an earlier link", async () => {
    const api = createFakeApi();
    api.userId = OUTSIDER;
    api.addInvitationToken(
      EARLIER_INVITATION_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.ADMIN,
      OUTSIDER_EMAIL,
    );
    pendingInvitation.save(EARLIER_INVITATION_TOKEN);
    renderApp(`/billing/invitations/accept#token=${INVITATION_TOKEN}`, { api });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    await settle(60);
    expect(calls(api, "AcceptInvitation")).toEqual([
      expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
    ]);
  });

  test("a link opened while the page is shown drops the stored token of an earlier link", async () => {
    pendingInvitation.save(EARLIER_INVITATION_TOKEN);
    renderApp("/billing/invitations/accept");
    expect(
      await screen.findByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
    await act(async () => {
      window.location.hash = `token=${INVITATION_TOKEN}`;
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    await settle(30);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.location.hash).toBe("");
    cleanup();
    renderApp("/billing/invitations/accept");
    expect(await screen.findByText(/needs the link/)).toBeTruthy();
  });

  test("a replacement link opened while an earlier request is pending can be accepted once", async () => {
    const api = createFakeApi();
    api.userId = OUTSIDER;
    api.addInvitationToken(
      EARLIER_INVITATION_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.ADMIN,
      OUTSIDER_EMAIL,
    );
    // Hold the request of the earlier link so that it stays pending.
    const held = holdAcceptance();
    api.gates.set(`AcceptInvitation:${EARLIER_INVITATION_TOKEN}`, held.promise);
    renderApp(`/billing/invitations/accept#token=${EARLIER_INVITATION_TOKEN}`, {
      api,
    });
    await click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
    expect(calls(api, "AcceptInvitation")).toEqual([
      expect.objectContaining({ invitationToken: EARLIER_INVITATION_TOKEN }),
    ]);
    await act(async () => {
      window.location.hash = `token=${INVITATION_TOKEN}`;
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    await settle(30);
    const accept = screen.getByRole("button", {
      name: "Accept invitation",
    }) as HTMLButtonElement;
    expect(accept.disabled).toBe(false);
    expect(accept.getAttribute("aria-disabled")).not.toBe("true");
    // Two quick clicks send one request.
    await act(async () => {
      fireEvent.click(accept);
      fireEvent.click(accept);
    });
    await settle(60);
    expect(calls(api, "AcceptInvitation")).toEqual([
      expect.objectContaining({ invitationToken: EARLIER_INVITATION_TOKEN }),
      expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
    ]);
    expect(window.location.pathname).toBe(ACCOUNT_PATH);
    // The late result of the earlier request changes nothing on screen.
    held.resolve();
    await settle(60);
    expect(window.location.pathname).toBe(ACCOUNT_PATH);
    expect(calls(api, "AcceptInvitation")).toHaveLength(2);
  });

  test("keeps a replacement fragment readable when success comes before hashchange", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    api.userId = OUTSIDER;
    const earlierAccountId = [...api.accounts.keys()].find(
      (id) => id !== ACCOUNT_ID,
    )!;
    api.addInvitationToken(
      EARLIER_INVITATION_TOKEN,
      earlierAccountId,
      BillingAccountRole.ADMIN,
      OUTSIDER_EMAIL,
    );
    const held = holdAcceptance();
    api.gates.set(`AcceptInvitation:${EARLIER_INVITATION_TOKEN}`, held.promise);
    pendingInvitation.save(EARLIER_INVITATION_TOKEN);
    // Happy DOM delivers hashchange for replaceState. Hold the event here
    // so the fixture can settle the request before notifying the page.
    const holdHashChange = (event: Event) => event.stopImmediatePropagation();
    window.addEventListener("hashchange", holdHashChange);
    try {
      renderApp(INVITATION_PATH, { api });
      const accept = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      await click(accept);
      expect(accept.hasAttribute("data-pending")).toBe(true);
      const replacementHash = `#token=${INVITATION_TOKEN}`;
      window.history.replaceState(null, "", replacementHash);
      held.resolve();
      await waitFor(() =>
        expect(accept.hasAttribute("data-pending")).toBe(false),
      );
      expect(window.location.pathname).toBe(INVITATION_PATH);
      expect(window.location.hash).toBe(replacementHash);
      expect(pendingInvitation.read()).toBe(EARLIER_INVITATION_TOKEN);
      window.removeEventListener("hashchange", holdHashChange);
      await act(async () =>
        window.dispatchEvent(new HashChangeEvent("hashchange")),
      );
      expect(window.location.hash).toBe("");
      expect(pendingInvitation.read()).toBeUndefined();
      const replacement = screen.getByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      expect(replacement).not.toBe(accept);
      await click(replacement);
      await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
      expect(window.location.pathname).toBe(ACCOUNT_PATH);
      expect(calls(api, "AcceptInvitation")).toEqual([
        expect.objectContaining({ invitationToken: EARLIER_INVITATION_TOKEN }),
        expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
      ]);
    } finally {
      held.resolve();
      window.removeEventListener("hashchange", holdHashChange);
    }
  });

  test("a success from an earlier visit of the same page keeps the route, history and stored token", async () => {
    const api = createFakeApi();
    api.userId = OUTSIDER;
    const held = holdAcceptance();
    api.gates.set(`AcceptInvitation:${INVITATION_TOKEN}`, held.promise);
    const queryClient = createQueryClient();
    // A cached list that the accepted invitation must mark stale.
    const listKey = createConnectQueryKey({
      schema: BillingAccountService.method.listBillingAccounts,
      cardinality: undefined,
    });
    queryClient.setQueryData([...listKey, "cached"], { billingAccounts: [] });
    const isListStale = () =>
      queryClient
        .getQueryCache()
        .findAll({ queryKey: listKey, exact: false })
        .every((query) => query.state.isInvalidated);
    renderApp(`${INVITATION_PATH}#token=${INVITATION_TOKEN}`, {
      api,
      queryClient,
    });
    const accept = await screen.findByRole<HTMLButtonElement>("button", {
      name: "Accept invitation",
    });
    await click(accept);
    expect(accept.hasAttribute("data-pending")).toBe(true);
    expect(isListStale()).toBe(false);

    // Leave and return inside one batched update: React never renders the
    // billing route, so the invitation page stays mounted for the new visit.
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Not now" }));
      window.history.replaceState(null, "", INVITATION_PATH);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    const historyLength = window.history.length;
    // A stored token of the new visit must survive the earlier result.
    pendingInvitation.save(EARLIER_INVITATION_TOKEN);
    expect(window.location.pathname).toBe(INVITATION_PATH);
    expect(
      screen.getByRole("heading", { name: "Join the billing account" }),
    ).toBeTruthy();

    held.resolve();
    // The request settled and the page handled it: the button is usable again.
    await waitFor(() =>
      expect(accept.hasAttribute("data-pending")).toBe(false),
    );
    // The joined membership still refreshes the account list.
    await waitFor(() => expect(isListStale()).toBe(true));
    expect(window.location.pathname).toBe(INVITATION_PATH);
    expect(window.history.length).toBe(historyLength);
    expect(pendingInvitation.read()).toBe(EARLIER_INVITATION_TOKEN);
    expect(
      screen.queryByRole("heading", { name: "Acme Robotics", level: 1 }),
    ).toBeNull();
  });

  test.each([false, true])(
    "a replacement link can be accepted when incomplete success arrives before opening it: %s",
    async (completeFirst) => {
      const api = createFakeApi();
      const held = holdAcceptance();
      const accepted: string[] = [];
      api.transport = createRouterTransport(({ service }) => {
        service(BillingAccountService, {
          async acceptInvitation({ invitationToken }) {
            accepted.push(invitationToken);
            if (invitationToken === EARLIER_INVITATION_TOKEN) {
              await held.promise;
              return {};
            }
            return { billingAccount: { billingAccountId: ACCOUNT_ID } };
          },
        });
      });
      pendingInvitation.save(EARLIER_INVITATION_TOKEN);
      const { queryClient } = renderApp(INVITATION_PATH, { api });
      const main = within(screen.getByRole("main"));
      try {
        await click(screen.getByRole("button", { name: "Accept invitation" }));
        expect(accepted).toEqual([EARLIER_INVITATION_TOKEN]);
        if (completeFirst) {
          held.resolve();
          expect((await main.findByRole("alert")).textContent).toBe(
            "You may have joined the billing account.",
          );
          expect(pendingInvitation.read()).toBeUndefined();
        }
        await act(async () => {
          window.history.replaceState(null, "", `#token=${INVITATION_TOKEN}`);
          window.dispatchEvent(new HashChangeEvent("hashchange"));
        });
        held.resolve();
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
        expect(main.queryByRole("alert")).toBeNull();
        expect(window.location.pathname).toBe(INVITATION_PATH);
        const replacement = screen.getByRole("button", {
          name: "Accept invitation",
        });
        await click(replacement);
        expect(window.location.pathname).toBe(ACCOUNT_PATH);
        expect(accepted).toEqual([EARLIER_INVITATION_TOKEN, INVITATION_TOKEN]);
      } finally {
        held.resolve();
      }
    },
  );

  test.each([INVITATION_TOKEN, "bai_missing"])(
    "refreshes the open billing list only if the held acceptance succeeds (%s)",
    async (token) => {
      const api = createFakeApi();
      api.userId = OUTSIDER;
      const held = holdAcceptance();
      api.gates.set(`AcceptInvitation:${token}`, held.promise);
      const { queryClient } = renderApp(`${INVITATION_PATH}#token=${token}`, {
        api,
      });
      try {
        await click(screen.getByRole("button", { name: "Accept invitation" }));
        expect(queryClient.isMutating()).toBe(1);
        await click(screen.getByRole("link", { name: "Not now" }));
        await screen.findByText("No billing accounts yet");
        expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
        const historyLength = window.history.length;
        held.resolve();
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
        if (token === INVITATION_TOKEN) {
          await screen.findByRole("link", { name: /Acme Robotics.*Viewer/ });
          expect(calls(api, "ListBillingAccounts")).toHaveLength(2);
        } else {
          expect(screen.getByText("No billing accounts yet")).toBeTruthy();
          expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
        }
        expect(calls(api, "AcceptInvitation")).toHaveLength(1);
        expect(window.location.pathname).toBe("/billing");
        expect(window.history.length).toBe(historyLength);
      } finally {
        held.resolve();
      }
    },
  );

  test.each([INVITATION_TOKEN, "bai_missing"])(
    "replaces the pending first billing list read only if acceptance succeeds (%s)",
    async (token) => {
      const api = createFakeApi();
      api.userId = OUTSIDER;
      const firstRead = holdFirstBillingAccountRead(api);
      const held = holdAcceptance();
      api.gates.set(`AcceptInvitation:${token}`, held.promise);
      const queryClient = createQueryClient();
      renderApp(`${INVITATION_PATH}#token=${token}`, { api, queryClient });

      try {
        await click(screen.getByRole("button", { name: "Accept invitation" }));
        expect(queryClient.isMutating()).toBe(1);
        await click(screen.getByRole("link", { name: "Not now" }));
        await firstRead.captured;
        expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
        const historyLength = window.history.length;
        const joined = { name: /Acme Robotics.*Viewer/ };

        held.resolve();
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
        if (token === INVITATION_TOKEN) {
          await screen.findByRole("link", joined);
        }
        firstRead.release();
        await settle();

        if (token === INVITATION_TOKEN) {
          expect(screen.getByRole("link", joined)).toBeTruthy();
          expect(calls(api, "ListBillingAccounts")).toHaveLength(2);
        } else {
          await screen.findByText("No billing accounts yet");
          expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
        }
        expect(calls(api, "AcceptInvitation")).toEqual([
          expect.objectContaining({ invitationToken: token }),
        ]);
        expect(window.location.pathname).toBe("/billing");
        expect(window.history.length).toBe(historyLength);
      } finally {
        held.resolve();
        firstRead.release();
      }
    },
  );

  test.each([
    { outcome: "succeeds", registered: true },
    { outcome: "fails", registered: false },
  ])(
    "a replacement link keeps its stored token for the sign-in return when the earlier request $outcome meanwhile",
    async ({ registered }) => {
      const api = createFakeApi();
      // The earlier link joins another account, so its late success cannot
      // block the acceptance of the replacement link.
      addBillingAccounts(api, 1);
      const earlierAccountId = [...api.accounts.keys()].find(
        (id) => id !== ACCOUNT_ID,
      )!;
      const earlierInvitationId = registered
        ? api.addInvitationToken(
            EARLIER_INVITATION_TOKEN,
            earlierAccountId,
            BillingAccountRole.ADMIN,
            OUTSIDER_EMAIL,
          )
        : undefined;
      api.userId = OUTSIDER;
      // Hold the request of the earlier link so that it settles after the
      // replacement link started its sign-in redirect.
      const held = holdAcceptance();
      api.gates.set(
        `AcceptInvitation:${EARLIER_INVITATION_TOKEN}`,
        held.promise,
      );
      const { signIns } = renderApp(
        `/billing/invitations/accept#token=${EARLIER_INVITATION_TOKEN}`,
        { api },
      );
      await click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
      // The session of the replacement link has ended.
      api.failNext.set(
        "AcceptInvitation",
        new ConnectError("token expired", Code.Unauthenticated),
      );
      await act(async () => {
        window.location.hash = `token=${INVITATION_TOKEN}`;
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      });
      await settle(30);
      await click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
      await settle(30);
      await click(screen.getByRole("button", { name: "Sign in with Delino" }));
      expect(signIns).toHaveLength(1);
      expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);

      // The earlier request settles during the sign-in redirect.
      held.resolve();
      await settle(60);
      const earlierAccount = api.accounts.get(earlierAccountId)!;
      expect(
        earlierAccount.members.find((member) => member.userId === OUTSIDER)
          ?.role,
      ).toBe(registered ? BillingAccountRole.ADMIN : undefined);
      expect(
        earlierAccount.invitations.find(
          (invitation) => invitation.invitationId === earlierInvitationId,
        )?.state,
      ).toBe(registered ? InvitationState.ACCEPTED : undefined);
      expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
      expect(window.location.pathname).toBe("/billing/invitations/accept");

      // The sign-in return opens the invitation route, and the next
      // acceptance submits the replacement token.
      expect(afterSignInPath()).toBe("/billing/invitations/accept");
      cleanup();
      renderApp("/billing/invitations/accept", { api });
      await click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
      await settle(60);
      expect(calls(api, "AcceptInvitation")).toEqual([
        expect.objectContaining({ invitationToken: EARLIER_INVITATION_TOKEN }),
        expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
        expect.objectContaining({ invitationToken: INVITATION_TOKEN }),
      ]);
      expect(window.location.pathname).toBe(ACCOUNT_PATH);
      expect(pendingInvitation.read()).toBeUndefined();
    },
  );

  test("keeps the stored token for the sign-in return when the fragment is empty", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    renderApp("/billing/invitations/accept", { signedIn: false });
    expect(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    ).toBeTruthy();
    expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
  });

  test("leaving the invitation flow deletes the stored token", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    renderApp("/billing/invitations/accept");
    await click(await screen.findByRole("link", { name: "Not now" }));
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test.each(["/billing", "/", ACCOUNT_PATH, "/unknown"])(
    "a fresh load of %s deletes the stored token of an abandoned redirect",
    async (path) => {
      pendingInvitation.save(INVITATION_TOKEN);
      renderApp(path, { signedIn: false });
      expect(pendingInvitation.read()).toBeUndefined();
      await settle();
      expect(pendingInvitation.read()).toBeUndefined();
    },
  );

  test("a fresh load of the invitation page keeps the stored token", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    renderApp("/billing/invitations/accept", { signedIn: false });
    await settle();
    expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
  });

  test("a fresh load of the invitation page under StrictMode keeps the stored token", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    renderApp("/billing/invitations/accept", { signedIn: false, strict: true });
    await settle();
    expect(pendingInvitation.read()).toBe(INVITATION_TOKEN);
  });

  test("a fresh load outside the flow under StrictMode deletes the stored token", async () => {
    pendingInvitation.save(INVITATION_TOKEN);
    renderApp("/billing", { signedIn: false, strict: true });
    await settle();
    expect(pendingInvitation.read()).toBeUndefined();
  });
});

describe("settings", () => {
  test("shows a queued automatic top-up as monthly cap usage", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.autoTopUp = {
      ...account.autoTopUp,
      monthToDateUsdMicros: 25_000_000n,
    };
    await renderAccount(ADMIN, { api });
    await openTab("Settings");

    expect(
      (await screen.findByText("Monthly cap usage")).nextSibling?.textContent,
    ).toBe("25,000 credits");
    expect(
      screen.getByText(/Automatic top-ups in progress count toward the cap\./),
    ).toBeTruthy();
    expect(screen.queryByText("Charged this month")).toBeNull();
  });

  test("tells the accepted amount syntax on every amount field", async () => {
    await renderAccount(ADMIN);
    await openTab("Settings");
    await screen.findByRole("textbox", { name: "Threshold (credits)" });
    const syntax = (example: string) =>
      new RegExp(`Enter credits in multiples of 10, for example ${example}\\.`);
    // The fields show the guidance while automatic top-up is off ...
    for (const [name, example] of [
      ["Threshold (credits)", "25,000"],
      ["Top-up amount (credits)", "25,000"],
      ["Monthly cap (credits)", "10,000,000"],
      ["Alert threshold (credits)", "25,000"],
    ] as const) {
      expect(
        screen.getByRole("textbox", { name, description: syntax(example) }),
      ).toBeTruthy();
    }
    // ... and keep it next to the limits once it is on.
    await click(screen.getByRole("switch", { name: "Automatic top-up" }));
    expect(
      screen.getByRole("textbox", {
        name: "Top-up amount (credits)",
        description: new RegExp(
          `25,000 credits to 10,000,000 credits\\. 1,000 credits cost 1 USD before tax\\. ${syntax("25,000").source}`,
        ),
      }),
    ).toBeTruthy();
  });

  test("clears each automatic top-up error when its value becomes valid", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const form = threshold.closest("form")!;
    const invalid = () =>
      [threshold, amount, cap].map(
        (field) => field.getAttribute("aria-invalid") === "true",
      );
    await click(within(form).getByRole("button", { name: "Save" }));
    expect(invalid()).toEqual([true, true, true]);

    await type(threshold, "10000");
    expect(invalid()).toEqual([false, true, true]);
    await type(amount, "25000");
    expect(invalid()).toEqual([false, false, true]);
    // A rejected field that is still wrong explains its current value.
    await type(cap, "10000");
    expect(
      within(form).getByRole("textbox", {
        name: "Monthly cap (credits)",
        description: /Enter at least the top-up amount \(25,000\)\./,
      }),
    ).toBe(cap);
    await type(cap, "50000");
    expect(invalid()).toEqual([false, false, false]);
    expect(within(form).queryByText("Enter an amount.")).toBeNull();
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
  });

  test("checks the automatic top-up minimums and the required cap before saving", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const form = threshold.closest("form")!;
    const save = within(form).getByRole("button", { name: "Save" });
    await type(threshold, "9990");
    await type(amount, "24990");
    await click(save);
    expect(
      within(form).getByRole("textbox", {
        name: "Threshold (credits)",
        description: /Enter at least 10,000\./,
      }),
    ).toBe(threshold);
    expect(
      within(form).getByRole("textbox", {
        name: "Top-up amount (credits)",
        description: /Enter at least 25,000\./,
      }),
    ).toBe(amount);
    expect(
      within(form).getByRole("textbox", {
        name: "Monthly cap (credits)",
        description: /Enter an amount\./,
      }),
    ).toBe(cap);
    await type(threshold, "10000");
    await type(amount, "50000");
    await type(cap, "40000");
    await click(save);
    expect(
      within(form).getByRole("textbox", {
        name: "Monthly cap (credits)",
        description: /Enter at least the top-up amount \(50,000\)\./,
      }),
    ).toBe(cap);
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    await type(cap, "200000");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: true,
          thresholdUsdMicros: 10_000_000n,
          amountUsdMicros: 50_000_000n,
          monthlyCapUsdMicros: 200_000_000n,
        }),
      }),
    ]);
  });

  test("a refetch that changes only the read-only counters keeps the unsaved automatic top-up draft", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const amount = await screen.findByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    await type(amount, "75000");
    expect(screen.getByText("Monthly cap usage").nextSibling?.textContent).toBe(
      "0 credits",
    );
    const fake = api.accounts.get(ACCOUNT_ID)!;
    fake.autoTopUp = {
      ...fake.autoTopUp,
      monthToDateUsdMicros: 30_000_000n,
      consecutiveFailures: 1,
    };
    const before = calls(api, "GetAutoTopUpSettings").length;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle(60);
    expect(calls(api, "GetAutoTopUpSettings").length).toBeGreaterThan(before);
    expect(screen.getByText("Monthly cap usage").nextSibling?.textContent).toBe(
      "30,000 credits",
    );
    expect(
      screen.getByText("Failed top-ups in a row").nextSibling?.textContent,
    ).toBe("1");
    expect(
      (
        screen.getByRole("textbox", {
          name: "Top-up amount (credits)",
        }) as HTMLInputElement
      ).value,
    ).toBe("75000");
  });

  test("a refetch that changes a saved editable value resets the automatic top-up form", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const amount = await screen.findByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    await type(amount, "75000");
    const fake = api.accounts.get(ACCOUNT_ID)!;
    fake.autoTopUp = { ...fake.autoTopUp, amountUsdMicros: 40_000_000n };
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle(60);
    expect(
      (
        screen.getByRole("textbox", {
          name: "Top-up amount (credits)",
        }) as HTMLInputElement
      ).value,
    ).toBe("40000");
  });

  test("rejects an enabled automatic top-up amount above $10,000 without a request", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const form = threshold.closest("form")!;
    const save = within(form).getByRole("button", { name: "Save" });
    await type(threshold, "10000");
    await type(amount, "15000000");
    await type(cap, "20000000");
    await click(save);
    expect(screen.getByText("Enter at most 10,000,000.")).toBeTruthy();
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    await type(amount, "10000000");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: true,
          amountUsdMicros: 10_000_000_000n,
          monthlyCapUsdMicros: 20_000_000_000n,
        }),
      }),
    ]);
  });

  test("reveals and focuses an invalid automatic top-up amount after saving", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    }) as HTMLInputElement;
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const scrollIntoView = rs.fn();
    amount.scrollIntoView = scrollIntoView;
    await type(threshold, "10000");
    await type(amount, "10000010");
    await type(cap, "20000000");

    await click(
      within(threshold.closest("form")!).getByRole("button", { name: "Save" }),
    );

    expect(amount.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(amount);
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "center" });
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
  });

  test("rejects an automatic top-up threshold and monthly cap above the int64 bound without a request", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const save = within(threshold.closest("form")!).getByRole("button", {
      name: "Save",
    });
    await type(threshold, "99999999999999000");
    await type(amount, "25000");
    await type(cap, "99999999999999000");
    await click(save);
    expect(
      screen.getAllByText("Enter at most 9,223,372,036,854,770."),
    ).toHaveLength(2);
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    await type(threshold, "9223372036854770");
    await type(cap, "9223372036854770");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          thresholdUsdMicros: 9_223_372_036_854_770_000n,
          monthlyCapUsdMicros: 9_223_372_036_854_770_000n,
        }),
      }),
    ]);
  });

  test("rejects an alert threshold above the int64 bound without a request", async () => {
    const api = createFakeApi();
    await renderAccount(undefined, { api });
    await openTab("Settings");
    const input = await screen.findByRole("textbox", {
      name: "Alert threshold (credits)",
    });
    const save = within(input.closest("form")!).getByRole("button", {
      name: "Save",
    });
    await type(input, "9223372036854780");
    await click(save);
    expect(
      screen.getByText("Enter at most 9,223,372,036,854,770."),
    ).toBeTruthy();
    expect(calls(api, "UpdateAlertSettings")).toHaveLength(0);
  });

  test("saves the low-balance alert threshold from $0 with the $10 default", async () => {
    const api = createFakeApi();
    await renderAccount(undefined, { api });
    await openTab("Settings");
    const input = await screen.findByRole("textbox", {
      name: "Alert threshold (credits)",
    });
    expect((input as HTMLInputElement).value).toBe("10000");
    const save = within(input.closest("form")!).getByRole("button", {
      name: "Save",
    });
    await type(input, "-1");
    await click(save);
    expect(
      screen.getByText("Enter a credit amount, for example 25,000."),
    ).toBeTruthy();
    await type(input, "0");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAlertSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          lowBalanceThresholdUsdMicros: 0n,
        }),
      }),
    ]);
  });

  test("a viewer sees the settings read-only", async () => {
    await renderAccount(VIEWER);
    await openTab("Settings");
    const threshold = await screen.findByRole("textbox", {
      name: "Threshold (credits)",
    });
    expect((threshold as HTMLInputElement).disabled).toBe(true);
    expect(
      (
        screen.getByRole("textbox", {
          name: "Alert threshold (credits)",
        }) as HTMLInputElement
      ).disabled,
    ).toBe(true);
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(
      screen.getAllByText("Only owners and admins can change these settings.")
        .length,
    ).toBe(3);
  });
});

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

/** The continuation tokens that the requests of a method sent, in order. */
function pageTokens(api: ReturnType<typeof createFakeApi>, method: string) {
  return calls(api, method).map((request) => request.pageToken);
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
          within(last).getByRole("button", { name: "Make owner" }),
        ).toBeTruthy();
        expect(
          within(last).getByRole("combobox", {
            name: `Role of Member ${numbered(198)}`,
          }),
        ).toBeTruthy();
        await click(within(last).getByRole("button", { name: "Remove" }));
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
        within(list).getAllByRole("button", { name: "Revoke" }),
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
      await click(within(last).getByRole("button", { name: "Revoke" }));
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

/** Triggers the refetch of every stale query, like a return to the tab. */
async function refocus() {
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await settle(60);
}

/** The notice text of a ResourceExhausted failure. */
const BUSY = "Too many requests. Wait a moment and try again.";
const BACKGROUND_FAILURE = new ConnectError("busy", Code.ResourceExhausted);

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
      within(
        screen.getByRole("navigation", { name: "Billing account sections" }),
      )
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
          screen.getByRole("navigation", { name: "Account sections" }),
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
      within(
        screen.getByRole("navigation", { name: "Billing account sections" }),
      )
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
    await waitFor(() => expect(moreButton(entry).disabled).toBe(false));
    expect(rowCount(entry.list)).toBe(entry.firstPage);
    expect(pageTokens(api, entry.method)).toEqual([""]);
    return api;
  }

  const moreButton = (entry: (typeof lists)[number]) =>
    screen.getByRole("button", { name: entry.more }) as HTMLButtonElement;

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
      await waitFor(() => expect(moreButton(entry).disabled).toBe(false));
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
        expect(moreButton(entry).disabled).toBe(false);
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
            expect(moreButton(entry).disabled).toBe(true);
          });
          await click(moreButton(entry));
          expect(pageTokens(api, entry.method)).toEqual(["", ""]);
        } finally {
          api.gates.delete(entry.method);
          release();
        }
        // The refresh finished and no request used the cached token.
        await waitFor(() => expect(moreButton(entry).disabled).toBe(false));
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
        expect(moreButton(entry).disabled).toBe(true);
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
          expect(moreButton(entry).disabled).toBe(true);
        } finally {
          api.gates.delete(entry.method);
          releaseRetry();
        }

        // A successful retry supplies the token again.
        await waitFor(() => expect(moreButton(entry).disabled).toBe(false));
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
        expect(moreButton(entry).disabled).toBe(true);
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
