// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  calls,
  click,
  openTab,
  refocus,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import { ACCOUNT_ID, OWNER, createFakeApi } from "./testing/fake-api.ts";

setupBillingTest();

const READ_AUTO_TOP_UP = "GetAutoTopUpSettings";
const READ_ALERT = "GetAlertSettings";
const SAVE_AUTO_TOP_UP = "UpdateAutoTopUpSettings";
const SAVE_ALERT = "UpdateAlertSettings";

function savedApi() {
  const api = createFakeApi();
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.autoTopUp = {
    ...account.autoTopUp,
    enabled: true,
    thresholdUsdMicros: 20_000_000n,
    amountUsdMicros: 50_000_000n,
    monthlyCapUsdMicros: 200_000_000n,
  };
  account.alertThreshold = 40_000_000n;
  return api;
}

function textbox(name: string) {
  return screen.getByRole("textbox", { name }) as HTMLInputElement;
}

describe("settings responses without the settings record", () => {
  test("a stale focus refresh that omits both settings records keeps the loaded settings and edits", async () => {
    const api = savedApi();
    await renderAccount(OWNER, { api });
    await openTab("Settings");

    const autoThreshold = await screen.findByRole("textbox", {
      name: "Threshold (credits)",
    });
    expect(textbox("Alert threshold (credits)").value).toBe("40000");
    await type(autoThreshold, "35000");

    api.omitNextSettings.add(READ_AUTO_TOP_UP);
    api.omitNextSettings.add(READ_ALERT);
    await refocus();
    expect(
      calls(api, READ_AUTO_TOP_UP).length + calls(api, READ_ALERT).length,
    ).toBe(4);
    expect(
      screen.getByRole("button", {
        name: "Try again: automatic top-up settings",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "Try again: low-balance alert settings",
      }),
    ).toBeTruthy();
    expect(
      screen
        .getByRole("switch", { name: "Automatic top-up" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(textbox("Threshold (credits)").value).toBe("35000");
    expect(textbox("Top-up amount (credits)").value).toBe("50000");
    expect(textbox("Monthly cap (credits)").value).toBe("200000");
    expect(textbox("Alert threshold (credits)").value).toBe("40000");

    api.failNext.set(
      SAVE_AUTO_TOP_UP,
      new ConnectError("blocked", Code.Unavailable),
    );
    api.failNext.set(SAVE_ALERT, new ConnectError("blocked", Code.Unavailable));
    for (const [name, saveName] of [
      ["Threshold (credits)", "Save Automatic top-up"],
      ["Alert threshold (credits)", "Save Low-balance alert"],
    ] as const) {
      const form = screen.getByRole("textbox", { name }).closest("form")!;
      await click(within(form).getByRole("button", { name: saveName }));
    }
    expect(calls(api, SAVE_AUTO_TOP_UP)).toEqual([
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        settings: expect.objectContaining({
          enabled: true,
          thresholdUsdMicros: 35_000_000n,
          amountUsdMicros: 50_000_000n,
          monthlyCapUsdMicros: 200_000_000n,
        }),
      }),
    ]);
    expect(calls(api, SAVE_ALERT)).toEqual([
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        settings: expect.objectContaining({
          lowBalanceThresholdUsdMicros: 40_000_000n,
        }),
      }),
    ]);
    expect(textbox("Threshold (credits)").value).toBe("35000");
    expect(textbox("Alert threshold (credits)").value).toBe("40000");

    await click(
      screen.getByRole("button", {
        name: "Try again: automatic top-up settings",
      }),
    );
    await click(
      screen.getByRole("button", {
        name: "Try again: low-balance alert settings",
      }),
    );
    expect(
      screen.queryByRole("button", {
        name: "Try again: automatic top-up settings",
      }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", {
        name: "Try again: low-balance alert settings",
      }),
    ).toBeNull();
    expect(textbox("Threshold (credits)").value).toBe("35000");
    expect(textbox("Alert threshold (credits)").value).toBe("40000");
  });

  test("a first read that omits both settings records shows the error notice until a retry loads the settings", async () => {
    const api = savedApi();
    api.omitNextSettings.add(READ_AUTO_TOP_UP);
    api.omitNextSettings.add(READ_ALERT);
    await renderAccount(OWNER, { api });
    await openTab("Settings");

    expect(
      await screen.findByText("Could not load automatic top-up settings."),
    ).toBeTruthy();
    expect(
      screen.getByText("Could not load low-balance alert settings."),
    ).toBeTruthy();
    expect(
      screen.queryByRole("textbox", { name: "Threshold (credits)" }),
    ).toBeNull();
    expect(
      screen.queryByRole("textbox", { name: "Alert threshold (credits)" }),
    ).toBeNull();

    await click(
      screen.getByRole("button", {
        name: "Try again: automatic top-up settings",
      }),
    );
    await click(
      screen.getByRole("button", {
        name: "Try again: low-balance alert settings",
      }),
    );
    const autoThreshold = await screen.findByRole("textbox", {
      name: "Threshold (credits)",
    });
    expect(
      screen
        .getByRole("switch", { name: "Automatic top-up" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect((autoThreshold as HTMLInputElement).value).toBe("20000");
    expect(textbox("Top-up amount (credits)").value).toBe("50000");
    expect(textbox("Monthly cap (credits)").value).toBe("200000");
    expect(textbox("Alert threshold (credits)").value).toBe("40000");
  });
});
