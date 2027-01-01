// SPDX-License-Identifier: Apache-2.0
// Keyboard focus when a failed snapshot or template deletion keeps its
// confirmation open for a retry.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe.each([
  {
    name: "snapshot",
    path: `/orgs/${MOCK_IDS.acme}/snapshots`,
    opener: `Delete snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
    confirm: "Delete snapshot",
    method: "DeleteSnapshot",
  },
  {
    name: "template",
    path: `/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`,
    opener: `Delete template node-24-toolchain from snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
    confirm: "Delete template",
    method: "DeleteTemplate",
  },
] as const)("$name deletion confirmation", (flow) => {
  test(
    "keeps a keyboard focus target inside the alert while the request runs and after it fails",
    async () => {
      const held = holdingTransport([flow.method]);
      onFixtureTeardown(held.releaseAll);
      renderConsole(flow.path, {
        transport: held.transport,
        queryClient: new QueryClient({
          defaultOptions: {
            queries: { retry: false },
            mutations: { retry: false },
          },
        }),
      });

      const opener = await screen.findByRole(
        "button",
        { name: flow.opener },
        WAIT,
      );
      await act(async () => {
        opener.focus();
        // A click event is what Enter on a native button produces.
        fireEvent.click(opener);
      });
      const dialog = await screen.findByRole("alertdialog", {}, WAIT);
      const cancel = within(dialog).getByRole("button", { name: "Cancel" });
      await waitFor(() => expect(document.activeElement).toBe(cancel), WAIT);
      await act(async () => {
        // The alert traps Tab at its answer buttons: Shift+Tab on the first
        // answer wraps to the confirmation, as forward Tab reaches it.
        fireEvent.keyDown(cancel, { key: "Tab", shiftKey: true });
      });
      const confirm = within(dialog).getByRole("button", {
        name: flow.confirm,
      }) as HTMLButtonElement;
      expect(document.activeElement).toBe(confirm);

      await act(async () => {
        fireEvent.keyDown(confirm, { key: "Enter" });
        fireEvent.click(confirm);
      });
      await waitFor(
        () => expect(held.calls[flow.method]).toHaveLength(1),
        WAIT,
      );

      // While the request is pending, the focused confirmation must stay a
      // focus target inside the alert. A native disabled attribute makes a
      // browser drop the focus to the document body.
      expect(dialog.contains(document.activeElement)).toBe(true);
      expect(document.activeElement).toBe(confirm);
      expect(confirm.disabled).toBe(false);
      expect(confirm.getAttribute("aria-disabled")).toBe("true");

      // A second activation while pending sends no request.
      await act(async () => {
        fireEvent.keyDown(confirm, { key: "Enter" });
        fireEvent.click(confirm);
      });
      await settle(30);
      expect(held.calls[flow.method]).toHaveLength(1);

      await act(async () => {
        held.calls[flow.method]![0]!.settle(
          new ConnectError("the request failed", Code.Unavailable),
        );
      });
      await waitFor(() => {
        expect(dialog.querySelector(".notice-error")).not.toBeNull();
      }, WAIT);

      // The error makes the retry available and keeps the focus inside the
      // alert on the confirmation.
      expect(confirm.disabled).toBe(false);
      expect(confirm.getAttribute("aria-disabled")).not.toBe("true");
      expect(document.activeElement).toBe(confirm);

      // Tab stays inside the alert dialog.
      await act(async () => {
        fireEvent.keyDown(confirm, { key: "Tab" });
      });
      expect(document.activeElement).toBe(cancel);
      expect(dialog.contains(document.activeElement)).toBe(true);
    },
    TEST_SETUP_MS + 4 * WAIT.timeout,
  );
});
