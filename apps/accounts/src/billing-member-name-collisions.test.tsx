// SPDX-License-Identifier: Apache-2.0
// Members whose names render the same share no visible difference, so their
// rows, role fields, action names and confirmations need the user ID.
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { calls, click } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  addMembers,
  createFakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { HEAVY_LIST_WAIT_MS, listRows } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

const FIRST_ID = "user-first";
const SECOND_ID = "user-second";
const UNIQUE_ID = "user-unique";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("billing members whose names render identically", () => {
  test.each([
    {
      kind: "names that differ only by whitespace",
      first: "Riley Chen",
      second: "Riley  Chen ",
    },
    {
      kind: "exactly matching names",
      first: "Riley Chen",
      second: "Riley Chen",
    },
    {
      kind: "canonically equivalent names",
      first: "Jos\u00e9",
      second: "Jose\u0301",
    },
  ])("identify each member by ID for $kind", async ({ first, second }) => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    const joined = account.members[0]!.createTime;
    for (const [userId, displayName] of [
      [FIRST_ID, first],
      [SECOND_ID, second],
      [UNIQUE_ID, "Sam Rivera"],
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

    const rows = within(list).getAllByRole("listitem");
    const rowFor = (id: string) => {
      const row = rows.find((item) => item.textContent?.includes(`(${id})`));
      expect(row).toBeTruthy();
      return row!;
    };

    for (const [id, displayName] of [
      [FIRST_ID, first],
      [SECOND_ID, second],
    ] as const) {
      const row = rowFor(id);
      expect(row.textContent?.normalize("NFC")).toContain(
        `${displayName.normalize("NFC")} (${id})`,
      );
      expect(
        within(row).getByRole("combobox", {
          name: new RegExp(`^Role of .* \\(${id}\\)$`),
        }),
      ).toBeTruthy();
      expect(
        within(row).getByRole("button", {
          name: new RegExp(`^Make owner .* \\(${id}\\)$`),
        }),
      ).toBeTruthy();
      expect(
        within(row).getByRole("button", {
          name: new RegExp(`^Remove .* \\(${id}\\)$`),
        }),
      ).toBeTruthy();
    }

    // A member whose name no one else shares stays unqualified.
    const unique = rows.find((item) =>
      item.textContent?.includes("Sam Rivera"),
    )!;
    expect(unique.textContent).not.toContain(`(${UNIQUE_ID})`);
    expect(
      within(unique).getByRole("combobox", { name: "Role of Sam Rivera" }),
    ).toBeTruthy();

    for (const id of [FIRST_ID, SECOND_ID]) {
      const other = id === FIRST_ID ? SECOND_ID : FIRST_ID;
      const row = rowFor(id);
      for (const action of ["Remove", "Make owner"] as const) {
        await click(
          within(row).getByRole("button", {
            name: new RegExp(`^${action} .* \\(${id}\\)$`),
          }),
        );
        const dialog = within(await screen.findByRole("alertdialog"));
        expect(dialog.getByText(new RegExp(`\\(${id}\\)`))).toBeTruthy();
        expect(dialog.queryByText(new RegExp(`\\(${other}\\)`))).toBeNull();
        await click(dialog.getByRole("button", { name: "Cancel" }));
      }
    }
  });

  test("identifies the member by ID while a later roster page is pending", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    // Three seeded members and 196 numbered viewers fill the first page once
    // the first Robin Green is added.
    addMembers(account, 196);
    const joinTime = (minute: number) =>
      timestampFromMs(Date.UTC(2026, 10, 2, 0, minute));
    account.members.push(
      {
        billingAccountId: account.id,
        userId: FIRST_ID,
        role: BillingAccountRole.VIEWER,
        displayName: "Robin Green",
        createTime: joinTime(0),
      },
      {
        billingAccountId: account.id,
        userId: SECOND_ID,
        role: BillingAccountRole.VIEWER,
        displayName: "Robin Green",
        createTime: joinTime(1),
      },
    );
    // Hold both pages first so page two stays in flight while the dialog is
    // inspected; release page one immediately after render starts.
    const firstPage = deferNextCall(api, "ListMembers");
    const secondPage = deferNextCall(api, "ListMembers");
    try {
      renderApp(`/billing/${ACCOUNT_ID}/members`, { api });
      firstPage.release();
      await waitFor(() => expect(listRows("Members")).toHaveLength(200), {
        timeout: HEAVY_LIST_WAIT_MS,
      });
      await waitFor(() => expect(calls(api, "ListMembers")).toHaveLength(2));

      // Without the ID, the first Robin Green's confirmation is actionable
      // with only a name that page two can show belongs to two members.
      const firstRow = listRows("Members").find((row) =>
        row.textContent?.includes(`(${FIRST_ID})`),
      );
      expect(firstRow).toBeTruthy();
      expect(firstRow!.textContent).toContain(`Robin Green (${FIRST_ID})`);
      await click(
        within(firstRow!).getByRole("button", {
          name: `Remove Robin Green (${FIRST_ID})`,
        }),
      );
      const dialog = within(
        await screen.findByRole("alertdialog", {
          name: `Remove Robin Green (${FIRST_ID})?`,
        }),
      );
      expect(
        dialog.getByRole("button", { name: "Remove member" }),
      ).toBeTruthy();
      expect(dialog.queryByText(new RegExp(`\\(${SECOND_ID}\\)`))).toBeNull();

      secondPage.release();
      await waitFor(() => expect(listRows("Members")).toHaveLength(201), {
        timeout: HEAVY_LIST_WAIT_MS,
      });
      const secondRow = listRows("Members").find((row) =>
        row.textContent?.includes(`(${SECOND_ID})`),
      );
      expect(secondRow).toBeTruthy();
      expect(secondRow!.textContent).toContain(`Robin Green (${SECOND_ID})`);
      const stillOpen = within(
        screen.getByRole("alertdialog", {
          name: `Remove Robin Green (${FIRST_ID})?`,
        }),
      );
      expect(
        stillOpen.getByRole("button", { name: "Remove member" }),
      ).toBeTruthy();
      expect(
        stillOpen.queryByText(new RegExp(`\\(${SECOND_ID}\\)`)),
      ).toBeNull();
      expect(calls(api, "RemoveMember")).toEqual([]);
    } finally {
      firstPage.release();
      secondPage.release();
    }
  });
});
