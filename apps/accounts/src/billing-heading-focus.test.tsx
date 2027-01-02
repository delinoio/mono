// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
  VIEWER,
} from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const ACCOUNT_NAME = "Acme Robotics";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Opens the account from the billing list with the keyboard focus on it. */
async function openAccount() {
  const link = await screen.findByRole("link", {
    name: new RegExp(ACCOUNT_NAME),
  });
  link.focus();
  await act(async () => {
    fireEvent.click(link);
  });
}

function accountHeading() {
  return screen.findByRole("heading", { name: ACCOUNT_NAME, level: 1 });
}

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

async function pressTab() {
  const active = document.activeElement;
  const stops = Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
  const next =
    stops.find(
      (element) =>
        active instanceof Node &&
        (active.compareDocumentPosition(element) &
          Node.DOCUMENT_POSITION_FOLLOWING) !==
          0,
    ) ??
    stops[0] ??
    document.body;
  await act(async () => {
    next.focus();
  });
  return next;
}

describe("billing account heading focus", () => {
  test("focuses the heading after a first load and with a cached account", async () => {
    const api = createFakeApi();
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp("/billing", { api });

    await openAccount();
    expect(screen.queryByRole("heading", { name: ACCOUNT_NAME })).toBeNull();
    expect(document.activeElement).toBe(document.body);
    await act(async () => read.release());
    const heading = await accountHeading();
    await waitFor(() => expect(document.activeElement).toBe(heading));

    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Billing accounts" }));
    });
    await openAccount();
    await waitFor(async () =>
      expect(document.activeElement).toBe(await accountHeading()),
    );
  });

  test("keeps the focus that the user moved while the account loaded", async () => {
    const api = createFakeApi();
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp("/billing", { api });

    await openAccount();
    const home = screen.getByRole("link", { name: "Delino Accounts" });
    home.focus();
    home.blur();
    await act(async () => read.release());
    await accountHeading();
    await settle();
    expect(document.activeElement).toBe(document.body);
  });

  test("does not move the focus on a direct page load", async () => {
    renderApp(ACCOUNT_PATH, { api: createFakeApi() });
    await accountHeading();
    await settle();
    expect(document.activeElement).toBe(document.body);
  });

  test("keeps the focus off the heading when a viewer's Invoices deep link falls back to Overview", async () => {
    const api = createFakeApi();
    api.userId = VIEWER;
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp(`${ACCOUNT_PATH}/invoices`, { api });
    expect(document.activeElement).toBe(document.body);

    await act(async () => read.release());
    await accountHeading();
    await waitFor(() => expect(window.location.pathname).toBe(ACCOUNT_PATH));
    await settle();
    expect(document.activeElement).toBe(document.body);
  });

  test("keeps focus on the language trigger during a viewer's Invoices fallback", async () => {
    const api = createFakeApi();
    api.userId = VIEWER;
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp(`${ACCOUNT_PATH}/invoices`, { api });
    const language = screen.getByRole("combobox", { name: "Language" });
    language.focus();
    expect(document.activeElement).toBe(language);

    await act(async () => read.release());
    await accountHeading();
    await waitFor(() => expect(window.location.pathname).toBe(ACCOUNT_PATH));
    await settle();
    expect(document.activeElement).toBe(language);
  });

  test("keeps an owner's empty Invoices deep link on Invoices without moving focus", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.invoices = [];
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp(`${ACCOUNT_PATH}/invoices`, { api });

    await act(async () => read.release());
    expect(
      await screen.findByRole("heading", { name: "Invoices", level: 1 }),
    ).toBeTruthy();
    expect(await screen.findByText("No invoices yet")).toBeTruthy();
    await settle();
    expect(window.location.pathname).toBe(`${ACCOUNT_PATH}/invoices`);
    expect(document.activeElement).toBe(document.body);
  });

  test("keeps the open language menu and its keyboard focus when Invoices loads", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.invoices = [];
    const read = deferNextCall(api, "GetBillingAccount");
    const invoicesPath = `${ACCOUNT_PATH}/invoices`;
    renderApp(invoicesPath, { api });

    const language = screen.getByRole("combobox", { name: "Language" });
    let focusedOption: Element;
    try {
      await waitFor(() =>
        expect(api.calls.map(({ method }) => method)).toContain(
          "GetBillingAccount",
        ),
      );
      expect(screen.queryByRole("heading", { name: "Invoices" })).toBeNull();
      await act(async () => {
        language.focus();
        fireEvent.keyDown(language, { key: "ArrowDown" });
      });
      expect(language.getAttribute("aria-expanded")).toBe("true");
      const options = await screen.findAllByRole("option");
      expect(options).toHaveLength(8);
      focusedOption = await waitFor(() => {
        expect(options).toContain(document.activeElement);
        return document.activeElement!;
      });
    } finally {
      await act(async () => read.release());
    }

    await screen.findByRole("heading", { name: "Invoices", level: 1 });
    await screen.findByText("No invoices yet");
    expect(window.location.pathname).toBe(invoicesPath);

    const loadedLanguage = screen.getByRole("combobox", { name: "Language" });
    expect(loadedLanguage.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getAllByRole("option")).toHaveLength(8);
    expect(document.activeElement).toBe(focusedOption);

    await act(async () => fireEvent.keyDown(focusedOption, { key: "Escape" }));
    await waitFor(() => expect(document.activeElement).toBe(loadedLanguage));
    expect(loadedLanguage.getAttribute("aria-expanded")).toBe("false");
    await act(async () =>
      fireEvent.keyDown(loadedLanguage, { key: "ArrowDown" }),
    );
    expect(await screen.findAllByRole("option")).toHaveLength(8);
  });

  test("focuses the new heading after switching to an uncached account", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const next = [...api.accounts.values()].at(-1)!;
    renderApp(ACCOUNT_PATH, { api });
    await accountHeading();

    const read = deferNextCall(api, "GetBillingAccount");
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: /, Switch billing account$/ }),
      );
    });
    const item = await screen.findByText(next.name, {
      selector: '[role="menuitem"]',
    });
    await act(async () => {
      fireEvent.click(item);
    });
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${next.id}`),
    );
    expect(
      screen.queryByRole("heading", { name: next.name, level: 1 }),
    ).toBeNull();
    await act(async () => read.release());
    const heading = await screen.findByRole("heading", {
      name: next.name,
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(heading));

    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: /, Switch billing account$/ }),
      );
    });
    const previous = await screen.findByText(ACCOUNT_NAME, {
      selector: '[role="menuitem"]',
    });
    await act(async () => {
      fireEvent.click(previous);
    });
    const previousHeading = await screen.findByRole("heading", {
      name: ACCOUNT_NAME,
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(previousHeading));
  });

  test("moves focus to the loaded heading when a successful retry replaces the focused Try again action", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 39);
    const last = [...api.accounts.values()].at(-1)!;
    last.balance = 0n;
    last.grants = [];
    last.ledger = [];
    last.linked = [];
    last.invoices = [];
    last.usage = [];
    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("invalid account request", Code.InvalidArgument),
    );
    renderApp("/billing", { api });

    const link = await screen.findByRole("link", {
      name: new RegExp(last.name),
    });
    link.focus();
    await act(async () => {
      fireEvent.click(link);
    });
    const retry = await screen.findByRole<HTMLButtonElement>("button", {
      name: "Try again",
    });
    const recoveryHeading = screen.getByRole("heading", {
      name: last.name,
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(recoveryHeading));
    await act(async () => retry.focus());
    expect(document.activeElement).toBe(retry);

    // A browser activates a focused button with Enter by dispatching click.
    await act(async () => {
      fireEvent.keyDown(retry, { key: "Enter" });
      fireEvent.click(retry);
    });
    // Both views name the account. Only the loaded Overview shows Balance.
    await screen.findByRole("region", { name: "Balance" });
    const heading = screen.getByRole("heading", {
      name: last.name,
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(heading));

    const next = await pressTab();
    expect(screen.getByRole("main").contains(next)).toBe(true);
  });

  test("keeps focus on another control while a recovery retry succeeds", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 39);
    const last = [...api.accounts.values()].at(-1)!;
    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("invalid account request", Code.InvalidArgument),
    );
    renderApp("/billing", { api });

    const link = await screen.findByRole("link", {
      name: new RegExp(last.name),
    });
    link.focus();
    await act(async () => {
      fireEvent.click(link);
    });
    const retry = await screen.findByRole<HTMLButtonElement>("button", {
      name: "Try again",
    });
    const held = deferNextCall(api, "GetBillingAccount");
    await act(async () => retry.focus());
    await act(async () => {
      fireEvent.keyDown(retry, { key: "Enter" });
      fireEvent.click(retry);
    });
    const language = screen.getByRole("combobox", { name: "Language" });
    await act(async () => language.focus());
    try {
      await act(async () => held.release());
    } finally {
      held.release();
    }
    await screen.findByRole("region", { name: "Balance" });
    expect(
      screen.getByRole("heading", { name: last.name, level: 1 }),
    ).toBeTruthy();
    await settle();
    expect(document.activeElement).toBe(language);
  });
});
