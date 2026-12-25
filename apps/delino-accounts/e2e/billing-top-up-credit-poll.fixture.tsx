// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { type Transport } from "@connectrpc/connect";
import {
  CreditService,
  LedgerEntryKind,
} from "@delino/accounts-protos/v1/credit_pb";
import { createRoot } from "react-dom/client";
import { Accounts } from "../src/App.tsx";
import { createQueryClient } from "../src/api.ts";
import { AuthContextProvider, NOT_CONFIGURED } from "../src/auth.tsx";
import { ACCOUNT_ID, createFakeApi, OWNER } from "../src/testing/fake-api.ts";

/** How long after the accepted charge the fake webhook posts the credit. */
const WEBHOOK_DELAY_MS = 4000;
const PAID_USD_MICROS = 25_000_000n;

const api = createFakeApi();
api.userId = OWNER;
const account = api.accounts.get(ACCOUNT_ID)!;

// Like the verified payment webhook, post the credit and its grant after
// `CreateTopUp` already returned its empty response, so the read at
// acceptance still sees the old balance.
const transport: Transport = {
  ...api.transport,
  async unary(method, ...args) {
    const response = await api.transport.unary(method, ...args);
    if (
      method.parent.typeName === CreditService.typeName &&
      method.name === "CreateTopUp"
    ) {
      setTimeout(() => {
        account.balance += PAID_USD_MICROS;
        account.grants = [
          ...account.grants,
          {
            ...account.grants[1]!,
            creditGrantId: "0193a1b2-0000-7000-8000-0000000000g9",
            source: LedgerEntryKind.MANUAL_TOP_UP,
            originalUsdMicros: PAID_USD_MICROS,
            remainingUsdMicros: PAID_USD_MICROS,
            paddleTransactionId: "txn_late_top_up",
          },
        ];
      }, WEBHOOK_DELAY_MS);
    }
    return response;
  },
};

declare global {
  interface Window {
    topUpCreditPollFixture: { reads(method: string): number };
  }
}

window.topUpCreditPollFixture = {
  reads: (method) => api.calls.filter((call) => call.method === method).length,
};
window.history.replaceState(null, "", `/billing/${ACCOUNT_ID}`);
createRoot(document.getElementById("root")!).render(
  <AuthContextProvider
    value={{ ...NOT_CONFIGURED, isAuthenticated: true, userId: OWNER }}
  >
    <Accounts
      config={{
        apiOrigin: window.location.origin,
        logto: undefined,
        paddle: undefined,
      }}
      transport={transport}
      queryClient={createQueryClient()}
      checkout={undefined}
    />
  </AuthContextProvider>,
);
