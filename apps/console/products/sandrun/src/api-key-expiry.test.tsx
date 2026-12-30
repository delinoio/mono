// SPDX-License-Identifier: Apache-2.0
// A key whose expiry passes while the page is open leaves the Active filter
// and shows as expired without a reload.
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen } from "@testing-library/react";
import {
  cleanupApiKeys,
  personalKey,
  renderApiKeys,
} from "./api-key-test-support.tsx";

const SOON_ID = "0193b000-0000-7000-8000-0000000000b1";
const LATER_ID = "0193b000-0000-7000-8000-0000000000b2";
// Longer than `testTimeout`, so the key cannot expire while a slow runner
// still renders the page. The fake clock then skips the rest of the time.
const EXPIRY_DELAY_MS = 5 * 60_000;
// The page arms its expiry timer slightly after the expiry.
const PAST_EXPIRY_MS = EXPIRY_DELAY_MS + 1_000;

let queryClient: QueryClient | undefined;

afterEach(async () => {
  await cleanupApiKeys(queryClient);
  queryClient = undefined;
  rs.useRealTimers();
});

async function chooseFilter(name: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("radio", { name }));
  });
}

describe("API key expiry while the page is open", () => {
  test("drops an expired key from the Active filter and labels it expired", async () => {
    // The fake clock follows the real one, so that rendering and the Testing
    // Library queries work, and can jump to the expiry.
    rs.useFakeTimers({
      toFake: ["Date", "setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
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

    await act(async () => {
      await rs.advanceTimersByTimeAsync(PAST_EXPIRY_MS);
    });
    expect(screen.queryByText("short-lived · Active")).toBeNull();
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
