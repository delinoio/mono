// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type { LinkBillingAccountResponse } from "@delino/ownsand-protos/v1/billing_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * The mock API, with a switch that makes GetBillingStatus fail after a
 * confirmed link or unlink. The mutation itself reaches the mock and changes
 * its stored billing state, so a later successful readback sees that state.
 */
function statusFailingAfterChange(
  options?: Parameters<typeof createMockTransport>[0],
) {
  const mock = createMockTransport(options);
  const state = { failStatus: false, omitLinkBilling: false };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "GetBillingStatus" && state.failStatus) {
        throw new ConnectError("status is unavailable", Code.Internal);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "LinkBillingAccount" && state.omitLinkBilling) {
        (response.message as LinkBillingAccountResponse).billing = undefined;
      }
      return response;
    },
  };
  return { transport, state };
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

describe("confirmed billing changes when the status refresh fails", () => {
  test(
    "keeps the linked state after a successful link",
    async () => {
      const { transport, state } = statusFailingAfterChange({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      });
      renderConsole(SETTINGS, { transport });
      const section = within(
        await screen.findByRole("region", { name: "Billing" }, WAIT),
      );
      const linkButton = await section.findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );

      await click(linkButton);
      const dialog = await screen.findByRole(
        "dialog",
        { name: "Link a billing account" },
        WAIT,
      );
      const [first] = await within(dialog).findAllByRole("radio", {}, WAIT);
      await click(first!);
      state.failStatus = true;
      await click(within(dialog).getByRole("button", { name: "Link" }));

      const unlink = await section.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );
      expect(unlink).toBeTruthy();
      expect(
        section.queryByRole("button", { name: "Link a billing account" }),
      ).toBeNull();
      expect(section.queryByText(/No billing account is linked/)).toBeNull();
      expect(await section.findByText("Active", undefined, WAIT)).toBeTruthy();
      expect(section.queryByText("Blocked")).toBeNull();
      expect(
        await section.findByText(/The last refresh failed/, undefined, WAIT),
      ).toBeTruthy();
      expect(
        await section.findByText("Acme Robotics billing", undefined, WAIT),
      ).toBeTruthy();
      expect(
        screen.queryByRole("region", { name: "This organization is blocked" }),
      ).toBeNull();

      state.failStatus = false;
      await click(section.getByRole("button", { name: "Try again" }));
      await screen.findByText("Active", undefined, WAIT);
      expect(section.queryByText(/The last refresh failed/)).toBeNull();
      expect(
        section.getByRole("button", { name: "Unlink billing account" }),
      ).toBeTruthy();
    },
    TEST_SETUP_MS + 15_000,
  );

  test(
    "keeps the unlinked state after a successful unlink",
    async () => {
      const { transport, state } = statusFailingAfterChange();
      renderConsole(SETTINGS, { transport });
      const section = within(
        await screen.findByRole("region", { name: "Billing" }, WAIT),
      );
      const content = await section.findByText(
        "Acme Robotics billing",
        undefined,
        WAIT,
      );
      expect(content).toBeTruthy();

      await click(
        section.getByRole("button", { name: "Unlink billing account" }),
      );
      const dialog = await screen.findByRole("alertdialog", undefined, WAIT);
      state.failStatus = true;
      await click(
        within(dialog).getByRole("button", { name: "Unlink billing account" }),
      );

      expect(
        await section.findByRole(
          "button",
          { name: "Link a billing account" },
          WAIT,
        ),
      ).toBeTruthy();
      expect(
        section.queryByRole("button", { name: "Unlink billing account" }),
      ).toBeNull();
      expect(section.queryByText("Active")).toBeNull();
      expect(section.queryByText("Acme Robotics billing")).toBeNull();
      expect(section.getByText(/No billing account is linked/)).toBeTruthy();
      expect(
        await section.findByText(/The last refresh failed/, undefined, WAIT),
      ).toBeTruthy();
      expect(
        await screen.findByRole(
          "region",
          { name: "This organization is blocked" },
          WAIT,
        ),
      ).toBeTruthy();

      state.failStatus = false;
      await click(section.getByRole("button", { name: "Try again" }));
      await section.findByRole(
        "button",
        { name: "Link a billing account" },
        WAIT,
      );
      expect(section.queryByText(/The last refresh failed/)).toBeNull();
      expect(section.queryByText("Active")).toBeNull();
    },
    TEST_SETUP_MS + 15_000,
  );

  test(
    "leaves a link response without billing uncertain until readback",
    async () => {
      const { transport, state } = statusFailingAfterChange({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      });
      state.omitLinkBilling = true;
      renderConsole(SETTINGS, { transport });
      const section = within(
        await screen.findByRole("region", { name: "Billing" }, WAIT),
      );
      await click(
        await section.findByRole(
          "button",
          { name: "Link a billing account" },
          WAIT,
        ),
      );
      const dialog = await screen.findByRole(
        "dialog",
        { name: "Link a billing account" },
        WAIT,
      );
      const [first] = await within(dialog).findAllByRole("radio", {}, WAIT);
      await click(first!);
      state.failStatus = true;
      await click(within(dialog).getByRole("button", { name: "Link" }));

      expect(
        await section.findByText(/Something went wrong/, undefined, WAIT),
      ).toBeTruthy();
      expect(
        section.queryByRole("button", { name: "Link a billing account" }),
      ).toBeNull();
      expect(
        section.queryByRole("button", { name: "Unlink billing account" }),
      ).toBeNull();
      expect(section.queryByText(/No billing account is linked/)).toBeNull();
      expect(section.queryByText("Active")).toBeNull();

      state.failStatus = false;
      await click(section.getByRole("button", { name: "Try again" }));
      await section.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );
      expect(await section.findByText("Active", undefined, WAIT)).toBeTruthy();
      expect(section.queryByText(/Something went wrong/)).toBeNull();
    },
    TEST_SETUP_MS + 15_000,
  );
});
