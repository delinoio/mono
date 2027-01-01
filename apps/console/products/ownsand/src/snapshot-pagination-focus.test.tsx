// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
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
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 20_000 };
const LONG_LIST_TEST_TIMEOUT_MS = 60_000;

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

function tabbableElements(): HTMLElement[] {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const elements = tabbableElements();
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

/**
 * Serves 200 rows on the first page and one row on a held continuation with
 * another token, while the other list stays empty.
 */
function paginationFixture(method: "ListSnapshots" | "ListTemplates") {
  const mock = createMockTransport({
    extraSnapshots: method === "ListSnapshots" ? 200 : 0,
    extraTemplates: method === "ListTemplates" ? 200 : 0,
    ...(method === "ListSnapshots" ? { templateFixtures: [] } : {}),
  });
  const tokens: string[] = [];
  let releaseContinuation!: () => void;
  const continuationHeld = new Promise<void>((resolve) => {
    releaseContinuation = resolve;
  });
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      const request = input as typeof input & { pageToken: string };
      if (m.name === method) {
        tokens.push(request.pageToken);
        if (request.pageToken !== "") {
          await continuationHeld;
          const response = await mock.unary(
            m,
            signal,
            timeout,
            header,
            request,
            contextValues,
          );
          return {
            ...response,
            message: {
              ...response.message,
              nextPageToken: "further-page",
            },
          };
        }
      }
      if (method === "ListTemplates" && m.name === "ListSnapshots") {
        const response = await mock.unary(
          m,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        return {
          ...response,
          message: {
            ...response.message,
            snapshots: [],
            nextPageToken: "",
          },
        };
      }
      return mock.unary(m, signal, timeout, header, input, contextValues);
    },
  };
  return { transport, tokens, releaseContinuation };
}

describe.each([
  {
    list: "Snapshots",
    method: "ListSnapshots" as const,
    path: `/orgs/${MOCK_IDS.acme}/snapshots`,
    showMore: "Show more snapshots",
  },
  {
    list: "Templates",
    method: "ListTemplates" as const,
    path: `/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`,
    showMore: "Show more templates",
  },
])(
  "Show more keeps keyboard position after loading another $list page",
  ({ list, method, path, showMore }) => {
    test(
      "keeps focus in the list and Tab reaches the newly loaded row",
      async () => {
        const fixture = paginationFixture(method);
        renderConsole(path, { transport: fixture.transport });
        const rows = () =>
          within(screen.getByRole("list", { name: list })).getAllByRole(
            "listitem",
          );
        await waitFor(() => expect(rows()).toHaveLength(200), WAIT);

        const showMoreButton = screen.getByRole<HTMLButtonElement>("button", {
          name: showMore,
        });
        await act(async () => {
          showMoreButton.focus();
        });
        expect(document.activeElement).toBe(showMoreButton);

        // A browser sends a click when the user presses Enter on a button.
        await act(async () => {
          fireEvent.keyDown(showMoreButton, { key: "Enter" });
          fireEvent.click(showMoreButton);
        });
        await waitFor(() => {
          expect(fixture.tokens).toHaveLength(2);
          expect(fixture.tokens[0]).toBe("");
          expect(fixture.tokens[1]).not.toBe("");
        }, WAIT);

        const loading = screen.getByRole<HTMLButtonElement>("button", {
          name: showMore,
        });
        // A native disabled attribute drops focus to the body in a browser.
        if (loading.disabled) document.body.focus();
        expect(loading.disabled).toBe(false);
        expect(loading.getAttribute("aria-disabled")).toBe("true");
        expect(document.activeElement).toBe(loading);

        await act(async () => {
          fixture.releaseContinuation();
        });
        await waitFor(() => expect(rows()).toHaveLength(201), WAIT);
        const loaded = rows();
        await waitFor(() => {
          const active = document.activeElement;
          expect(active).not.toBe(document.body);
          expect(loaded[199]?.contains(active)).toBe(true);
        }, WAIT);

        await pressTab();
        const active = document.activeElement;
        expect(active).not.toBe(document.body);
        expect(rows()[200]?.contains(active)).toBe(true);
      },
      LONG_LIST_TEST_TIMEOUT_MS,
    );
  },
);
