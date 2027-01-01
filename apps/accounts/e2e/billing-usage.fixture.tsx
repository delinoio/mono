// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type ListUsageSummaryRequest,
  Meter,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { createRoot } from "react-dom/client";
import { createQueryClient } from "../src/api.ts";
import { Accounts } from "../src/App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "../src/auth.tsx";
import { ACCOUNTS_CONFIG } from "../src/build-config.ts";
import type { UtcMonth } from "../src/format.ts";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";
import {
  ACCOUNT_ID,
  addLedgerEntries,
  addUsageRows,
  createFakeApi,
  VIEWER,
} from "../src/testing/fake-api.ts";

const api = createFakeApi({ usageMonth: window.billingUsageMonth });
api.userId = VIEWER;

const usageSummaryMethod = "ListUsageSummary";
const account = api.accounts.get(ACCOUNT_ID)!;
const queryClient = createQueryClient();
const fixture = {
  seedKeyboardScroll() {
    account.usage = [
      {
        service: ServiceId.OWNSAND,
        organizationId: "0193a1b2-0000-7000-8000-000000000001",
        meter: Meter.OWNSAND_RELAY_EGRESS,
        quantity: 1_048_576n,
        amountUsdMicros: 4_567n,
      },
    ];
    // Ensure there is a Tab stop after the single-page usage table.
    addLedgerEntries(account, 51);
  },
  seedExtremeLedger() {
    account.ledger = [
      {
        ...account.ledger[0]!,
        amountUsdMicros: -9_223_372_036_854_775_807n,
        balanceAfterUsdMicros: -9_223_372_036_854_775_807n,
      },
    ];
  },
  seedPagination() {
    account.usage.length = 0;
    addUsageRows(account, 201, 1_000_000n);
  },
  seedOrganizationMeters() {
    account.usage.length = 0;
    addUsageRows(account, 199);
    account.usage.push(
      {
        service: ServiceId.OWNSAND,
        organizationId: "usage-org-shared",
        meter: Meter.OWNSAND_CLASS_A_RPC,
        quantity: 11n,
        amountUsdMicros: 1_100n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "usage-org-shared",
        meter: Meter.OWNSAND_CLASS_B_RPC,
        quantity: 13n,
        amountUsdMicros: 1_300n,
      },
    );
  },
  async refreshOrganizationMeters() {
    account.usage = [
      {
        service: ServiceId.OWNSAND,
        organizationId: "usage-org-first",
        meter: Meter.OWNSAND_RELAY_EGRESS,
        quantity: 1n,
        amountUsdMicros: 5_000n,
      },
      ...account.usage.slice(-2).reverse(),
    ];
    await queryClient.refetchQueries({ type: "active" });
  },
  summaryMonths() {
    return api.calls
      .filter(({ method }) => method === usageSummaryMethod)
      .map(({ request }) => {
        const { year, month } = request as ListUsageSummaryRequest;
        return [year, month];
      });
  },
  raiseLastRowCost() {
    account.usage.at(-1)!.amountUsdMicros = 3_000_000n;
  },
  failNextContinuation() {
    api.failContinuation.set(
      usageSummaryMethod,
      new ConnectError("busy", Code.ResourceExhausted),
    );
  },
  pageTokens() {
    return api.calls
      .filter(({ method }) => method === usageSummaryMethod)
      .map(({ request }) => (request as ListUsageSummaryRequest).pageToken);
  },
};

declare global {
  interface Window {
    billingUsageMonth?: UtcMonth;
    billingUsageFixture: typeof fixture;
  }
}

window.billingUsageFixture = fixture;
window.history.replaceState(null, "", `/billing/${ACCOUNT_ID}`);
const initial = await loadInitialLanguage();
api.accountPreferences.language = initial.lang;
createRoot(document.getElementById("root")!).render(
  <I18nProvider initial={initial}>
    <AuthContextProvider
      value={{ ...NOT_CONFIGURED, isAuthenticated: true, userId: VIEWER }}
    >
      <Accounts
        config={ACCOUNTS_CONFIG}
        transport={api.transport}
        queryClient={queryClient}
        checkout={undefined}
      />
    </AuthContextProvider>
  </I18nProvider>,
);
