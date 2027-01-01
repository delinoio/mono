// SPDX-License-Identifier: Apache-2.0
// Focus when a refresh removes the Revoke button after an enrollment token is
// revoked.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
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
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

/** The list, the closed dialog, the revoked row and the focus, plus setup. */
const TEST_TIMEOUT_MS = 5 * WAIT.timeout + TEST_SETUP_MS;

afterEach(() => {
  cleanup();
  toast.dismiss();
  focusManager.setFocused(undefined);
  document.body.replaceChildren();
});

/** A transport that fails the first token list after a revoke, on request. */
async function revokeRefreshTransport({
  failRefresh,
}: {
  failRefresh: boolean;
}) {
  const mock = createMockTransport();
  const { token } = await createClient(
    DeviceService,
    mock,
  ).createEnrollmentToken({
    organizationId: MOCK_IDS.acme,
    ttl: { seconds: 3600n },
  });
  if (token === undefined) throw new Error("the mock issued no token");
  let failNextList = false;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListEnrollmentTokens" && failNextList) {
        failNextList = false;
        throw new ConnectError("list failed", Code.Internal);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "RevokeEnrollmentToken") failNextList = failRefresh;
      return response;
    },
  };
  return { transport, token };
}

/** Opens the confirmation for the pending token from its focused button. */
async function openRevokeConfirmation(transport: Transport) {
  renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
  const list = await screen.findByRole(
    "list",
    { name: "Enrollment tokens" },
    WAIT,
  );
  const opener = within(list).getByRole("button", {
    name: /^Revoke enrollment token/,
  });
  const row = opener.closest("li")!;
  await act(async () => {
    opener.focus();
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  const confirm = within(dialog).getByRole("button", { name: "Revoke token" });
  return { opener, row, confirm };
}

async function revokeToken(failRefresh: boolean) {
  const { transport, token } = await revokeRefreshTransport({ failRefresh });
  const { opener, row, confirm } = await openRevokeConfirmation(transport);
  await act(async () => {
    fireEvent.click(confirm);
  });
  await waitFor(
    () => expect(screen.queryByRole("alertdialog")).toBeNull(),
    WAIT,
  );
  await settle(60);
  return { opener, row, token };
}

/** The automatic refresh of a window that becomes visible again. */
async function refocusWindow() {
  await act(async () => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
  await settle(60);
}

const heading = () =>
  screen.getByRole("heading", { level: 1, name: "Enrollment tokens" });

async function expectRevokedRow(opener: HTMLElement, row: HTMLElement) {
  await waitFor(() => expect(opener.isConnected).toBe(false), WAIT);
  expect(row.isConnected).toBe(true);
  expect(within(row).getByText("Revoked")).toBeTruthy();
}

describe("focus after a confirmed enrollment token revoke", () => {
  test(
    "moves to the heading when a later refresh removes the focused button",
    async () => {
      const { opener, row } = await revokeToken(true);
      // The failed refresh keeps the pending row, so the button has the focus.
      expect(opener.isConnected).toBe(true);
      expect(document.activeElement).toBe(opener);

      await refocusWindow();

      await expectRevokedRow(opener, row);
      await waitFor(() => expect(document.activeElement).toBe(heading()), WAIT);
    },
    TEST_TIMEOUT_MS,
  );

  test(
    "stays on a control that was focused before the later refresh",
    async () => {
      const { opener, row } = await revokeToken(true);
      const other = screen.getByRole("button", { name: "Create token" });
      act(() => other.focus());

      await refocusWindow();

      await expectRevokedRow(opener, row);
      expect(document.activeElement).toBe(other);
    },
    TEST_TIMEOUT_MS,
  );

  test(
    "moves to the heading when the immediate refresh removes the button",
    async () => {
      const { opener, row } = await revokeToken(false);

      await expectRevokedRow(opener, row);
      await waitFor(() => expect(document.activeElement).toBe(heading()), WAIT);
    },
    TEST_TIMEOUT_MS,
  );
});
