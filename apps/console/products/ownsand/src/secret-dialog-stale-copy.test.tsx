// SPDX-License-Identifier: Apache-2.0
// A copy of an earlier one-time enrollment token that settles after the
// dialog closed must not show its confirmation over a later result.
import { afterEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { toast } from "delino-ui/toast";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

const FIRST_LABEL = "ose_first_inert_label";
const SECOND_LABEL = "ose_second_inert_label";

afterEach(() => {
  cleanup();
  // The toaster and its announcers are module state outside the rendered tree.
  toast.dismiss();
  for (const announcer of document.querySelectorAll(
    "[data-ui-sdk-announcer]",
  )) {
    announcer.remove();
  }
});

/** Serves an empty token list and two distinct secrets on creation. */
function emptyTokensWithTwoLabels() {
  const mock = createMockTransport();
  const labels = [FIRST_LABEL, SECOND_LABEL];
  const state = { created: 0 };
  const transport: Transport = {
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
        message.enrollmentToken =
          labels[state.created] ?? labels[labels.length - 1]!;
        state.created += 1;
      }
      return response;
    },
  };
  return { transport, state };
}

async function createToken(label: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
  });
  await settle(60);
  const form = await screen.findByRole("dialog", {
    name: "Create an enrollment token",
  });
  await act(async () => {
    fireEvent.click(within(form).getByRole("button", { name: "Create token" }));
  });
  const result = await screen.findByRole("dialog", {
    name: "Your new enrollment token",
  });
  expect(
    (within(result).getByLabelText("Enrollment token") as HTMLTextAreaElement)
      .value,
  ).toBe(label);
  return result;
}

describe("one-time secret copy feedback", () => {
  test("a delayed copy from a closed result does not show over the next result", async () => {
    const originalClipboard = Object.getOwnPropertyDescriptor(
      navigator,
      "clipboard",
    );
    const writes: string[] = [];
    let resolveFirst!: () => void;
    try {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: {
          writeText: (text: string) => {
            writes.push(text);
            return new Promise<void>((resolve) => {
              resolveFirst = resolve;
            });
          },
        },
      });

      const { transport, state } = emptyTokensWithTwoLabels();
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      await screen.findByRole("button", { name: "Create token" });

      const first = await createToken(FIRST_LABEL);
      expect(state.created).toBe(1);
      await act(async () => {
        fireEvent.click(within(first).getByRole("button", { name: "Copy" }));
      });
      expect(writes).toEqual([FIRST_LABEL]);

      await act(async () => {
        fireEvent.click(within(first).getByRole("button", { name: "Done" }));
      });
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

      const second = await createToken(SECOND_LABEL);
      expect(state.created).toBe(2);
      const secondCopy = within(second).getByRole("button", { name: "Copy" });
      expect(secondCopy.hasAttribute("data-pending")).toBe(false);

      await act(async () => {
        resolveFirst();
      });
      await settle(100);

      expect(screen.queryByText("Copied")).toBeNull();
      expect(document.querySelector(".dui-toast")).toBeNull();
      expect(
        within(second)
          .getByRole("button", { name: "Copy" })
          .hasAttribute("data-pending"),
      ).toBe(false);
      expect(
        (
          within(second).getByLabelText(
            "Enrollment token",
          ) as HTMLTextAreaElement
        ).value,
      ).toBe(SECOND_LABEL);
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, "clipboard", originalClipboard);
      } else {
        Reflect.deleteProperty(navigator, "clipboard");
      }
    }
  });
});
