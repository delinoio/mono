// SPDX-License-Identifier: Apache-2.0
// A confirmed revocation removes the row's Revoke action, so focus moves to
// a remaining Revoke action or the page heading instead of the body.
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import {
  cleanupApiKeys,
  personalKey,
  renderApiKeys,
} from "./api-key-test-support.tsx";
import {
  click,
  holdDialogExit,
  settle,
  waitForDialogExit,
} from "./test-support.tsx";

const EXPIRED_ID = "0193b000-0000-7000-8000-0000000000c1";
const REVOKED_ID = "0193b000-0000-7000-8000-0000000000c2";
const TABBABLE_SELECTOR =
  'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])';

let queryClient: QueryClient | undefined;

afterEach(async () => {
  await cleanupApiKeys(queryClient);
  queryClient = undefined;
});

/** Moves focus to the next tabbable element, as Tab does in the browser. */
async function pressTab() {
  const elements = Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

async function openFirstRevoke(name: RegExp) {
  const opener = screen.getByRole<HTMLButtonElement>("button", { name });
  await act(async () => {
    opener.focus();
  });
  await click(opener);
  const dialog = screen.getByRole("alertdialog");
  return {
    dialog,
    confirm: within(dialog).getByRole("button", { name: "Revoke key" }),
  };
}

async function confirmRevoke(name: RegExp) {
  const { confirm } = await openFirstRevoke(name);
  await click(confirm);
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await settle();
}

function renderMixedKeys() {
  return renderApiKeys([
    personalKey(
      EXPIRED_ID,
      "expired-key",
      "sandrun_exp1",
      Date.now() - 3_600_000,
    ),
    {
      ...personalKey(REVOKED_ID, "revoked-key", "sandrun_rev1"),
      state: ApiKeyState.REVOKED,
    },
  ]);
}

describe("API key revocation focus", () => {
  test("returns focus to the next Revoke action after the opener disappears", async () => {
    queryClient = await renderMixedKeys();

    await confirmRevoke(/^Revoke claude-on-laptop/);

    expect(
      screen.queryByRole("button", { name: /^Revoke claude-on-laptop/ }),
    ).toBeNull();
    const remaining = screen.getByRole("button", {
      name: /^Revoke expired-key/,
    });
    expect(document.activeElement).toBe(remaining);
    await pressTab();
    expect(document.activeElement).not.toBe(document.body);
  });

  test("returns focus to an earlier Revoke action when the last action disappears", async () => {
    queryClient = await renderMixedKeys();

    await confirmRevoke(/^Revoke expired-key/);

    expect(
      screen.queryByRole("button", { name: /^Revoke expired-key/ }),
    ).toBeNull();
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: /^Revoke claude-on-laptop/ }),
    );
  });

  test("restores focus while the exiting dialog is still mounted", async () => {
    queryClient = await renderMixedKeys();
    const { dialog, confirm } = await openFirstRevoke(
      /^Revoke claude-on-laptop/,
    );
    const endExit = holdDialogExit(dialog);

    await click(confirm);
    await waitForDialogExit(dialog);

    const remaining = screen.getByRole("button", {
      name: /^Revoke expired-key/,
    });
    expect(dialog.isConnected).toBe(true);
    expect(document.activeElement).toBe(remaining);

    await endExit();
    expect(document.activeElement).toBe(remaining);
  });

  test("moves focus to the page heading when no Revoke action remains", async () => {
    queryClient = await renderApiKeys([]);

    await confirmRevoke(/^Revoke claude-on-laptop/);

    expect(screen.queryByRole("button", { name: /^Revoke / })).toBeNull();
    expect(document.activeElement).toBe(
      screen.getByRole("heading", { level: 1 }),
    );
  });
});
