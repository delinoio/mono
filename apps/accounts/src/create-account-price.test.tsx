// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";
import { DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS, formatUsd } from "./money.ts";

/**
 * The description of the create-account dialog names the monthly subscription
 * price. It is the default subscription price, formatted for the selected
 * language like every other amount in the app.
 */

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

/** Opens the create dialog of the billing list. */
async function openDialog(buttonName: string) {
  await click(await screen.findByRole("button", { name: buttonName }));
  await settle(60);
  return screen.getByRole("dialog");
}

test.each([
  {
    lang: "en",
    button: "Create billing account",
    intro: "You will be the owner",
  },
  { lang: "fr", button: "", intro: "Vous en devenez" },
  { lang: "es", button: "", intro: "Al crearla" },
])(
  "shows the default price formatted for $lang in the create-account dialog",
  async ({ lang, button, intro }) => {
    window.localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang, generation: 1 }),
    );
    const api = createFakeApi();
    api.accountPreferences.language = lang;
    await renderAppWithI18n("/billing", { api });
    const price = formatUsd(DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS, lang);
    // The button label is translated, so the first button of the empty-state
    // or header action is found by the dialog it opens.
    const trigger =
      button !== ""
        ? button
        : (await screen.findAllByRole("button")).find((b) =>
            /^(Créer|Crear)/u.test(b.textContent ?? ""),
          )?.textContent;
    expect(trigger).toBeTruthy();
    const dialog = await openDialog(trigger as string);
    expect(dialog.textContent).toContain(intro);
    expect(dialog.textContent).toContain(price);
    expect(dialog.textContent).not.toContain("{price}");
  },
);

test("a language switch with the dialog open updates the price", async () => {
  const api = createFakeApi();
  await renderAppWithI18n("/billing", { api });
  const dialog = await openDialog("Create billing account");
  expect(dialog.textContent).toContain("$10.00/month");
  await act(async () => {
    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
  });
  await click(await screen.findByRole("option", { name: "Français" }));
  await waitFor(() =>
    expect(screen.getByRole("dialog").textContent).toContain(
      formatUsd(DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS, "fr"),
    ),
  );
  expect(api.calls.some((c) => c.method === "CreateBillingAccount")).toBe(
    false,
  );
});
