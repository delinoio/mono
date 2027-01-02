// SPDX-License-Identifier: Apache-2.0
import { BillingAccountRole } from "@delino/ownsand-protos/v1/billing_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  createMockTransport,
  type MockBillingAccount,
  MOCK_IDS,
  MockBillingState,
} from "./mock/mock-api.ts";
import {
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
  TEST_SETUP_MS,
  USAGE_TABLE_NAME,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;
const GARDEN_ID = "0193a000-0000-7000-8000-000000000101";
const OFFICE_ID = "0193a000-0000-7000-8000-000000000102";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

function account(billingAccountId: string, name: string): MockBillingAccount {
  return {
    billingAccountId,
    name,
    role: BillingAccountRole.OWNER,
    createTimeUnixMicros: 1_736_000_000_000_000n,
    balanceUsdMicros: 10_000_000n,
    subscriptionActive: true,
  };
}

describe("the billing account link submission", () => {
  test(
    "keeps the submitted account selected while the link request is pending",
    async () => {
      const mock = createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
        linkableBillingAccounts: [
          account(GARDEN_ID, "Garden"),
          account(OFFICE_ID, "Office"),
        ],
      });
      const held = holdingTransport(["LinkBillingAccount"], () => true, mock);
      onFixtureTeardown(held.releaseAll);
      renderConsole(SETTINGS, { transport: held.transport });

      const section = await screen.findByRole(
        "region",
        { name: "Billing" },
        WAIT,
      );
      await act(async () => {
        fireEvent.click(
          await within(section).findByRole(
            "button",
            { name: "Link a billing account" },
            WAIT,
          ),
        );
      });
      const dialog = await screen.findByRole(
        "dialog",
        { name: "Link a billing account" },
        WAIT,
      );
      const body = within(dialog);
      const garden = await body.findByRole("radio", { name: /Garden/ }, WAIT);
      const office = body.getByRole("radio", { name: /Office/ });
      await act(async () => fireEvent.click(garden));
      expect(garden.getAttribute("aria-checked")).toBe("true");

      await act(async () => {
        fireEvent.click(body.getByRole("button", { name: "Link" }));
      });
      await waitFor(
        () => expect(held.calls.LinkBillingAccount).toHaveLength(1),
        WAIT,
      );
      expect(held.calls.LinkBillingAccount![0]!.input).toMatchObject({
        organizationId: MOCK_IDS.acme,
        billingAccountId: GARDEN_ID,
      });

      // The in-flight submission keeps Garden visible and ignores a later
      // Office choice, so the radio group never shows an unsubmitted account.
      await act(async () => fireEvent.click(office));
      await settle();
      expect(garden.getAttribute("aria-checked")).toBe("true");
      expect(office.getAttribute("aria-checked")).toBe("false");
      await waitFor(() => {
        expect(office.getAttribute("aria-disabled")).toBe("true");
      }, WAIT);

      await act(async () => held.calls.LinkBillingAccount![0]!.settle());
      await waitFor(
        () => expect(screen.queryByRole("dialog")).toBeNull(),
        WAIT,
      );
      const billing = within(
        await screen.findByRole("region", { name: "Billing" }, WAIT),
      );
      expect(await billing.findByText("Garden", {}, WAIT)).toBeTruthy();
      expect(
        await billing.findByRole("table", { name: USAGE_TABLE_NAME }, WAIT),
      ).toBeTruthy();
      expect(billing.queryByText("Office")).toBeNull();
    },
    TEST_SETUP_MS + 10_000,
  );
});
