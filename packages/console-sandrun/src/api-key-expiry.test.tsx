// SPDX-License-Identifier: Apache-2.0
// A key whose expiry passes while the page is open leaves the Active filter
// and shows as expired without a reload.
import { afterEach, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import {
  cleanupApiKeys,
  personalKey,
  renderApiKeys,
} from "./api-key-test-support.tsx";

const SOON_ID = "0193b000-0000-7000-8000-0000000000b1";
const LATER_ID = "0193b000-0000-7000-8000-0000000000b2";
const EXPIRY_DELAY_MS = 1_200;
const WAIT = { timeout: 5_000 };

let queryClient: QueryClient | undefined;

afterEach(async () => {
  await cleanupApiKeys(queryClient);
  queryClient = undefined;
});

async function chooseFilter(name: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("radio", { name }));
  });
}

describe("API key expiry while the page is open", () => {
  test("drops an expired key from the Active filter and labels it expired", async () => {
    queryClient = await renderApiKeys([
      personalKey(
        SOON_ID,
        "short-lived",
        "sandrun_soon",
        Date.now() + EXPIRY_DELAY_MS,
      ),
      personalKey(
        LATER_ID,
        "long-lived",
        "sandrun_late",
        Date.now() + 3_600_000,
      ),
    ]);
    await chooseFilter("Active");
    expect(screen.getByText("short-lived · Active")).toBeTruthy();
    expect(screen.getByText("long-lived · Active")).toBeTruthy();

    await waitFor(
      () => expect(screen.queryByText("short-lived · Active")).toBeNull(),
      WAIT,
    );
    // The filter drops the key. The other keys keep their state.
    expect(screen.queryByText(/short-lived/)).toBeNull();
    expect(screen.getByText("long-lived · Active")).toBeTruthy();

    await chooseFilter("All keys");
    expect(screen.getByText("short-lived · Expired")).toBeTruthy();
    expect(screen.getByText("long-lived · Active")).toBeTruthy();
    // An expired key keeps its Revoke action.
    expect(
      screen.getByRole("button", { name: /^Revoke short-lived/ }),
    ).toBeTruthy();
  });
});
