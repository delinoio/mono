// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  CreateEnrollmentTokenResponseSchema,
  ListEnrollmentTokensResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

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

/**
 * The mock API, except that ListEnrollmentTokens returns no rows and
 * CreateEnrollmentToken succeeds with its one-time value omitted.
 */
function missingSecretTransport(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "ListEnrollmentTokens") {
        return {
          ...response,
          message: create(
            ListEnrollmentTokensResponseSchema,
            {},
          ) as unknown as typeof response.message,
        };
      }
      if (method.name === "CreateEnrollmentToken") {
        return {
          ...response,
          message: create(
            CreateEnrollmentTokenResponseSchema,
            {},
          ) as unknown as typeof response.message,
        };
      }
      return response;
    },
  };
}

describe("enrollment token creation without a returned secret", () => {
  test("reports the missing result and disables copying", async () => {
    let writes = 0;
    const originalClipboard = Object.getOwnPropertyDescriptor(
      navigator,
      "clipboard",
    );
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async () => {
          writes += 1;
        },
      },
    });
    try {
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: missingSecretTransport(),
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
      expect(
        within(form).getByRole("combobox", { name: "Expires after" })
          .textContent,
      ).toContain("1 hour");
      await act(async () => {
        fireEvent.click(
          within(form).getByRole("button", { name: "Create token" }),
        );
      });
      await settle(100);

      const result = await screen.findByRole("dialog", {
        name: "Your new enrollment token",
      });
      expect(
        within(result).getByText(
          "OwnSand did not return the new value. Close this dialog and create it again to get a new one.",
        ),
      ).toBeTruthy();
      expect(within(result).queryByLabelText("Enrollment token")).toBeNull();
      const copy = within(result).getByRole("button", {
        name: "Copy",
      }) as HTMLButtonElement;
      expect(copy.disabled).toBe(true);
      expect(
        (
          within(result).getByRole("button", {
            name: "Done",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(false);

      await act(async () => {
        fireEvent.click(copy);
      });
      await settle(60);
      expect(writes).toBe(0);
      expect(screen.queryByText("Copied")).toBeNull();
      expect(
        screen.getByRole("dialog", { name: "Your new enrollment token" }),
      ).toBeTruthy();
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, "clipboard", originalClipboard);
      } else {
        Reflect.deleteProperty(navigator, "clipboard");
      }
    }
  });
});
