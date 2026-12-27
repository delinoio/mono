// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";
import {
  SandboxDeleteOutcome,
  sandboxDeleteTransport,
} from "../e2e/sandbox-delete-mock.ts";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const LIST = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const DETAIL_PATH = `${LIST}/${MOCK_IDS.runningSandbox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** The delete fixture, counting the `ListSandboxes` requests of the page. */
function countingFixture(outcome: SandboxDeleteOutcome) {
  const base = sandboxDeleteTransport(createMockTransport, outcome);
  const counts = { lists: 0 };
  const transport: Transport = {
    ...base,
    async unary(method, ...rest) {
      if (method.name === "ListSandboxes") counts.lists += 1;
      return base.unary(method, ...rest);
    },
  };
  return { transport, counts };
}

/**
 * Opens the list of the console's production query client (10 s staleness),
 * follows the running sandbox to its page and confirms its deletion, whose
 * request fails with a deadline. Returns once the confirmation settled.
 */
async function deleteWithDeadline(outcome: SandboxDeleteOutcome) {
  const { transport, counts } = countingFixture(outcome);
  renderConsole(LIST, { transport, queryClient: createQueryClient() });
  const row = await screen.findByRole(
    "link",
    { name: new RegExp(MOCK_IDS.runningSandbox.slice(-4)) },
    WAIT,
  );
  expect(counts.lists).toBe(1);
  await act(async () => {
    fireEvent.click(row);
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete" }, WAIT),
    );
  });
  const dialog = await screen.findByRole("alertdialog", undefined, WAIT);
  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Delete sandbox" }),
    );
  });
  await waitFor(
    () => expect(window.sandboxDeleteFixture.readCounts().deletes).toBe(1),
    WAIT,
  );
  await settle(200);
  return counts;
}

async function returnToList() {
  await act(async () => {
    fireEvent.click(await screen.findByRole("link", { name: "Sandboxes" }));
  });
  await screen.findByRole("heading", { name: "Sandboxes", level: 1 }, WAIT);
}

test(
  "a delete that timed out but ended the sandbox refreshes the list at once",
  async () => {
    const counts = await deleteWithDeadline(SandboxDeleteOutcome.Immediate);
    expect(window.location.pathname).toBe(DETAIL_PATH);

    // The list was fresh within its 10 s staleness; only an invalidation
    // makes the return to it send a new request.
    await returnToList();
    await waitFor(() => expect(counts.lists).toBeGreaterThan(1), WAIT);
  },
  3 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "a delete that timed out while the sandbox is deleting refreshes the list at once",
  async () => {
    const counts = await deleteWithDeadline(SandboxDeleteOutcome.Delayed);
    expect(window.location.pathname).toBe(DETAIL_PATH);
    expect(
      window.sandboxDeleteFixture.readCounts().detailReadsAfterDelete,
    ).toBe(1);

    await returnToList();
    await waitFor(() => expect(counts.lists).toBeGreaterThan(1), WAIT);
  },
  3 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "a delete that timed out while the sandbox still runs keeps the fresh list",
  async () => {
    const counts = await deleteWithDeadline(SandboxDeleteOutcome.StillRunning);
    expect(window.location.pathname).toBe(DETAIL_PATH);

    await returnToList();
    await settle(200);
    expect(counts.lists).toBe(1);
  },
  3 * WAIT.timeout + TEST_SETUP_MS,
);
