// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import type { ListSandboxesRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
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

const rows = () => document.querySelectorAll("tbody tr");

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
 * Serves 50 rows on the first page and holds the continuation that adds the
 * final row.
 */
function paginationFixture() {
  const mock = createMockTransport({ extraSandboxes: 48 });
  const tokens: string[] = [];
  let releaseContinuation!: () => void;
  const continuationHeld = new Promise<void>((resolve) => {
    releaseContinuation = resolve;
  });
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      const request = input as typeof input & { pageToken: string };
      if (m.name === "ListSandboxes") {
        tokens.push(request.pageToken);
        if (request.pageToken !== "") await continuationHeld;
      }
      return mock.unary(m, signal, timeout, header, input, contextValues);
    },
  };
  return { transport, tokens, releaseContinuation };
}

describe("sandbox list Show more keeps keyboard position", () => {
  test(
    "keeps focus in the list and Tab reaches the newly loaded final row",
    async () => {
      const fixture = paginationFixture();
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: fixture.transport,
      });
      await waitFor(() => expect(rows()).toHaveLength(50), WAIT);

      const showMoreButton = screen.getByRole<HTMLButtonElement>("button", {
        name: "Show more",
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
        name: "Show more",
      });
      // A native disabled attribute drops focus to the body in a browser.
      if (loading.disabled) document.body.focus();
      expect(loading.disabled).toBe(false);
      expect(loading.getAttribute("aria-disabled")).toBe("true");
      expect(document.activeElement).toBe(loading);

      await act(async () => {
        fixture.releaseContinuation();
      });
      await waitFor(() => expect(rows()).toHaveLength(51), WAIT);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      await waitFor(() => {
        const active = document.activeElement;
        expect(active).not.toBe(document.body);
        expect(rows()[49]?.contains(active)).toBe(true);
      }, WAIT);

      await pressTab();
      expect(rows()[50]?.contains(document.activeElement)).toBe(true);
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test(
    "moves focus to Try again when the final page fails and keeps retries usable",
    async () => {
      const mock = createMockTransport({ extraSandboxes: 48 });
      let failContinuation = true;
      let continuationRequests = 0;
      const transport: Transport = {
        ...mock,
        async unary(m, ...args) {
          const request = args[3] as ListSandboxesRequest;
          if (m.name === "ListSandboxes" && request.pageToken !== "") {
            continuationRequests += 1;
            if (failContinuation) {
              throw new ConnectError("the page failed", Code.Internal);
            }
          }
          return mock.unary(m, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      const more = await screen.findByRole(
        "button",
        { name: "Show more" },
        WAIT,
      );
      await act(async () => {
        more.focus();
      });
      await act(async () => {
        fireEvent.click(more);
      });
      const retry = await screen.findByRole(
        "button",
        { name: "Try again" },
        WAIT,
      );
      await waitFor(() => expect(document.activeElement).toBe(retry), WAIT);
      expect(continuationRequests).toBe(1);

      // A second failure leaves the same error visible; the following retry
      // must still start a request.
      await act(async () => {
        fireEvent.click(retry);
      });
      await waitFor(() => expect(continuationRequests).toBe(2), WAIT);

      failContinuation = false;
      const retryAgain = await screen.findByRole(
        "button",
        { name: "Try again" },
        WAIT,
      );
      await act(async () => {
        fireEvent.click(retryAgain);
      });
      await waitFor(() => expect(rows()).toHaveLength(51), WAIT);
      expect(continuationRequests).toBe(3);
      await waitFor(() => {
        const active = document.activeElement;
        expect(active).not.toBe(document.body);
        expect(rows()[49]?.contains(active)).toBe(true);
      }, WAIT);
    },
    2 * WAIT.timeout + 10_000,
  );
});
