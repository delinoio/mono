// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import {
  openTab,
  renderAccount,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import { ADMIN } from "./testing/fake-api.ts";

setupBillingTest();

describe("billing settings Save actions", () => {
  test("names each Save button for the form it submits", async () => {
    await renderAccount(ADMIN);
    await openTab("Settings");

    for (const [formName, saveName] of [
      ["Name", "Save Name"],
      ["Automatic top-up", "Save Automatic top-up"],
      ["Low-balance alert", "Save Low-balance alert"],
    ] as const) {
      const form = await screen.findByRole("form", { name: formName });
      const save = within(form).getByRole("button", { name: saveName });
      expect(save.textContent).toBe("Save");
    }
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });
});
