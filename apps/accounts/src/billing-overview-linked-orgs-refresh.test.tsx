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
import { BillingUsageService } from "@delino/accounts-protos/v1/usage_pb";
import { invalidateServices } from "./api.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  OWNER,
  type FakeApi,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * A refresh of a populated linked organization preview on the billing account
 * Overview when the new first page is empty and has a continuation token. The
 * loaded preview stays visible until the replacement chain has a result.
 */

const PATH = `/billing/${ACCOUNT_ID}`;
const METHOD = "ListLinkedOrganizations";
const TITLE = "Linked organizations";
const NEXT_TOKEN = "after-empty-page";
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

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

type Refresh = {
  hold?: Promise<void>;
  failure?: ConnectError;
  emptyContinuation?: boolean;
};

/**
 * Lets the test replace subsequent `ListLinkedOrganizations` reads with an
 * empty first page and a continuation request whose result the refresh
 * descriptor controls.
 */
function controlledRefresh() {
  const api = createFakeApi();
  api.userId = OWNER;
  const inner = api.transport;
  const requests: { pageSize: number; pageToken: string }[] = [];
  let refresh: Refresh | undefined;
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
    if (descriptor.name !== METHOD) return send(input);
    const { pageSize, pageToken } = input as {
      pageSize: number;
      pageToken: string;
    };
    requests.push({ pageSize, pageToken });
    const active = refresh;
    if (active === undefined) return send(input);
    if (pageToken === "") {
      const response = await send(input);
      return {
        ...response,
        message: create(descriptor.output, {
          linkedOrganizations: [],
          nextPageToken: NEXT_TOKEN,
        } as never),
      };
    }
    await active.hold;
    const failure = active.failure;
    active.failure = undefined;
    if (failure !== undefined) throw failure;
    if (active.emptyContinuation) {
      const response = await send({
        ...(input as object),
        pageToken: "",
      } as unknown as typeof input);
      return {
        ...response,
        message: create(descriptor.output, {
          linkedOrganizations: [],
          nextPageToken: "",
        } as never),
      };
    }
    // The fake reads its own tokens only, so the followed page is its first.
    return send({
      ...(input as object),
      pageToken: "",
    } as unknown as typeof input);
  };
  api.transport = { unary, stream: inner.stream.bind(inner) };
  return {
    api,
    requests,
    setRefresh(next: Refresh | undefined) {
      refresh = next;
    },
  };
}

function replaceLinkedOrganization(api: FakeApi) {
  const account = api.accounts.get(ACCOUNT_ID)!;
  const organization = account.linked[0]!;
  account.linked = [
    {
      ...organization,
      organizationId: "org-2",
      organizationName: "Replacement sandboxes",
      status:
        organization.status === undefined
          ? undefined
          : { ...organization.status, organizationId: "org-2" },
    },
  ];
}

describe("the linked organization preview during a refresh", () => {
  test("keeps the loaded preview while the replacement continuation loads", async () => {
    const { api, requests, setRefresh } = controlledRefresh();
    const { queryClient } = renderApp(PATH, { api });
    const preview = await screen.findByRole("region", { name: TITLE });
    expect(await within(preview).findByText("Acme sandboxes")).toBeTruthy();

    replaceLinkedOrganization(api);
    const hold = deferred();
    setRefresh({ hold: hold.promise });
    await act(async () => {
      void invalidateServices(queryClient, BillingUsageService);
    });
    await waitFor(() =>
      expect(requests.map((request) => request.pageToken)).toEqual([
        "",
        "",
        NEXT_TOKEN,
      ]),
    );

    const retained = within(preview).getByRole("list", { name: TITLE });
    expect(within(retained).getByText("Acme sandboxes")).toBeTruthy();
    expect(within(retained).queryByText("Replacement sandboxes")).toBeNull();
    expect(within(preview).getByText("Loading more")).toBeTruthy();

    await act(async () => hold.resolve());
    await waitFor(() => {
      expect(within(preview).queryByText("Replacement sandboxes")).toBeTruthy();
    });
    expect(within(preview).queryByText("Acme sandboxes")).toBeNull();
  });

  test("keeps the loaded preview when the replacement continuation fails", async () => {
    const { api, requests, setRefresh } = controlledRefresh();
    const { queryClient } = renderApp(PATH, { api });
    const preview = await screen.findByRole("region", { name: TITLE });
    expect(await within(preview).findByText("Acme sandboxes")).toBeTruthy();

    replaceLinkedOrganization(api);
    setRefresh({ failure: new ConnectError("down", Code.Unavailable) });
    await act(async () => {
      void invalidateServices(queryClient, BillingUsageService);
    });
    const notice = await within(preview).findByRole("alert");
    const retained = within(preview).getByRole("list", { name: TITLE });
    expect(within(retained).getByText("Acme sandboxes")).toBeTruthy();
    expect(within(retained).queryByText("Replacement sandboxes")).toBeNull();

    await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
    await waitFor(() => {
      expect(within(preview).queryByText("Replacement sandboxes")).toBeTruthy();
    });
    expect(within(preview).queryByText("Acme sandboxes")).toBeNull();
    expect(within(preview).queryByRole("alert")).toBeNull();
    expect(requests.map((request) => request.pageToken)).toEqual([
      "",
      "",
      NEXT_TOKEN,
      NEXT_TOKEN,
    ]);
  });

  test("keeps the loaded preview until the replacement ends as an empty list", async () => {
    const { api, requests, setRefresh } = controlledRefresh();
    const { queryClient } = renderApp(PATH, { api });
    const preview = await screen.findByRole("region", { name: TITLE });
    expect(await within(preview).findByText("Acme sandboxes")).toBeTruthy();

    replaceLinkedOrganization(api);
    const hold = deferred();
    setRefresh({ hold: hold.promise, emptyContinuation: true });
    await act(async () => {
      void invalidateServices(queryClient, BillingUsageService);
    });
    await waitFor(() =>
      expect(requests.map((request) => request.pageToken)).toEqual([
        "",
        "",
        NEXT_TOKEN,
      ]),
    );
    expect(within(preview).getByText("Acme sandboxes")).toBeTruthy();

    await act(async () => hold.resolve());
    await waitFor(() =>
      expect(screen.queryByRole("region", { name: TITLE })).toBeNull(),
    );
  });
});
