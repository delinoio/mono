// SPDX-License-Identifier: Apache-2.0
// A failed copy of a one-time enrollment token must leave the user a
// keyboard-accessible way to select and copy only the displayed token.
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
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

const LABEL = "INERT DEMO TEXT";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  for (const announcer of document.querySelectorAll(
    "[data-ui-sdk-announcer]",
  )) {
    announcer.remove();
  }
});

/** Serves an empty token list and one constant enrollment token label. */
function emptyTokensWithLabel(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      const message = response.message as {
        tokens?: unknown[];
        nextPageToken?: string;
        enrollmentToken?: string;
      };
      if (method.name === "ListEnrollmentTokens") {
        message.tokens = [];
        message.nextPageToken = "";
      } else if (method.name === "CreateEnrollmentToken") {
        message.enrollmentToken = LABEL;
      }
      return response;
    },
  };
}

describe("one-time secret copy fallback", () => {
  test("focuses the read-only token field on a failed copy so the keyboard selects only the token", async () => {
    const originalClipboard = Object.getOwnPropertyDescriptor(
      navigator,
      "clipboard",
    );
    try {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: {
          writeText: async () => {
            throw new Error("Clipboard denied");
          },
        },
      });

      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: emptyTokensWithLabel(),
      });
      const [opener] = await screen.findAllByRole("button", {
        name: "Create token",
      });
      await act(async () => {
        fireEvent.click(opener!);
      });
      await settle(60);
      const form = await screen.findByRole("dialog", {
        name: "Create an enrollment token",
      });
      await act(async () => {
        fireEvent.click(
          within(form).getByRole("button", { name: "Create token" }),
        );
      });
      const result = await screen.findByRole("dialog", {
        name: "Your new enrollment token",
      });
      const field = within(result).getByLabelText(
        "Enrollment token",
      ) as HTMLTextAreaElement;
      expect(field.readOnly).toBe(true);
      expect(field.value).toBe(LABEL);
      expect(field.tabIndex).toBe(-1);

      const copy = within(result).getByRole("button", { name: "Copy" });
      await act(async () => {
        copy.focus();
        fireEvent.click(copy);
      });
      await waitFor(() => expect(document.activeElement).toBe(field));
      expect(field.tabIndex).toBe(0);
      expect(field.value.slice(field.selectionStart, field.selectionEnd)).toBe(
        LABEL,
      );
      expect(
        screen.getByText("Copy failed. Select the text and copy it."),
      ).toBeTruthy();
      expect(within(result).getByRole("button", { name: "Done" })).toBeTruthy();
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, "clipboard", originalClipboard);
      } else {
        Reflect.deleteProperty(navigator, "clipboard");
      }
    }
  });
});
