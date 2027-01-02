// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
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
import { createQueryClient } from "./api.ts";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
} from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { HEAVY_LIST_WAIT_MS } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

function forcedColorsDeclarations(selector: string): string {
  const marker = "@media (forced-colors: active)";
  expect(css).toContain(marker);
  let declarations = "";
  for (
    let start = css.indexOf(marker);
    start !== -1;
    start = css.indexOf(marker, start + marker.length)
  ) {
    const open = css.indexOf("{", start);
    if (open === -1) break;
    let depth = 0;
    let end = css.length;
    for (let index = open; index < css.length; index += 1) {
      if (css[index] === "{") depth += 1;
      else if (css[index] === "}") {
        depth -= 1;
        if (depth === 0) {
          end = index;
          break;
        }
      }
    }
    const block = css.slice(open + 1, end);
    for (const match of block.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const selectors = match[1]!.split(",").map((value) => value.trim());
      if (selectors.includes(selector)) declarations += match[2]!;
    }
  }
  return declarations;
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
}

describe("billing account switcher", () => {
  test("loads all pages on demand so accounts beyond the first 200 can be selected", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 200);
    const [laterAccountId, laterAccount] = [...api.accounts.entries()].at(-1)!;
    expect(laterAccountId).not.toBe(ACCOUNT_ID);

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    // On-demand: opening the account page alone does not list accounts.
    expect(
      api.calls.filter((call) => call.method === "ListBillingAccounts"),
    ).toHaveLength(0);

    await click(
      screen.getByRole("button", { name: /, Switch billing account$/ }),
    );

    const laterItem = await screen.findByText(
      laterAccount.name,
      { selector: '[role="menuitem"]' },
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    expect(
      api.calls
        .filter((call) => call.method === "ListBillingAccounts")
        .map((call) => call.request.pageToken),
    ).toEqual(["", expect.stringMatching(/./)]);

    await click(laterItem);
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${laterAccountId}`),
    );
    expect(
      await screen.findByRole("heading", { name: laterAccount.name, level: 1 }),
    ).toBeTruthy();
  });

  test("tells same-named accounts apart and marks the current one", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 2);
    const [twinId, twin] = [...api.accounts.entries()].at(-2)!;
    const [uniqueId] = [...api.accounts.entries()].at(-1)!;
    // The same visible name in another Unicode spelling and spacing.
    api.accounts.get(ACCOUNT_ID)!.name = "Caf\u00e9 Labs";
    twin.name = "Cafe\u0301  Labs ";

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { level: 1 });
    const trigger = screen.getByRole("button", {
      name: /, Switch billing account$/,
    });
    const item = async (id: string) =>
      (
        await screen.findByText(`Account ID: ${id}`, {
          selector: '[role="menuitem"] *',
        })
      ).closest('[role="menuitem"]')!;

    await click(trigger);
    expect((await item(ACCOUNT_ID)).getAttribute("aria-current")).toBe("true");
    expect((await item(twinId)).getAttribute("aria-current")).toBeNull();
    // A name that no other account has needs no ID.
    expect(screen.queryByText(`Account ID: ${uniqueId}`)).toBeNull();

    await click(await item(twinId));
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${twinId}`),
    );
    await click(
      await screen.findByRole("button", { name: /, Switch billing account$/ }),
    );
    expect((await item(twinId)).getAttribute("aria-current")).toBe("true");
    expect((await item(ACCOUNT_ID)).getAttribute("aria-current")).toBeNull();

    await click(await item(ACCOUNT_ID));
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${ACCOUNT_ID}`),
    );
  });

  test("keeps the current account marker when keyboard focus moves to another account", async () => {
    expect(forcedColorsDeclarations(".account-switcher-current-dot")).toMatch(
      /background:\s*Highlight\s*;/,
    );

    const api = createFakeApi();
    addBillingAccounts(api, 1);

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
    await click(
      screen.getByRole("button", { name: /, Switch billing account$/ }),
    );

    const menu = await screen.findByRole("menu");
    const otherItem = await screen.findByRole("menuitem", {
      name: "Account 0001",
    });
    const currentItem = screen.getByRole("menuitem", {
      name: "Acme Robotics",
    });
    expect(screen.getAllByRole("menuitem").at(-1)).toBe(otherItem);

    const expectCurrentMarker = () => {
      expect(currentItem.getAttribute("aria-current")).toBe("true");
      expect(
        currentItem.querySelector(".account-switcher-current-dot"),
      ).toBeTruthy();
      expect(otherItem.getAttribute("aria-current")).toBeNull();
      expect(
        otherItem.querySelector(".account-switcher-current-dot"),
      ).toBeNull();
    };
    expectCurrentMarker();

    await act(async () => {
      fireEvent.keyDown(menu, { key: "End" });
    });
    expect(otherItem.hasAttribute("data-highlighted")).toBe(true);
    expect(currentItem.hasAttribute("data-highlighted")).toBe(false);
    expectCurrentMarker();
  });

  test("retries a failed account list read when reopened", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const secondAccount = [...api.accounts.values()].at(-1)!;
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("temporarily unavailable", Code.Unavailable),
    );

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    const trigger = screen.getByRole("button", {
      name: /, Switch billing account$/,
    });
    await click(trigger);
    await screen.findByText("Try again", { selector: '[role="menuitem"]' });

    // Close the menu and reopen it after connectivity recovers.
    await click(trigger);
    await click(trigger);

    expect(
      await screen.findByText(secondAccount.name, {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    expect(
      api.calls.filter((call) => call.method === "ListBillingAccounts"),
    ).toHaveLength(2);
  });

  test("offers an inline retry item when the account list read fails", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const secondAccount = [...api.accounts.values()].at(-1)!;
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("temporarily unavailable", Code.Unavailable),
    );

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    await click(
      screen.getByRole("button", { name: /, Switch billing account$/ }),
    );
    const retry = await screen.findByText("Try again", {
      selector: '[role="menuitem"]',
    });
    await click(retry);

    expect(
      await screen.findByText(secondAccount.name, {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    expect(
      api.calls.filter((call) => call.method === "ListBillingAccounts"),
    ).toHaveLength(2);
  });

  test("retries a failed continuation page when reopened", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 200);
    const laterAccount = [...api.accounts.values()].at(-1)!;
    api.failContinuation.set(
      "ListBillingAccounts",
      new ConnectError("page 2 unavailable", Code.Unavailable),
    );

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    const trigger = screen.getByRole("button", {
      name: /, Switch billing account$/,
    });
    await click(trigger);
    await screen.findByText(
      "Try again",
      { selector: '[role="menuitem"]' },
      { timeout: HEAVY_LIST_WAIT_MS },
    );

    // Close and reopen to resume the failed continuation page.
    await click(trigger);
    await click(trigger);

    expect(
      await screen.findByText(
        laterAccount.name,
        { selector: '[role="menuitem"]' },
        { timeout: HEAVY_LIST_WAIT_MS },
      ),
    ).toBeTruthy();
  });

  for (const cacheAgeMs of [0, 32_000]) {
    test(`keeps a cached failed continuation on first open and resumes it on reopen (${cacheAgeMs === 0 ? "fresh" : "aged"} list)`, async () => {
      rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
      const api = createFakeApi();
      addBillingAccounts(api, 200);
      api.failContinuation.set(
        "ListBillingAccounts",
        new ConnectError("page 2 unavailable", Code.Unavailable),
      );
      const reads = () =>
        api.calls
          .filter((call) => call.method === "ListBillingAccounts")
          .map((call) =>
            call.request.pageToken === "" ? "first" : "continuation",
          );

      renderApp("/billing", { api });
      await screen.findByText(
        /Some items did not load/,
        {},
        { timeout: HEAVY_LIST_WAIT_MS },
      );
      expect(reads()).toEqual(["first", "continuation"]);
      const link = document.querySelector<HTMLAnchorElement>(
        'ul[aria-label="Billing accounts"] a.list-link',
      );
      if (link === null) throw new Error("Missing billing account link");
      await click(link);
      await waitFor(() =>
        expect(window.location.pathname).toMatch(/^\/billing\//),
      );
      await settle();

      rs.setSystemTime(Date.now() + cacheAgeMs);
      const trigger = await screen.findByRole("button", {
        name: /, Switch billing account$/,
      });
      await click(trigger);
      expect(
        await screen.findByText("Try again", {
          selector: '[role="menuitem"]',
        }),
      ).toBeTruthy();
      expect(
        screen.getByText("Account 0001", { selector: '[role="menuitem"]' }),
      ).toBeTruthy();
      expect(
        screen.queryByText("Account 0200", { selector: '[role="menuitem"]' }),
      ).toBeNull();
      await settle();
      expect(reads()).toEqual(["first", "continuation"]);

      await click(trigger);
      api.failContinuation.delete("ListBillingAccounts");
      await click(trigger);
      expect(
        await screen.findByText(
          "Account 0200",
          { selector: '[role="menuitem"]' },
          { timeout: HEAVY_LIST_WAIT_MS },
        ),
      ).toBeTruthy();
      expect(reads()).toEqual(["first", "continuation", "continuation"]);
    });
  }

  test("retries a cached failed continuation page from the switcher action", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 200);
    api.failContinuation.set(
      "ListBillingAccounts",
      new ConnectError("page 2 unavailable", Code.Unavailable),
    );
    const reads = () =>
      api.calls
        .filter((call) => call.method === "ListBillingAccounts")
        .map((call) =>
          call.request.pageToken === "" ? "first" : "continuation",
        );

    renderApp("/billing", { api });
    await screen.findByText(
      /Some items did not load/,
      {},
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    const link = document.querySelector<HTMLAnchorElement>(
      'ul[aria-label="Billing accounts"] a.list-link',
    );
    if (link === null) throw new Error("Missing billing account link");
    await click(link);
    await waitFor(() =>
      expect(window.location.pathname).toMatch(/^\/billing\//),
    );
    await settle();

    const trigger = await screen.findByRole("button", {
      name: /, Switch billing account$/,
    });
    await click(trigger);
    const retry = await screen.findByText("Try again", {
      selector: '[role="menuitem"]',
    });
    await settle();
    expect(reads()).toEqual(["first", "continuation"]);

    api.failContinuation.delete("ListBillingAccounts");
    await click(retry);
    expect(
      await screen.findByText(
        "Account 0200",
        { selector: '[role="menuitem"]' },
        { timeout: HEAVY_LIST_WAIT_MS },
      ),
    ).toBeTruthy();
    expect(reads()).toEqual(["first", "continuation", "continuation"]);
  });

  test("keeps the loaded accounts and retries when an open switcher refresh fails", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const [alpha, beta] = [...api.accounts.values()];
    alpha!.name = "Alpha";
    beta!.name = "Beta";

    renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
    const nameField = await screen.findByRole("textbox", {
      name: "Billing account name",
    });
    const pending = deferNextCall(api, "UpdateBillingAccount");
    try {
      await act(async () => {
        fireEvent.input(nameField, { target: { value: "Renamed" } });
      });
      await click(
        within(nameField.closest("form")!).getByRole("button", {
          name: "Save Name",
        }),
      );
      expect(
        api.calls.filter((call) => call.method === "UpdateBillingAccount"),
      ).toHaveLength(1);

      // Open the switcher while the rename is still pending, so its first
      // list read returns the names from before the rename.
      await click(
        screen.getByRole("button", { name: /, Switch billing account$/ }),
      );
      const menuItem = (text: string) =>
        screen.queryByText(text, { selector: '[role="menuitem"]' });
      expect(
        await screen.findByText("Alpha", {
          selector: '[role="menuitem"]',
        }),
      ).toBeTruthy();
      expect(menuItem("Beta")).toBeTruthy();

      // The rename completes, its account read returns the new name, and
      // only the open switcher's list refresh fails.
      api.failNext.set(
        "ListBillingAccounts",
        new ConnectError("internal error", Code.Internal),
      );
      await act(async () => pending.release());
      await waitFor(() =>
        expect(
          api.calls.filter((call) => call.method === "ListBillingAccounts"),
        ).toHaveLength(2),
      );
      expect(
        await screen.findByRole("button", {
          name: /Renamed, Switch billing account$/,
        }),
      ).toBeTruthy();

      expect(
        await screen.findByText("Something went wrong. Try again.", {
          selector: '[role="menuitem"]',
        }),
      ).toBeTruthy();
      expect(menuItem("Try again")).toBeTruthy();
      expect(menuItem("Alpha")).toBeTruthy();
      expect(menuItem("Beta")).toBeTruthy();

      await click(menuItem("Try again")!);
      expect(
        await screen.findByText("Renamed", {
          selector: '[role="menuitem"]',
        }),
      ).toBeTruthy();
      expect(menuItem("Alpha")).toBeNull();
      expect(menuItem("Try again")).toBeNull();
      expect(menuItem("Something went wrong. Try again.")).toBeNull();
      expect(
        api.calls.filter((call) => call.method === "ListBillingAccounts"),
      ).toHaveLength(3);
    } finally {
      pending.release();
    }
  });

  test("reads the list again when reopened after 30 seconds", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    const reads = () =>
      api.calls.filter((call) => call.method === "ListBillingAccounts");

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    const trigger = screen.getByRole("button", {
      name: /, Switch billing account$/,
    });
    await click(trigger);
    const item = () =>
      screen.queryByText("Acme Robotics", { selector: '[role="menuitem"]' });
    await waitFor(() => expect(item()).toBeTruthy());
    expect(reads()).toHaveLength(1);
    api.accounts.get(ACCOUNT_ID)!.name = "Renamed QA Café";

    // A reopen within the freshness interval sends no request.
    await click(trigger);
    rs.setSystemTime(Date.now() + 29_000);
    await click(trigger);
    await settle();
    expect(reads()).toHaveLength(1);
    expect(item()).toBeTruthy();

    // A later reopen keeps the rows while it reads the current names.
    await click(trigger);
    rs.setSystemTime(Date.now() + 2_000);
    let release!: () => void;
    api.gates.set(
      "ListBillingAccounts",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    await click(trigger);
    await waitFor(() => expect(reads()).toHaveLength(2));
    expect(item()).toBeTruthy();
    await act(async () => release());
    expect(
      await screen.findByText("Renamed QA Café", {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
  });

  test("keeps the trigger and heading in step when the switcher refresh learns the current account's new name", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const current = api.accounts.get(ACCOUNT_ID)!;
    const other = [...api.accounts.values()].at(-1)!;
    current.name = "Alpha";
    other.name = "Beta";

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Alpha", level: 1 });
    const trigger = () =>
      screen.getByRole("button", { name: /, Switch billing account$/ });
    await click(trigger());
    expect(
      await screen.findByText("Alpha", { selector: '[role="menuitem"]' }),
    ).toBeTruthy();
    await click(trigger());

    current.name = "Alpha Renamed";
    other.name = "Beta Renamed";
    rs.setSystemTime(Date.now() + 32_000);
    await click(trigger());

    expect(
      await screen.findByText("Alpha Renamed", {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    expect(
      screen.getByText("Beta Renamed", { selector: '[role="menuitem"]' }),
    ).toBeTruthy();
    expect(trigger().textContent).toContain("Alpha Renamed");
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();

    await click(
      screen.getByText("Alpha Renamed", { selector: '[role="menuitem"]' }),
    );
    expect(window.location.pathname).toBe(ACCOUNT_PATH);
    expect(trigger().textContent).toContain("Alpha Renamed");
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();

    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();
    expect(trigger().textContent).toContain("Alpha Renamed");
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();
  });

  test("keeps a newer account name when a later switcher page loads and after navigation", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    addBillingAccounts(api, 200);
    const current = api.accounts.get(ACCOUNT_ID)!;
    current.name = "Alpha";
    api.failContinuation.set(
      "ListBillingAccounts",
      new ConnectError("page 2 failed", Code.Internal),
    );

    renderApp(ACCOUNT_PATH, { api, queryClient: createQueryClient() });
    await screen.findByRole("heading", { name: "Alpha", level: 1 });
    const trigger = () =>
      screen.getByRole("button", { name: /, Switch billing account$/ });
    await click(trigger());
    expect(
      await screen.findByText("Alpha", { selector: '[role="menuitem"]' }),
    ).toBeTruthy();
    await screen.findByText(
      "Try again",
      { selector: '[role="menuitem"]' },
      { timeout: HEAVY_LIST_WAIT_MS },
    );

    current.name = "Alpha Renamed";
    rs.setSystemTime(Date.now() + 32_000);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();
    await waitFor(() =>
      expect(trigger().textContent).toContain("Alpha Renamed"),
    );
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();

    rs.setSystemTime(Date.now() + 1_000);
    api.failContinuation.delete("ListBillingAccounts");
    await click(
      screen.getByText("Try again", { selector: '[role="menuitem"]' }),
    );
    expect(
      await screen.findByText(
        "Account 0200",
        { selector: '[role="menuitem"]' },
        { timeout: HEAVY_LIST_WAIT_MS },
      ),
    ).toBeTruthy();
    await settle();
    expect(trigger().textContent).toContain("Alpha Renamed");
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();

    // Remount the switcher while both the account and the list are fresh.
    const accountReads = () =>
      api.calls.filter(
        ({ method }) =>
          method === "GetBillingAccount" || method === "ListBillingAccounts",
      ).length;
    const readsBeforeNavigation = accountReads();
    await act(async () => {
      window.history.pushState(null, "", "/unknown");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(
      screen.queryByRole("button", { name: /Switch billing account/ }),
    ).toBeNull();
    await act(async () => {
      window.history.pushState(null, "", ACCOUNT_PATH);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await settle();
    expect(accountReads()).toBe(readsBeforeNavigation);
    expect(trigger().textContent).toContain("Alpha Renamed");
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();
  });

  test("advances switcher page freshness when an identical refresh confirms the name", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const current = api.accounts.get(ACCOUNT_ID)!;
    const other = [...api.accounts.values()].at(-1)!;
    current.name = "Alpha";
    other.name = "Other";

    const { queryClient } = renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Alpha", level: 1 });
    const trigger = () =>
      screen.getByRole("button", { name: /, Switch billing account$/ });
    await click(trigger());
    expect(
      await screen.findByText("Alpha", { selector: '[role="menuitem"]' }),
    ).toBeTruthy();
    await click(trigger());

    const list = queryClient.getQueryCache().find({
      queryKey: createConnectQueryKey({
        schema: BillingAccountService.method.listBillingAccounts,
        cardinality: undefined,
      }),
      exact: false,
    });
    const cachedData = list?.state.data;
    expect(cachedData).toBeDefined();
    current.name = "Beta";
    rs.setSystemTime(Date.now() + 1_000);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();
    await waitFor(() => expect(trigger().textContent).toContain("Beta"));
    expect(
      screen.getByRole("heading", { name: "Beta", level: 1 }),
    ).toBeTruthy();

    current.name = "Alpha";
    rs.setSystemTime(Date.now() + 32_000);
    await click(trigger());
    expect(
      await screen.findByText("Alpha", { selector: '[role="menuitem"]' }),
    ).toBeTruthy();
    await waitFor(() => expect(trigger().textContent).toContain("Alpha"));
    expect(list?.state.data).toBe(cachedData);
    expect(
      screen.getByRole("heading", { name: "Alpha", level: 1 }),
    ).toBeTruthy();
  });

  test("keeps a failed account refresh notice when the switcher updates the name", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const current = api.accounts.get(ACCOUNT_ID)!;
    const other = [...api.accounts.values()].at(-1)!;
    current.name = "Alpha";
    other.name = "Beta";

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Alpha", level: 1 });
    rs.setSystemTime(Date.now() + 1_000);
    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("internal error", Code.Internal),
    );
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();
    expect(
      await screen.findByText("Something went wrong. Try again."),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();

    current.name = "Alpha Renamed";
    other.name = "Beta Renamed";
    rs.setSystemTime(Date.now() + 32_000);
    await click(
      screen.getByRole("button", { name: /, Switch billing account$/ }),
    );
    expect(
      await screen.findByText("Alpha Renamed", {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    expect(
      screen.getByText("Beta Renamed", { selector: '[role="menuitem"]' }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: /Alpha Renamed, Switch billing account/,
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Alpha Renamed", level: 1 }),
    ).toBeTruthy();
    expect(screen.getByText("Something went wrong. Try again.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });

  test("offers sign-in when an open switcher refresh fails with Unauthenticated", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const secondAccount = [...api.accounts.values()].at(-1)!;

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
    const trigger = screen.getByRole("button", {
      name: /, Switch billing account$/,
    });
    await click(trigger);
    expect(
      await screen.findByText(secondAccount.name, {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    await click(trigger);

    rs.setSystemTime(Date.now() + 31_000);
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("token expired", Code.Unauthenticated),
    );
    await click(trigger);
    expect(
      await screen.findByText("Your session ended. Sign in again.", {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    expect(
      await screen.findByText("Sign in with Delino", {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
    expect(
      screen.queryByText("Try again", { selector: '[role="menuitem"]' }),
    ).toBeNull();
    expect(
      screen.getByText(secondAccount.name, {
        selector: '[role="menuitem"]',
      }),
    ).toBeTruthy();
  });

  test("offers sign-in when the switcher read fails with Unauthenticated", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "ListBillingAccounts",
      new ConnectError("token expired", Code.Unauthenticated),
    );

    const { signIns } = renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    await click(
      screen.getByRole("button", { name: /, Switch billing account$/ }),
    );
    const signInItem = await screen.findByText("Sign in with Delino", {
      selector: '[role="menuitem"]',
    });
    expect(
      screen.queryByText("Try again", { selector: '[role="menuitem"]' }),
    ).toBeNull();
    await click(signInItem);
    expect(signIns).toHaveLength(1);
  });
});
