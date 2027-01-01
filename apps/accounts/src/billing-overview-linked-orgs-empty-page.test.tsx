// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * The linked organization preview of the billing account Overview when the
 * first `ListLinkedOrganizations` page is empty and returns a continuation.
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
  await settle();
}

/**
 * Answers the first `ListLinkedOrganizations` page without organizations and
 * with `NEXT_TOKEN`. A request using that token reads the fake's first page,
 * which returns the seeded organization and an empty token.
 */
function emptyFirstPage() {
  const api = createFakeApi();
  api.userId = OWNER;
  const inner = api.transport;
  const requests: {
    billingAccountId: string;
    pageSize: number;
    pageToken: string;
  }[] = [];
  const state = { failure: undefined as ConnectError | undefined };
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
    const { billingAccountId, pageSize, pageToken } = input as {
      billingAccountId: string;
      pageSize: number;
      pageToken: string;
    };
    requests.push({ billingAccountId, pageSize, pageToken });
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
    const failure = state.failure;
    state.failure = undefined;
    if (failure !== undefined) throw failure;
    // The fake reads its own tokens only, so the followed page is its first.
    return send({
      ...(input as object),
      pageToken: "",
    } as unknown as typeof input);
  };
  api.transport = { unary, stream: inner.stream.bind(inner) };
  return { api, state, requests };
}

describe("the linked organization preview after an empty first page", () => {
  test("follows the continuation on Overview and Organizations reads the same list", async () => {
    const { api, requests } = emptyFirstPage();
    renderApp(PATH, { api });

    await screen.findByRole("heading", { name: "Balance" });
    const preview = await screen.findByRole("region", { name: TITLE });
    const previewList = await within(preview).findByRole("list", {
      name: TITLE,
    });
    expect(within(previewList).getByText("Acme sandboxes")).toBeTruthy();
    expect(within(previewList).getByText("Active")).toBeTruthy();
    expect(requests).toEqual([
      { billingAccountId: ACCOUNT_ID, pageSize: 3, pageToken: "" },
      {
        billingAccountId: ACCOUNT_ID,
        pageSize: 3,
        pageToken: NEXT_TOKEN,
      },
    ]);

    const nav = screen.getByRole("navigation", {
      name: "Billing account sections",
    });
    await click(within(nav).getByRole("link", { name: "Organizations" }));
    const organizations = await screen.findByRole("region", { name: TITLE });
    const organizationsList = await within(organizations).findByRole("list", {
      name: TITLE,
    });
    expect(within(organizationsList).getByText("Acme sandboxes")).toBeTruthy();
    expect(within(organizationsList).getByText("Active")).toBeTruthy();
    expect(requests).toEqual([
      { billingAccountId: ACCOUNT_ID, pageSize: 3, pageToken: "" },
      {
        billingAccountId: ACCOUNT_ID,
        pageSize: 3,
        pageToken: NEXT_TOKEN,
      },
      { billingAccountId: ACCOUNT_ID, pageSize: 200, pageToken: "" },
      {
        billingAccountId: ACCOUNT_ID,
        pageSize: 200,
        pageToken: NEXT_TOKEN,
      },
    ]);
    expect(api.calls.filter((call) => call.method === METHOD)).toHaveLength(4);
  });

  test("a failed continuation shows the retry and the retry shows the organization", async () => {
    const { api, state, requests } = emptyFirstPage();
    state.failure = new ConnectError("down", Code.Unavailable);
    renderApp(PATH, { api });

    const preview = await screen.findByRole("region", { name: TITLE });
    const notice = await within(preview).findByRole("alert");
    expect(within(preview).queryByRole("list")).toBeNull();
    expect(requests.map((request) => request.pageToken)).toEqual([
      "",
      NEXT_TOKEN,
    ]);

    await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
    const list = await within(preview).findByRole("list", { name: TITLE });
    expect(within(list).getByText("Acme sandboxes")).toBeTruthy();
    expect(within(preview).queryByRole("alert")).toBeNull();
    expect(requests.map((request) => request.pageToken)).toEqual([
      "",
      NEXT_TOKEN,
      NEXT_TOKEN,
    ]);
  });
});
