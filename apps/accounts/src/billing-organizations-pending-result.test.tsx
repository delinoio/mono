// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { ServiceId } from "@delino/accounts-protos/v1/usage_pb";
import { toast } from "delino-ui/toast";
import {
  ACCOUNT_PATH,
  calls,
  click,
  openTab,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";

setupBillingTest();

const deferrals = createDeferralRegistry();

afterEach(() => {
  deferrals.releaseAll();
  toast.dismiss();
});

/**
 * Starts a link request as an owner with no linked organizations, leaves
 * Organizations while the request is held, and returns the held request.
 */
async function startLinkAndLeave() {
  const api = createFakeApi();
  api.userId = OWNER;
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.linked = [];
  const transport = api.transport;
  api.transport = {
    ...transport,
    async unary(...args) {
      const response = await transport.unary(...args);
      if (args[0].name === "SetProductBilling") {
        // Model the three-service response reported in the issue.
        account.linked = account.linked.filter(
          (org) => org.service !== ServiceId.GATEWAY,
        );
      }
      return response;
    },
  };
  const held = deferrals.deferNextCall(api, "SetProductBilling");
  await renderAccount(undefined, { api });
  await openTab("Organizations");
  await screen.findByText("No linked organizations");
  await type(
    screen.getByRole("textbox", { name: "Organization slug" }),
    "studio",
  );
  await click(screen.getByRole("button", { name: "Link services" }));
  await waitFor(() => expect(calls(api, "SetProductBilling")).toHaveLength(1));
  await openTab("Members");
  await screen.findByRole("heading", { name: "Members" });
  return { api, held };
}

describe("pending product billing result after navigation", () => {
  test("reports success after leaving Organizations and keeps the new route", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const { held } = await startLinkAndLeave();
    try {
      await act(async () => held.release());
      await waitFor(() =>
        expect(successToasts.mock.calls.map((call) => call[0])).toEqual([
          "Product billing updated.",
        ]),
      );
      expect(errorToasts).not.toHaveBeenCalled();
      expect(window.location.pathname).toBe(`${ACCOUNT_PATH}/members`);
      expect(screen.getByRole("heading", { name: "Members" })).toBeTruthy();

      await openTab("Organizations");
      const list = await screen.findByRole("list", {
        name: "Linked organizations",
      });
      expect(within(list).getAllByRole("listitem")).toHaveLength(3);
    } finally {
      held.release();
    }
  });

  test("reports a failed link after leaving Organizations and keeps the route", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const { api, held } = await startLinkAndLeave();
    try {
      await act(async () =>
        held.fail(new ConnectError("Synthetic error", Code.InvalidArgument)),
      );
      await waitFor(() =>
        expect(errorToasts.mock.calls.map((call) => call[0])).toEqual([
          "Synthetic error",
        ]),
      );
      expect(successToasts).not.toHaveBeenCalled();
      expect(window.location.pathname).toBe(`${ACCOUNT_PATH}/members`);
      expect(screen.getByRole("heading", { name: "Members" })).toBeTruthy();
      expect(
        screen.queryByRole("button", { name: "Sign in with Delino" }),
      ).toBe(null);

      await openTab("Organizations");
      expect(await screen.findByText("No linked organizations")).toBeTruthy();
      expect(calls(api, "SetProductBilling")).toHaveLength(1);
    } finally {
      held.release();
    }
  });

  test("reports an ended session as a toast after leaving Organizations", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const { held } = await startLinkAndLeave();
    try {
      await act(async () =>
        held.fail(new ConnectError("token expired", Code.Unauthenticated)),
      );
      await waitFor(() =>
        expect(errorToasts.mock.calls.map((call) => call[0])).toEqual([
          "Your session ended. Sign in again.",
        ]),
      );
      expect(successToasts).not.toHaveBeenCalled();
      expect(screen.getByRole("heading", { name: "Members" })).toBeTruthy();
    } finally {
      held.release();
    }
  });
});
