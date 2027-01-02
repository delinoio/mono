// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createQueryClient } from "./api.ts";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
  INVITATION_TOKEN,
  OUTSIDER,
} from "./testing/fake-api.ts";
import { holdAcceptance } from "./testing/billing-harness.ts";
import { HEAVY_LIST_WAIT_MS } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

const noticeText = /Some items did not load/;

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

function pageTokens(api: ReturnType<typeof createFakeApi>) {
  return api.calls
    .filter((call) => call.method === "ListBillingAccounts")
    .map((call) => call.request.pageToken);
}

function rows() {
  return Array.from(
    document.querySelectorAll<HTMLElement>(
      'ul[aria-label="Billing accounts"] > li',
    ),
  );
}

describe("billing account invitation continuation", () => {
  test(
    "refreshes the accepted account list after retrying an older failed continuation",
    async () => {
      const api = createFakeApi();
      api.userId = OUTSIDER;
      addBillingAccounts(api, 201);
      api.failContinuation.set(
        "ListBillingAccounts",
        new ConnectError("internal", Code.Internal),
      );
      const held = holdAcceptance();
      api.gates.set(`AcceptInvitation:${INVITATION_TOKEN}`, held.promise);
      const queryClient = createQueryClient();
      renderApp(`/billing/invitations/accept#token=${INVITATION_TOKEN}`, {
        api,
        queryClient,
      });
      try {
        await click(
          await screen.findByRole("button", { name: "Accept invitation" }),
        );
        await click(
          screen.getByRole("link", { name: "Return to billing accounts" }),
        );
        await screen.findByText(
          noticeText,
          {},
          { timeout: HEAVY_LIST_WAIT_MS },
        );
        expect(rows()).toHaveLength(200);
        expect(pageTokens(api)).toEqual(["", expect.stringMatching(/./)]);

        await click(
          within(
            screen.getByRole("navigation", { name: "Accounts navigation" }),
          ).getByRole("link", { name: "Profile" }),
        );
        await screen.findByRole("heading", { name: "Profile", level: 1 });

        held.resolve();
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
        await settle();

        await act(async () => {
          window.history.back();
        });
        await settle();
        await screen.findByRole("heading", {
          name: "Billing accounts",
          level: 1,
        });
        expect(rows()).toHaveLength(200);

        const notice = screen
          .getByText(noticeText)
          .closest<HTMLElement>('[role="alert"]');
        if (notice === null) throw new Error("missing continuation notice");
        await click(within(notice).getByRole("button", { name: "Try again" }));

        await waitFor(() => expect(rows()).toHaveLength(202), {
          timeout: HEAVY_LIST_WAIT_MS,
        });
        const joined = document.querySelector(
          `a[href="/billing/${ACCOUNT_ID}"]`,
        );
        expect(joined).not.toBeNull();
        expect(rows().map((row) => row.textContent ?? "")).toEqual([
          expect.stringContaining("Acme Robotics"),
          ...Array.from({ length: 201 }, (_, index) =>
            expect.stringContaining(
              `Account ${String(index + 1).padStart(4, "0")}`,
            ),
          ),
        ]);
        const tokens = pageTokens(api);
        expect(tokens).toEqual([
          "",
          tokens[1],
          tokens[1],
          "",
          expect.stringMatching(/./),
        ]);
        expect(tokens[4]).not.toBe(tokens[1]);

        const navigation = screen.getByRole("navigation", {
          name: "Accounts navigation",
        });
        await click(within(navigation).getByRole("link", { name: "Home" }));
        await screen.findByRole("heading", { name: "Delino Accounts" });
        await click(
          within(
            screen.getByRole("navigation", { name: "Accounts navigation" }),
          ).getByRole("link", { name: "Billing accounts" }),
        );
        await screen.findByRole("heading", {
          name: "Billing accounts",
          level: 1,
        });
        expect(rows()).toHaveLength(202);

        cleanup();
        renderApp("/billing", { api, queryClient: createQueryClient() });
        await waitFor(() => expect(rows()).toHaveLength(202), {
          timeout: HEAVY_LIST_WAIT_MS,
        });
        expect(
          document.querySelector(`a[href="/billing/${ACCOUNT_ID}"]`),
        ).not.toBeNull();
      } finally {
        held.resolve();
      }
    },
    HEAVY_LIST_WAIT_MS + 10_000,
  );
});
