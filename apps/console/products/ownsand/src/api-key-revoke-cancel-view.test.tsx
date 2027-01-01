// SPDX-License-Identifier: Apache-2.0
// The tall API key revocation confirmation reveals its initially focused
// Cancel button inside the scrolling panel.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  apiKeyCollisionTransport,
  LONG_KEY_NAME,
  LONG_KEY_PREFIX,
} from "../e2e/api-key-collision-fixture.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

/** The list, the open dialog, the focused Cancel and its scroll, plus setup. */
const TEST_TIMEOUT_MS = 3 * WAIT.timeout + TEST_SETUP_MS;

afterEach(() => {
  cleanup();
  toast.dismiss();
  document.body.replaceChildren();
});

describe("API key revocation confirmation", () => {
  test(
    "scrolls the initially focused Cancel button into view",
    async () => {
      const scrolls: Array<{ element: Element; options: unknown }> = [];
      const originalScrollIntoView = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = function (options) {
        scrolls.push({ element: this, options });
      };
      try {
        const transport = apiKeyCollisionTransport(createMockTransport(), {
          firstName: LONG_KEY_NAME,
          secondName: LONG_KEY_NAME,
          firstPrefix: LONG_KEY_PREFIX,
          secondPrefix: LONG_KEY_PREFIX,
          onRevoke: () => {},
        });
        renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
        const list = await screen.findByRole(
          "list",
          { name: "API keys" },
          WAIT,
        );
        const opener = within(list).getAllByRole("button", {
          name: /^Revoke API key/,
        })[0]!;
        await act(async () => {
          opener.focus();
          fireEvent.click(opener);
        });
        const dialog = await screen.findByRole("alertdialog", {}, WAIT);
        const cancel = within(dialog).getByRole("button", { name: "Cancel" });
        await waitFor(() => expect(document.activeElement).toBe(cancel), WAIT);
        await waitFor(() =>
          expect(scrolls).toContainEqual({
            element: cancel,
            options: { block: "center" },
          }),
        );
      } finally {
        Element.prototype.scrollIntoView = originalScrollIntoView;
      }
    },
    TEST_TIMEOUT_MS,
  );
});
