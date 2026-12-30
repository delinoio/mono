// SPDX-License-Identifier: Apache-2.0
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test } from "@rstest/core";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

afterEach(() => {
  cleanup();
});

test("shows the full sandbox ID when copying it fails", async () => {
  const originalClipboard = Object.getOwnPropertyDescriptor(
    navigator,
    "clipboard",
  );
  try {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async () => {
          throw new Error("clipboard denied");
        },
      },
    });

    renderConsole(
      `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
    );
    fireEvent.click(await screen.findByRole("button", { name: "Copy ID" }));

    await waitFor(() => {
      expect(screen.getByText(MOCK_IDS.runningSandbox)).toBeTruthy();
    });
  } finally {
    if (originalClipboard) {
      Object.defineProperty(navigator, "clipboard", originalClipboard);
    } else {
      Reflect.deleteProperty(navigator, "clipboard");
    }
  }
});
