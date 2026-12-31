// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS } from "./mock/mock-api.ts";
import {
  holdingTransport,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

function expectPending(button: HTMLElement) {
  expect(button.hasAttribute("aria-busy")).toBe(true);
  // Keep the pending button focusable, as the action focus tests require.
  expect(button.getAttribute("aria-disabled")).toBe("true");
  expect(button.hasAttribute("disabled")).toBe(false);
}

function expectActive(button: HTMLElement) {
  expect(button.hasAttribute("aria-busy")).toBe(false);
  expect(button.hasAttribute("disabled")).toBe(false);
  expect(button.getAttribute("aria-disabled")).toBeNull();
}

describe("a pending sandbox action after returning from the sandbox list", () => {
  for (const { action, method, sandboxId, nextAction } of [
    {
      action: "Take snapshot",
      method: "CreateSnapshot",
      sandboxId: MOCK_IDS.runningSandbox,
      nextAction: "Take snapshot",
    },
    {
      action: "Pause",
      method: "PauseSandbox",
      sandboxId: MOCK_IDS.runningSandbox,
      nextAction: "Resume",
    },
    {
      action: "Resume",
      method: "ResumeSandbox",
      sandboxId: MOCK_IDS.pausedSandbox,
      nextAction: "Pause",
    },
  ]) {
    test(
      `${action} stays pending until its request and refresh settle`,
      async () => {
        let holdRefresh = false;
        const { transport, calls, seen } = holdingTransport(
          [method, "GetSandbox"],
          (name) => name === method || (name === "GetSandbox" && holdRefresh),
        );
        renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes/${sandboxId}`, {
          transport,
        });

        const first = await screen.findByRole("button", { name: action }, WAIT);
        await act(async () => {
          fireEvent.click(first);
        });
        await waitFor(() => expect(calls[method]).toHaveLength(1), WAIT);

        await act(async () => {
          fireEvent.click(
            await screen.findByRole("link", { name: "Go to sandboxes" }, WAIT),
          );
        });
        await screen.findByRole(
          "heading",
          { name: "Sandboxes", level: 1 },
          WAIT,
        );

        await act(async () => {
          window.history.back();
        });
        await settle(40);
        const returned = await screen.findByRole(
          "button",
          { name: action },
          WAIT,
        );
        expectPending(returned);

        // A repeated activation after returning sends no second request.
        await act(async () => {
          fireEvent.click(returned);
        });
        await settle(100);
        expect(seen[method]).toBe(1);

        // Hold the refresh that follows the request: the action stays pending
        // until the refresh settles.
        await waitFor(
          () =>
            expect(calls.GetSandbox?.every((call) => call.settled)).not.toBe(
              false,
            ),
          WAIT,
        );
        const readsBefore = calls.GetSandbox?.length ?? 0;
        holdRefresh = true;
        await act(async () => {
          calls[method]![0]!.settle();
        });
        await waitFor(
          () =>
            expect(calls.GetSandbox?.length ?? 0).toBeGreaterThan(readsBefore),
          WAIT,
        );
        const refreshing = await screen.findByRole(
          "button",
          { name: action },
          WAIT,
        );
        expectPending(refreshing);

        const held = (calls.GetSandbox ?? []).filter((call) => !call.settled);
        expect(held.length).toBeGreaterThan(0);
        await act(async () => {
          for (const call of held) call.settle();
        });

        const settled = await screen.findByRole(
          "button",
          { name: nextAction },
          WAIT,
        );
        await waitFor(() => expectActive(settled), WAIT);
      },
      TEST_SETUP_MS + 20_000,
    );
  }
});
