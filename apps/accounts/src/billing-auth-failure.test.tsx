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
import { Code, ConnectError } from "@connectrpc/connect";
import {
  BillingAccountRole,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  ACCOUNT_ID,
  addInvitations,
  addInvoices,
  ADMIN,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { toast } from "delino-ui/toast";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * The direct billing actions (open an invoice, resume the subscription,
 * change a role, revoke an invitation) offer the sign-in redirect when the
 * session ended, instead of a toast that cannot offer it.
 */

const SESSION_ENDED = "Your session ended. Sign in again.";
const SIGN_IN = { name: "Sign in with Delino" };
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

const unauthenticated = () =>
  new ConnectError("token expired", Code.Unauthenticated);
/**
 * A failure other than an ended session. The message is unique per action
 * because toasts of earlier tests stay in the document.
 */
const denied = (action: string) =>
  new ConnectError(`Not allowed to ${action}.`, Code.PermissionDenied);

/** Waits for the error toast with `text`. */
async function expectToast(text: string) {
  const titles = await screen.findAllByText(text);
  expect(
    titles.some((el) => el.getAttribute("data-slot") === "toast-title"),
  ).toBe(true);
}

/** Fails when a toast title with `text` is already shown. */
function expectNoToast(text: string) {
  const titles = screen.queryAllByText(text);
  expect(
    titles.some((el) => el.getAttribute("data-slot") === "toast-title"),
  ).toBe(false);
}

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

async function openTab(name: string) {
  const nav = await screen.findByRole("navigation", {
    name: "Billing account sections",
  });
  await click(await within(nav).findByRole("link", { name }));
}

async function renderAccount(
  userId: string,
  configure: (api: ReturnType<typeof createFakeApi>) => void = () => {},
) {
  const api = createFakeApi();
  api.userId = userId;
  configure(api);
  const result = renderApp(ACCOUNT_PATH, { api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await settle();
  return result;
}

function calls(api: ReturnType<typeof createFakeApi>, method: string) {
  return api.calls.filter((c) => c.method === method).map((c) => c.request);
}

/** Stands in for the blank tabs that opening an invoice reserves. */
function stubWindowOpen() {
  const original = window.open;
  const tabs: FakeTab[] = [];
  window.open = (() => {
    const tab: FakeTab = {
      opener: "app",
      closed: false,
      closeCalls: 0,
      replaced: [],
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
    tabs.push(tab);
    return tab;
  }) as unknown as typeof window.open;
  return {
    tabs,
    restore() {
      window.open = original;
    },
  };
}

interface FakeTab {
  opener: unknown;
  closed: boolean;
  closeCalls: number;
  replaced: string[];
  location: { replace(url: string): void };
  close(): void;
}

let restoreWindowOpen: (() => void) | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  rs.useRealTimers();
  cleanup();
  // The toast queue is shared across mounts and outlives the DOM cleanup, so
  // an earlier case's toast would otherwise satisfy a later case's assertion.
  toast.dismiss();
  restoreWindowOpen?.();
  restoreWindowOpen = undefined;
});

/** The notice shows the message and the button; no toast repeats it. */
function expectSessionNotice() {
  const notice = document.querySelector(".notice-error");
  expect(notice?.textContent).toContain(SESSION_ENDED);
  expect(
    screen
      .getAllByText(SESSION_ENDED)
      .some((el) => el.getAttribute("data-slot") === "toast-title"),
  ).toBe(false);
  expect(screen.getByRole("button", SIGN_IN)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
}

describe("invoices", () => {
  async function openInvoice(
    failure: ConnectError | undefined,
    stub = stubWindowOpen(),
  ) {
    restoreWindowOpen = stub.restore;
    const rendered = await renderAccount(ADMIN, (api) => {
      if (failure !== undefined) api.failNext.set("GetInvoiceUrl", failure);
    });
    await openTab("Invoices");
    const list = await screen.findByRole("list", { name: "Invoices" });
    await click(
      within(list).getByRole("button", { name: /^Open invoice dated / }),
    );
    return { ...rendered, stub };
  }

  test("an ended session offers sign-in, closes the tab and keeps the list", async () => {
    const { api, signIns, stub } = await openInvoice(unauthenticated());
    expectSessionNotice();
    expect(stub.tabs).toHaveLength(1);
    expect(stub.tabs[0]!.closeCalls).toBe(1);
    expect(stub.tabs[0]!.replaced).toEqual([]);
    const list = screen.getByRole("list", { name: "Invoices" });
    expect(list.textContent).toContain("Top-up · $25.00");
    // Nothing starts or replays by itself.
    expect(signIns).toHaveLength(0);
    expect(calls(api, "GetInvoiceUrl")).toHaveLength(1);
    await click(screen.getByRole("button", SIGN_IN));
    expect(signIns).toHaveLength(1);
    expect(calls(api, "GetInvoiceUrl")).toHaveLength(1);
  });

  test("another failure keeps its toast, closes the tab and shows no sign-in", async () => {
    const { stub } = await openInvoice(denied("open the invoice"));
    await expectToast("Not allowed to open the invoice.");
    expect(stub.tabs).toHaveLength(1);
    expect(stub.tabs[0]!.closeCalls).toBe(1);
    expect(screen.queryByRole("button", SIGN_IN)).toBeNull();
    expect(document.querySelector(".notice-error")).toBeNull();
  });

  test("a later successful open removes the notice", async () => {
    const { stub } = await openInvoice(unauthenticated());
    expectSessionNotice();
    const list = screen.getByRole("list", { name: "Invoices" });
    await click(
      within(list).getByRole("button", { name: /^Open invoice dated / }),
    );
    expect(stub.tabs).toHaveLength(2);
    expect(stub.tabs[1]!.closeCalls).toBe(0);
    expect(stub.tabs[1]!.replaced).toEqual([
      "https://sandbox-invoice.paddle.test/txn_top1.pdf",
    ]);
    expect(document.querySelector(".notice-error")).toBeNull();
    expect(screen.queryByRole("button", SIGN_IN)).toBeNull();
  });

  test.each([false, true])(
    "an older invoice failure closes its tab silently (visit Usage and go back: %s)",
    async (visitUsage) => {
      const stub = stubWindowOpen();
      restoreWindowOpen = stub.restore;
      const { api } = await renderAccount(OWNER, (fake) => {
        const account = fake.accounts.get(ACCOUNT_ID)!;
        addInvoices(account, 1);
        account.usage = [];
        account.ledger = [];
      });
      await openTab("Invoices");
      const held = deferNextCall(api, "GetInvoiceUrl");
      try {
        await click(await screen.findByRole("button", { name: /txn_top1/ }));
        expect(calls(api, "GetInvoiceUrl")).toHaveLength(1);
        if (visitUsage) {
          await openTab("Usage");
          expect(screen.queryByRole("list", { name: "Invoices" })).toBeNull();
          await act(async () => {
            window.history.back();
          });
        }
        const latest = "Second invoice is not ready.";
        api.failNext.set(
          "GetInvoiceUrl",
          new ConnectError(latest, Code.FailedPrecondition),
        );
        await click(await screen.findByRole("button", { name: /txn_inv0001/ }));
        await expectToast(latest);
        expect(stub.tabs.map((tab) => tab.closeCalls)).toEqual([0, 1]);

        const older = "First invoice is not ready.";
        await act(async () => {
          held.fail(new ConnectError(older, Code.FailedPrecondition));
        });
        await settle(60);
        expect(stub.tabs.map((tab) => tab.closeCalls)).toEqual([1, 1]);
        expect(stub.tabs.map((tab) => tab.replaced)).toEqual([[], []]);
        expectNoToast(older);
      } finally {
        held.release();
      }
    },
  );

  test("a slow success of an older open keeps the notice of a newer failed open", async () => {
    const stub = stubWindowOpen();
    restoreWindowOpen = stub.restore;
    let release!: () => void;
    const { api } = await renderAccount(ADMIN, (fake) => {
      addInvoices(fake.accounts.get(ACCOUNT_ID)!, 1);
      // Holds every authorized response, so the first open settles late.
      fake.gates.set(
        "GetInvoiceUrl",
        new Promise<void>((resolve) => {
          release = resolve;
        }),
      );
    });
    await openTab("Invoices");
    const list = await screen.findByRole("list", { name: "Invoices" });
    const buttons = within(list).getAllByRole("button", {
      name: /^Open invoice dated /,
    });
    expect(buttons).toHaveLength(2);
    // The older open waits for the held response.
    await click(buttons[0]!);
    expect(calls(api, "GetInvoiceUrl")).toHaveLength(1);
    // The newer open fails immediately with an ended session.
    api.failNext.set("GetInvoiceUrl", unauthenticated());
    await click(buttons[1]!);
    expectSessionNotice();
    // The older open succeeds late.
    await act(async () => {
      release();
    });
    await settle(60);
    expect(stub.tabs).toHaveLength(2);
    expect(stub.tabs[0]!.replaced).toHaveLength(1);
    expect(stub.tabs[1]!.closeCalls).toBe(1);
    expectSessionNotice();
  });
});

describe("subscription", () => {
  async function resume(failure: ConnectError | undefined) {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 10, 24, 12) });
    const rendered = await renderAccount(ADMIN, (api) => {
      api.accounts.get(ACCOUNT_ID)!.subscription.cancelAtPeriodEnd = true;
      if (failure !== undefined)
        api.failNext.set("ResumeSubscription", failure);
    });
    await screen.findByText(/Ends on Dec 1, 2026/);
    await click(screen.getByRole("button", { name: "Resume subscription" }));
    return rendered;
  }

  test("an ended session offers sign-in and keeps the subscription", async () => {
    const { api, signIns } = await resume(unauthenticated());
    expectSessionNotice();
    expect(screen.getByText(/Ends on Dec 1, 2026/)).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Resume subscription" }),
    ).toBeTruthy();
    expect(signIns).toHaveLength(0);
    expect(calls(api, "ResumeSubscription")).toHaveLength(1);
    await click(screen.getByRole("button", SIGN_IN));
    expect(signIns).toHaveLength(1);
    expect(calls(api, "ResumeSubscription")).toHaveLength(1);
  });

  test("the ended-session notice sits above the loaded subscription data", async () => {
    await resume(unauthenticated());
    const notice = document.querySelector(".notice-error")!;
    const loaded = [
      screen.getByRole("heading", { name: "Subscription" }),
      screen.getByText(/Ends on Dec 1, 2026/),
    ];
    for (const element of loaded) {
      // The notice precedes the element in document order.
      expect(
        notice.compareDocumentPosition(element) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
    expect(
      notice.compareDocumentPosition(screen.getByRole("button", SIGN_IN)) &
        Node.DOCUMENT_POSITION_CONTAINED_BY,
    ).toBeTruthy();
  });

  test("another failure keeps its toast and shows no sign-in", async () => {
    await resume(denied("resume the subscription"));
    await expectToast("Not allowed to resume the subscription.");
    expect(screen.queryByRole("button", SIGN_IN)).toBeNull();
  });

  test("a successful resume keeps its success and refresh behavior", async () => {
    const { api } = await resume(undefined);
    expect(calls(api, "ResumeSubscription")).toHaveLength(1);
    expect(await screen.findByText(/Renews on Dec 1, 2026/)).toBeTruthy();
    expect(screen.queryByRole("button", SIGN_IN)).toBeNull();
  });

  test("a retry that succeeds removes the notice", async () => {
    await resume(unauthenticated());
    expectSessionNotice();
    await click(screen.getByRole("button", { name: "Resume subscription" }));
    expect(await screen.findByText(/Renews on Dec 1, 2026/)).toBeTruthy();
    expect(document.querySelector(".notice-error")).toBeNull();
  });
});

describe("members", () => {
  async function selectAdmin(section: HTMLElement) {
    await click(
      await within(section).findByRole("combobox", {
        name: "Role of Vera Viewer",
      }),
    );
    await click(screen.getByRole("option", { name: "Admin" }));
  }

  async function changeRole(failure: ConnectError) {
    const rendered = await renderAccount(OWNER, (api) => {
      api.failNext.set("UpdateMemberRole", failure);
    });
    await openTab("Members");
    const section = screen.getByRole("region", { name: "Members" });
    await selectAdmin(section);
    return { ...rendered, section };
  }

  test("an ended session offers sign-in and keeps the member list", async () => {
    const { api, signIns } = await changeRole(unauthenticated());
    expectSessionNotice();
    const list = screen.getByRole("list", { name: "Members" });
    expect(list.textContent).toContain("Vera Viewer");
    expect(signIns).toHaveLength(0);
    expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
    await click(screen.getByRole("button", SIGN_IN));
    expect(signIns).toHaveLength(1);
    expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
  });

  test("another failure keeps its toast and shows no sign-in", async () => {
    await changeRole(denied("change the role"));
    await expectToast("Not allowed to change the role.");
    expect(screen.queryByRole("button", SIGN_IN)).toBeNull();
  });

  test("a successful role change clears the session notice", async () => {
    const { api, section } = await changeRole(unauthenticated());
    const members = within(section);
    expect(members.getByText(SESSION_ENDED)).toBeTruthy();
    expect(members.getByRole("button", SIGN_IN)).toBeTruthy();
    const request = expect.objectContaining({
      billingAccountId: ACCOUNT_ID,
      userId: VIEWER,
      role: BillingAccountRole.ADMIN,
    });
    expect(calls(api, "UpdateMemberRole")).toEqual([request]);

    const listCallsBeforeRetry = calls(api, "ListMembers").length;
    await selectAdmin(section);

    expect(calls(api, "UpdateMemberRole")).toEqual([request, request]);
    await expectToast("Role changed.");
    expect(calls(api, "ListMembers").length).toBeGreaterThan(
      listCallsBeforeRetry,
    );
    expect(members.queryByText(SESSION_ENDED)).toBeNull();
    expect(members.queryByRole("button", SIGN_IN)).toBeNull();
  });
});

describe("invitations", () => {
  const firstPage = expect.objectContaining({
    billingAccountId: ACCOUNT_ID,
    pageToken: "",
  });
  const nonPending = "the invitation is not pending";
  const revoked = "Invitation revoked.";
  const retainedEmail = "invitee-0001@example.com";
  const pendingEmail = "pending@example.com";

  async function revoke(failure: ConnectError) {
    const rendered = await renderAccount(OWNER, (api) => {
      api.failNext.set("RevokeInvitation", failure);
    });
    await openTab("Members");
    const section = screen.getByRole("region", { name: "Invitations" });
    await click(
      await within(section).findByRole("button", {
        name: `Revoke ${pendingEmail}`,
      }),
    );
    return { ...rendered, section };
  }

  async function revokeStaleInvitation(refreshFailure?: ConnectError) {
    const { api } = await renderAccount(OWNER, (api) => {
      addInvitations(api.accounts.get(ACCOUNT_ID)!, 1);
    });
    await openTab("Members");
    const staleEmail = await screen.findByText("pending@example.com");
    expect(screen.getByText(retainedEmail)).toBeTruthy();
    expect(calls(api, "ListInvitations")).toEqual([firstPage]);

    const invitations = api.accounts.get(ACCOUNT_ID)!.invitations;
    const stale = invitations[0]!;
    invitations[0] = { ...stale, state: InvitationState.REVOKED };
    api.failNext.set(
      "RevokeInvitation",
      new ConnectError(nonPending, Code.FailedPrecondition),
    );
    if (refreshFailure !== undefined) {
      api.failNext.set("ListInvitations", refreshFailure);
    }
    expectNoToast(nonPending);
    await click(
      within(staleEmail.closest("li")!).getByRole("button", {
        name: `Revoke ${pendingEmail}`,
      }),
    );

    await expectToast(nonPending);
    expect(screen.queryByText(revoked)).toBeNull();
    const expectedRevoke = expect.objectContaining({
      billingAccountId: ACCOUNT_ID,
      invitationId: stale.invitationId,
    });
    expect(calls(api, "RevokeInvitation")).toEqual([expectedRevoke]);
    expect(calls(api, "ListInvitations")).toEqual([firstPage, firstPage]);
    return { api, expectedRevoke };
  }

  test("a non-pending revoke refreshes the list and removes only the stale invitation", async () => {
    await revokeStaleInvitation();
    await waitFor(() =>
      expect(screen.queryByText("pending@example.com")).toBeNull(),
    );
    expect(screen.getByText(retainedEmail)).toBeTruthy();
    expect(
      screen.getAllByRole("button", { name: `Revoke ${retainedEmail}` }),
    ).toHaveLength(1);
  });

  test("a failed invitation refresh keeps the list and can be retried", async () => {
    const { api, expectedRevoke } = await revokeStaleInvitation(
      new ConnectError("down", Code.Unavailable),
    );
    const section = within(screen.getByRole("region", { name: "Invitations" }));
    const notice = await section.findByRole("alert");
    expect(notice.textContent).toContain("Delino Accounts is not available");
    expect(screen.getByText("pending@example.com")).toBeTruthy();
    expect(screen.getByText(retainedEmail)).toBeTruthy();

    await click(within(notice).getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText("pending@example.com")).toBeNull(),
    );
    expect(screen.getByText(retainedEmail)).toBeTruthy();
    expect(section.queryByRole("alert")).toBeNull();
    expect(calls(api, "ListInvitations")).toEqual([
      firstPage,
      firstPage,
      firstPage,
    ]);
    expect(calls(api, "RevokeInvitation")).toEqual([expectedRevoke]);
  });

  test("an ended session offers sign-in and keeps the invitation list", async () => {
    const { api, signIns } = await revoke(unauthenticated());
    expectSessionNotice();
    expect(
      screen.getByRole("list", { name: "Pending invitations" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: `Revoke ${pendingEmail}` }),
    ).toBeTruthy();
    expect(signIns).toHaveLength(0);
    expect(calls(api, "RevokeInvitation")).toHaveLength(1);
    expect(calls(api, "ListInvitations")).toEqual([firstPage]);
    await click(screen.getByRole("button", SIGN_IN));
    expect(signIns).toHaveLength(1);
    expect(calls(api, "RevokeInvitation")).toHaveLength(1);
    expect(calls(api, "ListInvitations")).toEqual([firstPage]);
  });

  for (const [failure, feedback] of [
    [denied("revoke the invitation"), "Not allowed to revoke the invitation."],
    [
      new ConnectError("down", Code.Unavailable),
      "Delino Accounts is not available right now. Try again in a moment.",
    ],
  ] as const) {
    test(`a revoke rejected with ${Code[failure.code]} keeps its toast without refreshing`, async () => {
      const { api } = await revoke(failure);
      await expectToast(feedback);
      expect(screen.queryByText(revoked)).toBeNull();
      expect(screen.queryByRole("button", SIGN_IN)).toBeNull();
      expect(
        screen.getByRole("button", { name: `Revoke ${pendingEmail}` }),
      ).toBeTruthy();
      expect(calls(api, "RevokeInvitation")).toHaveLength(1);
      expect(calls(api, "ListInvitations")).toEqual([firstPage]);
    });
  }

  test("a successful revoke clears the session notice", async () => {
    const { api, section } = await revoke(unauthenticated());
    const invitations = within(section);
    expect(invitations.getByText(SESSION_ENDED)).toBeTruthy();
    expect(invitations.getByRole("button", SIGN_IN)).toBeTruthy();
    const firstAttempts = calls(api, "RevokeInvitation");
    expect(firstAttempts).toHaveLength(1);
    expect(calls(api, "ListInvitations")).toEqual([firstPage]);

    await click(
      invitations.getByRole("button", { name: `Revoke ${pendingEmail}` }),
    );

    expect(calls(api, "RevokeInvitation")).toEqual([
      firstAttempts[0],
      firstAttempts[0],
    ]);
    expect(await invitations.findByText("No pending invitations")).toBeTruthy();
    await expectToast(revoked);
    expect(calls(api, "ListInvitations")).toEqual([firstPage, firstPage]);
    expect(invitations.queryByText(SESSION_ENDED)).toBeNull();
    expect(invitations.queryByRole("button", SIGN_IN)).toBeNull();
  });
});
