// SPDX-License-Identifier: Apache-2.0
// Cancelling the create form discards the name and the expiry choice, so the
// next form starts from the 90-day default.
import { afterEach, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { cleanupApiKeys, renderApiKeys } from "./api-key-test-support.tsx";

let queryClient: QueryClient | undefined;

afterEach(async () => {
  await cleanupApiKeys(queryClient);
  queryClient = undefined;
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

describe("API key create form after Cancel", () => {
  test("starts again with an empty name and the 90-day expiry", async () => {
    queryClient = await renderApiKeys([]);

    await click(screen.getByRole("button", { name: "Create API key" }));
    let dialog = within(await screen.findByRole("dialog"));
    expect(
      dialog.getByRole("combobox", { name: "Expires after" }).textContent,
    ).toContain("90 days");

    await act(async () => {
      fireEvent.change(dialog.getByRole("textbox", { name: /^Name/ }), {
        target: { value: "ci-agent" },
      });
    });
    await click(dialog.getByRole("combobox", { name: "Expires after" }));
    await click(await screen.findByRole("option", { name: "Never" }));
    expect(
      dialog.getByRole("combobox", { name: "Expires after" }).textContent,
    ).toContain("Never");

    await click(dialog.getByRole("button", { name: "Cancel" }));
    await click(screen.getByRole("button", { name: "Create API key" }));
    dialog = within(await screen.findByRole("dialog"));
    expect(
      (dialog.getByRole("textbox", { name: /^Name/ }) as HTMLInputElement)
        .value,
    ).toBe("");
    expect(
      dialog.getByRole("combobox", { name: "Expires after" }).textContent,
    ).toContain("90 days");
  });
});
