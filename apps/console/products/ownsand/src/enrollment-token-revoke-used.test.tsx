// SPDX-License-Identifier: Apache-2.0
// A revocation that the service rejects because the token is already used
// reads the list again before another confirmation can send a second request.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { EnrollmentTokenState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  type ListEnrollmentTokensResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { focusManager } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const TEST_TIMEOUT_MS = 3 * WAIT.timeout + TEST_SETUP_MS;

afterEach(() => {
  cleanup();
  toast.dismiss();
  focusManager.setFocused(undefined);
  for (const announcer of document.querySelectorAll(
    "[data-ui-sdk-announcer]",
  )) {
    announcer.remove();
  }
});

/** A pending token whose next list refresh can be held before it answers. */
async function usedTokenFixture() {
  const mock = createMockTransport();
  const { token } = await createClient(
    DeviceService,
    mock,
  ).createEnrollmentToken({
    organizationId: MOCK_IDS.acme,
    ttl: { seconds: 3600n },
  });
  if (token === undefined) throw new Error("the mock issued no token");
  const state = {
    rows: [token],
    listReads: 0,
    revokes: 0,
    holdList: false,
    heldList: false,
  };
  let releaseList: (() => void) | undefined;
  const release = () => {
    releaseList?.();
    releaseList = undefined;
  };
  onFixtureTeardown(release);
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "RevokeEnrollmentToken") {
        state.revokes += 1;
        throw new ConnectError(
          "a used enrollment token cannot be revoked; remove the device instead",
          Code.FailedPrecondition,
        );
      }
      if (method.name === "ListEnrollmentTokens") {
        state.listReads += 1;
        if (state.holdList) {
          state.holdList = false;
          state.heldList = true;
          await new Promise<void>((resolve) => {
            releaseList = resolve;
          });
        }
        const response = await mock.unary(method, ...rest);
        const message = response.message as ListEnrollmentTokensResponse;
        return {
          ...response,
          message: {
            ...message,
            tokens: state.rows,
            nextPageToken: "",
          } as unknown as typeof response.message,
        };
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, state, token, release };
}

const rows = () =>
  within(screen.getByRole("list", { name: "Enrollment tokens" })).getAllByRole(
    "listitem",
  );

function tokenRow(prefix: string): HTMLElement | undefined {
  return rows().find((row) => row.textContent?.includes(prefix));
}

describe("enrollment token revocation after a used record response", () => {
  test(
    "rechecks the list, retires the confirmation and updates the Active count without a second submission",
    async () => {
      const { transport, state, token, release } = await usedTokenFixture();
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });

      expect(
        await screen.findByRole("radio", { name: "Active (1)" }, WAIT),
      ).toBeTruthy();
      expect(
        screen.getByRole("radio", { name: "All tokens (1)" }),
      ).toBeTruthy();
      await waitFor(() => expect(state.listReads).toBe(1), WAIT);

      const pendingRow = tokenRow(token.tokenPrefix) as HTMLElement;
      expect(pendingRow).toBeTruthy();
      expect(pendingRow.textContent).toContain("Not used");
      const opener = within(pendingRow).getByRole("button", {
        name: new RegExp(`^Revoke enrollment token .*${token.tokenPrefix}`),
      });
      await act(async () => {
        fireEvent.click(opener);
      });
      const dialog = await screen.findByRole("alertdialog", {}, WAIT);
      const confirm = within(dialog).getByRole("button", {
        name: "Revoke token",
      });
      expect(confirm.hasAttribute("disabled")).toBe(false);

      // The record is used by the time the confirmation reaches the service,
      // and the next list read reports that state.
      state.rows = [{ ...token, state: EnrollmentTokenState.USED }];
      state.holdList = true;
      await act(async () => {
        fireEvent.click(confirm);
      });
      await waitFor(() => expect(state.heldList).toBe(true), WAIT);
      expect(state.listReads).toBe(2);
      expect(state.revokes).toBe(1);
      expect(screen.getByRole("alertdialog")).toBeTruthy();

      // A second press while the reconciliation read is in flight sends no
      // second revocation.
      await act(async () => {
        fireEvent.click(confirm);
      });
      await settle(60);
      expect(state.revokes).toBe(1);

      await act(async () => release());
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(state.listReads).toBe(2);
      expect(state.revokes).toBe(1);
      expect(screen.getByRole("radio", { name: "Active (0)" })).toBeTruthy();
      expect(
        screen.getByRole("radio", { name: "All tokens (1)" }),
      ).toBeTruthy();
      const usedRow = tokenRow(token.tokenPrefix) as HTMLElement;
      expect(usedRow.textContent).toContain("Used");
      expect(
        within(usedRow).queryByRole("button", { name: /^Revoke/ }),
      ).toBeNull();

      // A stale-window focus refresh keeps the reconciled state and sends no
      // revocation.
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(() => expect(state.listReads).toBe(3), WAIT);
      await settle(60);
      expect(state.revokes).toBe(1);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.getByRole("radio", { name: "Active (0)" })).toBeTruthy();
      expect(tokenRow(token.tokenPrefix)?.textContent).toContain("Used");
    },
    TEST_TIMEOUT_MS,
  );
});
