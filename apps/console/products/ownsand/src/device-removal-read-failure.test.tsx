// SPDX-License-Identifier: Apache-2.0
// A confirmed removal must stay in effect when the device reads that follow
// it fail with a transient error: the device leaves the active list, and the
// detail page keeps the removed tombstone without a removal action.
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DETAIL_PATH = `${DEVICES_PATH}/${MOCK_IDS.buildBox}`;
const REMOVE = { name: "Remove device" };
const REFRESH_NOTICE = /The last refresh failed/;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

test(
  "keeps a confirmed removal when the following device reads fail",
  async () => {
    const mock = createMockTransport({ userId: ADMIN });
    let failReads = false;
    const seen: Record<string, number> = {};
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const name = method.name;
        seen[name] = (seen[name] ?? 0) + 1;
        if (failReads && (name === "GetDevice" || name === "ListDevices")) {
          throw new ConnectError("read failed", Code.Internal);
        }
        const response = await mock.unary(method, ...rest);
        if (name === "RemoveDevice") failReads = true;
        return response;
      },
    };
    renderConsole(DEVICES_PATH, { transport, userId: ADMIN });

    fireEvent.click(
      await screen.findByRole("link", { name: "build-box-1" }, WAIT),
    );
    await waitFor(
      () => expect(window.location.pathname).toBe(DETAIL_PATH),
      WAIT,
    );
    fireEvent.click(await screen.findByRole("button", REMOVE, WAIT));
    const dialog = await screen.findByRole("alertdialog", {}, WAIT);
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", REMOVE));
    });
    await waitFor(
      () => expect(window.location.pathname).toBe(DEVICES_PATH),
      WAIT,
    );

    // The list refresh fails, but the removed device leaves the inventory.
    await waitFor(() => expect(seen.ListDevices).toBeGreaterThan(1), WAIT);
    await screen.findByText(REFRESH_NOTICE, {}, WAIT);
    expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();
    expect(screen.getByRole("link", { name: "studio-mac" })).toBeTruthy();

    // Going back to the removed device keeps its confirmed tombstone.
    await act(async () => {
      window.history.back();
    });
    await settle(20);
    await waitFor(
      () => expect(window.location.pathname).toBe(DETAIL_PATH),
      WAIT,
    );
    await screen.findByText(REFRESH_NOTICE, {}, WAIT);
    expect(screen.getByText("Removed")).toBeTruthy();
    expect(screen.queryByRole("button", REMOVE)).toBeNull();
    expect(seen.RemoveDevice).toBe(1);
  },
  5 * WAIT.timeout,
);
