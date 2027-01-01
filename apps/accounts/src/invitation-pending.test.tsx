// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { screen } from "@testing-library/react";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  calls,
  click,
  holdAcceptance,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  OUTSIDER,
  OUTSIDER_EMAIL,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

const INVITATION_PATH = "/billing/invitations/accept";
const TOKEN = "bai_pending-navigation";
const PENDING_NOTICE =
  "Leaving this page does not cancel the request. Acceptance continues, and the billing account appears in the list when it finishes.";

setupBillingTest();

describe("pending invitation acceptance", () => {
  test("labels the navigation as returning to billing accounts and continues the held acceptance", async () => {
    const api = createFakeApi();
    api.userId = OUTSIDER;
    api.addInvitationToken(
      TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.VIEWER,
      OUTSIDER_EMAIL,
    );
    const held = holdAcceptance();
    api.gates.set(`AcceptInvitation:${TOKEN}`, held.promise);
    const { queryClient } = renderApp(`${INVITATION_PATH}#token=${TOKEN}`, {
      api,
    });

    try {
      const accept = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Accept invitation",
      });
      expect(screen.getByRole("link", { name: "Not now" })).toBeTruthy();
      expect(screen.queryByText(PENDING_NOTICE)).toBeNull();

      await click(accept);
      expect(accept.hasAttribute("data-pending")).toBe(true);
      expect(queryClient.isMutating()).toBe(1);
      expect(screen.getByText(PENDING_NOTICE)).toBeTruthy();
      expect(screen.queryByRole("link", { name: "Not now" })).toBeNull();

      await click(
        screen.getByRole("link", { name: "Return to billing accounts" }),
      );
      await screen.findByText("No billing accounts yet");
      expect(calls(api, "AcceptInvitation")).toEqual([
        expect.objectContaining({ invitationToken: TOKEN }),
      ]);
      expect(calls(api, "ListBillingAccounts")).toHaveLength(1);
      const historyLength = window.history.length;

      held.resolve();
      await screen.findByRole("link", { name: /Acme Robotics.*Viewer/ });
      expect(calls(api, "ListBillingAccounts")).toHaveLength(2);
      expect(window.location.pathname).toBe("/billing");
      expect(window.history.length).toBe(historyLength);
    } finally {
      held.resolve();
    }
  });
});
