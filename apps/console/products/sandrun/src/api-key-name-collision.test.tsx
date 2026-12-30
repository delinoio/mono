// SPDX-License-Identifier: Apache-2.0
// Personal API keys whose names differ only by interior whitespace render the
// same text, so their rows, Revoke buttons and confirmations need the key ID.
import { afterEach, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, within } from "@testing-library/react";
import {
  cleanupApiKeys,
  personalKey,
  renderApiKeys,
} from "./api-key-test-support.tsx";

const FIRST_ID = "0193b000-0000-7000-8000-0000000000a1";
const SECOND_ID = "0193b000-0000-7000-8000-0000000000a2";
const PREFIX = "sandrun_aBcD";

let queryClient: QueryClient | undefined;

afterEach(async () => {
  await cleanupApiKeys(queryClient);
  queryClient = undefined;
});

describe("API key names that differ only by whitespace", () => {
  test("identify both keys by ID in the rows, the button names and the confirmation", async () => {
    queryClient = await renderApiKeys([
      personalKey(FIRST_ID, "Two spaces", PREFIX),
      personalKey(SECOND_ID, "Two  spaces", PREFIX),
    ]);

    const list = screen.getByRole("list", { name: "Personal API keys" });
    expect(within(list).getAllByText(`Key ID: ${FIRST_ID}`)).toHaveLength(1);
    expect(within(list).getAllByText(`Key ID: ${SECOND_ID}`)).toHaveLength(1);
    const second = within(list).getByRole("button", {
      name: new RegExp(`Revoke Two\\s+spaces .*${SECOND_ID}`),
    });
    expect(
      within(list).getByRole("button", {
        name: new RegExp(`Revoke Two\\s+spaces .*${FIRST_ID}`),
      }),
    ).toBeTruthy();

    await act(async () => {
      fireEvent.click(second);
    });
    const dialog = within(await screen.findByRole("alertdialog"));
    expect(dialog.getByText(new RegExp(SECOND_ID))).toBeTruthy();
    expect(dialog.queryByText(new RegExp(FIRST_ID))).toBeNull();
  });

  test("keep the ordinary wording for keys with different names", async () => {
    queryClient = await renderApiKeys([
      personalKey(FIRST_ID, "Two spaces", PREFIX),
      personalKey(SECOND_ID, "Two spacess", PREFIX),
    ]);

    const list = screen.getByRole("list", { name: "Personal API keys" });
    expect(within(list).queryByText(/Key ID:/)).toBeNull();
  });

  test("ignore whitespace at the edges of a name", async () => {
    queryClient = await renderApiKeys([
      personalKey(FIRST_ID, "Edge", PREFIX),
      personalKey(SECOND_ID, " Edge ", PREFIX),
    ]);

    const list = screen.getByRole("list", { name: "Personal API keys" });
    expect(within(list).getAllByText(/Key ID:/)).toHaveLength(2);
  });
});
