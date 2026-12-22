// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * A page of a list can have no rows and still return a continuation token. The
 * list then has not ended: it reads on, shows the progress and the failure of
 * that read, and keeps its empty state for a list that ended with an empty
 * token.
 */

const NEXT_TOKEN = "after-empty-page";
const UNAVAILABLE =
  "Delino Accounts is not available right now. Try again in a moment.";
const TRY_AGAIN = "Try again";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
}

/**
 * Makes `method` answer the first page without rows. `token` is the
 * continuation of that page: the next request returns the rows that the fake
 * has, and an empty token ends the list at the empty page.
 */
function serveEmptyFirstPage(method: string, token: string = NEXT_TOKEN) {
  const api = createFakeApi();
  api.userId = OWNER;
  const inner = api.transport;
  const followed = {
    tokens: [] as string[],
    /** Holds the next request for the followed page until it resolves. */
    hold: undefined as Promise<void> | undefined,
    /** Fails the next request for the followed page once. */
    failure: undefined as ConnectError | undefined,
  };
  const unary: Transport["unary"] = async (
    descriptor,
    signal,
    timeoutMs,
    header,
    input,
    contextValues,
  ) => {
    const send = (message: typeof input) =>
      inner.unary(
        descriptor,
        signal,
        timeoutMs,
        header,
        message,
        contextValues,
      );
    if (descriptor.name !== method) return send(input);
    const { pageToken } = input as { pageToken: string };
    followed.tokens.push(pageToken);
    if (pageToken === "") {
      const response = await send(input);
      return {
        ...response,
        message: create(descriptor.output, {
          nextPageToken: token,
        } as never),
      };
    }
    await followed.hold;
    const failure = followed.failure;
    followed.failure = undefined;
    if (failure !== undefined) throw failure;
    // The fake reads its own tokens only, so the followed page is its first.
    return send({
      ...(input as object),
      pageToken: "",
    } as unknown as typeof input);
  };
  api.transport = { unary, stream: inner.stream.bind(inner) };
  return { api, followed };
}

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

/** The lists that read all of their pages without a user action. */
const automaticLists = [
  {
    name: "billing accounts",
    method: "ListBillingAccounts",
    path: "/billing",
    empty: "No billing accounts yet",
    list: "Billing accounts",
  },
  {
    name: "home preview",
    method: "ListBillingAccounts",
    path: "/",
    empty: "No billing accounts yet",
    list: "Your billing accounts",
  },
  {
    name: "organizations",
    method: "ListLinkedOrganizations",
    path: `/billing/${ACCOUNT_ID}/organizations`,
    empty: "No linked organizations",
    list: "Linked organizations",
  },
  {
    name: "invitations",
    method: "ListInvitations",
    path: `/billing/${ACCOUNT_ID}/members`,
    empty: "No pending invitations",
    list: "Pending invitations",
  },
];

describe.each(automaticLists)(
  "the $name list after an empty first page",
  ({ method, path, empty, list }) => {
    test("shows the progress, the failure and the retry of the next page", async () => {
      const { api, followed } = serveEmptyFirstPage(method);
      const hold = deferred();
      followed.hold = hold.promise;
      followed.failure = new ConnectError("down", Code.Unavailable);
      renderApp(path, { api });

      await screen.findByText("Loading more");
      expect(screen.queryByText(empty)).toBeNull();
      expect(screen.queryByRole("list", { name: list })).toBeNull();

      await act(async () => hold.resolve());
      const notice = (
        await screen.findByText(/Some items did not load/)
      ).closest('[role="alert"]') as HTMLElement;
      expect(screen.queryByText(empty)).toBeNull();

      followed.hold = undefined;
      await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
      const rows = await screen.findByRole("list", { name: list });
      expect(within(rows).getAllByRole("listitem").length).toBeGreaterThan(0);
      expect(screen.queryByText(/Some items did not load/)).toBeNull();
      expect(followed.tokens).toEqual(["", NEXT_TOKEN, NEXT_TOKEN]);
    });

    test("shows the empty state when the empty page ends the list", async () => {
      const { api, followed } = serveEmptyFirstPage(method, "");
      renderApp(path, { api });
      expect(await screen.findByText(empty)).toBeTruthy();
      expect(followed.tokens).toEqual([""]);
    });
  },
);

/** The lists that read on with a button. */
const manualLists = [
  {
    name: "invoices",
    method: "ListInvoices",
    path: `/billing/${ACCOUNT_ID}/invoices`,
    empty: "No invoices yet",
    more: "Show older invoices",
    row: () => screen.queryByRole("list", { name: "Invoices" }),
  },
  {
    name: "ledger",
    method: "ListLedgerEntries",
    path: `/billing/${ACCOUNT_ID}/usage`,
    empty: "No ledger entries yet",
    more: "Show older entries",
    row: () => screen.queryByRole("list", { name: "Ledger entries" }),
  },
  {
    name: "usage summary",
    method: "ListUsageSummary",
    path: `/billing/${ACCOUNT_ID}/usage`,
    empty: "No usage in this month",
    more: "Show more usage",
    row: () => document.querySelector("table tbody tr"),
  },
];

describe.each(manualLists)(
  "the $name list after an empty first page",
  ({ method, path, empty, more, row }) => {
    test("offers the button, keeps it through a failure and reaches the rows", async () => {
      const { api, followed } = serveEmptyFirstPage(method);
      followed.failure = new ConnectError("down", Code.Unavailable);
      renderApp(path, { api });

      const button = await screen.findByRole("button", { name: more });
      await settle();
      expect(screen.queryByText(empty)).toBeNull();
      expect(row()).toBeNull();
      // The button reads on only when the user presses it.
      expect(followed.tokens).toEqual([""]);

      await click(button);
      await screen.findByText(UNAVAILABLE);
      expect(screen.queryByText(empty)).toBeNull();
      await click(screen.getByRole("button", { name: more }));

      await waitFor(() => expect(row()).not.toBeNull());
      expect(screen.queryByRole("button", { name: more })).toBeNull();
      expect(followed.tokens).toEqual(["", NEXT_TOKEN, NEXT_TOKEN]);
    });

    test("shows the empty state when the empty page ends the list", async () => {
      const { api } = serveEmptyFirstPage(method, "");
      renderApp(path, { api });
      expect(await screen.findByText(empty)).toBeTruthy();
      expect(screen.queryByRole("button", { name: more })).toBeNull();
    });
  },
);
