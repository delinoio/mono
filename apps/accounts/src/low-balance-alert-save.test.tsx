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
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

async function type(element: Element, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

function alertInput(): HTMLInputElement {
  return screen.getByRole("textbox", {
    name: "Alert threshold (credits)",
  }) as HTMLInputElement;
}

function saveButton(input: HTMLInputElement): HTMLButtonElement {
  return within(input.closest("form")!).getByRole("button", {
    name: "Save Low-balance alert",
  }) as HTMLButtonElement;
}

function alertUpdates(api: FakeApi) {
  return api.calls
    .filter((call) => call.method === "UpdateAlertSettings")
    .map((call) => call.request);
}

const deferrals = createDeferralRegistry();

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  // A failed assertion can leave a fake call held.
  deferrals.releaseAll();
  await settle();
  rs.restoreAllMocks();
});

describe("low-balance alert save", () => {
  test("keeps the confirmed threshold after switching accounts and a failed read", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const owner = api.accounts.get(ACCOUNT_ID)!;
    owner.alertThreshold = 10_000_000n;
    addBillingAccounts(api, 1);
    const [adminId, admin] = [...api.accounts.entries()].at(-1)!;
    admin.name = "Beta Operations";
    admin.alertThreshold = 22_000_000n;
    admin.members[0]!.role = BillingAccountRole.ADMIN;

    const successToasts = rs.spyOn(toast, "success");
    renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
    const firstInput = (await screen.findByRole("textbox", {
      name: "Alert threshold (credits)",
    })) as HTMLInputElement;
    expect(firstInput.value).toBe("10000");

    const firstSave = deferrals.deferNextCall(api, "UpdateAlertSettings");
    await type(firstInput, "35000");
    await click(saveButton(firstInput));
    expect(alertUpdates(api)).toEqual([
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        settings: expect.objectContaining({
          lowBalanceThresholdUsdMicros: 35_000_000n,
        }),
      }),
    ]);

    // Switch to the second account while the owner's save is still pending.
    await click(
      screen.getByRole("button", { name: /, Switch billing account$/ }),
    );
    const secondItem = await screen.findByText("Beta Operations", {
      selector: '[role="menuitem"]',
    });
    await click(secondItem);
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${adminId}/settings`),
    );
    await screen.findByRole("button", {
      name: /Beta Operations, Switch billing account$/,
    });
    await waitFor(() => expect(alertInput().value).toBe("22000"));

    // Let the owner's save finish while the other account is open.
    await act(async () => firstSave.release());
    await waitFor(() =>
      expect(successToasts.mock.calls.map((call) => String(call[0]))).toEqual([
        "Alert saved.",
      ]),
    );
    expect(api.accounts.get(ACCOUNT_ID)!.alertThreshold).toBe(35_000_000n);
    expect(alertInput().value).toBe("22000");

    // Back returns to the owner's account. Its next read fails.
    api.failNext.set(
      "GetAlertSettings",
      new ConnectError("read failed", Code.Internal),
    );
    await act(async () => {
      window.history.back();
    });
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${ACCOUNT_ID}/settings`),
    );
    await waitFor(() => expect(alertInput().value).toBe("35000"));
    expect(
      screen.getByText(
        "Could not refresh low-balance alert settings. The settings shown may be out of date.",
      ),
    ).toBeTruthy();

    // Saving the unedited form must send the confirmed threshold, not the old
    // threshold from before the first save.
    const secondSave = deferrals.deferNextCall(api, "UpdateAlertSettings");
    const secondSaveButton = saveButton(alertInput());
    await click(secondSaveButton);
    expect(alertUpdates(api)).toHaveLength(2);
    expect(alertUpdates(api)[1]).toEqual(
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        settings: expect.objectContaining({
          lowBalanceThresholdUsdMicros: 35_000_000n,
        }),
      }),
    );
    await act(async () =>
      secondSave.fail(new ConnectError("write failed", Code.Internal)),
    );
    await settle();
    expect(api.accounts.get(ACCOUNT_ID)!.alertThreshold).toBe(35_000_000n);

    // Retrying the read restores the confirmed threshold from the server.
    await click(
      screen.getByRole("button", {
        name: "Try again: low-balance alert settings",
      }),
    );
    await waitFor(() => expect(alertInput().value).toBe("35000"));
    expect(
      screen.queryByText(
        "Could not refresh low-balance alert settings. The settings shown may be out of date.",
      ),
    ).toBeNull();
  });
});
