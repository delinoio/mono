// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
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
import { click } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  addInvitations,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * `CreateInvitation` returns `unavailable` when it cannot confirm that the
 * invitation email was sent, and the invitation can stay pending. The Members
 * page then has to show that invitation so that the user can revoke it.
 */

const EMAIL = "guest@example.com";
const deferrals = createDeferralRegistry();

function unconfirmedNotice(email: string) {
  return `We could not confirm that the invitation to ${email} was sent. If the address is in the pending list, revoke that invitation before you invite the address again.`;
}

function unavailable() {
  return new ConnectError(
    "could not confirm that the email provider accepted the invitation email",
    Code.Unavailable,
  );
}

/** Opens the Members page of an account without pending invitations. */
async function openMembers(api: FakeApi) {
  api.accounts.get(ACCOUNT_ID)!.invitations = [];
  renderApp(`/billing/${ACCOUNT_ID}/members`, { api });
  await screen.findByText("No pending invitations");
}

async function typeEmail(value: string) {
  await act(async () => {
    fireEvent.input(screen.getByRole("textbox", { name: "Email" }), {
      target: { value },
    });
  });
}

async function invite(email = EMAIL) {
  await click(screen.getByRole("button", { name: "Invite by email" }));
  await typeEmail(email);
  await click(screen.getByRole("button", { name: "Send invitation" }));
}

/** The alert of the open invitation dialog. */
function dialogAlert() {
  const dialog = screen.getByRole("dialog", { name: "Invite by email" });
  return within(dialog).getByRole("alert").textContent;
}

async function closeDialog() {
  await click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }),
  );
}

function pendingList() {
  return screen.getByRole("list", { name: "Pending invitations" });
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  deferrals.releaseAll();
  await settle();
});

test("shows a saved invitation after an unconfirmed send and revokes it", async () => {
  const api = createFakeApi();
  await openMembers(api);
  api.nextInvitationFault = unavailable();

  await invite();

  expect(dialogAlert()).toContain(unconfirmedNotice(EMAIL));
  expect(screen.queryByText(`Invitation sent to ${EMAIL}.`)).toBeNull();

  await closeDialog();
  expect(within(pendingList()).getByText(EMAIL)).toBeTruthy();

  await click(
    within(pendingList()).getByRole("button", { name: `Revoke ${EMAIL}` }),
  );
  expect(screen.getByText("No pending invitations")).toBeTruthy();

  // The revoked address can be invited again.
  await invite();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByText(`Invitation sent to ${EMAIL}.`)).toBeTruthy();
  expect(within(pendingList()).getByText(EMAIL)).toBeTruthy();
});

test("shows no invitation when a failed request saved none", async () => {
  const api = createFakeApi();
  await openMembers(api);
  api.failNext.set("CreateInvitation", unavailable());

  await invite();

  expect(dialogAlert()).toContain(unconfirmedNotice(EMAIL));
  await closeDialog();
  expect(screen.getByText("No pending invitations")).toBeTruthy();
  expect(
    screen.queryByRole("list", { name: "Pending invitations" }),
  ).toBeNull();
});

test("names the submitted address after an unconfirmed send and unlocks the draft", async () => {
  const api = createFakeApi();
  const submitted = "submitted@example.test";
  const draft = "other-pending@example.test";
  api.accounts.get(ACCOUNT_ID)!.invitations = [];
  api.addInvitationToken("token", ACCOUNT_ID, BillingAccountRole.VIEWER, draft);
  renderApp(`/billing/${ACCOUNT_ID}/members`, { api });
  await screen.findByText(draft);
  const held = deferrals.deferNextCall(api, "CreateInvitation");
  api.nextInvitationFault = unavailable();

  await invite(`\u00a0${submitted}\u00a0`);
  const send = screen.getByRole<HTMLButtonElement>("button", {
    name: "Send invitation",
  });
  expect(send.disabled).toBe(false);
  expect(send.getAttribute("aria-disabled")).toBe("true");
  const field = screen.getByRole<HTMLInputElement>("textbox", {
    name: "Email",
  });
  expect(field.disabled).toBe(true);
  const submittedDraft = field.value;
  held.release();
  await settle();

  expect(field.value).toBe(submittedDraft);
  expect(field.disabled).toBe(false);
  expect(send.disabled).toBe(false);
  expect(send.getAttribute("aria-disabled")).toBeNull();
  await typeEmail(draft);
  expect(field.value).toBe(draft);
  expect(dialogAlert()).toBe(unconfirmedNotice(submitted));
  expect(
    api.calls
      .filter(({ method }) => method === "CreateInvitation")
      .map(({ request }) => request.email),
  ).toEqual([submitted]);
  expect(screen.queryByText(`Invitation sent to ${submitted}.`)).toBeNull();

  await closeDialog();
  for (const address of [submitted, draft]) {
    const row = within(pendingList()).getByText(address).closest("li")!;
    expect(
      within(row).getByRole("button", { name: `Revoke ${address}` }),
    ).toBeTruthy();
  }
});

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

function tabbableElements() {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const before = document.activeElement;
  await act(async () => {
    fireEvent.keyDown(before ?? document.body, { key: "Tab" });
  });
  const after = document.activeElement;
  if (after !== before) return after;
  const elements = tabbableElements();
  const index = before instanceof HTMLElement ? elements.indexOf(before) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
  return next;
}

/** A browser moves focus to the page body when a focused control becomes disabled. */
async function dropFocusWhenDisabled(element: HTMLElement) {
  if (!("disabled" in element) || !(element as HTMLButtonElement).disabled) {
    return;
  }
  await act(async () => {
    const other = document.createElement("button");
    document.body.append(other);
    other.focus();
    other.remove();
  });
}

test.each([
  ["the Send invitation button", "button"],
  ["Enter in the Email field", "email"],
] as const)(
  "keeps keyboard focus inside the invitation dialog after an unconfirmed send submitted with %s",
  async (_name, submittedWith) => {
    const api = createFakeApi();
    await openMembers(api);
    const held = deferrals.deferNextCall(api, "CreateInvitation");
    api.nextInvitationFault = unavailable();
    const submitter = "focus@example.test";

    await click(screen.getByRole("button", { name: "Invite by email" }));
    const dialog = screen.getByRole("dialog", { name: "Invite by email" });
    const email = within(dialog).getByRole<HTMLInputElement>("textbox", {
      name: "Email",
    });
    const role = within(dialog).getByRole("combobox", { name: "Role" });
    const cancel = within(dialog).getByRole("button", { name: "Cancel" });
    const send = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Send invitation",
    });
    await typeEmail(submitter);

    if (submittedWith === "button") {
      expect(document.activeElement).toBe(email);
      expect(await pressTab()).toBe(role);
      expect(await pressTab()).toBe(cancel);
      expect(await pressTab()).toBe(send);
      await act(async () => {
        fireEvent.keyDown(send, { key: "Enter" });
        fireEvent.click(send);
      });
    } else {
      expect(document.activeElement).toBe(email);
      await act(async () => {
        fireEvent.keyDown(email, { key: "Enter" });
        fireEvent.submit(email.form!);
      });
    }
    await settle();
    expect(
      api.calls.filter(({ method }) => method === "CreateInvitation"),
    ).toHaveLength(1);
    expect(send.disabled).toBe(false);
    expect(send.getAttribute("aria-disabled")).toBe("true");
    await dropFocusWhenDisabled(email);
    await dropFocusWhenDisabled(send);

    held.release();
    await settle(60);
    expect(dialogAlert()).toContain(unconfirmedNotice(submitter));
    expect(send.disabled).toBe(false);
    expect(send.getAttribute("aria-disabled")).toBeNull();
    expect(document.activeElement).toBe(send);

    for (let index = 0; index < 8; index += 1) {
      await pressTab();
      expect(dialog.contains(document.activeElement)).toBe(true);
      expect(document.activeElement).not.toBe(document.body);
    }

    await closeDialog();
    expect(within(pendingList()).getByText(submitter)).toBeTruthy();
  },
);

test("shows the pending invitation that rejects a repeated address", async () => {
  const api = createFakeApi();
  await openMembers(api);
  // The row appears after the page read the list, as after a send that
  // another tab or admin made.
  api.addInvitationToken("token", ACCOUNT_ID, BillingAccountRole.VIEWER, EMAIL);

  await invite();

  expect(dialogAlert()).toContain(
    "a pending invitation for this email address already exists",
  );
  await closeDialog();
  expect(within(pendingList()).getByText(EMAIL)).toBeTruthy();
});

/** Serves one invitation per page so the second page can fail. */
function oneRowInvitationPages(api: FakeApi) {
  const unary = api.transport.unary.bind(api.transport);
  api.transport.unary = (method, signal, timeout, headers, input, context) =>
    unary(
      method,
      signal,
      timeout,
      headers,
      method.name === "ListInvitations" ? { ...input, pageSize: 1 } : input,
      context,
    );
}

/** Opens Members with one row on the first page and a failed next page. */
async function openFailingInvitationPages(api: FakeApi) {
  addInvitations(api.accounts.get(ACCOUNT_ID)!, 1);
  oneRowInvitationPages(api);
  api.failContinuation.set("ListInvitations", unavailable());
  renderApp(`/billing/${ACCOUNT_ID}/members`, { api });
  const list = await screen.findByRole("list", { name: "Pending invitations" });
  await screen.findByText(/Some items did not load/);
  expect(within(list).getByText("invitee-0001@example.com")).toBeTruthy();
  expect(within(list).queryByText("pending@example.com")).toBeNull();
}

test.each(["leaving", "staying on"] as const)(
  "refreshes the first invitation page after a failed send while %s Members",
  async (where) => {
    const api = createFakeApi();
    await openFailingInvitationPages(api);
    const initialNow = api.now();
    const held = deferrals.deferNextCall(api, "CreateInvitation");
    api.nextInvitationFault = unavailable();
    api.now = () => initialNow + 60_000;

    await invite();
    await waitFor(() =>
      expect(
        api.calls.filter(({ method }) => method === "CreateInvitation"),
      ).toHaveLength(1),
    );
    await closeDialog();
    if (where === "leaving") {
      await click(screen.getByRole("link", { name: "Organizations" }));
      await screen.findByRole("heading", {
        name: "Linked organizations",
        level: 1,
      });
    }
    held.release();
    await settle();
    if (where === "leaving") {
      await click(screen.getByRole("link", { name: "Members" }));
      await screen.findByRole("heading", { name: "Members", level: 1 });
    }

    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    await waitFor(() => {
      expect(within(list).getByText(EMAIL)).toBeTruthy();
      expect(
        within(list).getByRole("button", { name: `Revoke ${EMAIL}` }),
      ).toBeTruthy();
      expect(within(list).getAllByRole("listitem")).toHaveLength(3);
    });
    expect(within(list).getByText("pending@example.com")).toBeTruthy();
    expect(within(list).getByText("invitee-0001@example.com")).toBeTruthy();
    expect(screen.queryByText(/Some items did not load/)).toBeNull();
  },
);
