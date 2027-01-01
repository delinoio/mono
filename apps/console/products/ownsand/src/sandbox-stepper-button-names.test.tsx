// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

afterEach(() => {
  cleanup();
});

test("create sandbox stepper buttons name the resource they change", async () => {
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`);
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  const dialog = await screen.findByRole("dialog", {
    name: "Create a sandbox",
  });
  const stepperNames = within(dialog)
    .getAllByRole("button")
    .map((button) => button.getAttribute("aria-label"))
    .filter(
      (name): name is string =>
        name !== null &&
        (name.startsWith("Increase ") || name.startsWith("Decrease ")),
    );
  expect(stepperNames).toEqual([
    "Decrease vCPUs",
    "Increase vCPUs",
    "Decrease memory",
    "Increase memory",
    "Decrease disk",
    "Increase disk",
    "Decrease idle TTL",
    "Increase idle TTL",
    "Decrease maximum TTL",
    "Increase maximum TTL",
  ]);
  for (const name of stepperNames) {
    expect(within(dialog).getByRole("button", { name })).toBeTruthy();
  }
});
