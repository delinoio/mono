// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { expect } from "e2e";

const ACME = "0193a000-0000-7000-8000-000000000001";

describe("sandbox state filter", () => {
  for (const state of [SandboxState.UNSPECIFIED, 99 as SandboxState]) {
    test(`rejects explicit state ${state}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/sandbox-idempotency.html");
      await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();
      const result = await browser.evaluate(
        (state) => window.listSandboxesForFilterTest({ state }),
        state,
      );
      expect(result).toEqual({
        code: Code.InvalidArgument,
        rawMessage: "invalid state: must be a sandbox state",
      });
    });
  }

  test("reflects the selected state in Show ended sandboxes", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${ACME}/sandboxes`);
    const ended = screen.getByRole("checkbox", "Show ended sandboxes");
    await expect(screen.getByText("Paused")).toBeVisible();
    await expect(ended).not.toBeChecked();

    await ended.tap();
    await expect(ended).toBeChecked();

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "Deleted").tap();
    await expect(ended).toBeChecked();
    await expect(ended).toBeDisabled();
    await app.screenshot("state-filter-deleted");

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "Paused").tap();
    await expect(ended).not.toBeChecked();
    await expect(ended).toBeDisabled();

    await screen.getByRole("combobox", "State").tap();
    await screen.getByRole("option", "All states").tap();
    await expect(ended).toBeEnabled();
    await expect(ended).toBeChecked();
  });
});
