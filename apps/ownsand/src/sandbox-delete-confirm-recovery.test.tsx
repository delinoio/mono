// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import type {
  DeleteSandboxRequest,
  DeleteSandboxResponse,
  GetSandboxResponse,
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
 * `state.failWith`. `deletes` counts the `DeleteSandbox` requests;
 * `deleteRequests` keeps each request message, and `deleteResponses` and
 * `deleteErrors` keep what the mock control plane answered, so a test can check
 * which sandbox was deleted and that the call succeeded.
 */
function controlPlane() {
  const mock = createMockTransport();
  const state = {
    failWith: null as Code | null,
    deletes: 0,
    failed: 0,
    deleteRequests: [] as DeleteSandboxRequest[],
    deleteResponses: [] as DeleteSandboxResponse[],
    deleteErrors: [] as unknown[],
  };
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === "GetSandbox" && state.failWith !== null) {
        state.failed += 1;
        throw new ConnectError("the sandbox read failed", state.failWith);
      }
      if (method.name !== "DeleteSandbox") {
        return mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      state.deletes += 1;
      state.deleteRequests.push(input as DeleteSandboxRequest);
      try {
        const response = await mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        state.deleteResponses.push(response.message as DeleteSandboxResponse);
        return response;
      } catch (error) {
        state.deleteErrors.push(error);
        throw error;
      }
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
      fireEvent.click(
        await screen.findByRole("button", { name: "Delete" }, WAIT),
      );
    });
    return screen.findByRole("alertdialog", {}, WAIT);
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
      await waitFor(() => expect(state.deleteResponses).toHaveLength(1), WAIT);
      expect(state.deletes).toBe(1);
      expect(state.deleteErrors).toEqual([]);
      // The request names the route organization and the selected running
      // sandbox, not only that some deletion happened.
      expect(state.deleteRequests).toHaveLength(1);
      expect(state.deleteRequests[0]).toMatchObject({
        organizationId: MOCK_IDS.acme,
        sandboxId: MOCK_IDS.runningSandbox,
      });
    },
    7 * WAIT.timeout + TEST_SETUP_MS,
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
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});

/**
 * A control plane where `DeleteSandbox` reaches its deadline and every later
 * `GetSandbox` reports the sandbox of an offline device, with `lastKnownState`
 * as its last known state.
 */
function offlineDeadline(lastKnownState: SandboxState): Transport {
  const mock = createMockTransport();
  let deleted = false;
  return {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "DeleteSandbox") {
        deleted = true;
        throw new ConnectError("deadline", Code.DeadlineExceeded);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "GetSandbox" && deleted) {
        const { sandbox } = response.message as GetSandboxResponse;
        sandbox!.state = SandboxState.UNREACHABLE;
        sandbox!.lastKnownState = lastKnownState;
      }
      return response;
    },
  };
}

async function deleteAtDeadline(lastKnownState: SandboxState) {
  renderConsole(SANDBOX, {
    transport: offlineDeadline(lastKnownState),
    queryClient: new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    }),
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete" }, WAIT),
    );
  });
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Delete sandbox" }),
    );
  });
  return dialog;
}

describe("sandbox Delete deadline on an offline device", () => {
  test(
    "a pending deletion closes the confirmation and shows the state that was read",
    async () => {
      await deleteAtDeadline(SandboxState.DELETING);
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(document.body.textContent).toContain(
        "Unreachable (last deleting)",
      );
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "another last known state keeps the failure and the retry",
    async () => {
      const dialog = await deleteAtDeadline(SandboxState.RUNNING);
      await within(dialog).findByRole("alert", undefined, WAIT);
      expect(screen.getByRole("alertdialog")).toBe(dialog);
      expect(
        within(dialog).getByRole("button", { name: "Delete sandbox" }),
      ).toBeTruthy();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});
