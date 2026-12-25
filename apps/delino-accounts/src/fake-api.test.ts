// SPDX-License-Identifier: Apache-2.0
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingUsageService,
  Meter,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  addInvoices,
  addLedgerEntries,
  addUsageRows,
  ADMIN,
  checkoutTransactionId,
  createFakeApi,
  OUTSIDER,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { walkPages } from "./testing/walk-pages.ts";

const DECEMBER = { year: 2026, month: 12 };
const JANUARY = { year: 2027, month: 1 };
const UTC_ROLLOVER = Date.parse("2027-01-01T00:00:00.000Z");

/** Seeds 201 rows per list, so that the first page of 200 leaves one row. */
function seeded() {
  const api = createFakeApi({ usageMonth: DECEMBER });
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.ledger = [];
  account.invoices = [];
  account.usage = [];
  addLedgerEntries(account, 201);
  addInvoices(account, 201);
  addUsageRows(account, 201);
  return {
    api,
    credit: createClient(CreditService, api.transport),
    usage: createClient(BillingUsageService, api.transport),
  };
}

const rejection = async (promise: Promise<unknown>) => {
  try {
    await promise;
  } catch (error) {
    return ConnectError.from(error);
  }
  throw new Error("the call did not fail");
};

describe("fake billing history pagination", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  test("ListLedgerEntries pages by the page size and ends with an empty token", async () => {
    const { credit } = seeded();
    const first = await credit.listLedgerEntries({
      billingAccountId: ACCOUNT_ID,
      pageSize: 200,
    });
    expect(first.ledgerEntries).toHaveLength(200);
    expect(first.nextPageToken).not.toBe("");
    const last = await credit.listLedgerEntries({
      billingAccountId: ACCOUNT_ID,
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    expect(last.ledgerEntries.map((entry) => entry.organizationId)).toEqual([
      "org-0001",
    ]);
    expect(last.nextPageToken).toBe("");
  });

  test("ListLedgerEntries traverses the stored rows newest first without reordering them", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    addLedgerEntries(account, 2);
    const storedLedger = account.ledger;
    const storedIds = storedLedger.map((entry) => entry.ledgerEntryId);
    const [newest, oldest, firstUsage, secondUsage] = storedLedger;
    const credit = createClient(CreditService, api.transport);

    let pageToken = "";
    for (const expected of [newest, secondUsage, firstUsage, oldest]) {
      const response = await credit.listLedgerEntries({
        billingAccountId: ACCOUNT_ID,
        pageSize: 1,
        pageToken,
      });
      expect(
        response.ledgerEntries.map((entry) => entry.ledgerEntryId),
      ).toEqual([expected.ledgerEntryId]);
      pageToken = response.nextPageToken;
    }
    expect(pageToken).toBe("");
    expect(account.ledger).toBe(storedLedger);
    expect(storedLedger.map((entry) => entry.ledgerEntryId)).toEqual(storedIds);
  });

  test("ListLedgerEntries compares nanoseconds before IDs when seconds match", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.ledger = [];
    addLedgerEntries(account, 3);
    account.ledger[0].createTime = {
      ...account.ledger[0].createTime!,
      nanos: 1,
    };
    const credit = createClient(CreditService, api.transport);

    const response = await credit.listLedgerEntries({
      billingAccountId: ACCOUNT_ID,
    });
    expect(response.ledgerEntries.map((entry) => entry.organizationId)).toEqual(
      ["org-0001", "org-0003", "org-0002"],
    );
  });

  test("ListLedgerEntries continues at the next row when the page size changes", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.ledger = [];
    addLedgerEntries(account, 6);
    const credit = createClient(CreditService, api.transport);
    const request = { billingAccountId: ACCOUNT_ID };

    const first = await credit.listLedgerEntries({ ...request, pageSize: 2 });
    expect(first.ledgerEntries.map((entry) => entry.organizationId)).toEqual([
      "org-0006",
      "org-0005",
    ]);
    expect(first.nextPageToken).not.toBe("");

    const continuation = { ...request, pageToken: first.nextPageToken };
    const larger = await credit.listLedgerEntries({
      ...continuation,
      pageSize: 3,
    });
    expect(larger.ledgerEntries.map((entry) => entry.organizationId)).toEqual([
      "org-0004",
      "org-0003",
      "org-0002",
    ]);
    expect(larger.nextPageToken).not.toBe("");

    const last = await credit.listLedgerEntries({
      ...request,
      pageSize: 1,
      pageToken: larger.nextPageToken,
    });
    expect(last.ledgerEntries.map((entry) => entry.organizationId)).toEqual([
      "org-0001",
    ]);
    expect(last.nextPageToken).toBe("");

    const smaller = await credit.listLedgerEntries({
      ...continuation,
      pageSize: 1,
    });
    expect(smaller.ledgerEntries.map((entry) => entry.organizationId)).toEqual([
      "org-0004",
    ]);
    expect(smaller.nextPageToken).not.toBe("");

    const same = await credit.listLedgerEntries({
      ...continuation,
      pageSize: 2,
    });
    expect(same.ledgerEntries.map((entry) => entry.organizationId)).toEqual([
      "org-0004",
      "org-0003",
    ]);
    expect(same.nextPageToken).not.toBe("");
  });

  test("ListInvoices pages by the page size and ends with an empty token", async () => {
    const { credit } = seeded();
    const first = await credit.listInvoices({
      billingAccountId: ACCOUNT_ID,
      pageSize: 200,
    });
    expect(first.invoices).toHaveLength(200);
    expect(first.nextPageToken).not.toBe("");
    const last = await credit.listInvoices({
      billingAccountId: ACCOUNT_ID,
      pageSize: 200,
      pageToken: first.nextPageToken,
    });
    expect(last.invoices.map((invoice) => invoice.paddleTransactionId)).toEqual(
      ["txn_inv0201"],
    );
    expect(last.nextPageToken).toBe("");
  });

  test("ListInvoices sorts newest first across pages and preserves insertion order for ties", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const [invoice] = account.invoices;
    const older = timestampFromDate(new Date("2026-10-15T00:00:00Z"));
    const newer = timestampFromDate(new Date("2026-11-01T00:00:00Z"));
    account.invoices = [
      { ...invoice, paddleTransactionId: "txn_old", createTime: older },
      { ...invoice, paddleTransactionId: "txn_tie_b", createTime: newer },
      {
        ...invoice,
        paddleTransactionId: "txn_latest",
        createTime: { ...newer, nanos: 1 },
      },
      { ...invoice, paddleTransactionId: "txn_tie_a", createTime: newer },
    ];
    const credit = createClient(CreditService, api.transport);
    const request = { billingAccountId: ACCOUNT_ID, pageSize: 2 };

    const first = await credit.listInvoices(request);
    expect(first.invoices.map((row) => row.paddleTransactionId)).toEqual([
      "txn_latest",
      "txn_tie_b",
    ]);
    expect(first.nextPageToken).not.toBe("");

    const last = await credit.listInvoices({
      ...request,
      pageToken: first.nextPageToken,
    });
    expect(last.invoices.map((row) => row.paddleTransactionId)).toEqual([
      "txn_tie_a",
      "txn_old",
    ]);
    expect(last.nextPageToken).toBe("");
    expect(account.invoices.map((row) => row.paddleTransactionId)).toEqual([
      "txn_old",
      "txn_tie_b",
      "txn_latest",
      "txn_tie_a",
    ]);
  });

  test("ListUsageSummary keeps the configured month's rows and total across UTC rollover", async () => {
    rs.useFakeTimers({ now: UTC_ROLLOVER - 1, toFake: ["Date"] });
    const { usage } = seeded();
    const request = {
      billingAccountId: ACCOUNT_ID,
      ...DECEMBER,
      pageSize: 200,
    };
    const first = await usage.listUsageSummary(request);
    expect(first.rows).toHaveLength(200);
    expect(first.nextPageToken).not.toBe("");
    expect(first.totalAmountUsdMicros).toBe(201n);

    rs.setSystemTime(UTC_ROLLOVER);
    const last = await usage.listUsageSummary({
      ...request,
      pageToken: first.nextPageToken,
    });
    expect(last.rows.map((row) => row.organizationId)).toEqual([
      "usage-org-0201",
    ]);
    expect(last.nextPageToken).toBe("");
    expect(last.totalAmountUsdMicros).toBe(201n);

    const fresh = await usage.listUsageSummary(request);
    expect(fresh).toEqual(first);
  });

  test.each([
    { year: 1999, month: 1, message: "year must be 2000 to 9999" },
    { year: 10000, month: 1, message: "year must be 2000 to 9999" },
    { year: 2026, month: 0, message: "month must be 1 to 12" },
    { year: 2026, month: 13, message: "month must be 1 to 12" },
    { year: 1999, month: 0, message: "year must be 2000 to 9999" },
  ])(
    "ListUsageSummary rejects year $year and month $month",
    async ({ year, month, message }) => {
      const { transport } = createFakeApi({ usageMonth: DECEMBER });
      const usage = createClient(BillingUsageService, transport);
      const error = await rejection(
        usage.listUsageSummary({ billingAccountId: ACCOUNT_ID, year, month }),
      );
      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe(message);
    },
  );

  test.each([
    { year: 2000, month: 1 },
    { year: 9999, month: 12 },
  ])(
    "ListUsageSummary accepts year $year and month $month with no usage",
    async (month) => {
      const { transport } = createFakeApi({ usageMonth: DECEMBER });
      const usage = createClient(BillingUsageService, transport);
      const summary = await usage.listUsageSummary({
        billingAccountId: ACCOUNT_ID,
        ...month,
      });
      expect(summary.rows).toEqual([]);
      expect(summary.totalAmountUsdMicros).toBe(0n);
      expect(summary.nextPageToken).toBe("");
    },
  );

  test("ListUsageSummary returns both seeded rows and the full-month total", async () => {
    const { transport } = createFakeApi({ usageMonth: DECEMBER });
    const usage = createClient(BillingUsageService, transport);
    const summary = await usage.listUsageSummary({
      billingAccountId: ACCOUNT_ID,
      ...DECEMBER,
    });
    expect(
      summary.rows.map(({ meter, amountUsdMicros }) => ({
        meter,
        amountUsdMicros,
      })),
    ).toEqual([
      { meter: Meter.OWNSAND_CLASS_A_RPC, amountUsdMicros: 1_250_000n },
      { meter: Meter.OWNSAND_RELAY_EGRESS, amountUsdMicros: 4_567n },
    ]);
    expect(summary.totalAmountUsdMicros).toBe(1_254_567n);
    expect(summary.nextPageToken).toBe("");
  });

  test("ListUsageSummary orders rows by service, organization and meter in byte order on every page", async () => {
    const fake = createFakeApi({ usageMonth: DECEMBER });
    const account = fake.accounts.get(ACCOUNT_ID)!;
    // Out of order on purpose, with two equal-key legacy rows in fixture order.
    account.usage = [
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-b",
        meter: Meter.OWNSAND_CLASS_B_RPC,
        quantity: 1n,
        amountUsdMicros: 1n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-a",
        meter: Meter.UNSPECIFIED,
        quantity: 2n,
        amountUsdMicros: 2n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-a",
        meter: Meter.UNSPECIFIED,
        quantity: 3n,
        amountUsdMicros: 3n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-a",
        meter: Meter.OWNSAND_RELAY_EGRESS,
        quantity: 4n,
        amountUsdMicros: 4n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "Org-z",
        meter: Meter.OWNSAND_CLASS_A_RPC,
        quantity: 5n,
        amountUsdMicros: 5n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-a",
        meter: Meter.OWNSAND_CLASS_A_RPC,
        quantity: 6n,
        amountUsdMicros: 6n,
      },
    ];
    const before = account.usage.map((row) => row.quantity);
    const usage = createClient(BillingUsageService, fake.transport);
    const quantities: bigint[] = [];
    await walkPages(
      6,
      (pageToken) =>
        usage.listUsageSummary({
          billingAccountId: ACCOUNT_ID,
          ...DECEMBER,
          pageSize: 1,
          pageToken,
        }),
      (page) => {
        expect(page.rows).toHaveLength(1);
        expect(page.totalAmountUsdMicros).toBe(21n);
        quantities.push(...page.rows.map((row) => row.quantity));
      },
    );
    // "Org-z" sorts before "org-*" in byte order; empty meters come first and
    // keep fixture order.
    expect(quantities).toEqual([5n, 2n, 3n, 6n, 4n, 1n]);
    // The stored fixture rows stay in seed order.
    expect(account.usage.map((row) => row.quantity)).toEqual(before);
  });

  test.each([
    ["above", 5_000_000_000_000_000_000n, 9_223_372_036_854_775_807n],
    ["at", 4_223_372_036_854_775_807n, 9_223_372_036_854_775_807n],
    ["below", 2n, 5_000_000_000_000_000_002n],
  ] as const)(
    "ListUsageSummary returns the full-month total on every page for a sum %s the int64 limit",
    async (_boundary, secondAmount, expectedTotal) => {
      const usageMonth = { year: 2026, month: 11 };
      const api = createFakeApi({ usageMonth });
      const account = api.accounts.get(ACCOUNT_ID)!;
      const firstAmount = 5_000_000_000_000_000_000n;
      account.usage = [];
      addUsageRows(account, 2, firstAmount);
      account.usage[1].amountUsdMicros = secondAmount;
      const usage = createClient(BillingUsageService, api.transport);
      const request = {
        billingAccountId: ACCOUNT_ID,
        ...usageMonth,
        pageSize: 1,
      };

      const first = await usage.listUsageSummary(request);
      expect(first.rows).toMatchObject([
        { organizationId: "usage-org-0001", amountUsdMicros: firstAmount },
      ]);
      expect(first.totalAmountUsdMicros).toBe(expectedTotal);
      expect(first.nextPageToken).toBe("p1");

      const last = await usage.listUsageSummary({
        ...request,
        pageToken: first.nextPageToken,
      });
      expect(last.rows).toMatchObject([
        { organizationId: "usage-org-0002", amountUsdMicros: secondAmount },
      ]);
      expect(last.totalAmountUsdMicros).toBe(expectedTotal);
      expect(last.nextPageToken).toBe("");

      const emptyContinuation = await usage.listUsageSummary({
        ...request,
        pageToken: "p2",
      });
      expect(emptyContinuation.rows).toEqual([]);
      expect(emptyContinuation.totalAmountUsdMicros).toBe(expectedTotal);
      expect(emptyContinuation.nextPageToken).toBe("");

      const emptyMonth = await usage.listUsageSummary({
        ...request,
        month: 10,
      });
      expect(emptyMonth.rows).toEqual([]);
      expect(emptyMonth.totalAmountUsdMicros).toBe(0n);
      expect(emptyMonth.nextPageToken).toBe("");
    },
  );

  test("ListUsageSummary uses the current UTC month on each request by default", async () => {
    rs.useFakeTimers({ now: UTC_ROLLOVER - 1, toFake: ["Date"] });
    const { transport } = createFakeApi();
    const usage = createClient(BillingUsageService, transport);
    const before = await usage.listUsageSummary({
      billingAccountId: ACCOUNT_ID,
      ...DECEMBER,
    });
    expect(before.rows.length).toBeGreaterThan(0);

    rs.setSystemTime(UTC_ROLLOVER);
    const previous = await usage.listUsageSummary({
      billingAccountId: ACCOUNT_ID,
      ...DECEMBER,
    });
    expect(previous.rows).toEqual([]);
    expect(previous.totalAmountUsdMicros).toBe(0n);
    expect(previous.nextPageToken).toBe("");
    const current = await usage.listUsageSummary({
      billingAccountId: ACCOUNT_ID,
      ...JANUARY,
    });
    expect(current).toEqual(before);
  });

  test("all list RPCs reject a negative page size", async () => {
    const { transport } = createFakeApi({ usageMonth: DECEMBER });
    const billing = createClient(BillingAccountService, transport);
    const credit = createClient(CreditService, transport);
    const usage = createClient(BillingUsageService, transport);
    const pagination = { pageSize: -1, pageToken: "" };
    const scoped = { ...pagination, billingAccountId: ACCOUNT_ID };

    const errors = await Promise.all(
      [
        billing.listBillingAccounts(pagination),
        billing.listMembers(scoped),
        billing.listInvitations(scoped),
        usage.listLinkedOrganizations(scoped),
        credit.listLedgerEntries(scoped),
        credit.listInvoices(scoped),
        usage.listUsageSummary({ ...scoped, ...DECEMBER }),
      ].map(rejection),
    );

    for (const error of errors) {
      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe("page_size must not be negative");
    }
  });

  test("a negative page size is rejected before an invalid page token", async () => {
    const { credit } = seeded();
    const error = await rejection(
      credit.listLedgerEntries({
        billingAccountId: ACCOUNT_ID,
        pageSize: -1,
        pageToken: "bogus",
      }),
    );
    expect(error.code).toBe(Code.InvalidArgument);
    expect(error.rawMessage).toBe("page_size must not be negative");
  });

  test.each([
    { size: "omitted", pagination: {}, length: 50 },
    { size: "0", pagination: { pageSize: 0 }, length: 50 },
    { size: "1", pagination: { pageSize: 1 }, length: 1 },
    { size: "1000", pagination: { pageSize: 1000 }, length: 200 },
  ])(
    "ListLedgerEntries returns $length rows when the page size is $size",
    async ({ pagination, length }) => {
      const { credit } = seeded();
      const response = await credit.listLedgerEntries({
        billingAccountId: ACCOUNT_ID,
        ...pagination,
      });
      expect(response.ledgerEntries).toHaveLength(length);
      expect(response.nextPageToken).not.toBe("");
    },
  );

  test("ListInvoices caps the page size at 200", async () => {
    const { credit } = seeded();
    const capped = await credit.listInvoices({
      billingAccountId: ACCOUNT_ID,
      pageSize: 1000,
    });
    expect(capped.invoices).toHaveLength(200);
  });

  test("a list that fits one page has an empty token", async () => {
    const api = createFakeApi();
    const credit = createClient(CreditService, api.transport);
    const res = await credit.listLedgerEntries({
      billingAccountId: ACCOUNT_ID,
      pageSize: 200,
    });
    expect(res.ledgerEntries).toHaveLength(2);
    expect(res.nextPageToken).toBe("");
  });

  test("an invalid page token is rejected with InvalidArgument", async () => {
    const { credit } = seeded();
    const calls = [
      credit.listLedgerEntries({
        billingAccountId: ACCOUNT_ID,
        pageToken: "bogus",
      }),
      credit.listInvoices({ billingAccountId: ACCOUNT_ID, pageToken: "bogus" }),
    ];
    for (const call of calls) {
      expect((await rejection(call)).code).toBe(Code.InvalidArgument);
    }
  });

  test("the role checks still apply to every page", async () => {
    const { api, credit } = seeded();
    api.userId = ADMIN;
    const first = await credit.listInvoices({ billingAccountId: ACCOUNT_ID });
    expect(first.invoices).toHaveLength(50);
    expect(first.nextPageToken).not.toBe("");
    api.userId = VIEWER;
    expect(
      (
        await rejection(
          credit.listInvoices({
            billingAccountId: ACCOUNT_ID,
            pageToken: first.nextPageToken,
          }),
        )
      ).code,
    ).toBe(Code.PermissionDenied);
    expect(
      (await credit.listLedgerEntries({ billingAccountId: ACCOUNT_ID }))
        .ledgerEntries,
    ).toHaveLength(50);
  });

  test("ListUsageSummary keeps member access and token validation after rollover", async () => {
    rs.useFakeTimers({ now: UTC_ROLLOVER, toFake: ["Date"] });
    const { api, usage } = seeded();
    api.userId = VIEWER;
    const request = { billingAccountId: ACCOUNT_ID, ...DECEMBER };
    const first = await usage.listUsageSummary(request);
    expect(first.rows).toHaveLength(50);
    expect(first.nextPageToken).not.toBe("");

    const otherMonth = await usage.listUsageSummary({
      billingAccountId: ACCOUNT_ID,
      ...JANUARY,
    });
    expect(otherMonth.rows).toEqual([]);
    expect(otherMonth.totalAmountUsdMicros).toBe(0n);
    expect(otherMonth.nextPageToken).toBe("");

    expect(
      (
        await rejection(
          usage.listUsageSummary({ ...request, pageToken: "bogus" }),
        )
      ).code,
    ).toBe(Code.InvalidArgument);

    api.userId = OUTSIDER;
    const denied = await rejection(
      usage.listUsageSummary({ ...request, pageToken: first.nextPageToken }),
    );
    expect(denied.code).toBe(Code.NotFound);
  });
});

describe("fake member list order", () => {
  /** Walks ListMembers one row per page and returns the user IDs in order. */
  async function memberIds(api: ReturnType<typeof createFakeApi>) {
    const billing = createClient(BillingAccountService, api.transport);
    const ids: string[] = [];
    let pageToken = "";
    do {
      const page = await billing.listMembers({
        billingAccountId: ACCOUNT_ID,
        pageSize: 1,
        pageToken,
      });
      ids.push(...page.members.map((row) => row.userId));
      pageToken = page.nextPageToken;
    } while (pageToken !== "" && ids.length < 10);
    return ids;
  }

  test("ListMembers orders members with the same join time by user ID", async () => {
    expect(await memberIds(createFakeApi())).toEqual([ADMIN, OWNER, VIEWER]);
  });

  test("ListMembers orders by join time before user ID without reordering the stored rows", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const [template] = account.members;
    const older = timestampFromDate(new Date("2026-10-15T00:00:00Z"));
    const newer = timestampFromDate(new Date("2026-11-01T00:00:00Z"));
    account.members = [
      { ...template, userId: "user-c", createTime: { ...newer, nanos: 1 } },
      { ...template, userId: OWNER, createTime: newer },
      { ...template, userId: "user-z", createTime: older },
      { ...template, userId: "user-b", createTime: newer },
    ];

    expect(await memberIds(api)).toEqual(["user-z", "user-b", OWNER, "user-c"]);
    expect(account.members.map((row) => row.userId)).toEqual([
      "user-c",
      OWNER,
      "user-z",
      "user-b",
    ]);
  });
});

describe("fake subscription checkout", () => {
  const SECOND_ID = "0193a1b2-0001-7000-8000-000000000001";

  /** Two billing accounts that the same caller owns. */
  function twoAccounts() {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    for (const account of api.accounts.values()) {
      account.subscription = {
        status: SubscriptionStatus.NONE,
        cancelAtPeriodEnd: false,
      };
    }
    return { api, credit: createClient(CreditService, api.transport) };
  }

  test.each([SubscriptionStatus.ACTIVE, SubscriptionStatus.PAST_DUE])(
    "StartSubscription rejects subscription status %s and keeps it",
    async (status) => {
      const { api, credit } = twoAccounts();
      const account = api.accounts.get(ACCOUNT_ID)!;
      account.subscription = {
        status,
        cancelAtPeriodEnd: true,
        periodEnd: new Date("2026-12-01T00:00:00Z"),
      };
      const before = structuredClone(account.subscription);

      const denied = await rejection(
        credit.startSubscription({ billingAccountId: ACCOUNT_ID }),
      );

      expect(denied.code).toBe(Code.AlreadyExists);
      expect(account.subscription).toEqual(before);
    },
  );

  test.each([
    SubscriptionStatus.NONE,
    SubscriptionStatus.CANCELED,
    SubscriptionStatus.PENDING,
  ])("StartSubscription opens checkout from status %s", async (status) => {
    const { api, credit } = twoAccounts();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.subscription = { status, cancelAtPeriodEnd: false };

    const response = await credit.startSubscription({
      billingAccountId: ACCOUNT_ID,
    });

    expect(response.paddleTransactionId).toBe(
      checkoutTransactionId(ACCOUNT_ID),
    );
    expect(account.subscription.status).toBe(SubscriptionStatus.PENDING);
  });

  test("StartSubscription returns a distinct stable transaction ID for each account", async () => {
    const { api, credit } = twoAccounts();
    const start = async (billingAccountId: string) =>
      (await credit.startSubscription({ billingAccountId }))
        .paddleTransactionId;
    const first = await start(ACCOUNT_ID);
    const second = await start(SECOND_ID);
    expect(first).toBe(checkoutTransactionId(ACCOUNT_ID));
    expect(second).toBe(checkoutTransactionId(SECOND_ID));
    expect(second).not.toBe(first);
    expect(await start(SECOND_ID)).toBe(second);
    expect(await start(ACCOUNT_ID)).toBe(first);
    expect(api.accounts.size).toBe(2);
  });
});

describe("fake subscription cancellation and resumption", () => {
  const PERIOD_END = new Date("2026-12-01T00:00:00Z");

  function setup(status: SubscriptionStatus, cancelAtPeriodEnd = false) {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.subscription = { status, cancelAtPeriodEnd, periodEnd: PERIOD_END };
    return { api, account, credit: createClient(CreditService, api.transport) };
  }

  const operations = [
    {
      name: "CancelSubscription",
      call: (credit: ReturnType<typeof setup>["credit"]) =>
        credit.cancelSubscription({ billingAccountId: ACCOUNT_ID }),
      // The flag that a successful call stores.
      stored: true,
    },
    {
      name: "ResumeSubscription",
      call: (credit: ReturnType<typeof setup>["credit"]) =>
        credit.resumeSubscription({ billingAccountId: ACCOUNT_ID }),
      stored: false,
    },
  ];

  describe.each(operations)("$name", ({ call, stored }) => {
    test.each([
      SubscriptionStatus.NONE,
      SubscriptionStatus.PENDING,
      SubscriptionStatus.CANCELED,
    ])("rejects subscription status %s and keeps it", async (status) => {
      const { account, credit } = setup(status, !stored);
      const before = structuredClone(account.subscription);

      const error = await rejection(call(credit));

      expect(error.code).toBe(Code.FailedPrecondition);
      expect(account.subscription).toEqual(before);
    });

    test("rejects a freshly created account", async () => {
      const { account, credit } = setup(SubscriptionStatus.NONE);
      account.subscription = {
        status: SubscriptionStatus.NONE,
        cancelAtPeriodEnd: false,
      };
      const error = await rejection(call(credit));
      expect(error.code).toBe(Code.FailedPrecondition);
      expect(account.subscription).toEqual({
        status: SubscriptionStatus.NONE,
        cancelAtPeriodEnd: false,
      });
    });

    test.each([SubscriptionStatus.ACTIVE, SubscriptionStatus.PAST_DUE])(
      "stores the flag for status %s and leaves a repeat unchanged",
      async (status) => {
        const { account, credit } = setup(status, !stored);

        const first = await call(credit);
        expect(first.subscription?.cancelAtPeriodEnd).toBe(stored);
        expect(first.subscription?.status).toBe(status);
        expect(account.subscription.cancelAtPeriodEnd).toBe(stored);
        const afterFirst = structuredClone(account.subscription);

        const repeat = await call(credit);
        expect(repeat.subscription?.cancelAtPeriodEnd).toBe(stored);
        expect(account.subscription).toEqual(afterFirst);
      },
    );

    test("keeps the role check ahead of the status check", async () => {
      const { api, account, credit } = setup(SubscriptionStatus.NONE);
      const before = structuredClone(account.subscription);
      api.userId = VIEWER;
      expect((await rejection(call(credit))).code).toBe(Code.PermissionDenied);
      api.userId = OUTSIDER;
      expect((await rejection(call(credit))).code).toBe(Code.NotFound);
      expect(account.subscription).toEqual(before);
    });

    test.each([BillingAccountRole.OWNER, BillingAccountRole.ADMIN])(
      "allows role %s on an active subscription",
      async (role) => {
        const { api, credit } = setup(SubscriptionStatus.ACTIVE, !stored);
        api.userId = role === BillingAccountRole.OWNER ? OWNER : ADMIN;
        const response = await call(credit);
        expect(response.subscription?.cancelAtPeriodEnd).toBe(stored);
      },
    );
  });
});

describe("fake invoice URL lookup", () => {
  const SECOND_ID = "0193a1b2-0001-7000-8000-000000000001";

  /** Two accounts that the same caller owns; only the first holds an invoice. */
  function twoAccounts() {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    api.accounts.get(SECOND_ID)!.invoices = [];
    return { api, credit: createClient(CreditService, api.transport) };
  }

  test("GetInvoiceUrl returns the synthetic URL for the account that holds the transaction", async () => {
    const { credit } = twoAccounts();
    const response = await credit.getInvoiceUrl({
      billingAccountId: ACCOUNT_ID,
      paddleTransactionId: "txn_top1",
    });
    expect(response.invoiceUrl).toBe(
      "https://sandbox-invoice.paddle.test/txn_top1.pdf",
    );
  });

  test("GetInvoiceUrl rejects a transaction that another account holds even when the caller owns both", async () => {
    const { api, credit } = twoAccounts();
    const caller = api.accounts
      .get(SECOND_ID)!
      .members.find((member) => member.userId === api.userId);
    expect(caller?.role).toBe(BillingAccountRole.OWNER);
    const error = await rejection(
      credit.getInvoiceUrl({
        billingAccountId: SECOND_ID,
        paddleTransactionId: "txn_top1",
      }),
    );
    expect(error.code).toBe(Code.NotFound);
  });

  test("GetInvoiceUrl rejects an unknown transaction before it waits on the response gate", async () => {
    const { api, credit } = twoAccounts();
    // A gate that never settles would hang the call if the lookup ran after it.
    api.gates.set("GetInvoiceUrl", new Promise(() => {}));
    const error = await rejection(
      credit.getInvoiceUrl({
        billingAccountId: ACCOUNT_ID,
        paddleTransactionId: "txn_missing",
      }),
    );
    expect(error.code).toBe(Code.NotFound);
  });

  test("GetInvoiceUrl keeps the role check ahead of the lookup", async () => {
    const { api, credit } = twoAccounts();
    api.userId = VIEWER;
    const error = await rejection(
      credit.getInvoiceUrl({
        billingAccountId: ACCOUNT_ID,
        paddleTransactionId: "txn_top1",
      }),
    );
    expect(error.code).toBe(Code.PermissionDenied);
  });
});

describe("fake ListLedgerEntries cursors", () => {
  /** Seeds `count` entries at one shared time; they list in descending ID order. */
  function seedTied(count: number) {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.ledger = [];
    addLedgerEntries(account, count);
    return { api, account, credit: createClient(CreditService, api.transport) };
  }
  const orgs = (page: { ledgerEntries: { organizationId: string }[] }) =>
    page.ledgerEntries.map((entry) => entry.organizationId);
  const request = { billingAccountId: ACCOUNT_ID, pageSize: 1 };

  test("continues after the unchanged list, with equal times ordered by descending ID", async () => {
    const { credit } = seedTied(4);
    const seen: string[] = [];
    let pages = 0;
    await walkPages(
      4,
      (pageToken) => credit.listLedgerEntries({ ...request, pageToken }),
      (page) => {
        seen.push(...orgs(page));
        pages++;
      },
    );
    expect(pages).toBe(4);
    expect(seen).toEqual(["org-0004", "org-0003", "org-0002", "org-0001"]);
  });

  test("does not repeat the returned row when a newer entry is inserted", async () => {
    const { account, credit } = seedTied(3);
    const first = await credit.listLedgerEntries(request);
    expect(orgs(first)).toEqual(["org-0003"]);
    account.ledger.push({
      ...account.ledger[0],
      ledgerEntryId: "0193a1b2-0003-7000-8000-0000000000ff",
      organizationId: "org-newer",
      createTime: timestampFromDate(new Date("2026-11-04T00:00:00Z")),
    });
    const second = await credit.listLedgerEntries({
      ...request,
      pageToken: first.nextPageToken,
    });
    expect(orgs(second)).toEqual(["org-0002"]);
  });

  test("does not skip the next row when an older entry is inserted ahead of it", async () => {
    const { account, credit } = seedTied(3);
    const first = await credit.listLedgerEntries(request);
    account.ledger.unshift({
      ...account.ledger[0],
      ledgerEntryId: "0193a1b2-0003-7000-8000-000000000000",
      organizationId: "org-oldest",
      createTime: timestampFromDate(new Date("2026-10-01T00:00:00Z")),
    });
    const rest = await credit.listLedgerEntries({
      billingAccountId: ACCOUNT_ID,
      pageSize: 10,
      pageToken: first.nextPageToken,
    });
    expect(orgs(rest)).toEqual(["org-0002", "org-0001", "org-oldest"]);
    expect(rest.nextPageToken).toBe("");
  });

  test("continues at the next row with a new page size and ends with an empty token", async () => {
    const { credit } = seedTied(4);
    const first = await credit.listLedgerEntries(request);
    const second = await credit.listLedgerEntries({
      ...request,
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(orgs(second)).toEqual(["org-0003", "org-0002"]);
    expect(second.nextPageToken).not.toBe("");
    const last = await credit.listLedgerEntries({
      ...request,
      pageSize: 200,
      pageToken: second.nextPageToken,
    });
    expect(orgs(last)).toEqual(["org-0001"]);
    expect(last.nextPageToken).toBe("");
  });

  test("keeps nanosecond precision in the cursor", async () => {
    const { account, credit } = seedTied(3);
    const [one, two, three] = account.ledger;
    one.createTime = { ...one.createTime!, nanos: 1 };
    two.createTime = { ...two.createTime!, nanos: 2 };
    three.createTime = { ...three.createTime!, nanos: 2 };
    const seen: string[] = [];
    await walkPages(
      3,
      (pageToken) => credit.listLedgerEntries({ ...request, pageToken }),
      (page) => seen.push(...orgs(page)),
    );
    // Nanosecond 2 comes before 1, and the two rows tied at 2 follow in
    // descending ID order.
    expect(seen).toEqual(["org-0003", "org-0002", "org-0001"]);
  });

  test("rejects a token of another RPC or billing account", async () => {
    const { api, credit } = seedTied(3);
    addBillingAccounts(api, 1);
    const other = [...api.accounts.values()].find(
      (account) => account.name === "Account 0001",
    )!;
    const billing = createClient(BillingAccountService, api.transport);
    const { nextPageToken: ledgerToken } =
      await credit.listLedgerEntries(request);
    expect(ledgerToken).not.toBe("");

    const errors = await Promise.all([
      rejection(
        credit.listLedgerEntries({
          billingAccountId: other.id,
          pageSize: 1,
          pageToken: ledgerToken,
        }),
      ),
      rejection(
        billing.listInvitations({
          billingAccountId: ACCOUNT_ID,
          pageSize: 1,
          pageToken: ledgerToken,
        }),
      ),
    ]);
    for (const error of errors) {
      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe("invalid page token");
    }
  });

  test.each([
    ["not base64url", "not a token!"],
    ["an offset token", "p1"],
    ["base64url of text that is not JSON", "bm90IGpzb24"],
    ["base64url of a JSON array", "W10"],
    ["base64url of an empty object", "e30"],
  ])("rejects a malformed token: %s", async (_name, pageToken) => {
    const { credit } = seedTied(2);
    const error = await rejection(
      credit.listLedgerEntries({ ...request, pageToken }),
    );
    expect(error.code).toBe(Code.InvalidArgument);
    expect(error.rawMessage).toBe("invalid page token");
  });

  test("keeps the account lookup ahead of the token", async () => {
    const { api, credit } = seedTied(2);
    const { nextPageToken } = await credit.listLedgerEntries(request);
    api.userId = OUTSIDER;
    const error = await rejection(
      credit.listLedgerEntries({ ...request, pageToken: nextPageToken }),
    );
    expect(error.code).toBe(Code.NotFound);
  });
});
