// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { toast } from "delino-ui/toast";
import { click, type } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const SECOND_ACCOUNT_ID = "0193a1b2-0001-7000-8000-000000000001";

function twoAccountApi(): FakeApi {
  const api = createFakeApi();
  api.userId = ADMIN;
  addBillingAccounts(api, 1);
  api.accounts.get(ACCOUNT_ID)!.name = "Alpha";
  api.accounts.get(SECOND_ACCOUNT_ID)!.name = "Beta";
  return api;
}

async function nameField(): Promise<HTMLInputElement> {
  return (await screen.findByRole("textbox", {
    name: "Billing account name",
  })) as HTMLInputElement;
}

function nameFieldValue(): string {
  return (
    screen.getByRole("textbox", {
      name: "Billing account name",
    }) as HTMLInputElement
  ).value;
}

async function switchAccount(name: string) {
  await click(
    screen.getByRole("button", { name: /, Switch billing account$/ }),
  );
  await click(await screen.findByText(name, { selector: '[role="menuitem"]' }));
  await waitFor(() =>
    expect(window.location.pathname).toBe(
      `/billing/${SECOND_ACCOUNT_ID}/settings`,
    ),
  );
}

async function goBack() {
  await act(async () => {
    window.history.back();
  });
  await settle();
}

const deferrals = createDeferralRegistry();

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  deferrals.releaseAll();
  toast.dismiss();
  await settle();
});

describe("name save finishing after an account switch", () => {
  test("names the originating account and keeps the other account's draft", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const api = twoAccountApi();
    const held = deferrals.deferNextCall(api, "UpdateBillingAccount");
    renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
    const firstNameField = await nameField();
    expect(firstNameField.value).toBe("Alpha");
    await type(firstNameField, "Alpha Renamed");
    await click(
      within(firstNameField.closest("form")!).getByRole("button", {
        name: "Save Name",
      }),
    );
    expect(
      api.calls
        .filter((call) => call.method === "UpdateBillingAccount")
        .map((call) => call.request),
    ).toEqual([
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        name: "Alpha Renamed",
      }),
    ]);

    await switchAccount("Beta");
    const secondNameField = await nameField();
    expect(secondNameField.value).toBe("Beta");
    expect(
      (
        within(secondNameField.closest("form")!).getByRole("button", {
          name: "Save Name",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(false);
    await type(secondNameField, "Beta Draft");

    await act(async () => held.release());
    await waitFor(() =>
      expect(successToasts.mock.calls.map((call) => String(call[0]))).toEqual([
        "Name saved for Alpha Renamed.",
      ]),
    );
    expect(errorToasts).not.toHaveBeenCalled();
    expect(secondNameField.value).toBe("Beta Draft");
    expect(api.accounts.get(SECOND_ACCOUNT_ID)?.name).toBe("Beta");
    expect(api.accounts.get(ACCOUNT_ID)?.name).toBe("Alpha Renamed");

    await goBack();
    expect(window.location.pathname).toBe(`/billing/${ACCOUNT_ID}/settings`);
    await waitFor(() => expect(nameFieldValue()).toBe("Alpha Renamed"));
  });

  test("reports a failed save after the switch and keeps the stored name", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const api = twoAccountApi();
    const held = deferrals.deferNextCall(api, "UpdateBillingAccount");
    renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
    const firstNameField = await nameField();
    await type(firstNameField, "Alpha Renamed");
    await click(
      within(firstNameField.closest("form")!).getByRole("button", {
        name: "Save Name",
      }),
    );

    await switchAccount("Beta");
    const secondNameField = await nameField();
    expect(secondNameField.value).toBe("Beta");
    expect(
      (
        within(secondNameField.closest("form")!).getByRole("button", {
          name: "Save Name",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(false);
    await type(secondNameField, "Beta Draft");

    await act(async () =>
      held.fail(new ConnectError("name not allowed", Code.InvalidArgument)),
    );
    await waitFor(() => expect(errorToasts).toHaveBeenCalledTimes(1));
    expect(errorToasts.mock.calls[0]?.[0]).toBe(
      "Could not save the name of Alpha.",
    );
    expect(errorToasts.mock.calls[0]?.[1]).toEqual({
      description: "name not allowed",
    });
    expect(successToasts).not.toHaveBeenCalled();
    expect(secondNameField.value).toBe("Beta Draft");
    expect(api.accounts.get(ACCOUNT_ID)?.name).toBe("Alpha");

    await goBack();
    expect(window.location.pathname).toBe(`/billing/${ACCOUNT_ID}/settings`);
    await waitFor(() => expect(nameFieldValue()).toBe("Alpha"));
  });

  test("keeps Save disabled when returning to its account while the save is pending", async () => {
    const api = twoAccountApi();
    const held = deferrals.deferNextCall(api, "UpdateBillingAccount");
    renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
    const firstNameField = await nameField();
    await type(firstNameField, "Alpha Renamed");
    await click(
      within(firstNameField.closest("form")!).getByRole("button", {
        name: "Save Name",
      }),
    );
    await switchAccount("Beta");
    await nameField();

    await goBack();
    expect(window.location.pathname).toBe(`/billing/${ACCOUNT_ID}/settings`);
    const returnedField = await nameField();
    const returnedSave = within(returnedField.closest("form")!).getByRole(
      "button",
      { name: "Save Name" },
    ) as HTMLButtonElement;
    expect(returnedSave.disabled).toBe(true);

    await act(async () => held.release());
    await waitFor(() => expect(returnedSave.disabled).toBe(false));
    await waitFor(() => expect(nameFieldValue()).toBe("Alpha Renamed"));
  });
});
