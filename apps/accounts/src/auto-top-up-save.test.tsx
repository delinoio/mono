// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { toast } from "delino-ui/toast";
import {
  changeRoleAndRefetch,
  click,
  openTab,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

async function type(element: Element, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

/** A fake API whose account has automatic top-up saved as 10.00/50.00/200.00. */
function savedApi(): FakeApi {
  const api = createFakeApi();
  api.userId = ADMIN;
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.autoTopUp = {
    ...account.autoTopUp,
    enabled: true,
    thresholdUsdMicros: 10_000_000n,
    amountUsdMicros: 50_000_000n,
    monthlyCapUsdMicros: 200_000_000n,
  };
  return api;
}

async function renderSettings(api: FakeApi) {
  renderApp(`/billing/${ACCOUNT_ID}`, { api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await click(await screen.findByRole("link", { name: "Settings" }));
  const amount = (await screen.findByRole("textbox", {
    name: "Top-up amount (credits)",
  })) as HTMLInputElement;
  const save = within(amount.closest("form")!).getByRole("button", {
    name: "Save Automatic top-up",
  }) as HTMLButtonElement;
  return { amount, save };
}

function amountValue(): string {
  return (
    screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    }) as HTMLInputElement
  ).value;
}

function thresholdValue(): string {
  return (
    screen.getByRole("textbox", {
      name: "Threshold (credits)",
    }) as HTMLInputElement
  ).value;
}

function updates(api: FakeApi) {
  return api.calls
    .filter((c) => c.method === "UpdateAutoTopUpSettings")
    .map((c) => c.request);
}

let successToasts: ReturnType<typeof rs.spyOn>;
const deferrals = createDeferralRegistry();

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  successToasts = rs.spyOn(toast, "success");
});

afterEach(async () => {
  cleanup();
  // A failed assertion can leave a fake call held.
  deferrals.releaseAll();
  await settle();
  successToasts.mockRestore();
});

describe("automatic top-up save", () => {
  test("a successful save replaces an equivalent amount text with the saved value", async () => {
    const api = savedApi();
    const { amount, save } = await renderSettings(api);
    expect(amountValue()).toBe("50000");
    await type(amount, "50,000");
    expect(amountValue()).toBe("50,000");
    await click(save);
    await settle(60);
    expect(updates(api)).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({ amountUsdMicros: 50_000_000n }),
      }),
    ]);
    expect(successToasts.mock.calls.map((call) => String(call[0]))).toEqual([
      "Automatic top-up settings saved.",
    ]);
    expect(amountValue()).toBe("50000");
  });

  test("a pending save stays disabled after leaving Settings and cannot be overtaken", async () => {
    const api = savedApi();
    const { save } = await renderSettings(api);
    const firstSave = deferrals.deferNextCall(api, "UpdateAutoTopUpSettings");
    await type(
      screen.getByRole("textbox", { name: "Threshold (credits)" }),
      "20000",
    );
    await click(save);
    expect(updates(api)).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({ thresholdUsdMicros: 20_000_000n }),
      }),
    ]);
    expect(save.disabled).toBe(true);

    await openTab("Invoices");
    await waitFor(() =>
      expect(
        screen.queryByRole("textbox", { name: "Threshold (credits)" }),
      ).toBeNull(),
    );
    await openTab("Settings");
    const returnedThreshold = (await screen.findByRole("textbox", {
      name: "Threshold (credits)",
    })) as HTMLInputElement;
    const returnedSave = within(returnedThreshold.closest("form")!).getByRole(
      "button",
      { name: "Save Automatic top-up" },
    ) as HTMLButtonElement;
    expect(returnedThreshold.value).toBe("10000");
    expect(returnedSave.disabled).toBe(true);
    await type(returnedThreshold, "30000");
    await act(async () => {
      fireEvent.click(returnedSave);
      fireEvent.submit(returnedSave.form!);
    });
    expect(updates(api)).toHaveLength(1);

    await act(async () => firstSave.release());
    await waitFor(() => expect(returnedSave.disabled).toBe(false));
    await waitFor(() => expect(thresholdValue()).toBe("20000"));
    expect(api.accounts.get(ACCOUNT_ID)?.autoTopUp.thresholdUsdMicros).toBe(
      20_000_000n,
    );
    expect(successToasts.mock.calls).toHaveLength(1);

    const nextThreshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    await type(nextThreshold, "30000");
    await click(returnedSave);
    await waitFor(() => expect(thresholdValue()).toBe("30000"));
    await waitFor(() => expect(successToasts.mock.calls).toHaveLength(2));
    expect(updates(api)).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({ thresholdUsdMicros: 20_000_000n }),
      }),
      expect.objectContaining({
        settings: expect.objectContaining({ thresholdUsdMicros: 30_000_000n }),
      }),
    ]);
    expect(api.accounts.get(ACCOUNT_ID)?.autoTopUp.thresholdUsdMicros).toBe(
      30_000_000n,
    );
  });

  test("keeps edits made during the save and its confirming read", async () => {
    const api = savedApi();
    const { amount, save } = await renderSettings(api);
    const toggle = screen.getByRole("switch", { name: "Automatic top-up" });
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    }) as HTMLInputElement;
    const cap = screen.getByRole("textbox", {
      name: "Monthly cap (credits)",
    }) as HTMLInputElement;
    const mutation = deferrals.deferNextCall(api, "UpdateAutoTopUpSettings");
    const confirmation = deferrals.deferNextCall(api, "GetAutoTopUpSettings");
    const readsBeforeSave = api.calls.filter(
      (call) => call.method === "GetAutoTopUpSettings",
    ).length;

    await type(amount, "60,000");
    await click(save);
    expect(updates(api)).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: true,
          thresholdUsdMicros: 10_000_000n,
          amountUsdMicros: 60_000_000n,
          monthlyCapUsdMicros: 200_000_000n,
        }),
      }),
    ]);
    expect(save.disabled).toBe(true);
    await type(threshold, "15,000");
    await type(amount, "75,000");
    await type(cap, "250,000");
    await click(toggle);
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    await click(toggle);
    expect(toggle.getAttribute("aria-checked")).toBe("true");

    await act(async () => mutation.release());
    await waitFor(() =>
      expect(
        api.calls.filter((call) => call.method === "GetAutoTopUpSettings"),
      ).toHaveLength(readsBeforeSave + 1),
    );
    expect([threshold.value, amount.value, cap.value]).toEqual([
      "15,000",
      "75,000",
      "250,000",
    ]);
    expect(save.disabled).toBe(true);
    expect(successToasts).not.toHaveBeenCalled();
    await type(amount, "80,000");
    // Leave the switch different from the saved value that the read confirms.
    await click(toggle);
    expect(toggle.getAttribute("aria-checked")).toBe("false");

    await act(async () => confirmation.release());
    await waitFor(() => expect(save.disabled).toBe(false));
    expect(amount.isConnected).toBe(true);
    expect([threshold.value, amount.value, cap.value]).toEqual([
      "15,000",
      "80,000",
      "250,000",
    ]);
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    expect(updates(api)).toHaveLength(1);
    await click(save);
    expect(updates(api)).toHaveLength(2);
    expect(updates(api)[1]).toEqual(
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: false,
          thresholdUsdMicros: 15_000_000n,
          amountUsdMicros: 80_000_000n,
          monthlyCapUsdMicros: 250_000_000n,
        }),
      }),
    );
    await waitFor(() => expect(amountValue()).toBe("80000"));
  });

  test("an equivalent save preserves a newer switch edit and draft text", async () => {
    const api = savedApi();
    const { amount, save } = await renderSettings(api);
    const toggle = screen.getByRole("switch", { name: "Automatic top-up" });
    const mutation = deferrals.deferNextCall(api, "UpdateAutoTopUpSettings");
    await type(amount, "50,000");
    await click(save);
    await click(toggle);
    expect(toggle.getAttribute("aria-checked")).toBe("false");

    await act(async () => mutation.release());
    await waitFor(() => expect(save.disabled).toBe(false));
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    expect(amountValue()).toBe("50,000");
    await click(save);
    expect(updates(api)).toHaveLength(2);
    expect(updates(api)[1]).toEqual(
      expect.objectContaining({
        settings: expect.objectContaining({ enabled: false }),
      }),
    );
  });

  test("keeps the confirmed settings and counters when the follow-up reads fail", async () => {
    const api = createFakeApi();
    api.userId = ADMIN;
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.autoTopUp = {
      ...account.autoTopUp,
      enabled: false,
      thresholdUsdMicros: 10_000_000n,
      amountUsdMicros: 50_000_000n,
      monthlyCapUsdMicros: 200_000_000n,
      monthToDateUsdMicros: 25_000_000n,
      consecutiveFailures: 2,
    };
    const { save } = await renderSettings(api);
    const toggle = screen.getByRole("switch", { name: "Automatic top-up" });
    const threshold = () =>
      screen.getByRole("textbox", {
        name: "Threshold (credits)",
      }) as HTMLInputElement;
    const counter = (term: string) =>
      screen.getByText(term).nextSibling?.textContent;
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    expect(threshold().value).toBe("10000");
    expect(counter("Monthly cap usage")).toBe("25,000 credits");
    expect(counter("Failed top-ups in a row")).toBe("2");

    await click(toggle);
    await type(threshold(), "30000");
    account.autoTopUp = {
      ...account.autoTopUp,
      monthToDateUsdMicros: 50_000_000n,
      consecutiveFailures: 0,
    };
    const readFailure = new ConnectError("read failed", Code.Unavailable);
    api.failNext.set("GetAutoTopUpSettings", readFailure);
    await click(save);
    await settle(60);
    expect(updates(api)).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: true,
          thresholdUsdMicros: 30_000_000n,
        }),
      }),
    ]);
    expect(counter("Monthly cap usage")).toBe("50,000 credits");
    expect(counter("Failed top-ups in a row")).toBe("0");

    api.failNext.set(
      "GetAutoTopUpSettings",
      new ConnectError("read failed", Code.Unavailable),
    );
    await changeRoleAndRefetch(api, ADMIN, BillingAccountRole.VIEWER);
    expect(screen.getByText("Your role: Viewer")).toBeTruthy();
    const readOnlyToggle = screen.getByRole("switch", {
      name: "Automatic top-up",
    }) as HTMLButtonElement;
    expect(readOnlyToggle.disabled).toBe(true);
    expect(readOnlyToggle.getAttribute("aria-checked")).toBe("true");
    expect(threshold().disabled).toBe(true);
    expect(threshold().value).toBe("30000");
    expect(counter("Monthly cap usage")).toBe("50,000 credits");
    expect(counter("Failed top-ups in a row")).toBe("0");

    await click(
      screen.getByRole("button", {
        name: "Try again: automatic top-up settings",
      }),
    );
    expect(
      screen.queryByRole("button", {
        name: "Try again: automatic top-up settings",
      }),
    ).toBeNull();
    expect(readOnlyToggle.disabled).toBe(true);
    expect(readOnlyToggle.getAttribute("aria-checked")).toBe("true");
    expect(threshold().value).toBe("30000");
    expect(counter("Monthly cap usage")).toBe("50,000 credits");
    expect(counter("Failed top-ups in a row")).toBe("0");
  });

  test("a rejected save keeps the newer draft available for retry", async () => {
    const api = savedApi();
    const { amount, save } = await renderSettings(api);
    const mutation = deferrals.deferNextCall(api, "UpdateAutoTopUpSettings");
    await type(amount, "60,000");
    await click(save);
    await type(amount, "75,000");
    await act(async () =>
      mutation.fail(new ConnectError("down", Code.Unavailable)),
    );
    expect(updates(api)).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({ amountUsdMicros: 60_000_000n }),
      }),
    ]);
    expect(
      await screen.findByText(/Delino Accounts is not available/),
    ).toBeTruthy();
    expect(amountValue()).toBe("75,000");
    expect(successToasts).not.toHaveBeenCalled();
    await click(save);
    expect(updates(api)).toHaveLength(2);
    expect(updates(api)[1]).toEqual(
      expect.objectContaining({
        settings: expect.objectContaining({ amountUsdMicros: 75_000_000n }),
      }),
    );
  });
});
