// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient, POLL_INTERVAL_MS } from "./api.ts";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, TEST_SETUP_MS } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const LIST_PATH = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const DETAIL_PATH = `${LIST_PATH}/${MOCK_IDS.runningSandbox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

const advance = (ms: number) =>
  act(async () => {
    rs.advanceTimersByTime(ms);
  });

test(
  "opening a newer Deleting list row reconciles a cached running detail and starts its deletion poll",
  async () => {
    rs.useFakeTimers({
      toFake: ["Date", "setInterval", "clearInterval"],
      shouldAdvanceTime: true,
    });
    rs.setSystemTime(Date.UTC(2027, 0, 1));
    let deleting = false;
    const mock = createMockTransport({
      sandboxDisplayState: (sandbox) =>
        deleting && sandbox.sandboxId === MOCK_IDS.runningSandbox
          ? SandboxState.DELETING
          : undefined,
    });
    const counts = { GetSandbox: 0, ListSandboxes: 0, ListDevices: 0 };
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name in counts) {
          counts[method.name as keyof typeof counts] += 1;
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(DETAIL_PATH, {
      transport,
      queryClient: createQueryClient(),
    });

    expect(
      await screen.findByRole("button", { name: "Pause" }, WAIT),
    ).toBeTruthy();
    await screen.findByRole("link", { name: "build-box-1" }, WAIT);
    expect(counts.GetSandbox).toBe(1);

    deleting = true;
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Go to sandboxes" }));
    });
    const rowLink = await screen.findByRole(
      "link",
      { name: shortIdText(MOCK_IDS.runningSandbox) },
      WAIT,
    );
    const row = rowLink.closest("tr");
    expect(row).not.toBeNull();
    expect(within(row!).getByText("Deleting")).toBeTruthy();
    expect(counts.ListSandboxes).toBeGreaterThan(0);
    expect(counts.ListDevices).toBeGreaterThan(0);

    await act(async () => {
      fireEvent.click(rowLink);
    });
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Pause" })).toBeNull();
      expect(screen.getByText("Deleting")).toBeTruthy();
    }, WAIT);
    // The detail read reconciles the stale running cache at once.
    await waitFor(() => expect(counts.GetSandbox).toBeGreaterThan(1), WAIT);

    // Leaving the detail open runs the three-second deletion poll.
    const beforePoll = counts.GetSandbox;
    await advance(POLL_INTERVAL_MS);
    await waitFor(
      () => expect(counts.GetSandbox).toBeGreaterThan(beforePoll),
      WAIT,
    );
    expect(screen.queryByRole("button", { name: "Pause" })).toBeNull();
    expect(screen.getByText("Deleting")).toBeTruthy();

    // A tab return after the 10 s stale time keeps the deleting detail and
    // does not bring back the obsolete running action.
    rs.setSystemTime(Date.now() + 11_000);
    const beforeTabReturn = counts.GetSandbox;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(
      () => expect(counts.GetSandbox).toBeGreaterThan(beforeTabReturn),
      WAIT,
    );
    expect(screen.queryByRole("button", { name: "Pause" })).toBeNull();
    expect(screen.getByText("Deleting")).toBeTruthy();
  },
  TEST_SETUP_MS + 5 * WAIT.timeout,
);
