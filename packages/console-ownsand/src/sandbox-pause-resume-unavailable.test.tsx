// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const UNAVAILABLE =
  "OwnSand is not available right now. Try again in a moment.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/** What the control plane does with a Pause or Resume that returns `unavailable`. */
enum Outcome {
  /** The command finishes after the response, so the next read shows it. */
  Finishes = "finishes",
  /** The command has not finished, so the next read shows the old state. */
  Pending = "pending",
  /** The next read fails with a transient error. */
  ReadFails = "read-fails",
}

/**
 * A control plane where `PauseSandbox` and `ResumeSandbox` return `unavailable`.
 * `calls` counts the requests by method name.
 */
function controlPlane(outcome: Outcome) {
  const mock = createMockTransport();
  const calls: Record<string, number> = {};
  let failReads = false;
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      calls[method.name] = (calls[method.name] ?? 0) + 1;
      if (method.name === "GetSandbox" && failReads) {
        throw new ConnectError("the read failed", Code.Unavailable);
      }
      if (method.name !== "PauseSandbox" && method.name !== "ResumeSandbox") {
        return mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      if (outcome === Outcome.Finishes) {
        await mock.unary(method, signal, timeout, header, input, contextValues);
      }
      failReads = outcome === Outcome.ReadFails;
      throw new ConnectError("no agent confirmation", Code.Unavailable);
    },
  };
  return { transport, calls };
}

async function start(sandboxId: string, outcome: Outcome) {
  const { transport, calls } = controlPlane(outcome);
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes/${sandboxId}`, {
    transport,
    queryClient,
  });
  return { calls, queryClient };
}

const click = (name: string) =>
  act(async () => {
    fireEvent.click(await screen.findByRole("button", { name }, WAIT));
  });

describe("sandbox Pause and Resume that return unavailable", () => {
  test(
    "a Pause that finishes later shows Resume after one fresh read",
    async () => {
      const { calls } = await start(MOCK_IDS.runningSandbox, Outcome.Finishes);
      await screen.findByRole("button", { name: "Pause" }, WAIT);
      const readsBefore = calls.GetSandbox ?? 0;

      await click("Pause");
      await screen.findByRole("button", { name: "Resume" }, WAIT);
      await settle(100);

      expect(screen.queryByRole("button", { name: "Pause" })).toBeNull();
      expect(calls.PauseSandbox).toBe(1);
      expect(calls.GetSandbox).toBe(readsBefore + 1);
      // The original error stays reported.
      expect(await screen.findByText(UNAVAILABLE, {}, WAIT)).toBeTruthy();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a Resume that finishes later shows Pause after one fresh read",
    async () => {
      const { calls } = await start(MOCK_IDS.pausedSandbox, Outcome.Finishes);
      await screen.findByRole("button", { name: "Resume" }, WAIT);
      const readsBefore = calls.GetSandbox ?? 0;

      await click("Resume");
      await screen.findByRole("button", { name: "Pause" }, WAIT);
      await settle(100);

      expect(screen.queryByRole("button", { name: "Resume" })).toBeNull();
      expect(calls.ResumeSandbox).toBe(1);
      expect(calls.GetSandbox).toBe(readsBefore + 1);
      expect(await screen.findByText(UNAVAILABLE, {}, WAIT)).toBeTruthy();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a read that shows the old state keeps the error and the action",
    async () => {
      const { calls } = await start(MOCK_IDS.runningSandbox, Outcome.Pending);
      await screen.findByRole("button", { name: "Pause" }, WAIT);
      const readsBefore = calls.GetSandbox ?? 0;

      await click("Pause");
      expect(await screen.findByText(UNAVAILABLE, {}, WAIT)).toBeTruthy();
      await settle(100);

      expect(screen.getByRole("button", { name: "Pause" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Resume" })).toBeNull();
      expect(calls.PauseSandbox).toBe(1);
      expect(calls.GetSandbox).toBe(readsBefore + 1);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a failed read keeps the error and sends the mutation once",
    async () => {
      const { calls } = await start(MOCK_IDS.pausedSandbox, Outcome.ReadFails);
      await screen.findByRole("button", { name: "Resume" }, WAIT);
      const readsBefore = calls.GetSandbox ?? 0;

      await click("Resume");
      expect(await screen.findByText(UNAVAILABLE, {}, WAIT)).toBeTruthy();
      await settle(100);

      expect(screen.getByRole("button", { name: "Resume" })).toBeTruthy();
      expect(calls.ResumeSandbox).toBe(1);
      expect(calls.GetSandbox).toBe(readsBefore + 1);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "starts no periodic polling after the read",
    async () => {
      const { calls } = await start(MOCK_IDS.runningSandbox, Outcome.Finishes);
      await screen.findByRole("button", { name: "Pause" }, WAIT);

      await click("Pause");
      await screen.findByRole("button", { name: "Resume" }, WAIT);
      const reads = calls.GetSandbox;
      // The poll interval is three seconds; wait for more than one of them.
      await settle(3500);

      expect(calls.GetSandbox).toBe(reads);
      expect(calls.PauseSandbox).toBe(1);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});
