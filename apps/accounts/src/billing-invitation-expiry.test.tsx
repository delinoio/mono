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

/** Runs the fake clock forward inside `act`, flushing pending requests. */
async function advance(ms: number) {
  await act(async () => {
    await rs.advanceTimersByTimeAsync(ms);
    await new Promise((resolve) => rs.getRealTimers().setTimeout(resolve, 20));
  });
}

function invitation(invitationId: string, email: string, lifetimeMs: number) {
  return {
    invitationId,
    billingAccountId: ACCOUNT_ID,
    email,
    role: BillingAccountRole.VIEWER,
    state: InvitationState.PENDING,
    inviterUserId: OWNER,
    createTime: timestampFromMs(NOW),
    expireTime: timestampFromMs(NOW + lifetimeMs),
  };
}

function invitationApi() {
  const api = createFakeApi();
  // The fake server clock follows the test clock, so it rejects an expired
  // invitation with FailedPrecondition and omits it from the pending list.
  api.now = () => Date.now();
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.invitations = [
    invitation(
      "0193a1b2-0002-7000-8000-000000000001",
      EXPIRING_EMAIL,
      EXPIRING_INVITATION_MS,
    ),
    invitation(
      "0193a1b2-0002-7000-8000-000000000002",
      LATER_EMAIL,
      LATER_INVITATION_MS,
    ),
  ];
  return api;
}

function listReads(api: FakeApi) {
  return api.calls.filter(({ method }) => method === "ListInvitations").length;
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

describe("pending invitation expiry", () => {
  test("refreshes the pending list when an open invitation reaches its expiry", async () => {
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
    expect(
      screen.getByRole("button", { name: `Revoke ${EXPIRING_EMAIL}` }),
    ).toBeTruthy();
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
  });
});
