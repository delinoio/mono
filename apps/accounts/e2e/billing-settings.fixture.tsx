// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  CreditService,
  type UpdateAlertSettingsRequest,
} from "@delino/accounts-protos/v1/credit_pb";
import { createRoot } from "react-dom/client";
import { createQueryClient, invalidateServices } from "../src/api.ts";
import { Accounts } from "../src/App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "../src/auth.tsx";
import { ACCOUNTS_CONFIG } from "../src/build-config.ts";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  ACCOUNT_ID,
  ADMIN,
  OWNER,
  createFakeApi,
} from "../src/testing/fake-api.ts";
import {
  deferNextCall,
  type FormSubmitDeferral,
} from "../src/testing/form-submit-deferral.ts";

const api = createFakeApi({
  subscriptionResponse:
    new URLSearchParams(window.location.search).get("subscription") === "none"
      ? {}
      : undefined,
});
const queryClient = createQueryClient();
api.userId = new URLSearchParams(window.location.search).has("owner")
  ? OWNER
  : ADMIN;
const account = api.accounts.get(ACCOUNT_ID)!;
account.autoTopUp = {
  ...account.autoTopUp,
  monthToDateUsdMicros: 25_000_000n,
};
window.addEventListener("billing-fixture:refresh-cap-usage", () => {
  account.autoTopUp = {
    ...account.autoTopUp,
    monthToDateUsdMicros: 30_000_000n,
    consecutiveFailures: 1,
  };
  void invalidateServices(queryClient, CreditService);
});

const capUsageFixture = {
  setUsage(micros: string, failNextRead = false) {
    account.autoTopUp = {
      ...account.autoTopUp,
      monthToDateUsdMicros: BigInt(micros),
    };
    if (failNextRead) {
      api.failNext.set(
        "GetAutoTopUpSettings",
        new ConnectError("busy", Code.ResourceExhausted),
      );
    }
    return null;
  },
  readCount() {
    return api.calls.filter(({ method }) => method === "GetAutoTopUpSettings")
      .length;
  },
  saveCount() {
    return api.calls.filter(
      ({ method }) => method === "UpdateAutoTopUpSettings",
    ).length;
  },
};

const updateMethod = "UpdateAlertSettings";
const readMethod = "GetAlertSettings";
let save: FormSubmitDeferral;
let confirmation: FormSubmitDeferral;
let heldTopUpRead: FormSubmitDeferral | undefined;
let heldAlertRead: FormSubmitDeferral | undefined;
const fixture = {
  populateSettings() {
    account.autoTopUp = {
      ...account.autoTopUp,
      enabled: true,
      thresholdUsdMicros: 10_000_000n,
      amountUsdMicros: 50_000_000n,
      monthlyCapUsdMicros: 200_000_000n,
    };
    account.alertThreshold = 20_000_000n;
    return null;
  },
  failSettingsReads() {
    api.failNext.set(
      "GetAutoTopUpSettings",
      new ConnectError("failed", Code.Internal),
    );
    api.failNext.set(readMethod, new ConnectError("failed", Code.Internal));
    return null;
  },
  failPageRefresh() {
    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("failed", Code.Internal),
    );
    return this.failSettingsReads();
  },
  accountReadCount() {
    return api.calls.filter(({ method }) => method === "GetBillingAccount")
      .length;
  },
  holdSettingsRead(section: "autoTopUp" | "alert") {
    if (section === "autoTopUp") {
      heldTopUpRead = deferNextCall(api, "GetAutoTopUpSettings");
    } else {
      heldAlertRead = deferNextCall(api, readMethod);
    }
    return null;
  },
  releaseSettingsRead(section: "autoTopUp" | "alert") {
    if (section === "autoTopUp") {
      heldTopUpRead?.release();
    } else {
      heldAlertRead?.release();
    }
    return null;
  },
  rejectNextNameSave() {
    api.failNext.set(
      "UpdateBillingAccount",
      new ConnectError("Fixture API validation error.", Code.InvalidArgument),
    );
    return null;
  },
  saveCalls() {
    return api.calls
      .filter(({ method }) =>
        [
          "UpdateBillingAccount",
          "UpdateAutoTopUpSettings",
          "UpdateAlertSettings",
        ].includes(method),
      )
      .map(({ method }) => method);
  },
  holdSaveAndRead() {
    save = deferNextCall(api, updateMethod);
    confirmation = deferNextCall(api, readMethod);
    return this.readCount();
  },
  releaseSave() {
    save.release();
    return null;
  },
  finishRead(fail: boolean, threshold?: string) {
    if (fail) {
      confirmation.fail(new ConnectError("busy", Code.ResourceExhausted));
    } else {
      if (threshold !== undefined) account.alertThreshold = BigInt(threshold);
      confirmation.release();
    }
    return null;
  },
  readCount() {
    return api.calls.filter(({ method }) => method === readMethod).length;
  },
  submittedThresholds() {
    return api.calls
      .filter(({ method }) => method === updateMethod)
      .map(
        ({ request }) =>
          (
            request as UpdateAlertSettingsRequest
          ).settings?.lowBalanceThresholdUsdMicros.toString() ?? null,
      );
  },
  savedThreshold() {
    return account.alertThreshold.toString();
  },
  async refreshAutoTopUp() {
    await queryClient.invalidateQueries({
      queryKey: createConnectQueryKey({
        schema: CreditService.method.getAutoTopUpSettings,
        cardinality: undefined,
      }),
    });
    return null;
  },
  /** Demotes the caller to a viewer and refreshes the account like a refocus. */
  async demoteCallerToViewer() {
    const member = account.members.find(({ userId }) => userId === api.userId);
    if (member === undefined) throw new Error("caller missing");
    member.role = BillingAccountRole.VIEWER;
    await queryClient.invalidateQueries();
    return null;
  },
  async refreshThreshold(micros: string) {
    account.alertThreshold = BigInt(micros);
    await invalidateServices(queryClient, CreditService);
    return null;
  },
};

declare global {
  interface Window {
    alertSettingsFixture: typeof fixture;
    capUsageFixture: typeof capUsageFixture;
  }
}

window.alertSettingsFixture = fixture;
window.capUsageFixture = capUsageFixture;
window.history.replaceState(null, "", `/billing/${ACCOUNT_ID}`);
const initial = await loadInitialLanguage();
api.accountPreferences.language = initial.lang;
createRoot(document.getElementById("root")!).render(
  <I18nProvider initial={initial}>
    <AuthContextProvider
      value={{ ...NOT_CONFIGURED, isAuthenticated: true, userId: api.userId }}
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
