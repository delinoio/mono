// SPDX-License-Identifier: Apache-2.0
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import type { FakeApi } from "./fake-api.ts";

/** Captures the first list result before holding delivery, even if the query cancels. */
export function holdFirstBillingAccountRead(api: FakeApi) {
  let markCaptured!: () => void;
  let release!: () => void;
  const captured = new Promise<void>((resolve) => {
    markCaptured = resolve;
  });
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  const transport = api.transport;
  let first = true;
  api.transport = {
    ...transport,
    async unary(...args) {
      if (
        first &&
        args[0].name === BillingAccountService.method.listBillingAccounts.name
      ) {
        first = false;
        const response = await transport.unary(...args);
        markCaptured();
        await gate;
        return response;
      }
      return transport.unary(...args);
    },
  };
  return { captured, release };
}
