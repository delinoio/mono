// SPDX-License-Identifier: Apache-2.0
// Members whose names render as the same text share one visible name, so their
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

// Each pair holds two names that render as the same text: a whitespace run,
// a canonical-equivalence pair (precomposed `é` and `e` with a combining
// acute accent) and two byte-identical names.
const collidingNamePairs = [
  { kind: "whitespace runs", names: ["Jane Doe", "Jane  Doe "] },
  {
    kind: "canonically equivalent names",
    names: ["\u00c9cole", "E\u0301cole"],
  },
  { kind: "byte-identical names", names: ["Atlas Team", "Atlas Team"] },
] as const;

describe("member names that render identically", () => {
  for (const { kind, names } of collidingNamePairs) {
    test(`identify ${kind} by ID in rows, role fields and removal confirmations`, async () => {
      const api = createFakeApi();
      api.userId = OWNER;
      const account = api.accounts.get(ACCOUNT_ID)!;
      const joined = account.members[0]!.createTime;
      for (const [userId, displayName] of [
        [FIRST_ID, names[0]],
        [SECOND_ID, names[1]],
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
      expect(within(list).getAllByText(new RegExp(FIRST_ID))).not.toHaveLength(
        0,
      );
      expect(within(list).getAllByText(new RegExp(SECOND_ID))).not.toHaveLength(
        0,
      );

      // Each role field identifies its member by ID too.
      for (const id of [FIRST_ID, SECOND_ID]) {
        expect(
          screen.getByRole("combobox", {
            name: new RegExp(`^Role of .*${id}`),
          }),
        ).toBeTruthy();
      }

      for (const id of [FIRST_ID, SECOND_ID]) {
        const other = id === FIRST_ID ? SECOND_ID : FIRST_ID;
        await click(
          within(list).getByRole("button", {
            name: new RegExp(`^Remove .*${id}`),
          }),
        );
        const dialog = within(await screen.findByRole("alertdialog"));
        expect(dialog.getByText(new RegExp(id))).toBeTruthy();
        expect(dialog.queryByText(new RegExp(other))).toBeNull();
        await click(dialog.getByRole("button", { name: "Cancel" }));
      }
    });
  }
});
