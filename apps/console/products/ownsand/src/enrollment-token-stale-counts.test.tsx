// SPDX-License-Identifier: Apache-2.0
// A terminal ListEnrollmentTokens refresh error replaces the loaded rows, so
// the All tokens and Active filters must not keep advertising their counts.
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import {
  DeviceService,
  type ListEnrollmentTokensResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { focusManager } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

afterEach(() => {
  cleanup();
  focusManager.setFocused(undefined);
});

async function refocusWindow() {
  await act(async () => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
}

describe("enrollment token filter counts after a terminal list error", () => {
  test(
    "hides the discarded counts while not_found replaces the rows and restores them on the next refresh",
    async () => {
      const mock = createMockTransport();
      const { token } = await createClient(
        DeviceService,
        mock,
      ).createEnrollmentToken({
        organizationId: MOCK_IDS.acme,
        ttl: { seconds: 3600n },
      });

      let failNextList = false;
      let listRequests = 0;
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "ListEnrollmentTokens") {
            listRequests += 1;
            if (failNextList) {
              throw new ConnectError("the list is gone", Code.NotFound);
            }
            // Return the pending token alone, so the loaded list has one row.
            const response = await mock.unary(method, ...rest);
            const message = response.message as ListEnrollmentTokensResponse;
            return {
              ...response,
              message: {
                ...message,
                tokens: message.tokens.filter(
                  (item) => item.enrollmentTokenId === token!.enrollmentTokenId,
                ),
              } as unknown as typeof response.message,
            };
          }
          return mock.unary(method, ...rest);
        },
      };

      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      expect(
        await screen.findByRole("radio", { name: "All tokens (1)" }, WAIT),
      ).toBeTruthy();
      expect(screen.getByRole("radio", { name: "Active (1)" })).toBeTruthy();
      expect(
        await screen.findByText(new RegExp(token!.tokenPrefix)),
      ).toBeTruthy();

      // A stale window-focus refresh reports the list as gone. The terminal
      // error replaces the row, so the filter counts cannot use it.
      failNextList = true;
      await refocusWindow();
      await waitFor(() => expect(listRequests).toBe(2), WAIT);
      expect(
        await screen.findByText(
          "This item was not found, or you no longer have access to it.",
          {},
          WAIT,
        ),
      ).toBeTruthy();
      expect(
        screen.queryByRole("list", { name: "Enrollment tokens" }),
      ).toBeNull();
      expect(
        screen.getByRole("radio", { name: "All tokens (—)" }),
      ).toBeTruthy();
      expect(screen.getByRole("radio", { name: "Active (—)" })).toBeTruthy();
      expect(
        screen.queryByRole("radio", { name: "All tokens (1)" }),
      ).toBeNull();
      expect(screen.queryByRole("radio", { name: "Active (1)" })).toBeNull();

      // A later window-focus refresh succeeds and restores the list and counts.
      failNextList = false;
      await refocusWindow();
      await waitFor(() => expect(listRequests).toBe(3), WAIT);
      expect(
        await screen.findByRole("radio", { name: "All tokens (1)" }, WAIT),
      ).toBeTruthy();
      expect(screen.getByRole("radio", { name: "Active (1)" })).toBeTruthy();
      expect(
        await screen.findByText(new RegExp(token!.tokenPrefix)),
      ).toBeTruthy();
      expect(screen.queryByText(/not found/)).toBeNull();
    },
    WAIT.timeout * 2 + TEST_SETUP_MS,
  );
});
