// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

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

describe("usage organization name lookup failures", () => {
  test("keeps usage rows and offers a retry when linked organization names fail to load", async () => {
    const api = createFakeApi();
    api.failNext.set(
      "ListLinkedOrganizations",
      new ConnectError("down", Code.Unavailable),
    );
    renderApp(`/billing/${ACCOUNT_ID}/usage`, { api });

    const message =
      "Organization names could not be loaded. Usage is still available by organization ID.";
    const notice = (await screen.findByText(message)).closest(
      '[role="alert"]',
    ) as HTMLElement;
    expect(screen.getByLabelText("Usage total").textContent).toBe(
      "1,254.567 credits",
    );
    expect(screen.getByRole("table").textContent).toContain("org-1");
    expect(screen.queryByText("Acme sandboxes")).toBeNull();

    await click(within(notice).getByRole("button", { name: "Try again" }));

    expect(await screen.findAllByText("Acme sandboxes")).not.toHaveLength(0);
    expect(screen.queryByText(message)).toBeNull();
    expect(screen.getByLabelText("Usage total").textContent).toBe(
      "1,254.567 credits",
    );
    expect(
      api.calls.filter((call) => call.method === "ListUsageSummary"),
    ).toHaveLength(1);
    expect(
      api.calls.filter((call) => call.method === "ListLinkedOrganizations"),
    ).toHaveLength(2);
  });
});
