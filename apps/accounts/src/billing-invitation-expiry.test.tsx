// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  BillingAccountRole,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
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
  within,
} from "@testing-library/react";
import {
  ACCOUNT_ID,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { deferNextReply } from "./testing/form-submit-deferral.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * The pending invitation list retires rows that expire while Members stays
 * open. Every test runs on a fake clock, because an invitation expiry cannot
 * be waited for in real time.
 */

const NOW = Date.parse("2026-11-01T00:00:00Z");
const EXPIRING_INVITATION_MS = 5_000;
const LATER_INVITATION_MS = 24 * 60 * 60 * 1000;
const EXPIRING_EMAIL = "expiring@example.com";
const LATER_EMAIL = "later@example.com";
/** Enough fake time for the loading skeleton delay and the first reads. */
const SETTLE_MS = 100;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

function useFakeClock() {
  rs.useFakeTimers({
    now: NOW,
    toFake: [
      "setTimeout",
      "clearTimeout",
      "setInterval",
      "clearInterval",
      "Date",
    ],
  });
}

/** Runs the fake clock forward inside `act`, flushing pending requests. */
async function advance(ms: number) {
  await act(async () => {
    await rs.advanceTimersByTimeAsync(ms);
    await new Promise((resolve) => rs.getRealTimers().setTimeout(resolve, 20));
  });
}

function invitation(invitationId: string, email: string, expiresAt: number) {
  return {
    invitationId,
    billingAccountId: ACCOUNT_ID,
    email,
    role: BillingAccountRole.VIEWER,
    state: InvitationState.PENDING,
    inviterUserId: OWNER,
    createTime: timestampFromMs(NOW),
    expireTime: timestampFromMs(expiresAt),
  };
}

function invitationApi({
  expiringAt = NOW + EXPIRING_INVITATION_MS,
  laterAt = NOW + LATER_INVITATION_MS,
  skewMs = 0,
}: {
  expiringAt?: number;
  laterAt?: number;
  skewMs?: number;
} = {}) {
  const api = createFakeApi();
  // The fake server clock follows the test clock, with an optional lag so a
  // test can make the browser clock ahead of the server.
  api.now = () => Date.now() - skewMs;
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.invitations = [
    invitation(
      "0193a1b2-0002-7000-8000-000000000001",
      EXPIRING_EMAIL,
      expiringAt,
    ),
    invitation("0193a1b2-0002-7000-8000-000000000002", LATER_EMAIL, laterAt),
  ];
  return api;
}

function listReads(api: FakeApi) {
  return api.calls.filter(({ method }) => method === "ListInvitations").length;
}

function revokeButton(email: string) {
  return screen.queryByRole("button", { name: `Revoke ${email}` });
}

async function openMembers(api: FakeApi) {
  renderApp(`/billing/${ACCOUNT_ID}`, { api });
  await advance(SETTLE_MS);
  await advance(SETTLE_MS);
  await act(async () => {
    fireEvent.click(screen.getByRole("link", { name: "Members" }));
  });
  await advance(SETTLE_MS);
}

async function advanceTo(instant: number) {
  const delay = instant - Date.now();
  if (delay > 0) await advance(delay);
  await advance(SETTLE_MS);
}

describe("pending invitation expiry", () => {
  test("refreshes the pending list when an open invitation reaches its expiry", async () => {
    useFakeClock();
    const api = invitationApi();

    await openMembers(api);
    const initial = screen.getByRole("list", {
      name: "Pending invitations",
    });
    expect(
      within(initial).getByRole("button", {
        name: `Revoke ${EXPIRING_EMAIL}`,
      }),
    ).toBeTruthy();
    expect(
      within(initial).getByRole("button", { name: `Revoke ${LATER_EMAIL}` }),
    ).toBeTruthy();
    expect(listReads(api)).toBe(1);

    // The expired row is still listed just before its expiry.
    const untilExpiry = NOW + EXPIRING_INVITATION_MS - Date.now();
    expect(untilExpiry).toBeGreaterThan(0);
    await advance(untilExpiry - 1);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(1);

    // The expiry refreshes only the unexpired row, before any revoke can fail.
    await advance(1);
    await advance(SETTLE_MS);

    const refreshed = screen.getByRole("list", {
      name: "Pending invitations",
    });
    expect(within(refreshed).getByText(LATER_EMAIL)).toBeTruthy();
    expect(within(refreshed).queryByText(EXPIRING_EMAIL)).toBeNull();
    expect(within(refreshed).getAllByRole("button")).toHaveLength(1);
    expect(listReads(api)).toBe(2);
    expect(
      api.calls.filter(({ method }) => method === "RevokeInvitation"),
    ).toHaveLength(0);

    // The removal is one-shot; the next expiry does not poll in the meantime.
    await advance(60_000);
    expect(listReads(api)).toBe(2);
    expect(revokeButton(LATER_EMAIL)).toBeTruthy();
  });

  test("recovers an invitation that expires while the pending list reply is in flight", async () => {
    useFakeClock();
    const api = invitationApi();
    const delivery = deferNextReply<{
      invitations: { email: string }[];
    }>(api, "ListInvitations");
    try {
      await openMembers(api);
      expect(
        screen.queryByRole("list", { name: "Pending invitations" }),
      ).toBeNull();
      expect(listReads(api)).toBe(1);
      expect(
        (await delivery.captured).invitations.map(({ email }) => email),
      ).toContain(EXPIRING_EMAIL);

      // The server filtered the list before the invitation expired, and the
      // reply arrives after its expiry.
      await advanceTo(NOW + EXPIRING_INVITATION_MS);
      await act(async () => {
        delivery.release();
      });
      await advance(SETTLE_MS);
      expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
      expect(revokeButton(LATER_EMAIL)).toBeTruthy();
      expect(listReads(api)).toBe(1);

      // The bounded recovery refresh reads the server after the expiry.
      await advance(1_000);
      await advance(SETTLE_MS);
      expect(revokeButton(EXPIRING_EMAIL)).toBeNull();
      expect(revokeButton(LATER_EMAIL)).toBeTruthy();
      expect(listReads(api)).toBe(2);
    } finally {
      delivery.release();
    }
  });

  test("recovers the expired row when a browser clock ahead of the server returns it again", async () => {
    useFakeClock();
    const api = invitationApi({ skewMs: 2_000 });

    await openMembers(api);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(revokeButton(LATER_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(1);

    // At the browser expiry the server still considers the row pending.
    await advanceTo(NOW + EXPIRING_INVITATION_MS);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(2);

    // The first bounded recovery read still gets the row from the server.
    await advance(1_000);
    await advance(SETTLE_MS);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(3);

    // The next bounded recovery read runs after the server expiry.
    await advance(2_000);
    await advance(SETTLE_MS);
    expect(revokeButton(EXPIRING_EMAIL)).toBeNull();
    expect(revokeButton(LATER_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(4);
  });

  test("keeps a later invitation expiry armed while an overdue row recovers", async () => {
    useFakeClock();
    const api = invitationApi({ laterAt: NOW + 7_000, skewMs: 2_000 });

    await openMembers(api);
    await advanceTo(NOW + EXPIRING_INVITATION_MS);
    // The expiry refresh returned both rows because the server is behind.
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(2);

    // A bounded recovery read still has the overdue row from the server.
    await advance(1_000);
    await advance(SETTLE_MS);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(3);

    // The later invitation expiry fires before the next overdue recovery read
    // and refreshes the list.
    await advanceTo(NOW + 7_000);
    expect(revokeButton(EXPIRING_EMAIL)).toBeNull();
    expect(revokeButton(LATER_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(4);
  });

  test("does not auto-refresh a row that expired before Members opened", async () => {
    useFakeClock();
    const api = invitationApi({
      expiringAt: NOW - 1_000,
      skewMs: 2_000,
    });

    await openMembers(api);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(1);

    await advance(60_000);
    await advance(60_000);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(1);
  });

  test("stops bounded recovery when the server keeps returning the expired row", async () => {
    useFakeClock();
    const api = invitationApi();
    api.now = () => NOW - 10_000;

    await openMembers(api);
    await advanceTo(NOW + EXPIRING_INVITATION_MS);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(2);

    // The expiry refresh plus five bounded recovery reads, then no more.
    await advance(40_000);
    await advance(SETTLE_MS);
    expect(revokeButton(EXPIRING_EMAIL)).toBeTruthy();
    expect(listReads(api)).toBe(7);

    await advance(120_000);
    expect(listReads(api)).toBe(7);
  });
});
