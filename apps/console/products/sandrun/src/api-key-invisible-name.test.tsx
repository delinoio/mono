// SPDX-License-Identifier: Apache-2.0
// A name of only U+200B ZERO WIDTH SPACE renders as nothing: the create form
// must reject it, and a stored key with such a name must show its key ID.
import { afterEach, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, within } from "@testing-library/react";
import {
  cleanupApiKeys,
  personalKey,
  renderApiKeys,
} from "./api-key-test-support.tsx";

const INVISIBLE_NAME = "\u200b";
const KEY_ID = "0193b000-0000-7000-8000-000000000081";
const PREFIX = "sandrun_2aBc";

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

describe("API key names with no visible characters", () => {
  test("rejects a name of only U+200B without creating a key", async () => {
    queryClient = await renderApiKeys([]);
    await click(screen.getByRole("button", { name: "Create API key" }));
    const dialog = within(await screen.findByRole("dialog"));
    const input = dialog.getByRole<HTMLInputElement>("textbox", {
      name: /^Name/,
    });
    await act(async () => {
      fireEvent.input(input, { target: { value: INVISIBLE_NAME } });
    });
    await click(dialog.getByRole("button", { name: "Create key" }));

    expect(input.value).toBe(INVISIBLE_NAME);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(dialog.getByText(/Enter a name of 1 to 64 characters/)).toBeTruthy();
    expect(
      screen.getByRole("dialog", { name: "Create a personal API key" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("dialog", { name: "Your new personal API key" }),
    ).toBeNull();
  });

  test("shows the key ID for a stored key with no visible name", async () => {
    queryClient = await renderApiKeys([
      personalKey(KEY_ID, INVISIBLE_NAME, PREFIX),
    ]);

    const list = screen.getByRole("list", { name: "Personal API keys" });
    expect(within(list).getByText(`${KEY_ID} · Active`)).toBeTruthy();
    const revoke = within(list).getByRole("button", {
      name: `Revoke ${KEY_ID} (${PREFIX}…)`,
    });
    await click(revoke);
    const dialog = within(await screen.findByRole("alertdialog"));
    expect(dialog.getByText(`Revoke ${KEY_ID} (${PREFIX}…)?`)).toBeTruthy();
  });
});
