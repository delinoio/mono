// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  LedgerEntryKind,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingStatus,
  BillingStatusReason,
  BillingUsageService,
  Meter,
  OrganizationBillingStatusSchema,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { describe, expect, test } from "@rstest/core";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  addInvitations,
  addInvoices,
  addLedgerEntries,
  addLinkedOrganizations,
  addMembers,
  addUsageRows,
  createFakeApi,
  OWNER,
} from "./testing/fake-api.ts";

/** The seed time of the fake and a day after it. */
const SEED_MS = Date.parse("2026-11-01T00:00:00Z");
const DAY_MS = 24 * 60 * 60 * 1000;

/** One page of a list: the row identities and the continuation token. */
interface Page {
  ids: string[];
  token: string;
}

type ReadPage = (token: string, pageSize: number) => Promise<Page>;

function setup() {
  const api = createFakeApi({ usageMonth: { year: 2026, month: 11 } });
  const account = api.accounts.get(ACCOUNT_ID)!;
  const accounts = createClient(BillingAccountService, api.transport);
  const credit = createClient(CreditService, api.transport);
  const usage = createClient(BillingUsageService, api.transport);
  const readers: Record<string, ReadPage> = {
    members: async (pageToken, pageSize) => {
      const res = await accounts.listMembers({
        billingAccountId: ACCOUNT_ID,
        pageToken,
        pageSize,
      });
      return {
        ids: res.members.map((row) => row.userId),
        token: res.nextPageToken,
      };
    },
    invoices: async (pageToken, pageSize) => {
      const res = await credit.listInvoices({
        billingAccountId: ACCOUNT_ID,
        pageToken,
        pageSize,
      });
      return {
        ids: res.invoices.map((row) => row.paddleTransactionId),
        token: res.nextPageToken,
      };
    },
    linked: async (pageToken, pageSize) => {
      const res = await usage.listLinkedOrganizations({
        billingAccountId: ACCOUNT_ID,
        pageToken,
        pageSize,
      });
      return {
        ids: res.linkedOrganizations.map((row) => row.organizationId),
        token: res.nextPageToken,
      };
    },
    usage: async (pageToken, pageSize) => {
      const res = await usage.listUsageSummary({
        billingAccountId: ACCOUNT_ID,
        year: 2026,
        month: 11,
        pageToken,
        pageSize,
      });
      return {
        ids: res.rows.map((row) => `${row.organizationId}/${Meter[row.meter]}`),
        token: res.nextPageToken,
      };
    },
  };
  return { api, account, readers };
}

/** Reads a whole list with one page size. */
async function readAll(read: ReadPage, pageSize: number): Promise<string[]> {
  const ids: string[] = [];
  let token = "";
  do {
    const page = await read(token, pageSize);
    ids.push(...page.ids);
    token = page.token;
  } while (token !== "");
  return ids;
}

const rejection = async (promise: Promise<unknown>) => {
  try {
    await promise;
  } catch (error) {
    return ConnectError.from(error);
  }
  throw new Error("the call did not fail");
};

describe("fake list continuation", () => {
  describe("with an unchanged list", () => {
    function seedMany(account: ReturnType<typeof setup>["account"]) {
      addMembers(account, 4);
      addInvoices(account, 4);
      addLinkedOrganizations(account, 4);
      addUsageRows(account, 4);
    }

    for (const name of ["members", "invoices", "linked", "usage"]) {
      test(`${name} returns every row once and ends with an empty token`, async () => {
        const { account, readers } = setup();
        seedMany(account);
        const read = readers[name]!;
        const whole = (await read("", 200)).ids;
        expect(whole.length).toBeGreaterThan(4);
        expect((await read("", 200)).token).toBe("");
        expect(new Set(whole).size).toBe(whole.length);

        for (const pageSize of [1, 2, 3]) {
          expect(await readAll(read, pageSize)).toEqual(whole);
        }
      });

      test(`${name} continues at the next row with a different page size`, async () => {
        const { account, readers } = setup();
        seedMany(account);
        const read = readers[name]!;
        const whole = (await read("", 200)).ids;

        const first = await read("", 1);
        expect(first.ids).toEqual(whole.slice(0, 1));
        const second = await read(first.token, 2);
        expect(second.ids).toEqual(whole.slice(1, 3));
        const third = await read(second.token, 200);
        expect(third.ids).toEqual(whole.slice(3));
        expect(third.token).toBe("");
      });
    }
  });

  describe("members", () => {
    test("a removed first row does not skip the next row", async () => {
      const { api, readers } = setup();
      const first = await readers.members!("", 1);
      expect(first.ids).toEqual(["user-admin"]);
      const client = createClient(BillingAccountService, api.transport);
      await client.removeMember({
        billingAccountId: ACCOUNT_ID,
        userId: "user-admin",
      });
      const second = await readers.members!(first.token, 1);
      expect(second.ids).toEqual([OWNER]);
    });

    test("a row added before the cursor is not repeated", async () => {
      const { account, readers } = setup();
      const first = await readers.members!("", 1);
      account.members.push({
        billingAccountId: ACCOUNT_ID,
        userId: "user-aaa-earlier",
        role: BillingAccountRole.VIEWER,
        displayName: "Earlier",
        createTime: timestampFromMs(SEED_MS - DAY_MS),
      });
      const second = await readers.members!(first.token, 1);
      expect(second.ids).toEqual([OWNER]);
    });
  });

  describe("invoices", () => {
    test("a removed first row does not skip the next row", async () => {
      const { account, readers } = setup();
      addInvoices(account, 2);
      const first = await readers.invoices!("", 1);
      expect(first.ids).toEqual(["txn_top1"]);
      account.invoices = account.invoices.filter(
        (invoice) => invoice.paddleTransactionId !== "txn_top1",
      );
      const second = await readers.invoices!(first.token, 1);
      expect(second.ids).toEqual(["txn_inv0001"]);
    });

    test("a newer invoice is not repeated and the older rows follow", async () => {
      const { account, readers } = setup();
      addInvoices(account, 2);
      const first = await readers.invoices!("", 1);
      expect(first.ids).toEqual(["txn_top1"]);
      account.invoices.push({
        paddleTransactionId: "txn_newer",
        kind: LedgerEntryKind.MANUAL_TOP_UP,
        amountUsdMicros: 1n,
        createTime: timestampFromMs(SEED_MS + DAY_MS),
      });
      const second = await readers.invoices!(first.token, 1);
      expect(second.ids).toEqual(["txn_inv0001"]);
      const third = await readers.invoices!(second.token, 200);
      expect(third.ids).toEqual(["txn_inv0002"]);
      expect(third.token).toBe("");
    });
  });

  describe("linked organizations", () => {
    test("a removed first row does not skip the next row", async () => {
      const { account, readers } = setup();
      addLinkedOrganizations(account, 2);
      const first = await readers.linked!("", 1);
      expect(first.ids).toEqual(["org-1"]);
      account.linked = account.linked.filter(
        (link) => link.organizationId !== "org-1",
      );
      const second = await readers.linked!(first.token, 1);
      expect(second.ids).toEqual(["org-0001"]);
    });

    test("a row linked before the cursor is not repeated", async () => {
      const { account, readers } = setup();
      addLinkedOrganizations(account, 2);
      const first = await readers.linked!("", 1);
      account.linked.unshift({
        service: ServiceId.OWNSAND,
        organizationId: "org-earlier",
        organizationName: "Earlier",
        organizationSlug: "",
        linkTime: timestampFromMs(SEED_MS - DAY_MS),
        status: create(OrganizationBillingStatusSchema, {
          service: ServiceId.OWNSAND,
          organizationId: "org-earlier",
          billingAccountId: ACCOUNT_ID,
          status: BillingStatus.ALLOWED,
          reason: BillingStatusReason.NONE,
          sequence: 1n,
        }),
      });
      const second = await readers.linked!(first.token, 1);
      expect(second.ids).toEqual(["org-0001"]);
    });
  });

  describe("usage summary", () => {
    test("a removed first row does not skip the next row", async () => {
      const { account, readers } = setup();
      const first = await readers.usage!("", 1);
      expect(first.ids).toEqual(["org-1/OWNSAND_CLASS_A_RPC"]);
      account.usage.splice(1, 1);
      expect(account.usage).toHaveLength(1);
      const second = await readers.usage!(first.token, 1);
      expect(second.ids).toEqual(["org-1/OWNSAND_RELAY_EGRESS"]);
      expect(second.token).toBe("");
    });

    test("a key added before the cursor is not repeated", async () => {
      const { account, readers } = setup();
      const first = await readers.usage!("", 1);
      account.usage.push({
        service: ServiceId.OWNSAND,
        organizationId: "org-0",
        meter: Meter.OWNSAND_RELAY_EGRESS,
        quantity: 1n,
        amountUsdMicros: 1n,
      });
      const second = await readers.usage!(first.token, 1);
      expect(second.ids).toEqual(["org-1/OWNSAND_RELAY_EGRESS"]);
    });

    test("rejects unknown meters and meters of a different service", async () => {
      const { account, readers } = setup();
      for (const meter of [Meter.UNSPECIFIED, Meter.SANDRUN_CI_JOB]) {
        account.usage[0]!.meter = meter;
        const error = await rejection(readers.usage!("", 1));
        expect(error.code).toBe(Code.Internal);
      }
    });

    test("groups reports by meter before pagination", async () => {
      const { api, account } = setup();
      const usage = createClient(BillingUsageService, api.transport);
      const report = { ...account.usage[1]! };
      account.usage.push({ ...report });
      const request = {
        billingAccountId: ACCOUNT_ID,
        year: 2026,
        month: 11,
        pageSize: 1,
      };
      const first = await usage.listUsageSummary(request);
      expect(first.rows).toHaveLength(1);
      expect(first.rows[0]).toMatchObject({
        ...report,
        quantity: 2n * report.quantity,
        amountUsdMicros: 2n * report.amountUsdMicros,
      });
      expect(first.totalAmountUsdMicros).toBe(
        2n * report.amountUsdMicros + account.usage[0]!.amountUsdMicros,
      );
      expect(first.nextPageToken).not.toBe("");
      const second = await usage.listUsageSummary({
        ...request,
        pageToken: first.nextPageToken,
      });
      expect(second.rows).toHaveLength(1);
      expect(second.rows[0]?.meter).toBe(Meter.OWNSAND_RELAY_EGRESS);
      expect(second.totalAmountUsdMicros).toBe(first.totalAmountUsdMicros);
      expect(second.nextPageToken).toBe("");
      expect(account.usage[1]).toEqual(report);
    });
  });

  describe("tokens", () => {
    test("reject an offset token and a token of another list", async () => {
      const { readers } = setup();
      for (const read of Object.values(readers)) {
        const error = await rejection(read("p1", 1));
        expect(error.code).toBe(Code.InvalidArgument);
      }
      const members = await readers.members!("", 1);
      const other = await rejection(readers.invoices!(members.token, 1));
      expect(other.code).toBe(Code.InvalidArgument);
    });
  });

  describe("token scope", () => {
    /** Every paged list, with the scope that its tokens bind. */
    function scoped() {
      const { api, account } = setup();
      const accounts = createClient(BillingAccountService, api.transport);
      const credit = createClient(CreditService, api.transport);
      const usage = createClient(BillingUsageService, api.transport);
      addBillingAccounts(api, 1);
      const other = [...api.accounts.keys()].find((id) => id !== ACCOUNT_ID)!;
      // At least two rows in each list of both accounts, so that a page of
      // one row has a token and the other account could accept it.
      for (const target of [account, api.accounts.get(other)!]) {
        addMembers(target, 2);
        addInvitations(target, 2);
        addLinkedOrganizations(target, 2);
        addLedgerEntries(target, 2);
        addInvoices(target, 2);
        addUsageRows(target, 2);
      }
      type Lister = (
        billingAccountId: string,
        pageToken: string,
        month?: number,
      ) => Promise<string>;
      const listers: Record<string, Lister> = {
        members: async (billingAccountId, pageToken) =>
          (
            await accounts.listMembers({
              billingAccountId,
              pageToken,
              pageSize: 1,
            })
          ).nextPageToken,
        invitations: async (billingAccountId, pageToken) =>
          (
            await accounts.listInvitations({
              billingAccountId,
              pageToken,
              pageSize: 1,
            })
          ).nextPageToken,
        invoices: async (billingAccountId, pageToken) =>
          (
            await credit.listInvoices({
              billingAccountId,
              pageToken,
              pageSize: 1,
            })
          ).nextPageToken,
        ledger: async (billingAccountId, pageToken) =>
          (
            await credit.listLedgerEntries({
              billingAccountId,
              pageToken,
              pageSize: 1,
            })
          ).nextPageToken,
        linked: async (billingAccountId, pageToken) =>
          (
            await usage.listLinkedOrganizations({
              billingAccountId,
              pageToken,
              pageSize: 1,
            })
          ).nextPageToken,
        usage: async (billingAccountId, pageToken, month = 11) =>
          (
            await usage.listUsageSummary({
              billingAccountId,
              year: 2026,
              month,
              pageToken,
              pageSize: 1,
            })
          ).nextPageToken,
      };
      return { api, other, listers };
    }

    test("continue the list of the same RPC and scope", async () => {
      const { listers } = scoped();
      for (const [name, list] of Object.entries(listers)) {
        const first = await list(ACCOUNT_ID, "");
        expect(first, name).not.toBe("");
        // The same request, with the token, reaches the next page.
        const second = await list(ACCOUNT_ID, first);
        expect(second, name).not.toBe(first);
        // An empty token starts a new traversal.
        expect(await list(ACCOUNT_ID, ""), name).toBe(first);
      }
    });

    test("reject a token of another RPC", async () => {
      const { listers } = scoped();
      for (const [from, source] of Object.entries(listers)) {
        const token = await source(ACCOUNT_ID, "");
        for (const [to, target] of Object.entries(listers)) {
          if (from === to) continue;
          const error = await rejection(target(ACCOUNT_ID, token));
          expect(error.code, `${from} to ${to}`).toBe(Code.InvalidArgument);
        }
      }
    });

    test("reject a token of another billing account", async () => {
      const { listers, other } = scoped();
      for (const [name, list] of Object.entries(listers)) {
        // Both accounts hold at least two rows of the list, so the other
        // account would continue at its second row if it accepted the token.
        expect(await list(other, ""), name).not.toBe("");
        const token = await list(ACCOUNT_ID, "");
        const error = await rejection(list(other, token));
        expect(error.code, name).toBe(Code.InvalidArgument);
      }
    });

    test("reject a usage token of another year and month", async () => {
      const { listers } = scoped();
      const token = await listers.usage!(ACCOUNT_ID, "");
      const error = await rejection(listers.usage!(ACCOUNT_ID, token, 10));
      expect(error.code).toBe(Code.InvalidArgument);
    });

    test("reject a billing account token of another RPC or caller", async () => {
      const { api, listers } = scoped();
      const accounts = createClient(BillingAccountService, api.transport);
      const first = await accounts.listBillingAccounts({ pageSize: 1 });
      expect(first.nextPageToken).not.toBe("");
      // The same caller continues the list; an empty token restarts it.
      const second = await accounts.listBillingAccounts({
        pageSize: 1,
        pageToken: first.nextPageToken,
      });
      expect(second.billingAccounts[0]?.billingAccountId).not.toBe(
        first.billingAccounts[0]?.billingAccountId,
      );
      const restarted = await accounts.listBillingAccounts({ pageSize: 1 });
      expect(restarted.billingAccounts[0]?.billingAccountId).toBe(
        first.billingAccounts[0]?.billingAccountId,
      );

      // A token of another RPC does not continue the account list, and an
      // account list token does not continue another RPC.
      for (const list of Object.values(listers)) {
        const token = await list(ACCOUNT_ID, "");
        const error = await rejection(
          accounts.listBillingAccounts({ pageSize: 1, pageToken: token }),
        );
        expect(error.code).toBe(Code.InvalidArgument);
        const reverse = await rejection(list(ACCOUNT_ID, first.nextPageToken));
        expect(reverse.code).toBe(Code.InvalidArgument);
      }

      // Another caller may not continue the list of the first caller.
      api.userId = ADMIN;
      const error = await rejection(
        accounts.listBillingAccounts({
          pageSize: 1,
          pageToken: first.nextPageToken,
        }),
      );
      expect(error.code).toBe(Code.InvalidArgument);
    });
  });
});
