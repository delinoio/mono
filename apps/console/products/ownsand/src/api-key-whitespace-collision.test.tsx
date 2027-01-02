// SPDX-License-Identifier: Apache-2.0
// API keys whose names render canonically the same text (after whitespace
// collapse and Unicode NFC normalization), so their rows, Revoke buttons and
// confirmations need the key ID.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  apiKeyCollisionTransport,
  FIRST_KEY_ID,
  KEY_PREFIX,
  SECOND_KEY_ID,
} from "../e2e/api-key-collision-fixture.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

afterEach(() => {
  cleanup();
  toast.dismiss();
  document.body.replaceChildren();
});

function renderKeys(options: {
  firstName: string;
  secondName: string;
  secondPrefix?: string;
}) {
  const transport = apiKeyCollisionTransport(createMockTransport(), {
    ...options,
    onRevoke: () => {},
  });
  renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
}

describe("API key names that render the same", () => {
  test(
    "identify both keys by ID in the rows, the button names and the confirmation",
    async () => {
      renderKeys({ firstName: "Build Corp", secondName: "Build  Corp" });
      const label = (id: string) =>
        `Revoke API key Build Corp (${KEY_PREFIX}), key ID ${id}`;
      const first = await screen.findByRole(
        "button",
        { name: label(FIRST_KEY_ID) },
        WAIT,
      );
      const second = screen.getByRole("button", { name: label(SECOND_KEY_ID) });
      expect(first.closest("li")?.textContent).toContain(FIRST_KEY_ID);
      expect(second.closest("li")?.textContent).toContain(SECOND_KEY_ID);

      await act(async () => {
        fireEvent.click(second);
      });
      const dialog = await screen.findByRole("alertdialog", {}, WAIT);
      expect(within(dialog).getByText(SECOND_KEY_ID)).toBeTruthy();
      expect(within(dialog).queryByText(FIRST_KEY_ID)).toBeNull();
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "identify canonically equivalent names by ID in the rows, buttons and first confirmation",
    async () => {
      const composed = "Caf\u00e9";
      const decomposed = "Cafe\u0301";
      renderKeys({ firstName: composed, secondName: decomposed });
      const first = await screen.findByRole(
        "button",
        { name: new RegExp(`${composed}.*${FIRST_KEY_ID}`) },
        WAIT,
      );
      const second = screen.getByRole("button", {
        name: new RegExp(`${decomposed}.*${SECOND_KEY_ID}`),
      });
      const list = screen.getByRole("list", { name: "API keys" });
      const rows = within(list).getAllByRole("listitem");
      expect(rows).toHaveLength(2);
      expect(rows[0]?.textContent).toContain(composed);
      expect(rows[1]?.textContent).toContain(decomposed);
      expect(first.closest("li")?.textContent).toContain(FIRST_KEY_ID);
      expect(second.closest("li")?.textContent).toContain(SECOND_KEY_ID);

      await act(async () => {
        fireEvent.click(first);
      });
      const dialog = await screen.findByRole("alertdialog", {}, WAIT);
      expect(within(dialog).getByText(FIRST_KEY_ID)).toBeTruthy();
      expect(within(dialog).queryByText(SECOND_KEY_ID)).toBeNull();
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keep the ordinary wording for a key with a different name",
    async () => {
      renderKeys({
        firstName: "Build Corp",
        secondName: "Build Corps",
        secondPrefix: KEY_PREFIX,
      });
      await screen.findByRole(
        "button",
        { name: `Revoke API key Build Corp (${KEY_PREFIX})` },
        WAIT,
      );
      expect(
        screen.getByRole("button", {
          name: `Revoke API key Build Corps (${KEY_PREFIX})`,
        }),
      ).toBeTruthy();
      expect(screen.queryByText(FIRST_KEY_ID)).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );
});
