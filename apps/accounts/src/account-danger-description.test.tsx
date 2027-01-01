// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

const BILLING_HINT = "Resolve the billing ownership blocker above to continue.";
const BILLING_PLURAL_HINT =
  "Resolve each billing ownership blocker above to continue.";
const PERSONAL_HINT = "Unlink your personal organization to continue.";
const TEAM_HINT = "Resolve the team ownership blocker above to continue.";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

function deleteButton() {
  return screen.getByRole("button", {
    name: "Delete account",
  }) as HTMLButtonElement;
}

async function refreshDeletionStatus(api: FakeApi) {
  const before = api.calls.filter(
    (call) => call.method === "GetAccountDeletionStatus",
  ).length;
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await waitFor(() => {
    expect(
      api.calls.filter((call) => call.method === "GetAccountDeletionStatus")
        .length,
    ).toBeGreaterThan(before);
  });
}

async function expectBlockedAction(description: string) {
  await waitFor(() => {
    const button = deleteButton();
    expect(button.disabled).toBe(true);
    const describedBy = button.getAttribute("aria-describedby");
    expect(describedBy).toBeTruthy();
    expect(document.getElementById(describedBy!)?.textContent).toBe(
      description,
    );
  });
  const button = screen.getByRole("button", {
    name: "Delete account",
    description,
  });
  expect((button as HTMLButtonElement).disabled).toBe(true);
}

describe("account danger zone deletion blocker description", () => {
  test("exposes the current blocker in the disabled Delete account action description", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    // The seeded account belongs to OWNER; this adds a second owned account.
    addBillingAccounts(api, 1);
    renderApp("/account/danger", { api });

    await screen.findByText("2 blockers");
    await expectBlockedAction(BILLING_PLURAL_HINT);

    const [extraAccountId] = [...api.accounts.keys()].filter(
      (id) => id !== ACCOUNT_ID,
    );
    api.accounts.delete(extraAccountId!);
    await refreshDeletionStatus(api);
    await screen.findByText("1 blocker");
    await expectBlockedAction(BILLING_HINT);

    api.accounts.delete(ACCOUNT_ID);
    api.personalBillingLinked = true;
    await refreshDeletionStatus(api);
    await expectBlockedAction(PERSONAL_HINT);

    api.personalBillingLinked = false;
    api.teamOwnerIds.add(OWNER);
    await refreshDeletionStatus(api);
    await expectBlockedAction(TEAM_HINT);

    api.teamOwnerIds.delete(OWNER);
    await refreshDeletionStatus(api);
    await waitFor(() => {
      const button = deleteButton();
      expect(button.disabled).toBe(false);
      expect(button.getAttribute("aria-describedby")).toBeNull();
    });
    expect(screen.queryByText(BILLING_PLURAL_HINT)).toBeNull();
    expect(screen.queryByText(BILLING_HINT)).toBeNull();
    expect(screen.queryByText(PERSONAL_HINT)).toBeNull();
    expect(screen.queryByText(TEAM_HINT)).toBeNull();
    expect(
      screen.queryByRole("button", {
        name: "Delete account",
        description: TEAM_HINT,
      }),
    ).toBeNull();
  });
});
