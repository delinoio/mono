// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const SANDBOX = `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A control plane where only `GetSandbox` can fail, with the code in
 * `state.failWith`. `deletes` counts the `DeleteSandbox` requests.
 */
function controlPlane() {
  const mock = createMockTransport();
  const state = { failWith: null as Code | null, deletes: 0, failed: 0 };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "GetSandbox" && state.failWith !== null) {
        state.failed += 1;
        throw new ConnectError("the sandbox read failed", state.failWith);
      }
      if (method.name === "DeleteSandbox") state.deletes += 1;
      return mock.unary(method, ...rest);
    },
  };
  return { transport, state };
}

async function start() {
  const { transport, state } = controlPlane();
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  renderConsole(SANDBOX, { transport, queryClient });
  const open = async () => {
    await act(async () => {
      fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    });
    return screen.findByRole("alertdialog");
  };
  /** Refetches the sandbox as a poll or a focus refetch would. */
  const refetch = async () => {
    await act(async () => {
      await queryClient.invalidateQueries();
    });
  };
  return { state, open, refetch };
}

describe("sandbox Delete confirmation across a read failure", () => {
  test(
    "a full error closes the confirmation, so a successful Retry does not reopen it",
    async () => {
      const { state, open, refetch } = await start();
      await open();

      state.failWith = Code.PermissionDenied;
      await refetch();
      await screen.findByRole("alert", undefined, WAIT);
      expect(screen.queryByRole("alertdialog")).toBeNull();

      state.failWith = null;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await screen.findByRole("button", { name: "Delete" }, WAIT);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(state.deletes).toBe(0);

      // A new click opens and confirms the deletion normally.
      const dialog = await open();
      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", { name: "Delete sandbox" }),
        );
      });
      await waitFor(() => expect(state.deletes).toBe(1), WAIT);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a transient refresh error with loaded data keeps the open confirmation",
    async () => {
      const { state, open, refetch } = await start();
      const dialog = await open();

      state.failWith = Code.Unavailable;
      await refetch();
      await waitFor(() => expect(state.failed).toBeGreaterThan(0), WAIT);
      await settle(100);
      expect(screen.getByRole("alertdialog")).toBe(dialog);
      expect(state.deletes).toBe(0);
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );
});
