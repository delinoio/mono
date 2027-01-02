// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  calls,
  click,
  openTab,
  renderAccount,
} from "./testing/billing-harness.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { settle } from "./testing/render.tsx";

const deferrals = createDeferralRegistry();

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  // A failed assertion can leave a fake call held.
  deferrals.releaseAll();
  await settle(0);
});

async function pressEscape(dialog: HTMLElement) {
  await act(async () => {
    fireEvent.keyDown(dialog, { key: "Escape" });
  });
  await settle(60);
}

function confirmButton(name: string) {
  return within(screen.getByRole("alertdialog")).getByRole("button", {
    name,
  }) as HTMLButtonElement;
}

interface ConfirmationScenario {
  name: string;
  method: string;
  open(): Promise<{ launch: HTMLElement; confirmName: string }>;
}

const SCENARIOS: ConfirmationScenario[] = [
  {
    name: "DeleteBillingAccount",
    method: "DeleteBillingAccount",
    async open() {
      await openTab("Settings");
      const launch = screen.getByRole("button", {
        name: "Delete billing account",
      });
      return { launch, confirmName: "Delete billing account" };
    },
  },
  {
    name: "RemoveMember",
    method: "RemoveMember",
    async open() {
      await openTab("Members");
      await screen.findByRole("list", { name: "Members" });
      const launch = screen.getByRole("button", {
        name: "Remove Vera Viewer",
      });
      return { launch, confirmName: "Remove member" };
    },
  },
  {
    name: "TransferOwnership",
    method: "TransferOwnership",
    async open() {
      await openTab("Members");
      await screen.findByRole("list", { name: "Members" });
      const launch = screen.getByRole("button", {
        name: "Make owner Adam Admin",
      });
      return { launch, confirmName: "Transfer ownership" };
    },
  },
];

describe.each(SCENARIOS)("$name confirmation", (scenario) => {
  test("stays pending when reopened after dismissal and blocks a second request", async () => {
    const { api } = await renderAccount();
    const held = deferrals.deferNextCall(api, scenario.method);
    const { launch, confirmName } = await scenario.open();

    await click(launch);
    await screen.findByRole("alertdialog");
    await click(confirmButton(confirmName));
    expect(calls(api, scenario.method)).toHaveLength(1);

    await pressEscape(screen.getByRole("alertdialog"));
    expect(screen.queryByRole("alertdialog")).toBeNull();

    await click(launch);
    await screen.findByRole("alertdialog");
    expect(confirmButton(confirmName).disabled).toBe(false);
    expect(confirmButton(confirmName).getAttribute("aria-disabled")).toBe(
      "true",
    );
    await click(confirmButton(confirmName));
    expect(calls(api, scenario.method)).toHaveLength(1);

    await act(async () => {
      held.fail(new ConnectError("backend refused", Code.Unavailable));
    });
    await settle(60);
    expect(confirmButton(confirmName).disabled).toBe(false);
    expect(confirmButton(confirmName).getAttribute("aria-disabled")).toBeNull();
    expect(calls(api, scenario.method)).toHaveLength(1);
  });
});
