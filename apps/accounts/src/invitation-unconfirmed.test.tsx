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
import { ACCOUNT_ID, createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * `CreateInvitation` returns `unavailable` when it cannot confirm that the
 * invitation email was sent, and the invitation can stay pending. The Members
 * page then has to show that invitation so that the user can revoke it.
 */

const EMAIL = "guest@example.com";
const UNCONFIRMED =
  "We could not confirm that the invitation was sent. If the address is in the pending list, revoke it before you invite it again.";

function unavailable() {
  return new ConnectError("the email is not confirmed", Code.Unavailable);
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

async function invite() {
  await click(screen.getByRole("button", { name: "Invite by email" }));
  await act(async () => {
    fireEvent.input(screen.getByRole("textbox", { name: "Email" }), {
      target: { value: EMAIL },
    });
  });
  await click(screen.getByRole("button", { name: "Send invitation" }));
}

async function closeDialog() {
  await click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }),
  );
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

test("shows a saved invitation after an unconfirmed send and revokes it", async () => {
  const api = createFakeApi();
  await openMembers(api);
  api.nextInvitationFault = unavailable();

  await invite();

  const dialog = screen.getByRole("dialog", { name: "Invite by email" });
  expect(within(dialog).getByRole("alert").textContent).toContain(UNCONFIRMED);
  expect(screen.queryByText(`An invitation is sent to ${EMAIL}.`)).toBeNull();

  await closeDialog();
  const list = screen.getByRole("list", { name: "Pending invitations" });
  expect(within(list).getByText(EMAIL)).toBeTruthy();

  await click(within(list).getByRole("button", { name: "Revoke" }));
  expect(screen.getByText("No pending invitations")).toBeTruthy();

  // The revoked address can be invited again.
  await invite();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(
    within(screen.getByRole("list", { name: "Pending invitations" })).getByText(
      EMAIL,
    ),
  ).toBeTruthy();
});

test("shows no invitation when a failed request saved none", async () => {
  const api = createFakeApi();
  await openMembers(api);
  api.failNext.set("CreateInvitation", unavailable());
  const reads = () =>
    api.calls.filter((call) => call.method === "ListInvitations").length;
  const readsBefore = reads();

  await invite();

  const dialog = screen.getByRole("dialog", { name: "Invite by email" });
  expect(within(dialog).getByRole("alert").textContent).toContain(UNCONFIRMED);
  expect(reads()).toBeGreaterThan(readsBefore);
  await closeDialog();
  expect(screen.getByText("No pending invitations")).toBeTruthy();
  expect(
    screen.queryByRole("list", { name: "Pending invitations" }),
  ).toBeNull();
});
