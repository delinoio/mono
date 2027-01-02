// SPDX-License-Identifier: Apache-2.0
// The modal focus trap wraps from the first control of the Create a sandbox
// dialog to its final Create action; that action must become visible too.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type { ListSandboxesResponse } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };
const TEST_TIMEOUT_MS = 3 * WAIT.timeout + TEST_SETUP_MS;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** The mock API with an empty sandbox list and rejected sandbox creation. */
function emptySandboxTransport(): {
  transport: Transport;
  creates: () => number;
} {
  const mock = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.AllowedLinked },
  });
  let creates = 0;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "CreateSandbox") {
        creates += 1;
        throw new ConnectError("Blocked in the test", Code.PermissionDenied);
      }
      if (method.name === "ListSandboxes") {
        const response = await mock.unary(method, ...rest);
        const page = response.message as ListSandboxesResponse;
        page.sandboxes = [];
        page.nextPageToken = "";
        return response;
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, creates: () => creates };
}

/** Opens the Create a sandbox dialog and waits for its Source control. */
async function openCreateDialog(transport: Transport) {
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
    );
  });
  const dialog = await screen.findByRole(
    "dialog",
    { name: "Create a sandbox" },
    WAIT,
  );
  const source = await within(dialog).findByRole(
    "combobox",
    { name: "Source" },
    WAIT,
  );
  await settle(30);
  return { dialog, source };
}

describe("Create a sandbox dialog focus wrap", () => {
  test(
    "scrolls the final Create action into view when Shift+Tab wraps to it",
    async () => {
      const { transport, creates } = emptySandboxTransport();
      const { dialog, source } = await openCreateDialog(transport);
      const create = within(dialog).getByRole("button", {
        name: "Create",
      }) as HTMLButtonElement;

      const scrolls: Array<{ target: Element; options: unknown }> = [];
      const originalScrollIntoView = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = function (options) {
        scrolls.push({ target: this, options });
      };
      try {
        await act(async () => {
          source.focus();
          fireEvent.keyDown(source, { key: "Tab", shiftKey: true });
        });
        await waitFor(() => expect(document.activeElement).toBe(create), WAIT);
        expect(scrolls).toContainEqual({
          target: create,
          options: { block: "center" },
        });
        expect(creates()).toBe(0);
      } finally {
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
    },
    TEST_TIMEOUT_MS,
  );

  test(
    "scrolls the final Create action into view when Shift+Tab wraps while the Source list is open",
    async () => {
      const { transport, creates } = emptySandboxTransport();
      const { dialog, source } = await openCreateDialog(transport);
      const create = within(dialog).getByRole("button", {
        name: "Create",
      }) as HTMLButtonElement;
      await act(async () => {
        source.focus();
        fireEvent.click(source);
      });
      await settle(30);
      expect(await screen.findByRole("listbox")).toBeTruthy();
      const option = document.activeElement as HTMLElement;
      expect(option.getAttribute("role")).toBe("option");

      const scrolls: Array<{ target: Element; options: unknown }> = [];
      const originalScrollIntoView = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = function (options) {
        scrolls.push({ target: this, options });
      };
      try {
        await act(async () => {
          fireEvent.keyDown(option, { key: "Tab", shiftKey: true });
        });
        await waitFor(() => expect(document.activeElement).toBe(source), WAIT);
        expect(source.getAttribute("aria-expanded")).toBe("false");

        await act(async () => {
          fireEvent.keyDown(source, { key: "Tab", shiftKey: true });
        });
        await waitFor(() => expect(document.activeElement).toBe(create), WAIT);
        expect(scrolls).toContainEqual({
          target: create,
          options: { block: "center" },
        });
        expect(creates()).toBe(0);
      } finally {
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
    },
    TEST_TIMEOUT_MS,
  );

  test(
    "does not recenter a visible control during pointer focus",
    async () => {
      const { transport } = emptySandboxTransport();
      const { dialog } = await openCreateDialog(transport);
      const checkbox = within(dialog).getByRole("checkbox", {
        name: "No maximum TTL",
      });
      const originalPanelRect = dialog.getBoundingClientRect;
      const originalCheckboxRect = checkbox.getBoundingClientRect;
      dialog.getBoundingClientRect = () => new DOMRect(40, 16, 240, 438);
      checkbox.getBoundingClientRect = () => new DOMRect(64, 300, 20, 20);

      const scrolls: Array<{ target: Element; options: unknown }> = [];
      const originalScrollIntoView = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = function (options) {
        scrolls.push({ target: this, options });
      };
      try {
        await act(async () => {
          fireEvent.pointerDown(checkbox);
          fireEvent.mouseDown(checkbox);
          checkbox.focus();
          fireEvent.pointerUp(checkbox);
          fireEvent.mouseUp(checkbox);
        });
        expect(document.activeElement).toBe(checkbox);
        expect(scrolls).toEqual([]);
      } finally {
        dialog.getBoundingClientRect = originalPanelRect;
        checkbox.getBoundingClientRect = originalCheckboxRect;
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
    },
    TEST_TIMEOUT_MS,
  );
});
