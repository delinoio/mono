// SPDX-License-Identifier: Apache-2.0
// A terminal ListApiKeys error replaces the API key rows, so the All keys and
// Active filters must not keep advertising counts from a list that is gone.
import { afterEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { focusManager } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

const NOT_FOUND_MESSAGE =
  "This item was not found, or you no longer have access to it.";

afterEach(() => {
  cleanup();
  focusManager.setFocused(undefined);
});

async function refocusWindow() {
  await act(async () => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
}

/** Two active keys in Acme whose list fails while `failNextList` is true. */
function failingListTransport(initialFailure: boolean) {
  const mock = createMockTransport({ extraApiKeys: 1 });
  let failNextList = initialFailure;
  let listRequests = 0;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListApiKeys") {
        listRequests += 1;
        if (failNextList) {
          throw new ConnectError("the list is gone", Code.NotFound);
        }
      }
      return mock.unary(method, ...rest);
    },
  };
  return {
    transport,
    listRequests: () => listRequests,
    setFailNextList: (fail: boolean) => {
      failNextList = fail;
    },
  };
}

async function expectUnavailableCounts() {
  expect(await screen.findByText(NOT_FOUND_MESSAGE, {}, WAIT)).toBeTruthy();
  expect(screen.queryByRole("list", { name: "API keys" })).toBeNull();
  expect(screen.getByRole("radio", { name: "All keys (—)" })).toBeTruthy();
  expect(screen.getByRole("radio", { name: "Active (—)" })).toBeTruthy();
  expect(screen.queryByRole("radio", { name: "All keys (2)" })).toBeNull();
  expect(screen.queryByRole("radio", { name: "Active (2)" })).toBeNull();
}

async function expectRestoredCounts() {
  expect(
    await screen.findByRole("radio", { name: "All keys (2)" }, WAIT),
  ).toBeTruthy();
  expect(screen.getByRole("radio", { name: "Active (2)" })).toBeTruthy();
  expect(
    await screen.findByRole("list", { name: "API keys" }, WAIT),
  ).toBeTruthy();
  expect(screen.queryByText(NOT_FOUND_MESSAGE)).toBeNull();
}

describe("API key filter counts after a terminal list error", () => {
  test(
    "hides the discarded counts while not_found replaces the rows and restores them on the next refresh",
    async () => {
      const { transport, listRequests, setFailNextList } =
        failingListTransport(false);

      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
      await expectRestoredCounts();

      // A stale window-focus refresh reports the list as gone. The terminal
      // error replaces the rows, so the filter counts cannot use them.
      setFailNextList(true);
      await refocusWindow();
      await waitFor(() => expect(listRequests()).toBe(2), WAIT);
      await expectUnavailableCounts();

      // A later window-focus refresh succeeds and restores the list and counts.
      setFailNextList(false);
      await refocusWindow();
      await waitFor(() => expect(listRequests()).toBe(3), WAIT);
      await expectRestoredCounts();
    },
    WAIT.timeout * 2 + TEST_SETUP_MS,
  );

  test(
    "shows unavailable counts instead of zeros when the first load fails",
    async () => {
      const { transport, listRequests, setFailNextList } =
        failingListTransport(true);

      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
      await waitFor(() => expect(listRequests()).toBe(1), WAIT);
      await expectUnavailableCounts();
      expect(screen.queryByRole("radio", { name: "All keys (0)" })).toBeNull();
      expect(screen.queryByRole("radio", { name: "Active (0)" })).toBeNull();

      // A later successful refresh restores the list and its counts.
      setFailNextList(false);
      await refocusWindow();
      await waitFor(() => expect(listRequests()).toBe(2), WAIT);
      await expectRestoredCounts();
    },
    WAIT.timeout * 2 + TEST_SETUP_MS,
  );
});
