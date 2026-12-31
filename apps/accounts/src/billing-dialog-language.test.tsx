// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import french from "../i18n/messages/fr.json";
import {
  ACCOUNT_ID,
  CreateResponseFault,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

/**
 * A language catalog that is still loading does not block the billing dialogs.
 * A message that a dialog shows in the old language must change with the rest
 * of the dialog when the catalog arrives, without another submission.
 */

// The catalog loads wait for this promise. The factory runs when `./i18n.ts`
// first imports `delino-i18n/react`.
const catalog = { gate: Promise.resolve() };
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang: string) => {
        await catalog.gate;
        return options.load(lang);
      },
    }),
}));

/** Lets the held catalog load finish. */
let releaseCatalog = () => {};

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  catalog.gate = new Promise<void>((resolve) => {
    releaseCatalog = resolve;
  });
});

afterEach(() => {
  releaseCatalog();
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

async function type(element: Element, value: string) {
  await act(async () => {
    fireEvent.change(element, { target: { value } });
  });
}

/** Selects French; the app stays in English until the catalog arrives. */
async function selectFrench() {
  await click(screen.getByRole("combobox", { name: "Language" }));
  await click(await screen.findByRole("option", { name: "Français" }));
}

/** Releases the catalog and waits until the open dialog shows `title`. */
async function loadFrench(title: string) {
  await act(async () => releaseCatalog());
  await waitFor(() =>
    expect(
      within(screen.getByRole("dialog")).getByRole("heading", { name: title }),
    ).toBeTruthy(),
  );
}

async function renderBilling(api: FakeApi = createFakeApi()) {
  await renderAppWithI18n("/billing", { api });
  await screen.findByRole("link", { name: /Acme Robotics/ });
  await selectFrench();
  await click(screen.getByRole("button", { name: "Create billing account" }));
  return api;
}

function calls(api: FakeApi, method: string) {
  return api.calls.filter((call) => call.method === method);
}

/** Asserts that the dialog shows only the French text of one message. */
function expectTranslated(
  english: string,
  translated: string,
  field: HTMLElement,
  invalid = true,
) {
  const dialog = screen.getByRole("dialog");
  expect(within(dialog).getByText(translated)).toBeTruthy();
  expect(within(dialog).queryByText(english)).toBeNull();
  expect(field.getAttribute("aria-invalid")).toBe(invalid ? "true" : null);
}

test("the Create billing account dialog translates a visible name error", async () => {
  const api = await renderBilling();
  const field = screen.getByRole("textbox", { name: "Name" });
  await type(field, "   ");
  await click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Create" }),
  );
  expect(screen.getByText("Enter a name.")).toBeTruthy();

  await loadFrench(french["createAccount.title"]);
  expectTranslated(
    "Enter a name.",
    french["validation.nameRequired"],
    screen.getByRole("textbox", { name: french["createAccount.name"] }),
  );
  expect(calls(api, "CreateBillingAccount")).toHaveLength(0);
});

test("the Create billing account dialog translates a visible unconfirmed notice", async () => {
  const api = await renderBilling();
  api.nextCreateResponseFault = CreateResponseFault.NoAccount;
  await type(screen.getByRole("textbox", { name: "Name" }), "Northwind");
  await click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Create" }),
  );
  const english = screen.getByText(/could not confirm/).textContent ?? "";

  await loadFrench(french["createAccount.title"]);
  expectTranslated(
    english,
    french["createAccount.unconfirmed"],
    screen.getByRole("textbox", { name: french["createAccount.name"] }),
    false,
  );
  expect(
    within(screen.getByRole("dialog")).getByRole("alert").textContent,
  ).toBe(french["createAccount.unconfirmed"]);
  expect(calls(api, "CreateBillingAccount")).toHaveLength(1);
});

test("the Invite member dialog translates a visible email error", async () => {
  const api = createFakeApi();
  await renderAppWithI18n(`/billing/${ACCOUNT_ID}/members`, { api });
  await screen.findByRole("list", { name: "Pending invitations" });
  await selectFrench();
  await click(screen.getByRole("button", { name: "Invite by email" }));
  await type(screen.getByRole("textbox", { name: "Email" }), "not-an-email");
  await click(screen.getByRole("button", { name: "Send invitation" }));
  const english = "Enter an email address like name@example.com.";
  expect(screen.getByText(english)).toBeTruthy();

  await loadFrench(french["invitations.invite"]);
  expectTranslated(
    english,
    french["validation.emailInvalid"],
    screen.getByRole("textbox", { name: french["invitations.dialog.email"] }),
  );
  expect(calls(api, "CreateInvitation")).toHaveLength(0);
});

test("the Top up dialog translates a visible amount error", async () => {
  const api = createFakeApi();
  await renderAppWithI18n(`/billing/${ACCOUNT_ID}`, { api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await settle(60);
  await selectFrench();
  await click(screen.getByRole("button", { name: "Top up" }));
  await type(
    screen.getByRole("textbox", { name: "Amount (credits)" }),
    "24990",
  );
  await click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Top up" }),
  );
  const english = "Enter at least 25,000.";
  expect(screen.getByText(english)).toBeTruthy();

  await loadFrench(french["topUp.title"]);
  expectTranslated(
    english,
    french["validation.amountMin"].replace("{amount}", "25,000"),
    screen.getByRole("textbox", { name: french["topUp.amount"] }),
  );
  expect(calls(api, "CreateTopUp")).toHaveLength(0);
});
