// SPDX-License-Identifier: Apache-2.0
// Members whose names render the same share no visible difference, so their
// rows, role fields, action names and confirmations need the user ID.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { click } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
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

  test("keeps generated labels distinct from literal display names", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.members.splice(1);
    const joined = account.members[0]!.createTime;
    for (const [userId, displayName] of [
      ["test-A", "Anna"],
      ["test-B", "Anna"],
      ["test-C", "Anna (test-A)"],
    ] as const) {
      account.members.push({
        billingAccountId: account.id,
        userId,
        role: BillingAccountRole.ADMIN,
        displayName,
        createTime: joined,
      });
    }
    renderApp(`/billing/${ACCOUNT_ID}/members`, { api });
    const list = await screen.findByRole("list", { name: "Members" });
    await settle();

    const rows = within(list).getAllByRole("listitem");
    const rowFor = (id: string) => {
      const row = rows.find(
        (item) =>
          within(item).queryByRole("combobox", {
            name: new RegExp(`^Role of .* \\(${id}\\)$`),
          }) !== null,
      );
      expect(row).toBeTruthy();
      return row!;
    };

    for (const id of ["test-A", "test-B", "test-C"] as const) {
      const row = rowFor(id);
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

    expect(
      within(list).getAllByRole("combobox", { name: /^Role of / }),
    ).toHaveLength(3);
    expect(
      within(list).getAllByRole("button", { name: /^Make owner / }),
    ).toHaveLength(3);
    expect(
      within(list).getAllByRole("button", { name: /^Remove / }),
    ).toHaveLength(3);
    for (const id of ["test-A", "test-B", "test-C"] as const) {
      expect(
        within(list).getAllByRole("combobox", {
          name: new RegExp(`^Role of .* \\(${id}\\)$`),
        }),
      ).toHaveLength(1);
      expect(
        within(list).getAllByRole("button", {
          name: new RegExp(`^Make owner .* \\(${id}\\)$`),
        }),
      ).toHaveLength(1);
      expect(
        within(list).getAllByRole("button", {
          name: new RegExp(`^Remove .* \\(${id}\\)$`),
        }),
      ).toHaveLength(1);
    }

    for (const action of ["Make owner", "Remove"] as const) {
      const titles: string[] = [];
      for (const id of ["test-A", "test-C"] as const) {
        const row = rowFor(id);
        await click(
          within(row).getByRole("button", {
            name: new RegExp(`^${action} .* \\(${id}\\)$`),
          }),
        );
        const dialog = within(await screen.findByRole("alertdialog"));
        const title = dialog.getByRole("heading").textContent ?? "";
        const qualifier =
          action === "Make owner"
            ? new RegExp(`\\(${id}\\) the owner\\?$`)
            : new RegExp(`\\(${id}\\)\\?$`);
        expect(title).toMatch(qualifier);
        titles.push(title);
        await click(dialog.getByRole("button", { name: "Cancel" }));
      }
      expect(titles[0]).not.toBe(titles[1]);
    }
  });
});
