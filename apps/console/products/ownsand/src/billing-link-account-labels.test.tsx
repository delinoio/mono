// SPDX-License-Identifier: Apache-2.0
import { BillingAccountRole } from "@delino/ownsand-protos/v1/billing_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  createMockTransport,
  type MockBillingAccount,
  MockBillingState,
  MOCK_IDS,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

const FIRST = "0193a000-0000-7000-8000-0000000000e1";
const SECOND = "0193a000-0000-7000-8000-0000000000e2";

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
    balanceUsdMicros: 0n,
    subscriptionActive: true,
  };
}

async function openLinkDialog(accounts: readonly MockBillingAccount[]) {
  renderConsole(SETTINGS, {
    transport: createMockTransport({
      billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      linkableBillingAccounts: accounts,
    }),
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      ),
    );
  });
  return within(
    await screen.findByRole("dialog", { name: "Link a billing account" }, WAIT),
  );
}

describe(
  "the billing accounts of the link dialog",
  () => {
    test("adds the account ID to names that differ only in repeated spaces", async () => {
      const dialog = await openLinkDialog([
        account(FIRST, "Build Corp"),
        account(SECOND, "Build  Corp"),
      ]);

      const options = await dialog.findAllByRole("radio", {}, WAIT);
      expect(
        options.map((option) => option.parentElement?.textContent),
      ).toEqual([
        `Build Corp · Owner (${FIRST})`,
        `Build Corp · Owner (${SECOND})`,
      ]);
    });

    test("adds the account ID to canonically equivalent names", async () => {
      const composed = "Caf\u00e9";
      const decomposed = "Cafe\u0301";
      const dialog = await openLinkDialog([
        account(FIRST, composed),
        account(SECOND, decomposed),
      ]);

      const options = await dialog.findAllByRole("radio", {}, WAIT);
      expect(
        options.map((option) => option.parentElement?.textContent),
      ).toEqual([
        `${composed} · Owner (${FIRST})`,
        `${decomposed} · Owner (${SECOND})`,
      ]);
      expect(
        dialog.getByRole("radio", { name: `${composed} · Owner (${FIRST})` }),
      ).toBe(options[0]);
      expect(
        dialog.getByRole("radio", {
          name: `${decomposed} · Owner (${SECOND})`,
        }),
      ).toBe(options[1]);
    });

    test("leaves distinct names without an ID", async () => {
      const dialog = await openLinkDialog([
        account(FIRST, "Build Corp"),
        account(SECOND, "Build Labs"),
      ]);

      const options = await dialog.findAllByRole("radio", {}, WAIT);
      expect(
        options.map((option) => option.parentElement?.textContent),
      ).toEqual(["Build Corp · Owner", "Build Labs · Owner"]);
    });
  },
  TEST_SETUP_MS + 10_000,
);
