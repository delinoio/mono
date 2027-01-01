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
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { LedgerEntryKind } from "@delino/accounts-protos/v1/credit_pb";
import { TOP_UP_CREDIT_POLL_MS } from "./pages/billing/overview.tsx";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
/** Enough fake time for the loading skeleton delay and the first reads. */
const SETTLE_MS = 100;
const PAID = 10_000_000n;
const NEW_GRANT_ID = "0193a1b2-0000-7000-8000-0000000000g9";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

/** Runs the fake clock forward inside `act`, flushing pending requests. */
async function advance(ms: number) {
  await act(async () => {
    await rs.advanceTimersByTimeAsync(ms);
    await new Promise((resolve) => rs.getRealTimers().setTimeout(resolve, 20));
  });
}

type Api = ReturnType<typeof createFakeApi>;

/** Renders the overview of an active subscription under fake timers. */
async function renderOverview() {
  const api = createFakeApi();
  api.userId = OWNER;
  rs.useFakeTimers({
    toFake: [
      "setTimeout",
      "clearTimeout",
      "setInterval",
      "clearInterval",
      "Date",
    ],
  });
  renderApp(ACCOUNT_PATH, { api });
  await advance(SETTLE_MS);
  await advance(SETTLE_MS);
  return api;
}

const count = (api: Api, method: string) =>
  api.calls.filter((call) => call.method === method).length;

const balanceNow = () =>
  screen.getByRole("region", { name: "Balance" }).querySelector(".balance")
    ?.textContent;

const grantTexts = () =>
  [...screen.getByRole("list", { name: "Credit grants" }).children].map(
    (item) => item.textContent ?? "",
  );

/** The verified webhook posts the credit and its grant on the server. */
function postCredit(api: Api, accountId = ACCOUNT_ID) {
  const account = api.accounts.get(accountId)!;
  account.balance += PAID;
  account.grants = [
    ...account.grants,
    {
      ...account.grants[1]!,
      creditGrantId: NEW_GRANT_ID,
      source: LedgerEntryKind.MANUAL_TOP_UP,
      originalUsdMicros: PAID,
      remainingUsdMicros: PAID,
      paddleTransactionId: "txn_top2",
    },
  ];
}

async function openTopUp() {
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Top up" }));
  });
  await advance(SETTLE_MS);
  return screen.getByRole("dialog");
}

async function submit(dialog: HTMLElement, name = "Top up") {
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name }));
  });
  await advance(SETTLE_MS);
}

/** Hides the document like a background tab and reports it to React Query. */
async function setVisibility(state: "hidden" | "visible") {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => state,
  });
  await act(async () => {
    document.dispatchEvent(new Event("visibilitychange"));
  });
}

afterEach(() => {
  Reflect.deleteProperty(document, "visibilityState");
});

describe("balance refresh after an accepted manual top-up", () => {
  test("a late credit appears without navigation, reload or focus change", async () => {
    const api = await renderOverview();
    expect(balanceNow()).toBe("12,345.678 credits");
    expect(grantTexts()).toHaveLength(2);

    const dialog = await openTopUp();
    await submit(dialog);
    // The immediate acceptance refresh still returns the old balance.
    expect(count(api, "CreateTopUp")).toBe(1);
    expect(balanceNow()).toBe("12,345.678 credits");

    // The webhook posts the credit between two interval reads.
    postCredit(api);
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(grantTexts()).toHaveLength(3);
    // The interval reads only, and only the paying account.
    expect(api.calls.map((call) => call.method)).toEqual(["GetBalance"]);
    expect(api.calls[0]!.request.billingAccountId).toBe(ACCOUNT_ID);
  });

  test("the balance is read every 10 seconds with reads only and one charge", async () => {
    const api = await renderOverview();
    const dialog = await openTopUp();
    await submit(dialog);
    api.calls.length = 0;
    for (let tick = 1; tick <= 4; tick++) {
      await advance(TOP_UP_CREDIT_POLL_MS);
      expect(count(api, "GetBalance")).toBe(tick);
    }
    expect(api.calls.every((call) => call.method === "GetBalance")).toBe(true);
    expect(count(api, "CreateTopUp")).toBe(0);
    // It has no fixed end.
    await advance(60 * 60 * 1000);
    expect(count(api, "GetBalance")).toBeGreaterThan(4);
  });

  test("a retry that is accepted starts the interval through the same charge path", async () => {
    const api = await renderOverview();
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("Paddle is unavailable", Code.Unavailable),
    );
    const dialog = await openTopUp();
    await submit(dialog);
    expect(within(dialog).getByRole("alert")).toBeTruthy();
    // The unresolved attempt starts no interval.
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 3);
    expect(api.calls).toEqual([]);

    await submit(dialog, "Retry top-up");
    expect(count(api, "CreateTopUp")).toBe(1);
    const keys = api.calls
      .filter((call) => call.method === "CreateTopUp")
      .map((call) => call.request.idempotencyKey);
    expect(keys).toHaveLength(1);
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 2);
    expect(count(api, "GetBalance")).toBe(2);
    expect(count(api, "CreateTopUp")).toBe(0);
  });

  test("a rejected top-up starts no interval", async () => {
    const api = await renderOverview();
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("No payment method", Code.FailedPrecondition),
    );
    const dialog = await openTopUp();
    await submit(dialog);
    expect(within(dialog).getByRole("alert")).toBeTruthy();
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 3);
    expect(api.calls).toEqual([]);
  });

  test("no interval runs before a top-up is accepted", async () => {
    const api = await renderOverview();
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 3);
    expect(api.calls).toEqual([]);
  });

  test("the interval pauses in a background tab and resumes in the foreground", async () => {
    const api = await renderOverview();
    const dialog = await openTopUp();
    await submit(dialog);
    await setVisibility("hidden");
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 3);
    expect(count(api, "GetBalance")).toBe(0);

    postCredit(api);
    await setVisibility("visible");
    await advance(TOP_UP_CREDIT_POLL_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
  });

  test("unmounting ends the interval", async () => {
    const api = await renderOverview();
    const dialog = await openTopUp();
    await submit(dialog);
    cleanup();
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("a switch to another account ends the interval and never reaches that account", async () => {
    const api = await renderOverview();
    addBillingAccounts(api, 1);
    const secondId = [...api.accounts.keys()].find((id) => id !== ACCOUNT_ID)!;
    const dialog = await openTopUp();
    await submit(dialog);

    await act(async () => {
      window.history.pushState(null, "", `/billing/${secondId}`);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 5);
    expect(api.calls).toEqual([]);

    // Coming back to the first account does not resume the interval.
    await act(async () => {
      window.history.pushState(null, "", ACCOUNT_PATH);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 5);
    expect(api.calls.filter((call) => call.method === "GetBalance")).toEqual(
      [],
    );
  });

  test("switching billing sections does not restart the interval for an accepted top-up", async () => {
    const api = await renderOverview();
    const dialog = await openTopUp();
    await submit(dialog);
    const nav = screen.getByRole("navigation", {
      name: "Billing account sections",
    });

    await act(async () => {
      fireEvent.click(within(nav).getByRole("link", { name: "Settings" }));
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByRole("region", { name: "Balance" })).toBeNull();
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 3);
    expect(api.calls.filter((call) => call.method === "GetBalance")).toEqual(
      [],
    );

    await act(async () => {
      fireEvent.click(within(nav).getByRole("link", { name: "Overview" }));
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(screen.getByRole("region", { name: "Balance" })).toBeTruthy();
    api.calls.length = 0;
    await advance(TOP_UP_CREDIT_POLL_MS * 3);
    expect(api.calls.filter((call) => call.method === "GetBalance")).toEqual(
      [],
    );
  });
});
