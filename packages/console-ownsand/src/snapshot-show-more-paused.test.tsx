// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { QueryClient, onlineManager } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  DEFAULT_WAIT_MS,
  TEST_SETUP_MS,
  renderConsole,
} from "./test-support.tsx";

const WAIT = { timeout: 20_000 };

afterEach(() => {
  onlineManager.setOnline(true);
  cleanup();
  toast.dismiss();
});

/**
 * Serves one row per page so that each list has a continuation token, and
 * records the `page_token` of every request of the method.
 */
function onePerPage(method: string) {
  const mock = createMockTransport();
  const tokens: string[] = [];
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      if (m.name !== method) {
        return mock.unary(m, signal, timeout, header, input, contextValues);
      }
      const request = input as typeof input & { pageToken: string };
      tokens.push(request.pageToken);
      return mock.unary(
        m,
        signal,
        timeout,
        header,
        { ...request, pageSize: 1 },
        contextValues,
      );
    },
  };
  return { transport, tokens };
}

describe.each([
  {
    list: "Snapshots",
    method: "ListSnapshots",
    showMore: "Show more snapshots",
  },
  {
    list: "Templates",
    method: "ListTemplates",
    showMore: "Show more templates",
  },
])(
  "$list Show more while a refresh is paused",
  ({ list, method, showMore }) => {
    test(
      "stays disabled until the query is idle, then requests the token once",
      async () => {
        const { transport, tokens } = onePerPage(method);
        const queryClient = new QueryClient({
          defaultOptions: { queries: { retry: false } },
        });
        renderConsole(
          list === "Templates"
            ? `/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`
            : `/orgs/${MOCK_IDS.acme}/snapshots`,
          {
            transport,
            queryClient,
          },
        );
        const rows = () =>
          within(screen.getByRole("list", { name: list })).getAllByRole(
            "listitem",
          );
        await waitFor(() => expect(rows()).toHaveLength(1), WAIT);
        const button = screen.getByRole("button", { name: showMore });
        expect((button as HTMLButtonElement).disabled).toBe(false);
        expect(tokens).toEqual([""]);

        // Going offline pauses the refresh instead of failing it.
        onlineManager.setOnline(false);
        await act(async () => {
          void queryClient.invalidateQueries({ refetchType: "active" });
        });
        await waitFor(
          () =>
            expect(
              (
                screen.getByRole("button", {
                  name: showMore,
                }) as HTMLButtonElement
              ).disabled,
            ).toBe(true),
          WAIT,
        );
        fireEvent.click(screen.getByRole("button", { name: showMore }));
        expect(tokens).toEqual([""]);
        expect(rows()).toHaveLength(1);

        // The refresh resumes. Once the query is idle, Show more requests the
        // current token exactly once.
        await act(async () => onlineManager.setOnline(true));
        await waitFor(
          () =>
            expect(
              (
                screen.getByRole("button", {
                  name: showMore,
                }) as HTMLButtonElement
              ).disabled,
            ).toBe(false),
          WAIT,
        );
        const afterRefresh = tokens.length;
        expect(tokens.slice(afterRefresh - 1)).toEqual([""]);
        fireEvent.click(screen.getByRole("button", { name: showMore }));
        await waitFor(
          () => expect(tokens).toHaveLength(afterRefresh + 1),
          WAIT,
        );
        expect(tokens[afterRefresh]).not.toBe("");
        expect(rows().length).toBeGreaterThanOrEqual(1);
      },
      2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
    );
  },
);
