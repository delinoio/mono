// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  AccountAppearance,
  AccountService,
} from "@delino/accounts-protos/v1/account_pb";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { accountPreferencesQueryOptions } from "./api.ts";
import { createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import { deferNextReply } from "./testing/form-submit-deferral.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  window.localStorage.clear();
  window.sessionStorage.clear();
  document.documentElement.lang = "en";
  delete document.documentElement.dataset.theme;
});

function preferencesApi(): FakeApi {
  const api = createFakeApi();
  api.accountPreferences = {
    ...api.accountPreferences,
    language: "en",
    timeZone: "UTC",
    appearance: AccountAppearance.LIGHT,
    billingAndAccountNoticesEnabled: true,
    productUpdatesEnabled: false,
  };
  return api;
}

const updates = (api: FakeApi) =>
  api.calls.filter(({ method }) => method === "UpdatePreferences");

test("Preferences keeps newer confirmed flags and theme over a late save response", async () => {
  const api = preferencesApi();
  const { queryClient } = await renderAppWithI18n("/account/preferences", {
    api,
  });
  const reply = deferNextReply<{ preferences: FakeApi["accountPreferences"] }>(
    api,
    "UpdatePreferences",
  );
  try {
    fireEvent.click(await screen.findByRole("radio", { name: "Dark" }));
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await reply.captured;
    expect(updates(api)).toHaveLength(1);

    // Leave and return while the dark save's response is still in flight.
    fireEvent.click(screen.getByRole("link", { name: "Danger zone" }));
    await screen.findByRole("heading", { name: "Danger zone", level: 1 });
    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    await screen.findByRole("heading", { name: "Preferences", level: 1 });

    // Another tab saves System appearance with product updates on, and this
    // visit's read confirms that newer record while the older reply is held.
    await createClient(AccountService, api.transport).updatePreferences({
      language: "en",
      timeZone: "UTC",
      appearance: AccountAppearance.SYSTEM,
      billingAndAccountNoticesEnabled: true,
      productUpdatesEnabled: true,
    });
    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: accountPreferencesQueryOptions(api.transport).queryKey,
      });
    });
    await waitFor(() => {
      expect(
        screen
          .getByRole("radio", { name: "System" })
          .getAttribute("aria-checked"),
      ).toBe("true");
      expect(
        screen
          .getByRole("switch", { name: "Product updates" })
          .getAttribute("aria-checked"),
      ).toBe("true");
    });
    expect(document.documentElement.dataset.theme).toBeUndefined();

    api.failNext.set(
      "GetPreferences",
      new ConnectError("read failed", Code.Internal),
    );
    await act(async () => reply.release());
    await settle();
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save preferences",
    });
    await waitFor(() => expect(save.disabled).toBe(false));

    expect(
      screen
        .getByRole("radio", { name: "System" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      screen
        .getByRole("switch", { name: "Product updates" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(window.localStorage.getItem("delino.appearance")).toBeNull();

    // Editing only billing notices keeps the newer appearance and product
    // updates in the next update request.
    fireEvent.click(
      screen.getByRole("switch", { name: "Billing and account notices" }),
    );
    fireEvent.click(save);
    await waitFor(() => expect(updates(api)).toHaveLength(3));
    expect(updates(api)[2]?.request).toMatchObject({
      language: "en",
      timeZone: "UTC",
      appearance: AccountAppearance.SYSTEM,
      billingAndAccountNoticesEnabled: false,
      productUpdatesEnabled: true,
    });
    await settle();
  } finally {
    reply.release();
  }
});
