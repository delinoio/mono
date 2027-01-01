// SPDX-License-Identifier: Apache-2.0
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import "delino-ui/styles.css";
import "../src/index.css";
import { createRoot } from "react-dom/client";
import { createQueryClient } from "../src/api.ts";
import { Accounts } from "../src/App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "../src/auth.tsx";
import { ACCOUNTS_CONFIG } from "../src/build-config.ts";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";
import { ACCOUNT_ID, createFakeApi, VIEWER } from "../src/testing/fake-api.ts";
import { GRANT_CREATE_TIME, GRANT_EXPIRE_TIME } from "./credit-grant-times.ts";

// Two manual top-ups of $10,000 each. The first leaves 0.99% of its credit and
// the second 99.99999999%, so each bar draws a fractional share of its track.
// Both original amounts keep their widest realistic form.
const api = createFakeApi();
api.userId = VIEWER;
const account = api.accounts.get(ACCOUNT_ID)!;
const [, manual] = account.grants;
account.balance = 99_000_000n + 9_999_999_999n;
account.grants = [
  {
    ...manual!,
    creditGrantId: "0193a1b2-0000-7000-8000-0000000000g9",
    originalUsdMicros: 10_000_000_000n,
    remainingUsdMicros: 99_000_000n,
    paddleTransactionId: "txn_big_1",
    createTime: timestampFromDate(new Date(GRANT_CREATE_TIME)),
    expireTime: timestampFromDate(new Date(GRANT_EXPIRE_TIME)),
  },
  {
    ...manual!,
    creditGrantId: "0193a1b2-0000-7000-8000-0000000000ga",
    originalUsdMicros: 10_000_000_000n,
    remainingUsdMicros: 9_999_999_999n,
    paddleTransactionId: "txn_big_2",
    createTime: timestampFromDate(new Date(GRANT_CREATE_TIME)),
    expireTime: timestampFromDate(new Date(GRANT_EXPIRE_TIME)),
  },
];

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
        queryClient={createQueryClient()}
        checkout={undefined}
      />
    </AuthContextProvider>
  </I18nProvider>,
);
