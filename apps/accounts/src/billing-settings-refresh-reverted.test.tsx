// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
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
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

setupBillingTest();

function textbox(name: string) {
  return screen.getByRole("textbox", { name }) as HTMLInputElement;
}

test("reopening Settings keeps both confirmed edits until each read succeeds", async () => {
  const api = createFakeApi();
  api.userId = OWNER;
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.name = "Fixture Alpha";
  account.alertThreshold = 10_000_000n;
  renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
  const name = () => textbox("Billing account name");
  const threshold = () => textbox("Alert threshold (credits)");
  await screen.findByRole("textbox", { name: "Alert threshold (credits)" });
  expect(name().value).toBe("Fixture Alpha");
  expect(threshold().value).toBe("10000");

  const failure = new ConnectError("refresh failed", Code.Internal);
  api.failNext.set("GetBillingAccount", failure);
  await type(name(), "  Fixture Zeta  ");
  await click(screen.getByRole("button", { name: "Save Name" }));
  await screen.findByRole("button", { name: "Try again" });
  api.failNext.set("GetAlertSettings", failure);
  await type(threshold(), "30000");
  await click(screen.getByRole("button", { name: "Save Low-balance alert" }));
  const retryAlert = { name: "Try again: low-balance alert settings" };
  await screen.findByRole("button", retryAlert);
  expect(account.name).toBe("Fixture Zeta");
  expect(account.alertThreshold).toBe(30_000_000n);
  expect(name().value).toBe("Fixture Zeta");
  expect(threshold().value).toBe("30000");

  await openTab("Members");
  api.failNext.set("GetAlertSettings", failure);
  await openTab("Settings");
  await screen.findByRole("button", retryAlert);
  expect(name().value).toBe("Fixture Zeta");
  expect(threshold().value).toBe("30000");

  account.name = "Fixture Alpha";
  account.alertThreshold = 10_000_000n;
  await click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(name().value).toBe("Fixture Alpha"));
  expect(threshold().value).toBe("30000");
  await click(screen.getByRole("button", retryAlert));
  await waitFor(() => expect(threshold().value).toBe("10000"));
});

test("an empty alert update reply keeps the submitted threshold on return", async () => {
  const { api } = await renderAccount(OWNER);
  await openTab("Settings");
  api.omitNextSettings.add("UpdateAlertSettings");
  const failure = new ConnectError("refresh failed", Code.Internal);
  api.failNext.set("GetAlertSettings", failure);
  await type(textbox("Alert threshold (credits)"), "30000");
  await click(screen.getByRole("button", { name: "Save Low-balance alert" }));
  const retry = { name: "Try again: low-balance alert settings" };
  await screen.findByRole("button", retry);
  await openTab("Members");
  api.failNext.set("GetAlertSettings", failure);
  await openTab("Settings");
  await screen.findByRole("button", retry);
  expect(textbox("Alert threshold (credits)").value).toBe("30000");
});

async function refreshAndSaveAlert(revertEdits: boolean) {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  const api = createFakeApi();
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.name = "Acme Robotics";
  account.alertThreshold = 10_000_000n;
  await renderAccount(OWNER, { api });
  await openTab("Settings");

  const alert = textbox("Alert threshold (credits)");
  const name = textbox("Billing account name");
  expect(alert.value).toBe("10000");
  expect(name.value).toBe("Acme Robotics");

  if (revertEdits) {
    await type(alert, "22000");
    expect(alert.value).toBe("22000");
    await type(alert, "10000");
    expect(alert.value).toBe("10000");
    await type(name, "Acme Labs");
    expect(name.value).toBe("Acme Labs");
    await type(name, "Acme Robotics");
    expect(name.value).toBe("Acme Robotics");
  }

  account.name = "Beta Operations";
  account.alertThreshold = 30_000_000n;
  rs.setSystemTime(Date.now() + 16_500);
  await refocus();

  expect(name.value).toBe("Beta Operations");
  expect(alert.value).toBe("30000");

  await click(
    within(alert.closest("form")!).getByRole("button", {
      name: "Save Low-balance alert",
    }),
  );
  await waitFor(() =>
    expect(calls(api, "UpdateAlertSettings")).toEqual([
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        settings: expect.objectContaining({
          lowBalanceThresholdUsdMicros: 30_000_000n,
        }),
      }),
    ]),
  );
  expect(account.alertThreshold).toBe(30_000_000n);
  await settle();
}

describe("billing settings refresh after reverted edits", () => {
  test("a refresh replaces an alert threshold and name restored to their loaded values", async () => {
    await refreshAndSaveAlert(true);
  });

  test("a refresh replaces an untouched alert threshold and name", async () => {
    await refreshAndSaveAlert(false);
  });
});
