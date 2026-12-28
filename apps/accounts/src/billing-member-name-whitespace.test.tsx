// SPDX-License-Identifier: Apache-2.0
// Members whose names differ only by whitespace render the same text, so their
// rows, role fields and confirmations need the user ID.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const FIRST_ID = "user-jane-one";
const SECOND_ID = "user-jane-two";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

describe("member names that differ only by whitespace", () => {
  test("identify the selected member by ID in the removal confirmation", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    const joined = account.members[0]!.createTime;
    for (const [userId, displayName] of [
      [FIRST_ID, "Jane Doe"],
      [SECOND_ID, "Jane  Doe "],
    ] as const) {
      account.members.push({
        billingAccountId: account.id,
        userId,
        role: BillingAccountRole.VIEWER,
        displayName,
        createTime: joined,
      });
    }
    renderApp(`/billing/${ACCOUNT_ID}/members`, { api });
    const list = await screen.findByRole("list", { name: "Members" });
    await settle();
    // Both rows show their own user ID next to the name.
    expect(within(list).getAllByText(new RegExp(FIRST_ID))).not.toHaveLength(0);
    expect(within(list).getAllByText(new RegExp(SECOND_ID))).not.toHaveLength(
      0,
    );

    for (const id of [FIRST_ID, SECOND_ID]) {
      const other = id === FIRST_ID ? SECOND_ID : FIRST_ID;
      await click(
        within(list).getByRole("button", {
          name: new RegExp(`^Remove .*Jane\\s+Doe.*${id}`),
        }),
      );
      const dialog = within(await screen.findByRole("alertdialog"));
      expect(dialog.getByText(new RegExp(id))).toBeTruthy();
      expect(dialog.queryByText(new RegExp(other))).toBeNull();
      await click(dialog.getByRole("button", { name: "Cancel" }));
    }
  });
});
