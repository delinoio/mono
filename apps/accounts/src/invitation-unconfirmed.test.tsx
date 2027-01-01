// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { ACCOUNT_ID, createFakeApi, type FakeApi } from "./testing/fake-api.ts";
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

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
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
  expect(send.disabled).toBe(true);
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
