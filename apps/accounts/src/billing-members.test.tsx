// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BillingAccountRole,
  BillingAccountService,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { createQueryClient } from "./api.ts";
import { pendingInvitation } from "./invitation.ts";
import { afterSignInPath } from "./pages/callback.tsx";
import {
  ACCOUNT_PATH,
  BACKGROUND_FAILURE,
  BUSY,
  calls,
  click,
  holdAcceptance,
  openTab,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  addInvitations,
  addMembers,
  createFakeApi,
  INVITATION_TOKEN,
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
import { renderApp, settle } from "./testing/render.tsx";

/** A token of an earlier link that waits in `sessionStorage`. */
const EARLIER_INVITATION_TOKEN = "bai_earlier-token";
const INVITATION_PATH = "/billing/invitations/accept";

function roleSelector(name: string) {
  return screen.getByRole("combobox", { name: `Role of ${name}` }) as
    HTMLButtonElement | HTMLDivElement;
}

function roleSelectorDisabled(name: string) {
  const selector = roleSelector(name);
  return (
    selector.matches(":disabled") ||
    selector.getAttribute("aria-disabled") === "true"
  );
}

/** An owner, three other members and two pending invitations. */
function memberFixture() {
  const api = createFakeApi();
  const account = api.accounts.get(ACCOUNT_ID)!;
  addMembers(account, 1);
  addInvitations(account, 1);
  return api;
}

setupBillingTest();

describe("members", () => {
  test("the owner manages admins and viewers but not the owner row", async () => {
    await renderAccount();
    await openTab("Members");
    const list = await screen.findByRole("list", { name: "Members" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[1]!.textContent).toContain("Olivia Owner");
    expect(within(rows[1]!).queryByRole("button")).toBeNull();
    expect(
      within(rows[0]!).getByRole("button", { name: "Make owner Adam Admin" }),
    ).toBeTruthy();
    expect(
      within(rows[2]!).getByRole("button", { name: "Remove Vera Viewer" }),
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
    expect(screen.queryByRole("button", { name: /^Make owner / })).toBeNull();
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

  test("keeps a member's role selector disabled across navigation while the update is pending", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    const held = deferNextCall(api, "UpdateMemberRole");
    try {
      await click(
        screen.getByRole("combobox", { name: "Role of Vera Viewer" }),
      );
      await click(screen.getByRole("option", { name: "Admin" }));
      expect(roleSelectorDisabled("Vera Viewer")).toBe(true);
      expect(roleSelectorDisabled("Adam Admin")).toBe(false);

      await openTab("Organizations");
      await screen.findByRole("heading", {
        name: "Linked organizations",
        level: 1,
      });
      await act(async () => {
        window.history.back();
      });
      await settle();
      await screen.findByRole("heading", { name: "Members", level: 1 });
      expect(roleSelectorDisabled("Vera Viewer")).toBe(true);
      expect(roleSelectorDisabled("Adam Admin")).toBe(false);
      expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
    } finally {
      held.release();
    }
    await settle(60);
    expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
    await waitFor(() =>
      expect(roleSelectorDisabled("Vera Viewer")).toBe(false),
    );
  });

  test("keeps a member's role selector disabled across navigation while the refresh is pending", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    const listed = calls(api, "ListMembers").length;
    // A mock that delays every ListMembers response holds both the refresh
    // started by the update and the refresh that restarts after Back.
    const firstRefresh = deferNextCall(api, "ListMembers");
    const returnRefresh = deferNextCall(api, "ListMembers");
    try {
      await click(
        screen.getByRole("combobox", { name: "Role of Vera Viewer" }),
      );
      await click(screen.getByRole("option", { name: "Admin" }));
      await waitFor(() =>
        expect(calls(api, "ListMembers").length).toBeGreaterThan(listed),
      );
      expect(roleSelectorDisabled("Vera Viewer")).toBe(true);
      expect(roleSelectorDisabled("Adam Admin")).toBe(false);

      await openTab("Organizations");
      await screen.findByRole("heading", {
        name: "Linked organizations",
        level: 1,
      });
      await act(async () => {
        window.history.back();
      });
      await settle();
      await screen.findByRole("heading", { name: "Members", level: 1 });
      expect(calls(api, "ListMembers").length).toBeGreaterThan(listed + 1);
      expect(roleSelectorDisabled("Vera Viewer")).toBe(true);
      expect(roleSelectorDisabled("Adam Admin")).toBe(false);
      expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
    } finally {
      firstRefresh.release();
      returnRefresh.release();
    }
    await settle(60);
    expect(calls(api, "UpdateMemberRole")).toHaveLength(1);
    await waitFor(() =>
      expect(roleSelectorDisabled("Vera Viewer")).toBe(false),
    );
  });

  test("removes a member and transfers ownership after confirmation", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    const list = await screen.findByRole("list", { name: "Members" });
    const listed = () => calls(api, "ListMembers").length;
    let before = listed();
    await click(within(list).getAllByRole("button", { name: /^Remove / })[1]!);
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
    await click(screen.getByRole("button", { name: /^Make owner / }));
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

  test("rejects pasted quotation marks around invitation addresses", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Pending invitations" });
    await click(screen.getByRole("button", { name: "Invite by email" }));
    const dialog = screen.getByRole("dialog", { name: "Invite by email" });
    const email = within(dialog).getByRole("textbox", { name: "Email" });
    const send = within(dialog).getByRole("button", {
      name: "Send invitation",
    });
    const error = "Enter an email address like name@example.com.";
    api.failNext.set(
      "CreateInvitation",
      new ConnectError("invalid invitation address", Code.InvalidArgument),
    );

    for (const address of [
      "‹name@example.test›",
      "«name@example.test»",
      "“name@example.test”",
      "＜name@example.test＞",
    ]) {
      await type(email, address);
      await click(send);
      expect(calls(api, "CreateInvitation")).toHaveLength(0);
      expect(within(dialog).getByText(error)).toBeTruthy();
      expect(email.getAttribute("aria-invalid")).toBe("true");
    }

    const address = "用户@例子.测试";
    await type(email, address);
    await click(send);
    expect(calls(api, "CreateInvitation")).toEqual([
      expect.objectContaining({ email: address }),
    ]);
    expect(within(dialog).queryByText(error)).toBeNull();
  });

  test("clears the email error when the address is corrected without submitting", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Pending invitations" });
    await click(screen.getByRole("button", { name: "Invite by email" }));
    await settle(60);
    const dialog = screen.getByRole("dialog", { name: "Invite by email" });
    const email = within(dialog).getByRole("textbox", { name: "Email" });
    const send = within(dialog).getByRole("button", {
      name: "Send invitation",
    });
    const error = "Enter an email address like name@example.com.";
    await type(email, "bad..name@example.test");
    await click(send);
    expect(within(dialog).getByText(error)).toBeTruthy();
    expect(email.getAttribute("aria-invalid")).toBe("true");
    expect(calls(api, "CreateInvitation")).toHaveLength(0);
    await type(email, "new@example.test");
    expect(within(dialog).queryByText(error)).toBeNull();
    expect(email.getAttribute("aria-invalid")).not.toBe("true");
    await click(send);
    await settle(60);
    expect(calls(api, "CreateInvitation")).toEqual([
      expect.objectContaining({ email: "new@example.test", role: 3 }),
    ]);
  });

  test("keeps the submitted email and role locked until the invitation is sent", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    const invite = screen.getByRole("button", { name: "Invite by email" });
    await click(invite);
    const dialog = within(
      screen.getByRole("dialog", { name: "Invite by email" }),
    );
    const email = dialog.getByRole<HTMLInputElement>("textbox", {
      name: "Email",
    });
    const role = dialog.getByRole("combobox", { name: "Role" });
    const submitted = "first@example.test";
    const request = expect.objectContaining({
      email: submitted,
      role: BillingAccountRole.VIEWER,
    });

    await type(email, submitted);
    const held = deferNextCall(api, "CreateInvitation");
    try {
      await click(dialog.getByRole("button", { name: "Send invitation" }));
      await waitFor(() =>
        expect(calls(api, "CreateInvitation")).toEqual([request]),
      );
      expect(email.disabled).toBe(true);
      expect(
        role.matches(":disabled") ||
          role.getAttribute("aria-disabled") === "true",
      ).toBe(true);
      expect(email.value).toBe(submitted);
      expect(role.textContent).toContain("Viewer");
    } finally {
      held.release();
    }

    await screen.findByText(`Invitation sent to ${submitted}.`);
    expect(
      screen.queryByRole("dialog", { name: "Invite by email" }),
    ).toBeNull();
    await click(invite);
    const reopened = within(
      screen.getByRole("dialog", { name: "Invite by email" }),
    );
    const draft = reopened.getByRole<HTMLInputElement>("textbox", {
      name: "Email",
    });
    expect(draft.value).toBe("");
    expect(draft.disabled).toBe(false);
    expect(
      reopened.getByRole("combobox", { name: "Role" }).textContent,
    ).toContain("Viewer");
    expect(calls(api, "CreateInvitation")).toEqual([request]);
  });

  test("revokes a pending invitation", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Pending invitations" });
    await click(
      screen.getByRole("button", { name: "Revoke pending@example.com" }),
    );
    await settle(60);
    expect(calls(api, "RevokeInvitation")).toHaveLength(1);
    expect(await screen.findByText("No pending invitations")).toBeTruthy();
  });

  test("restores keyboard focus after a role change, member removal and invitation revocation", async () => {
    const api = memberFixture();
    await renderAccount(OWNER, { api });
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    await screen.findByRole("list", { name: "Pending invitations" });
    const press = async (target: Element, key: string) => {
      await act(async () => {
        fireEvent.keyDown(target, { key });
      });
      await settle(30);
    };

    // Change the first member's role with the keyboard.
    const selector = roleSelector("Adam Admin") as HTMLButtonElement;
    await act(async () => selector.focus());
    const roleUpdate = deferNextCall(api, "UpdateMemberRole");
    await press(selector, "ArrowDown");
    expect(screen.getByRole("option", { name: "Admin" })).toBeTruthy();
    await press(document.activeElement!, "ArrowDown");
    await press(document.activeElement!, "Enter");
    await waitFor(() => expect(roleSelectorDisabled("Adam Admin")).toBe(true));
    // happy-dom keeps focus on a disabled button, while a browser moves it
    // to the page body. Move the focus to the body to match the browser.
    await act(async () => {
      const other = document.createElement("button");
      document.body.append(other);
      other.focus();
      other.remove();
    });
    expect(document.activeElement).toBe(document.body);
    roleUpdate.release();
    await waitFor(() => expect(roleSelectorDisabled("Adam Admin")).toBe(false));
    await settle(60);
    expect(calls(api, "UpdateMemberRole")).toEqual([
      expect.objectContaining({
        userId: ADMIN,
        role: BillingAccountRole.VIEWER,
      }),
    ]);
    expect(roleSelector("Adam Admin").textContent).toContain("Viewer");
    expect(document.activeElement).toBe(roleSelector("Adam Admin"));

    // Opening and cancelling the remove confirmation restores the Remove button.
    const remove = screen.getByRole("button", { name: "Remove Adam Admin" });
    await act(async () => remove.focus());
    await click(remove);
    let dialog = await screen.findByRole("alertdialog");
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(document.activeElement).toBe(remove);

    // Confirming the removal keeps the focus in the roster.
    await click(remove);
    dialog = await screen.findByRole("alertdialog");
    const confirm = within(dialog).getByRole("button", {
      name: "Remove member",
    });
    await act(async () => confirm.focus());
    await click(confirm);
    await settle(120);
    expect(calls(api, "RemoveMember")).toEqual([
      expect.objectContaining({ userId: ADMIN }),
    ]);
    const members = screen.getByRole("list", { name: "Members" });
    expect(within(members).queryByText(/Adam Admin/)).toBeNull();
    expect(document.activeElement).toBe(
      screen.getByRole("combobox", { name: "Role of Vera Viewer" }),
    );
    expect(members.contains(document.activeElement)).toBe(true);

    // Revoking the first invitation keeps the focus on the next Revoke button.
    const invitations = screen.getByRole("list", {
      name: "Pending invitations",
    });
    const firstRevoke = within(invitations).getAllByRole("button", {
      name: /^Revoke /,
    })[0]!;
    expect(firstRevoke.getAttribute("aria-label")).toBe(
      "Revoke invitee-0001@example.com",
    );
    await act(async () => firstRevoke.focus());
    await click(firstRevoke);
    await settle(120);
    expect(calls(api, "RevokeInvitation")).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: /^Revoke / })).toHaveLength(1);
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Revoke pending@example.com" }),
    );
  });

  test("moves focus to the roster and the Invite button when no row control remains", async () => {
    const { api } = await renderAccount();
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    const removeMemberByName = async (name: string) => {
      const remove = screen.getByRole("button", { name: `Remove ${name}` });
      await act(async () => remove.focus());
      await click(remove);
      const dialog = await screen.findByRole("alertdialog");
      const confirm = within(dialog).getByRole("button", {
        name: "Remove member",
      });
      await act(async () => confirm.focus());
      await click(confirm);
      await settle(120);
    };

    await removeMemberByName("Adam Admin");
    await removeMemberByName("Vera Viewer");
    expect(calls(api, "RemoveMember")).toHaveLength(2);
    expect(document.activeElement).toBe(
      screen.getByRole("list", { name: "Members" }),
    );

    const revoke = screen.getByRole("button", {
      name: "Revoke pending@example.com",
    });
    await act(async () => revoke.focus());
    await click(revoke);
    await settle(120);
    expect(await screen.findByText("No pending invitations")).toBeTruthy();
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Invite by email" }),
    );
  });

  test("applies the transferred owner and previous owner role before a failed account refresh", async () => {
    const api = memberFixture();
    await renderAccount(OWNER, { api });
    await openTab("Members");
    let list = await screen.findByRole("list", { name: "Members" });
    expect(
      within(list).getAllByRole("button", { name: /^Make owner / }),
    ).toHaveLength(3);
    api.failNext.set("GetBillingAccount", BACKGROUND_FAILURE);
    await click(screen.getByRole("button", { name: "Make owner Adam Admin" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Transfer ownership" }),
    );
    await settle(60);
    expect(calls(api, "TransferOwnership")).toEqual([
      expect.objectContaining({ userId: ADMIN }),
    ]);
    // The failed account refresh keeps its retry notice and the confirmed
    // transfer response.
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(
      screen.queryAllByRole("button", { name: /^Make owner / }),
    ).toHaveLength(0);
    list = screen.getByRole("list", { name: "Members" });
    const rows = within(list).getAllByRole("listitem");
    expect(
      rows
        .find((row) => row.textContent?.includes("Olivia Owner"))
        ?.querySelector(".role")?.textContent,
    ).toBe("Admin");
    expect(
      rows
        .find((row) => row.textContent?.includes("Adam Admin"))
        ?.querySelector(".role")?.textContent,
    ).toBe("Owner");
    const before = calls(api, "GetBillingAccount").length;
    await click(screen.getByRole("button", { name: "Try again" }));
    await settle(60);
    expect(calls(api, "GetBillingAccount").length).toBeGreaterThan(before);
    expect(screen.queryByText(BUSY)).toBeNull();
    expect(
      screen.queryAllByRole("button", { name: /^Make owner / }),
    ).toHaveLength(0);
    list = screen.getByRole("list", { name: "Members" });
    expect(
      within(list)
        .getAllByRole("listitem")
        .find((row) => row.textContent?.includes("Olivia Owner"))
        ?.querySelector(".role")?.textContent,
    ).toBe("Admin");
  });

  test("replaces a pending invitation read after demoting its inviter", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.invitations[0] = {
      ...account.invitations[0]!,
      inviterUserId: ADMIN,
    };
    await renderAccount(OWNER, { api });
    const heldList = deferNextReply<{
      invitations: { email: string }[];
    }>(api, "ListInvitations");
    try {
      await openTab("Members");
      await screen.findByRole("combobox", { name: "Role of Adam Admin" });
      expect(
        (await heldList.captured).invitations.map(({ email }) => email),
      ).toEqual([OUTSIDER_EMAIL]);
      expect(calls(api, "ListInvitations")).toHaveLength(1);

      await click(screen.getByRole("combobox", { name: "Role of Adam Admin" }));
      await click(screen.getByRole("option", { name: "Viewer" }));
      await waitFor(() =>
        expect(calls(api, "ListInvitations")).toHaveLength(2),
      );
      await waitFor(() =>
        expect(roleSelectorDisabled("Adam Admin")).toBe(false),
      );
      expect(roleSelector("Adam Admin").textContent).toContain("Viewer");
      expect(calls(api, "UpdateMemberRole")).toEqual([
        expect.objectContaining({
          userId: ADMIN,
          role: BillingAccountRole.VIEWER,
        }),
      ]);
      expect(await screen.findByText("No pending invitations")).toBeTruthy();
      expect(screen.queryByText(OUTSIDER_EMAIL)).toBeNull();
      expect(calls(api, "ListInvitations")).toHaveLength(2);

      heldList.release();
      await settle(60);
      expect(screen.queryByText(OUTSIDER_EMAIL)).toBeNull();
      expect(screen.getByText("No pending invitations")).toBeTruthy();
      expect(calls(api, "ListInvitations")).toHaveLength(2);
    } finally {
      heldList.release();
    }
  });

  test("applies a member role change before a failed member list refresh", async () => {
    const api = memberFixture();
    await renderAccount(OWNER, { api });
    await openTab("Members");
    await screen.findByRole("list", { name: "Members" });
    api.failNext.set("ListMembers", BACKGROUND_FAILURE);
    await click(screen.getByRole("combobox", { name: "Role of Adam Admin" }));
    await click(await screen.findByRole("option", { name: "Viewer" }));
    await settle(60);
    expect(calls(api, "UpdateMemberRole")).toEqual([
      expect.objectContaining({
        userId: ADMIN,
        role: BillingAccountRole.VIEWER,
      }),
    ]);
    expect(screen.getByText(BUSY)).toBeTruthy();
    expect(roleSelector("Adam Admin").textContent).toContain("Viewer");
    expect(roleSelectorDisabled("Adam Admin")).toBe(false);
    expect(screen.getByRole("list", { name: "Members" }).textContent).toContain(
      "Vera Viewer",
    );
    expect(screen.getAllByRole("button", { name: /^Revoke / })).toHaveLength(2);
    const before = calls(api, "ListMembers").length;
    await click(screen.getByRole("button", { name: "Try again" }));
    await settle(60);
    expect(calls(api, "ListMembers").length).toBeGreaterThan(before);
    expect(screen.queryByText(BUSY)).toBeNull();
    expect(roleSelector("Adam Admin").textContent).toContain("Viewer");
  });

  test("removes a revoked invitation before a failed invitation list refresh", async () => {
    const api = memberFixture();
    await renderAccount(OWNER, { api });
    await openTab("Members");
    const beforeList = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(
      within(beforeList).getAllByRole("button", { name: /^Revoke / }),
    ).toHaveLength(2);
    api.failNext.set("ListInvitations", BACKGROUND_FAILURE);
    await click(
      screen.getByRole("button", { name: "Revoke pending@example.com" }),
    );
    await settle(60);
    expect(calls(api, "RevokeInvitation")).toHaveLength(1);
    expect(screen.getByText(BUSY)).toBeTruthy();
    const list = screen.getByRole("list", { name: "Pending invitations" });
    expect(
      within(list).getAllByRole("button", { name: /^Revoke / }),
    ).toHaveLength(1);
    expect(within(list).queryByText("pending@example.com")).toBeNull();
    expect(within(list).getByText("invitee-0001@example.com")).toBeTruthy();
    expect(screen.getByRole("list", { name: "Members" })).toBeTruthy();
    const before = calls(api, "ListInvitations").length;
    await click(screen.getByRole("button", { name: "Try again" }));
    await settle(60);
    expect(calls(api, "ListInvitations").length).toBeGreaterThan(before);
    expect(screen.queryByText(BUSY)).toBeNull();
    expect(
      within(
        screen.getByRole("list", { name: "Pending invitations" }),
      ).getAllByRole("button", { name: /^Revoke / }),
    ).toHaveLength(1);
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
      fireEvent.click(
        screen.getByRole("link", { name: "Return to billing accounts" }),
      );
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
        await click(
          screen.getByRole("link", { name: "Return to billing accounts" }),
        );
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
        await click(
          screen.getByRole("link", { name: "Return to billing accounts" }),
        );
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
