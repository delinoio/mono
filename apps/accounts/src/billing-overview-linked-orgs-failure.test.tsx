// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { BillingUsageService } from "@delino/accounts-protos/v1/usage_pb";
import { invalidateServices } from "./api.ts";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * The linked organization preview of the billing account Overview when
 * `ListLinkedOrganizations` fails.
 */

const PATH = `/billing/${ACCOUNT_ID}`;
const METHOD = "ListLinkedOrganizations";
const TITLE = "Linked organizations";
const TRY_AGAIN = /Try again/;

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

const down = () => new ConnectError("down", Code.Unavailable);

/** The preview section, which is labelled by its heading. */
const section = () => screen.queryByRole("region", { name: TITLE });

const rows = () =>
  within(section()!)
    .queryAllByRole("listitem")
    .map((item) => item.textContent);

function calls(api: ReturnType<typeof createFakeApi>) {
  return api.calls.filter((call) => call.method === METHOD).length;
}

/** Holds every later `ListLinkedOrganizations` request until `release`. */
function holdPreviewReads(api: ReturnType<typeof createFakeApi>) {
  const inner = api.transport;
  let release!: () => void;
  let held: Promise<void> | undefined;
  const unary: Transport["unary"] = async (descriptor, ...rest) => {
    if (descriptor.name === METHOD) await held;
    return inner.unary(descriptor, ...rest);
  };
  api.transport = { unary, stream: inner.stream.bind(inner) };
  return {
    hold() {
      held = new Promise<void>((done) => {
        release = done;
      });
    },
    release: () => act(async () => release()),
  };
}

describe("the linked organization preview of the Overview", () => {
  test("a failed first read shows the notice, and the retry shows the organizations", async () => {
    const api = createFakeApi();
    const reads = holdPreviewReads(api);
    api.failNext.set(METHOD, down());
    renderApp(PATH, { api });

    await waitFor(() => expect(section()).toBeTruthy());
    const notice = await within(section()!).findByRole("alert");
    expect(within(section()!).queryByRole("list")).toBeNull();

    // The retry keeps the section while the request is in flight.
    reads.hold();
    await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
    await within(section()!).findByRole("status", {
      name: "Loading linked organizations",
    });
    expect(within(section()!).queryByRole("alert")).toBeNull();

    await reads.release();
    await within(section()!).findByRole("list");
    expect(rows().length).toBeGreaterThan(0);
    expect(within(section()!).queryByRole("alert")).toBeNull();
    expect(calls(api)).toBe(2);
  });

  test("a failed refetch keeps the organizations below a retryable notice", async () => {
    const api = createFakeApi();
    const { queryClient } = renderApp(PATH, { api });
    await waitFor(() => expect(section()).toBeTruthy());
    const before = rows();
    expect(before.length).toBeGreaterThan(0);

    api.failNext.set(METHOD, down());
    await act(async () => {
      await invalidateServices(queryClient, BillingUsageService);
    });
    const notice = await within(section()!).findByRole("alert");
    expect(rows()).toEqual(before);
    expect(
      notice.compareDocumentPosition(within(section()!).getByRole("list")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
    await waitFor(() =>
      expect(within(section()!).queryByRole("alert")).toBeNull(),
    );
    expect(rows()).toEqual(before);
    expect(calls(api)).toBe(3);
  });

  test("an empty list shows no section, also after a failed refetch", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.linked = [];
    const { queryClient } = renderApp(PATH, { api });
    await screen.findByRole("heading", { name: "Balance" });
    await settle(100);
    expect(calls(api)).toBe(1);
    expect(section()).toBeNull();

    api.failNext.set(METHOD, down());
    await act(async () => {
      await invalidateServices(queryClient, BillingUsageService);
    });
    await settle(100);
    expect(calls(api)).toBe(2);
    expect(section()).toBeNull();
  });
});
