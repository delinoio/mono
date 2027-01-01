// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { act, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ACCOUNT_PATH,
  calls,
  click,
  holdAcceptance,
  refocus,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

setupBillingTest();

test.each([
  {
    method: "GetBillingAccount",
    path: `${ACCOUNT_PATH}/invoices`,
    content: "No invoices yet",
  },
  {
    method: "ListBillingAccounts",
    path: "/billing",
    content: "Acme Robotics",
  },
])(
  "$method keeps a single retry pending after a failed refresh",
  async ({ method, path, content }) => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.invoices = [];
    renderApp(path, { api });
    const loadedContent = await screen.findByText(content);
    expect(calls(api, method)).toHaveLength(1);

    api.failNext.set(method, new ConnectError("refresh failed", Code.Internal));
    await refocus();
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(calls(api, method)).toHaveLength(2);

    const held = holdAcceptance();
    api.gates.set(method, held.promise);
    await click(retry);
    expect(calls(api, method)).toHaveLength(3);
    await click(retry);
    expect(calls(api, method)).toHaveLength(3);
    expect(retry.getAttribute("aria-busy")).toBe("true");
    expect(screen.getByText(content)).toBe(loadedContent);

    await act(async () => held.resolve());
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
    );
    expect(screen.getByText(content)).toBe(loadedContent);
    expect(calls(api, method)).toHaveLength(3);
  },
);
