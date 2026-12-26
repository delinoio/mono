// SPDX-License-Identifier: Apache-2.0
// An auto-following list must not send a continuation token that the server
// rejected again, also when the restart from the first page fails.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { invalidateServices } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 20_000 };
const TEST_TIMEOUT_MS = 60_000;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  // The toaster is module state outside the rendered tree.
  toast.dismiss();
});

/**
 * Records the `page_token` of every request of the method and serves one row on
 * the first page. Each first page gets its own continuation token, and the
 * server rejects the token of the first one with `invalid_argument`. While
 * `state.failFirstPage` is set, a first page fails with `unavailable`.
 */
function staleTokenTransport(method: string, mock: Transport) {
  const state = { tokens: [] as string[], failFirstPage: false };
  let firstPages = 0;
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      const send = (request: typeof input) =>
        mock.unary(m, signal, timeout, header, request, contextValues);
      if (m.name !== method) return send(input);

      const request = input as typeof input & { pageToken: string };
      state.tokens.push(request.pageToken);
      const [token = "", firstPage] = request.pageToken.split("#");
      if (request.pageToken === "") {
        if (state.failFirstPage) {
          throw new ConnectError("the page failed", Code.Unavailable);
        }
      } else if (firstPage === "1") {
        throw new ConnectError("invalid page token", Code.InvalidArgument);
      }
      const response = await send({
        ...request,
        pageSize: token === "" ? 1 : 200,
        pageToken: token,
      });
      const message = response.message as unknown as { nextPageToken: string };
      if (request.pageToken === "" && message.nextPageToken !== "") {
        firstPages += 1;
        message.nextPageToken += `#${firstPages}`;
      }
      return response;
    },
  };
  return { transport, state };
}

const lastTryAgain = () =>
  screen.getAllByRole("button", { name: "Try again" }).at(-1)!;

const click = (element: HTMLElement) =>
  act(async () => {
    fireEvent.click(element);
  });

describe("enrollment tokens after the server rejects a continuation token", () => {
  const notShown = "Some enrollment tokens are not shown yet.";
  const rows = () =>
    within(
      screen.getByRole("list", { name: "Enrollment tokens" }),
    ).getAllByRole("listitem");

  /** Opens the list and waits until the server rejects the second page. */
  async function openRejectedList() {
    const { transport, state } = staleTokenTransport(
      "ListEnrollmentTokens",
      createMockTransport({ extraEnrollmentTokens: 1 }),
    );
    const { queryClient } = renderConsole(
      `/orgs/${MOCK_IDS.acme}/enrollment-tokens`,
      { transport },
    );
    await screen.findByText(notShown, {}, WAIT);
    const rejected = state.tokens[1]!;
    expect(state.tokens).toEqual(["", rejected]);
    expect(rows()).toHaveLength(1);
    state.tokens.length = 0;
    return { state, queryClient, rejected };
  }

  /** Expects the loaded row with both notices after the failed restart. */
  async function expectFailedRestart() {
    await screen.findByText(/The last refresh failed/, {}, WAIT);
    // Lets an automatic next-page request start, if one would.
    await settle(60);
    expect(screen.getByText(/The last refresh failed/)).toBeTruthy();
    expect(screen.getByText(notShown)).toBeTruthy();
    expect(lastTryAgain()).toBeTruthy();
    expect(rows()).toHaveLength(1);
  }

  /** Restarts successfully and expects the list to follow the new token. */
  async function recover(
    state: { tokens: string[]; failFirstPage: boolean },
    rejected: string,
  ) {
    state.tokens.length = 0;
    state.failFirstPage = false;
    await click(lastTryAgain());
    await waitFor(() => expect(rows()).toHaveLength(2), WAIT);
    expect(state.tokens).toHaveLength(2);
    expect(state.tokens[0]).toBe("");
    expect(state.tokens[1]).not.toBe("");
    expect(state.tokens[1]).not.toBe(rejected);
    await waitFor(() => expect(screen.queryByText(notShown)).toBeNull(), WAIT);
    expect(screen.queryByText(/The last refresh failed/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  }

  test(
    "does not send the token again after Try again fails on the first page",
    async () => {
      const { state, rejected } = await openRejectedList();

      state.failFirstPage = true;
      await click(lastTryAgain());
      await expectFailedRestart();
      expect(state.tokens).toEqual([""]);

      await recover(state, rejected);
    },
    TEST_TIMEOUT_MS,
  );

  test(
    "does not send the token again after an invalidation fails on the first page",
    async () => {
      const { state, queryClient, rejected } = await openRejectedList();

      state.failFirstPage = true;
      await act(() => invalidateServices(queryClient, DeviceService));
      await expectFailedRestart();
      expect(state.tokens).toEqual([""]);

      await recover(state, rejected);
    },
    TEST_TIMEOUT_MS,
  );
});

describe("snapshot picker after the server rejects a continuation token", () => {
  const notShown = "Some snapshots are not shown yet.";

  async function openDialog() {
    await click(
      await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
    );
    return screen.findByRole("dialog", {}, WAIT);
  }

  test(
    "does not send the token again from a page that mounts after the failed restart",
    async () => {
      const { transport, state } = staleTokenTransport(
        "ListSnapshots",
        createMockTransport({ extraSnapshots: 1 }),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      const dialog = await openDialog();
      await within(dialog).findByText(notShown, {}, WAIT);
      const rejected = state.tokens[1]!;
      expect(state.tokens).toEqual(["", rejected]);

      state.tokens.length = 0;
      state.failFirstPage = true;
      await click(lastTryAgain());
      await within(dialog).findByText(/The last refresh failed/, {}, WAIT);
      await settle(60);
      expect(state.tokens).toEqual([""]);
      expect(within(dialog).getByText(notShown)).toBeTruthy();

      // Leaving the page and coming back mounts a new observer of the same
      // cached list. The dialog then refreshes the first page again.
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(
        () => expect(screen.queryByRole("dialog")).toBeNull(),
        WAIT,
      );
      state.tokens.length = 0;
      await click(screen.getByRole("link", { name: "Devices" }));
      await screen.findByRole("heading", { level: 1, name: "Devices" }, WAIT);
      await click(screen.getByRole("link", { name: "Sandboxes" }));
      const reopened = await openDialog();
      await waitFor(() => expect(state.tokens.length).toBeGreaterThan(0), WAIT);
      await within(reopened).findByText(/The last refresh failed/, {}, WAIT);
      await settle(60);
      expect(state.tokens).toEqual([""]);
      expect(within(reopened).getByText(notShown)).toBeTruthy();

      state.tokens.length = 0;
      state.failFirstPage = false;
      await click(lastTryAgain());
      await waitFor(
        () => expect(within(reopened).queryByText(notShown)).toBeNull(),
        WAIT,
      );
      await settle(60);
      expect(state.tokens).toHaveLength(2);
      expect(state.tokens[0]).toBe("");
      expect(state.tokens[1]).not.toBe(rejected);
    },
    TEST_TIMEOUT_MS,
  );
});

describe("Snapshots page after the server rejects a Show more token", () => {
  test(
    "keeps Show more hidden on a page that mounts after the failed restart",
    async () => {
      const { transport, state } = staleTokenTransport(
        "ListSnapshots",
        createMockTransport({ extraSnapshots: 1 }),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
      const showMore = () =>
        screen.queryByRole("button", { name: "Show more snapshots" });
      await click(
        await screen.findByRole(
          "button",
          { name: "Show more snapshots" },
          WAIT,
        ),
      );
      await screen.findByText("Some snapshots are not shown yet.", {}, WAIT);
      state.failFirstPage = true;
      await click(lastTryAgain());
      await screen.findByText(/The last refresh failed/, {}, WAIT);

      state.tokens.length = 0;
      await click(screen.getByRole("link", { name: "Devices" }));
      await screen.findByRole("heading", { level: 1, name: "Devices" }, WAIT);
      await click(screen.getByRole("link", { name: "Snapshots" }));
      await screen.findByText(/The last refresh failed/, {}, WAIT);
      await settle(60);
      expect(
        screen.getByText("Some snapshots are not shown yet."),
      ).toBeTruthy();
      expect(showMore()).toBeNull();
      expect(state.tokens).toEqual([""]);
    },
    TEST_TIMEOUT_MS,
  );
});
