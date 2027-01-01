// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  calls,
  click,
  openTab,
  refocus,
  renderAccount,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { settle } from "./testing/render.tsx";

setupBillingTest();

const deferrals = createDeferralRegistry();

afterEach(async () => {
  deferrals.releaseAll();
  await settle(0);
});

const AUTO_TOP_UP = "Automatic top-up";
const ALERT = "Low-balance alert";

function readCounts(api: FakeApi) {
  return {
    autoTopUp: calls(api, "GetAutoTopUpSettings").length,
    alert: calls(api, "GetAlertSettings").length,
  };
}

describe("billing settings refresh notices", () => {
  test("name each stale section and repeat only its own read on retry", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.autoTopUp = {
      ...account.autoTopUp,
      enabled: true,
      thresholdUsdMicros: 10_000_000n,
      amountUsdMicros: 50_000_000n,
      monthlyCapUsdMicros: 200_000_000n,
    };
    account.alertThreshold = 20_000_000n;
    await renderAccount(OWNER, { api });
    await openTab("Settings");
    const topUpAmount = (await screen.findByRole("textbox", {
      name: "Top-up amount (credits)",
    })) as HTMLInputElement;
    const alertThreshold = screen.getByRole("textbox", {
      name: "Alert threshold (credits)",
    }) as HTMLInputElement;
    expect(topUpAmount.value).toBe("50000");
    expect(alertThreshold.value).toBe("20000");
    expect(readCounts(api)).toEqual({ autoTopUp: 1, alert: 1 });

    api.failNext.set(
      "GetAutoTopUpSettings",
      new ConnectError("failed", Code.Internal),
    );
    api.failNext.set(
      "GetAlertSettings",
      new ConnectError("failed", Code.Internal),
    );
    await refocus();
    expect(readCounts(api)).toEqual({ autoTopUp: 2, alert: 2 });

    const topUp = screen.getByRole("region", { name: AUTO_TOP_UP });
    const alert = screen.getByRole("region", { name: ALERT });
    const topUpAlert = within(topUp).getByRole("alert");
    const alertAlert = within(alert).getByRole("alert");
    expect(
      within(topUpAlert).getByText(
        "Could not refresh automatic top-up settings. The settings shown may be out of date.",
      ),
    ).toBeTruthy();
    expect(
      within(alertAlert).getByText(
        "Could not refresh low-balance alert settings. The settings shown may be out of date.",
      ),
    ).toBeTruthy();
    const topUpRetry = within(topUpAlert).getByRole("button", {
      name: "Try again: automatic top-up settings",
    });
    const alertRetry = within(alertAlert).getByRole("button", {
      name: "Try again: low-balance alert settings",
    });
    expect(topUpAmount.value).toBe("50000");
    expect(alertThreshold.value).toBe("20000");

    deferrals.deferNextCall(api, "GetAutoTopUpSettings");
    await click(topUpRetry);
    expect(readCounts(api)).toEqual({ autoTopUp: 3, alert: 2 });
    expect(topUpRetry.getAttribute("aria-busy")).toBe("true");
    await click(topUpRetry);
    expect(readCounts(api)).toEqual({ autoTopUp: 3, alert: 2 });
    deferrals.releaseAll();
    await waitFor(() => expect(within(topUp).queryByRole("alert")).toBeNull());
    expect(within(alert).getByRole("alert")).toBe(alertAlert);

    deferrals.deferNextCall(api, "GetAlertSettings");
    await click(alertRetry);
    expect(readCounts(api)).toEqual({ autoTopUp: 3, alert: 3 });
    expect(alertRetry.getAttribute("aria-busy")).toBe("true");
    await click(alertRetry);
    expect(readCounts(api)).toEqual({ autoTopUp: 3, alert: 3 });
    deferrals.releaseAll();
    await waitFor(() => expect(within(alert).queryByRole("alert")).toBeNull());
    expect(readCounts(api)).toEqual({ autoTopUp: 3, alert: 3 });
  });
});
