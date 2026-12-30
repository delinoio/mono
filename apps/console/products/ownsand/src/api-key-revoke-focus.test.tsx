// SPDX-License-Identifier: Apache-2.0
// Focus when a refresh removes the Revoke button after an API key is revoked.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { invalidateServices } from "./api.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  settle,
} from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

/** The list, the closed dialog, the revoked row and the focus, plus setup. */
const TEST_TIMEOUT_MS = 5 * WAIT.timeout + TEST_SETUP_MS;

afterEach(() => {
  cleanup();
  toast.dismiss();
  document.body.replaceChildren();
});

/** A transport that fails the first key list after a revoke, on request. */
function revokeRefreshTransport({ failRefresh }: { failRefresh: boolean }) {
  const mock = createMockTransport();
  let failNextList = false;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListApiKeys" && failNextList) {
        failNextList = false;
        throw new ConnectError("list failed", Code.Unavailable);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "RevokeApiKey") failNextList = failRefresh;
      return response;
    },
  };
  return transport;
}

/** Opens the confirmation for the first active key from its focused button. */
async function openRevokeConfirmation(transport: Transport) {
  const { queryClient } = renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
    transport,
  });
  const list = await screen.findByRole("list", { name: "API keys" }, WAIT);
  const opener = within(list).getAllByRole("button", {
    name: /^Revoke API key/,
  })[0]!;
  const row = opener.closest("li")!;
  await act(async () => {
    opener.focus();
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  const confirm = within(dialog).getByRole("button", { name: "Revoke key" });
  return { queryClient, opener, row, confirm };
}

async function revokeFirstKey(failRefresh: boolean) {
  const { opener, row, confirm } = await openRevokeConfirmation(
    revokeRefreshTransport({ failRefresh }),
  );
  await act(async () => {
    fireEvent.click(confirm);
  });
  await waitFor(
    () => expect(screen.queryByRole("alertdialog")).toBeNull(),
    WAIT,
  );
  await settle(60);
  return { opener, row };
}

/** The automatic refresh of a window that becomes visible again. */
async function refocusWindow() {
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await settle(60);
}

const heading = () =>
  screen.getByRole("heading", { level: 1, name: "API keys" });

async function expectRevokedRow(opener: HTMLElement, row: HTMLElement) {
  await waitFor(() => expect(opener.isConnected).toBe(false), WAIT);
  expect(row.isConnected).toBe(true);
  expect(within(row).getByText("Revoked")).toBeTruthy();
}

describe("focus after a confirmed API key revoke", () => {
  test(
    "moves to the heading when a later refresh removes the focused button",
    async () => {
      const { opener, row } = await revokeFirstKey(true);
      // The failed refresh keeps the active row, so the button has the focus.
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
      const { opener, row } = await revokeFirstKey(true);
      const other = screen.getByRole("button", { name: "Create API key" });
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
      const { opener, row } = await revokeFirstKey(false);

      await expectRevokedRow(opener, row);
      await waitFor(() => expect(document.activeElement).toBe(heading()), WAIT);
    },
    TEST_TIMEOUT_MS,
  );
});

describe("API key revoked in another session", () => {
  test.each(["refresh", "confirm before render"] as const)(
    "retires the obsolete confirmation on %s",
    async (scenario) => {
      const mock = createMockTransport();
      const { transport, seen } = holdingTransport([], () => false, mock);
      const { queryClient, opener, row, confirm } =
        await openRevokeConfirmation(transport);
      const otherSession = createClient(ApiKeyService, mock);
      const organizationId = MOCK_IDS.acme;
      const { apiKeys } = await otherSession.listApiKeys({ organizationId });
      await otherSession.revokeApiKey({
        organizationId,
        apiKeyId: apiKeys[0]!.apiKeyId,
      });

      await act(async () => {
        await invalidateServices(queryClient, ApiKeyService);
        if (scenario === "confirm before render") {
          // The refresh has reached the cache while the old action is visible.
          expect(opener.isConnected).toBe(true);
          fireEvent.click(confirm);
        }
      });

      await expectRevokedRow(opener, row);
      expect(seen.RevokeApiKey ?? 0).toBe(0);
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      await waitFor(() => expect(document.activeElement).toBe(heading()), WAIT);
    },
    TEST_TIMEOUT_MS,
  );
});
