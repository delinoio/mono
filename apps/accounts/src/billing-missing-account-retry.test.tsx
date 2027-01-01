// SPDX-License-Identifier: Apache-2.0
import { expect, rs, test } from "@rstest/core";
import { screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createQueryClient } from "./api.ts";
import {
  ACCOUNT_PATH,
  calls,
  click,
  openTab,
  refocus,
  renderAccount,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import { ADMIN } from "./testing/fake-api.ts";
import { settle } from "./testing/render.tsx";

setupBillingTest();

test("keeps a missing billing account unavailable when its retry fails", async () => {
  const now = Date.parse("2027-01-02T12:00:00Z");
  rs.useFakeTimers({ now, toFake: ["Date"] });
  const { api } = await renderAccount(ADMIN, {
    queryClient: createQueryClient(),
  });
  const route = `${ACCOUNT_PATH}/settings`;
  await openTab("Settings");
  await screen.findByRole("textbox", { name: "Top-up amount (credits)" });
  expect(calls(api, "GetAutoTopUpSettings")).toHaveLength(1);
  expect(calls(api, "GetAlertSettings")).toHaveLength(1);

  api.failNext.set(
    "GetBillingAccount",
    new ConnectError("the account is gone", Code.NotFound),
  );
  rs.setSystemTime(now + 15_000);
  await refocus();

  const recoveryLink = () =>
    screen.getByRole("link", { name: "Go to your billing accounts" });
  expect(
    screen.getByText(
      "This item was not found, or you no longer have access to it.",
    ),
  ).toBeTruthy();
  expect(recoveryLink().getAttribute("href")).toBe("/billing");
  expect(
    screen.queryByRole("textbox", { name: "Top-up amount (credits)" }),
  ).toBeNull();
  expect(window.location.pathname).toBe(route);

  const settingsReads = {
    autoTopUp: calls(api, "GetAutoTopUpSettings").length,
    alert: calls(api, "GetAlertSettings").length,
  };
  api.failNext.set(
    "GetBillingAccount",
    new ConnectError("the retry failed", Code.Internal),
  );
  await click(screen.getByRole("button", { name: "Try again" }));
  await settle(60);

  expect(recoveryLink().getAttribute("href")).toBe("/billing");
  expect(screen.getByText("Something went wrong. Try again.")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(
    screen.queryByRole("textbox", { name: "Top-up amount (credits)" }),
  ).toBeNull();
  expect(calls(api, "GetAutoTopUpSettings")).toHaveLength(
    settingsReads.autoTopUp,
  );
  expect(calls(api, "GetAlertSettings")).toHaveLength(settingsReads.alert);
  expect(window.location.pathname).toBe(route);

  await click(screen.getByRole("button", { name: "Try again" }));
  await screen.findByRole("textbox", { name: "Top-up amount (credits)" });
  expect(
    screen.queryByRole("link", { name: "Go to your billing accounts" }),
  ).toBeNull();
  expect(window.location.pathname).toBe(route);
});
