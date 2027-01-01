// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { GetPreferencesResponseSchema } from "@delino/accounts-protos/v1/account_pb";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  LedgerEntryKind,
  ListLedgerEntriesResponseSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  ListLinkedOrganizationsResponseSchema,
  ListUsageSummaryResponseSchema,
  Meter,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}/usage`;
// The API accepts organization IDs of 1 to 128 printable ASCII bytes.
const LONG_ORGANIZATION_ID = "x".repeat(128);
const SHORT_ORGANIZATION_IDS = ["short-org-a", "short-org-b"] as const;

const ORGANIZATIONS = [
  {
    service: ServiceId.OWNSAND,
    organizationId: LONG_ORGANIZATION_ID,
    meter: Meter.OWNSAND_RELAY_EGRESS,
    quantity: 4n,
    amountUsdMicros: 1_000n,
    serviceId: "ownsand",
    meterId: "ownsand.relay_egress",
  },
  {
    service: ServiceId.SANDRUN,
    organizationId: SHORT_ORGANIZATION_IDS[0],
    meter: Meter.SANDRUN_CI_JOB,
    quantity: 5n,
    amountUsdMicros: 200n,
    serviceId: "sandrun",
    meterId: "sandrun.ci_job",
  },
  {
    service: ServiceId.SANDFLOW,
    organizationId: SHORT_ORGANIZATION_IDS[1],
    meter: Meter.SANDFLOW_STEP,
    quantity: 6n,
    amountUsdMicros: 300n,
    serviceId: "sandflow",
    meterId: "sandflow.step",
  },
] as const;

const LEDGER_TIME = Date.UTC(2026, 11, 3, 12, 0, 0);

function ledgerEntries() {
  let balance = 10_000_000n;
  return ORGANIZATIONS.map((organization, index) => {
    const createTime = timestampFromMs(LEDGER_TIME - index * 60_000);
    const entry = {
      ledgerEntryId: `0193a1b2-0000-7000-8000-0000000000l${index}`,
      billingAccountId: ACCOUNT_ID,
      kind: LedgerEntryKind.USAGE,
      amountUsdMicros: -organization.amountUsdMicros,
      balanceAfterUsdMicros: balance,
      createTime,
      paddleTransactionId: "",
      creditGrantId: "",
      service: organization.serviceId,
      organizationId: organization.organizationId,
      meter: organization.meterId,
      windowStart: createTime,
      quantity: organization.quantity,
    };
    balance -= organization.amountUsdMicros;
    return entry;
  });
}

async function intercept(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  const account = {
    billingAccountId: ACCOUNT_ID,
    name: "Acme Robotics",
    callerRole: BillingAccountRole.OWNER,
    createTime: timestampFromMs(LEDGER_TIME),
  };
  const responses: Record<string, Uint8Array> = {
    GetBillingAccount: toBinary(
      GetBillingAccountResponseSchema,
      create(GetBillingAccountResponseSchema, { billingAccount: account }),
    ),
    ListBillingAccounts: toBinary(
      ListBillingAccountsResponseSchema,
      create(ListBillingAccountsResponseSchema, {
        billingAccounts: [account],
      }),
    ),
    GetPreferences: toBinary(
      GetPreferencesResponseSchema,
      create(GetPreferencesResponseSchema, { preferences: {} }),
    ),
    ListLinkedOrganizations: toBinary(
      ListLinkedOrganizationsResponseSchema,
      create(ListLinkedOrganizationsResponseSchema, {
        linkedOrganizations: [],
      }),
    ),
    ListUsageSummary: toBinary(
      ListUsageSummaryResponseSchema,
      create(ListUsageSummaryResponseSchema, {
        rows: ORGANIZATIONS.map(
          ({ service, organizationId, meter, quantity, amountUsdMicros }) => ({
            service,
            organizationId,
            meter,
            quantity,
            amountUsdMicros,
          }),
        ),
        totalAmountUsdMicros: 1_500n,
      }),
    ),
    [CreditService.method.listLedgerEntries.name]: toBinary(
      ListLedgerEntriesResponseSchema,
      create(ListLedgerEntriesResponseSchema, {
        ledgerEntries: ledgerEntries(),
      }),
    ),
  };
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const method = new URL(route.request.url).pathname.split("/").pop() ?? "";
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: responses[method] ?? new Uint8Array(),
    });
  });
}

describe("billing ledger organization IDs", () => {
  for (const width of [320, 1120] as const) {
    test(`wraps a full-length service organization ID at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await intercept(browser, app.baseUrl);
      await app.open(ACCOUNT_PATH);

      const ledger = screen.getByRole("list", "Ledger entries");
      for (const organizationId of [
        LONG_ORGANIZATION_ID,
        ...SHORT_ORGANIZATION_IDS,
      ]) {
        await expect(
          ledger.getByText(organizationId, { exact: false }).first(),
        ).toBeVisible();
      }

      const layout = await browser.evaluate(
        async ({ listName, longOrganizationId }) => {
          await document.fonts.ready;
          const list = [
            ...document.querySelectorAll<HTMLElement>("ul.list"),
          ].find((element) => element.getAttribute("aria-label") === listName)!;
          const rows = [...list.querySelectorAll<HTMLElement>(".ledger-row")];
          const row = rows.find((element) =>
            element
              .querySelector(".list-main > .muted")
              ?.textContent?.includes(longOrganizationId),
          )!;
          const detail = row.querySelector<HTMLElement>(".list-main > .muted")!;
          const listBounds = list.getBoundingClientRect();
          const rowBounds = row.getBoundingClientRect();
          const detailBounds = detail.getBoundingClientRect();
          const range = document.createRange();
          range.selectNodeContents(detail);
          const rects = Array.from(range.getClientRects(), (bounds) => ({
            left: bounds.left,
            right: bounds.right,
          }));
          return {
            detailText: detail.textContent,
            rowCount: rows.length,
            rectCount: rects.length,
            rectsInsideList: rects.every(
              (rect) =>
                rect.left >= listBounds.left - 0.5 &&
                rect.right <= listBounds.right + 0.5,
            ),
            rectsInsideRow: rects.every(
              (rect) =>
                rect.left >= rowBounds.left - 0.5 &&
                rect.right <= rowBounds.right + 0.5,
            ),
            detailInsideRow:
              detailBounds.left >= rowBounds.left - 0.5 &&
              detailBounds.right <= rowBounds.right + 0.5,
            detailClientWidth: detail.clientWidth,
            detailScrollWidth: detail.scrollWidth,
            listScrolls: list.scrollWidth > list.clientWidth,
            pageScrolls:
              document.documentElement.scrollWidth >
              document.documentElement.clientWidth,
          };
        },
        {
          listName: "Ledger entries",
          longOrganizationId: LONG_ORGANIZATION_ID,
        },
      );

      expect(layout.detailText).toContain(LONG_ORGANIZATION_ID);
      expect(layout.rowCount).toBe(3);
      expect(layout.rectCount).toBeGreaterThan(0);
      expect(layout.listScrolls).toBe(false);
      expect(layout.pageScrolls).toBe(false);
      expect(layout.detailInsideRow).toBe(true);
      expect(layout.rectsInsideRow).toBe(true);
      expect(layout.rectsInsideList).toBe(true);
      expect(layout.detailScrollWidth).toBeLessThanOrEqual(
        layout.detailClientWidth + 1,
      );
      await app.screenshot(`ledger-long-organization-id-${width}px`);
    });
  }
});
