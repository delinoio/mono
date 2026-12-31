// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { type Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type DeleteSandboxResponse,
  type GetSandboxResponse,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { POLL_INTERVAL_MS } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const SANDBOX = `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

/**
 * A control plane where `DeleteSandbox` reports `DELETING`, the first
 * `GetSandbox` read after it also reports `DELETING`, and the next read
 * reports `DELETED`. `readsAfterDelete` counts the reads after the delete.
 */
function delayedDeletion() {
  const mock = createMockTransport();
  const state = { deleted: false, readsAfterDelete: 0 };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "DeleteSandbox") {
        state.deleted = true;
        (response.message as DeleteSandboxResponse).sandbox!.state =
          SandboxState.DELETING;
      }
      if (method.name === "GetSandbox" && state.deleted) {
        state.readsAfterDelete += 1;
        (response.message as GetSandboxResponse).sandbox!.state =
          state.readsAfterDelete === 1
            ? SandboxState.DELETING
            : SandboxState.DELETED;
      }
      return response;
    },
  };
  return { transport, state };
}

/** Opens the sandbox detail page and confirms the deletion of its sandbox. */
async function confirmDelete(transport: Transport) {
  renderConsole(SANDBOX, {
    transport,
    queryClient: new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    }),
  });
  const opener = await screen.findByRole("button", { name: "Delete" }, WAIT);
  await act(async () => {
    opener.focus();
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Delete sandbox" }),
    );
  });
  return opener;
}

/** Waits until the page heading holds the focus. */
async function expectHeadingFocused() {
  await waitFor(() => {
    const heading = screen.getByRole("heading", { level: 1, name: "Sandbox" });
    expect(document.activeElement).toBe(heading);
  }, WAIT);
}

describe("sandbox Delete focus when the deletion poll removes Delete", () => {
  test(
    "moves focus to the page heading when the poll after DELETING removes Delete",
    async () => {
      rs.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      const { transport, state } = delayedDeletion();
      const opener = await confirmDelete(transport);

      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      // The dialog finished closing and the SDK returned focus to Delete.
      await waitFor(() => expect(document.activeElement).toBe(opener), WAIT);
      expect(opener.isConnected).toBe(true);
      expect(state.readsAfterDelete).toBe(1);

      // The next poll reports DELETED and removes the focused opener.
      await act(async () => {
        rs.advanceTimersByTime(POLL_INTERVAL_MS);
      });
      await waitFor(() => expect(opener.isConnected).toBe(false), WAIT);
      await expectHeadingFocused();
      // The heading is a focus target and not a Tab stop.
      expect(document.activeElement?.getAttribute("tabindex")).toBe("-1");
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "moves focus to the page heading when the first refresh reports DELETED",
    async () => {
      const opener = await confirmDelete(createMockTransport());

      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      await waitFor(() => expect(opener.isConnected).toBe(false), WAIT);
      await expectHeadingFocused();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});
