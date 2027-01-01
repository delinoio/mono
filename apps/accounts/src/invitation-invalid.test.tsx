// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { act, cleanup, screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { pendingInvitation } from "./invitation.ts";
import { ACCOUNT_PATH, click } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  INVITATION_TOKEN,
  OUTSIDER,
  OUTSIDER_EMAIL,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * The literal wire message of the server contract. Do not import it from
 * `format.ts`: the tests then fail when only the constant in `format.ts`
 * drifts from the text that `servers/accounts-api` returns.
 */
const INVALID_MESSAGE = "the invitation is no longer valid";
const FRESH_TOKEN = "bai_fresh-token";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

test("replaces an invalidated invitation with replacement guidance and restores acceptance for a fresh link", async () => {
  pendingInvitation.save(INVITATION_TOKEN);
  const api = createFakeApi();
  api.userId = OUTSIDER;
  api.failNext.set(
    "AcceptInvitation",
    new ConnectError(INVALID_MESSAGE, Code.FailedPrecondition),
  );
  renderApp(`/billing/invitations/accept#token=${INVITATION_TOKEN}`, { api });
  await click(await screen.findByRole("button", { name: "Accept invitation" }));
  const main = within(screen.getByRole("main"));

  expect((await main.findByRole("alert")).textContent).toBe(
    "This invitation is no longer valid. Ask an owner or admin of the billing account to invite you again.",
  );
  expect(
    screen.queryByRole("button", { name: "Accept invitation" }),
  ).toBeNull();
  expect(screen.queryByRole("link", { name: "Not now" })).toBeNull();
  expect(
    screen
      .getByRole("link", { name: "Go to your billing accounts" })
      .getAttribute("href"),
  ).toBe("/billing");
  expect(
    api.calls.filter(({ method }) => method === "AcceptInvitation"),
  ).toHaveLength(1);
  expect(pendingInvitation.read()).toBeUndefined();

  // A fresh invitation link restores the acceptance form for its token.
  api.addInvitationToken(
    FRESH_TOKEN,
    ACCOUNT_ID,
    BillingAccountRole.VIEWER,
    OUTSIDER_EMAIL,
  );
  await act(async () => {
    window.location.hash = `token=${FRESH_TOKEN}`;
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  });
  await click(await screen.findByRole("button", { name: "Accept invitation" }));
  expect(window.location.pathname).toBe(ACCOUNT_PATH);
  expect(
    api.calls
      .filter(({ method }) => method === "AcceptInvitation")
      .map(({ request }) => request.invitationToken),
  ).toEqual([INVITATION_TOKEN, FRESH_TOKEN]);
});

test("keeps acceptance available for a transient failure and accepts on retry", async () => {
  const api = createFakeApi();
  api.userId = OUTSIDER;
  api.failNext.set(
    "AcceptInvitation",
    new ConnectError("down", Code.Unavailable),
  );
  renderApp(`/billing/invitations/accept#token=${INVITATION_TOKEN}`, { api });
  await click(await screen.findByRole("button", { name: "Accept invitation" }));

  expect(
    (await within(screen.getByRole("main")).findByRole("alert")).textContent,
  ).toBe("Delino Accounts is not available right now. Try again in a moment.");
  const retry = screen.getByRole<HTMLButtonElement>("button", {
    name: "Accept invitation",
  });
  expect(retry.disabled).toBe(false);
  await click(retry);
  expect(window.location.pathname).toBe(ACCOUNT_PATH);
  expect(
    api.calls.filter(({ method }) => method === "AcceptInvitation"),
  ).toHaveLength(2);
});

test("keeps acceptance available for another failed precondition", async () => {
  const api = createFakeApi();
  api.userId = OUTSIDER;
  api.failNext.set(
    "AcceptInvitation",
    new ConnectError(
      "cannot accept an invitation while your account is being deleted",
      Code.FailedPrecondition,
    ),
  );
  renderApp(`/billing/invitations/accept#token=${INVITATION_TOKEN}`, { api });
  await click(await screen.findByRole("button", { name: "Accept invitation" }));

  expect(
    (await within(screen.getByRole("main")).findByRole("alert")).textContent,
  ).toBe("cannot accept an invitation while your account is being deleted");
  expect(
    screen.getByRole("button", { name: "Accept invitation" }),
  ).toBeTruthy();
});
