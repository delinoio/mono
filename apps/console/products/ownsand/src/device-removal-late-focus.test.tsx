// SPDX-License-Identifier: Apache-2.0
// A device removal that was confirmed and then dismissed with Escape can
// still succeed in the background. The detail page keeps the current route,
// and when the late refresh removes the focused Remove device button, focus
// moves to the page heading unless another control holds it.
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DETAIL_PATH = `${DEVICES_PATH}/${MOCK_IDS.buildBox}`;
const REMOVE = { name: "Remove device" };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Opens the removal confirmation by keyboard and confirms while the response is held. */
async function confirmHeldRemoval() {
  const held = holdingTransport(
    ["RemoveDevice"],
    () => true,
    createMockTransport({ userId: ADMIN }),
  );
  renderConsole(DETAIL_PATH, { transport: held.transport, userId: ADMIN });
  const opener = await screen.findByRole("button", REMOVE, WAIT);
  await act(async () => {
    opener.focus();
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", REMOVE));
  });
  await waitFor(() => expect(held.calls.RemoveDevice).toHaveLength(1), WAIT);
  return { held, opener, dialog };
}

/** Dismisses the pending confirmation and waits for the focus return to the opener. */
async function dismissPendingRemoval(dialog: HTMLElement, opener: HTMLElement) {
  await act(async () => {
    fireEvent.keyDown(dialog, { key: "Escape" });
  });
  await waitFor(
    () => expect(screen.queryByRole("alertdialog")).toBeNull(),
    WAIT,
  );
  await waitFor(() => expect(document.activeElement).toBe(opener), WAIT);
  expect(window.location.pathname).toBe(DETAIL_PATH);
}

test(
  "moves focus to the device heading when a late removal removes the focused opener",
  async () => {
    const { held, opener, dialog } = await confirmHeldRemoval();
    await dismissPendingRemoval(dialog, opener);

    await act(async () => {
      held.calls.RemoveDevice![0]!.settle();
    });
    await waitFor(() => expect(opener.isConnected).toBe(false), WAIT);
    await waitFor(() => {
      const heading = screen.getByRole("heading", {
        level: 1,
        name: "Device",
      });
      expect(document.activeElement).toBe(heading);
    }, WAIT);
    expect(window.location.pathname).toBe(DETAIL_PATH);
    expect(screen.getByText("Removed", { exact: true })).toBeTruthy();
    // The heading is a focus target and not a Tab stop.
    expect(document.activeElement?.getAttribute("tabindex")).toBe("-1");
  },
  3 * WAIT.timeout + 3_000,
);

test(
  "keeps focus on another control when a late removal removes the opener",
  async () => {
    const { held, opener, dialog } = await confirmHeldRemoval();
    await dismissPendingRemoval(dialog, opener);
    const breadcrumb = screen.getByRole("link", { name: "Device list" });
    await act(async () => {
      breadcrumb.focus();
    });
    expect(document.activeElement).toBe(breadcrumb);

    await act(async () => {
      held.calls.RemoveDevice![0]!.settle();
    });
    await waitFor(() => expect(opener.isConnected).toBe(false), WAIT);
    await settle(60);
    expect(document.activeElement).toBe(breadcrumb);
    expect(window.location.pathname).toBe(DETAIL_PATH);
  },
  3 * WAIT.timeout + 3_000,
);
