// SPDX-License-Identifier: Apache-2.0
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, test } from "@rstest/core";
import { Code, createClient } from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { CreditService } from "@delino/accounts-protos/v1/credit_pb";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
  type FakeAccount,
  OUTSIDER,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { walkPages } from "./testing/walk-pages.ts";

const SEEDED_NAME = "Account 0001";

describe("addBillingAccounts", () => {
  test("seeds the signed-in user as the only owner of each account", async () => {
    const api = createFakeApi();
    api.userId = VIEWER;
    addBillingAccounts(api, 2);
    const client = createClient(BillingAccountService, api.transport);

    const { billingAccounts } = await client.listBillingAccounts({});
    const names = billingAccounts.map((a) => a.name);
    expect(names).toContain(SEEDED_NAME);
    expect(names).toContain("Account 0002");

    const seeded = [...api.accounts.values()].filter((a) =>
      a.name.startsWith("Account "),
    );
    expect(seeded).toHaveLength(2);
    for (const account of seeded) {
      expect(account.members).toHaveLength(1);
      expect(account.members[0]).toMatchObject({
        billingAccountId: account.id,
        userId: VIEWER,
        role: BillingAccountRole.OWNER,
      });
      expect(account.invitations).toEqual([]);
      expect(account.linked).toEqual([]);
    }
  });

  test("excludes the seeded accounts for another user", async () => {
    const api = createFakeApi();
    api.userId = VIEWER;
    addBillingAccounts(api, 1);
    api.userId = OUTSIDER;
    const client = createClient(BillingAccountService, api.transport);

    const { billingAccounts } = await client.listBillingAccounts({});
    expect(billingAccounts.map((a) => a.name)).not.toContain(SEEDED_NAME);
  });

  test("still lists the seeded accounts for the default owner identity", async () => {
    const api = createFakeApi();
    expect(api.userId).toBe(OWNER);
    addBillingAccounts(api, 1);
    const client = createClient(BillingAccountService, api.transport);

    const { billingAccounts } = await client.listBillingAccounts({});
    expect(billingAccounts.map((a) => a.name)).toContain(SEEDED_NAME);
  });

  test("gives each generated account its own ledger entries", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 2);
    const client = createClient(CreditService, api.transport);
    const generated = [...api.accounts.values()].filter(
      (a) => a.name.startsWith("Account ") && a.id !== ACCOUNT_ID,
    );
    expect(generated.length).toBeGreaterThanOrEqual(2);

    const seededEntries = (
      await client.listLedgerEntries({ billingAccountId: ACCOUNT_ID })
    ).ledgerEntries;
    expect(seededEntries.length).toBeGreaterThan(0);
    for (const entry of seededEntries) {
      expect(entry.billingAccountId).toBe(ACCOUNT_ID);
    }

    const entryIds = seededEntries.map((e) => e.ledgerEntryId);
    for (const account of generated) {
      const { ledgerEntries } = await client.listLedgerEntries({
        billingAccountId: account.id,
      });
      expect(ledgerEntries).toHaveLength(seededEntries.length);
      for (const entry of ledgerEntries) {
        expect(entry.billingAccountId).toBe(account.id);
        entryIds.push(entry.ledgerEntryId);
      }
    }
    expect(new Set(entryIds).size).toBe(entryIds.length);
  });
});

describe("fake ListBillingAccounts ordering", () => {
  const EARLY = timestampFromDate(new Date("2026-10-01T00:00:00Z"));
  const LATE = timestampFromDate(new Date("2026-10-02T00:00:00Z"));

  /** Inserts accounts in the given order with the given IDs and creation times. */
  function seedOrdered(
    specs: {
      id: string;
      name: string;
      createTime: FakeAccount["createTime"];
    }[],
  ) {
    const api = createFakeApi();
    const template = api.accounts.get(ACCOUNT_ID)!;
    api.accounts.clear();
    for (const { id, name, createTime } of specs) {
      api.accounts.set(id, {
        ...template,
        id,
        name,
        createTime,
        members: [{ ...template.members[0], billingAccountId: id }],
      });
    }
    return { api, client: createClient(BillingAccountService, api.transport) };
  }

  test("returns the stored creation time in every view", async () => {
    const { client } = seedOrdered([
      {
        id: "0193a1b2-0003-7000-8000-000000000001",
        name: "A",
        createTime: LATE,
      },
    ]);
    const { billingAccounts } = await client.listBillingAccounts({});
    expect(billingAccounts.map((a) => a.createTime)).toEqual([LATE]);
    const { billingAccount } = await client.getBillingAccount({
      billingAccountId: billingAccounts[0].billingAccountId,
    });
    expect(billingAccount?.createTime).toEqual(LATE);
  });

  test("orders by creation time and then ID before paging, not by insertion order", async () => {
    // A sorts first by ID but was created last. B and C tie in time, so the
    // ID decides between them. Insertion order is A, C, B.
    const { client } = seedOrdered([
      {
        id: "0193a1b2-0003-7000-8000-00000000000a",
        name: "A",
        createTime: LATE,
      },
      {
        id: "0193a1b2-0003-7000-8000-00000000000c",
        name: "C",
        createTime: EARLY,
      },
      {
        id: "0193a1b2-0003-7000-8000-00000000000b",
        name: "B",
        createTime: EARLY,
      },
    ]);

    const names: string[] = [];
    const tokens: string[] = [];
    await walkPages(
      3,
      (pageToken) => client.listBillingAccounts({ pageSize: 1, pageToken }),
      (page) => {
        expect(page.billingAccounts).toHaveLength(1);
        names.push(page.billingAccounts[0].name);
        tokens.push(page.nextPageToken);
      },
    );

    expect(names).toEqual(["B", "C", "A"]);
    expect(tokens.slice(0, -1).every((token) => token !== "")).toBe(true);
    expect(tokens.at(-1)).toBe("");
  });

  test.each([
    ["stays in the list", () => {}],
    [
      "is deleted",
      (account: FakeAccount) => {
        account.deleted = true;
      },
    ],
    [
      "loses the caller's membership",
      (account: FakeAccount) => {
        account.members = [];
      },
    ],
  ])(
    "continues after the last returned account when the first one %s",
    async (_name, change) => {
      // B and C tie in time, so the ID decides between them.
      const { api, client } = seedOrdered([
        {
          id: "0193a1b2-0003-7000-8000-00000000000a",
          name: "A",
          createTime: EARLY,
        },
        {
          id: "0193a1b2-0003-7000-8000-00000000000c",
          name: "C",
          createTime: LATE,
        },
        {
          id: "0193a1b2-0003-7000-8000-00000000000b",
          name: "B",
          createTime: LATE,
        },
      ]);

      const names: string[] = [];
      await walkPages(
        3,
        (pageToken) => client.listBillingAccounts({ pageSize: 1, pageToken }),
        (page) => {
          names.push(...page.billingAccounts.map((a) => a.name));
          if (names.length === 1) {
            change(api.accounts.get("0193a1b2-0003-7000-8000-00000000000a")!);
          }
        },
      );

      expect(names).toEqual(["A", "B", "C"]);
    },
  );

  test("continues within a creation time after the anchor row is deleted", async () => {
    const { api, client } = seedOrdered(
      ["a", "b", "c"].map((suffix) => ({
        id: `0193a1b2-0003-7000-8000-00000000000${suffix}`,
        name: suffix,
        createTime: EARLY,
      })),
    );
    const first = await client.listBillingAccounts({ pageSize: 2 });
    api.accounts.get("0193a1b2-0003-7000-8000-00000000000b")!.deleted = true;
    const last = await client.listBillingAccounts({
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(last.billingAccounts.map((a) => a.name)).toEqual(["c"]);
    expect(last.nextPageToken).toBe("");
  });

  test("rejects an offset token and a token of another caller", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const client = createClient(BillingAccountService, api.transport);
    const { nextPageToken } = await client.listBillingAccounts({ pageSize: 1 });
    await expect(
      client.listBillingAccounts({ pageToken: "p1" }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    api.userId = OUTSIDER;
    await expect(
      client.listBillingAccounts({ pageToken: nextPageToken }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  });

  test("compares nanoseconds when the seconds match", async () => {
    const { client } = seedOrdered([
      {
        id: "0193a1b2-0003-7000-8000-00000000000a",
        name: "A",
        createTime: { ...EARLY, nanos: 2 },
      },
      {
        id: "0193a1b2-0003-7000-8000-00000000000b",
        name: "B",
        createTime: { ...EARLY, nanos: 1 },
      },
    ]);
    const { billingAccounts } = await client.listBillingAccounts({});
    expect(billingAccounts.map((a) => a.name)).toEqual(["B", "A"]);
  });

  test("keeps the ascending ID order of generated accounts that share the seed time", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 201);
    const client = createClient(BillingAccountService, api.transport);

    const first = await client.listBillingAccounts({ pageSize: 200 });
    expect(first.billingAccounts).toHaveLength(200);
    expect(first.nextPageToken).not.toBe("");
    const last = await client.listBillingAccounts({
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    expect(last.nextPageToken).toBe("");
    const ids = [...first.billingAccounts, ...last.billingAccounts].map(
      (a) => a.billingAccountId,
    );
    expect(ids).toHaveLength(202);
    expect(ids).toEqual([...ids].sort());
  });
});
