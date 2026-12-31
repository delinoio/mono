// SPDX-License-Identifier: Apache-2.0
// An enrollment token whose expiry passes while the page is open leaves the
// Active count and filter and loses its Revoke action without a reload.
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { createClient } from "@connectrpc/connect";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
// The token expires after this delay. It is longer than the wait helpers, so
// a slow runner cannot let the token expire before the pending assertions.
// The fake clock then skips the rest of the time.
const EXPIRY_DELAY_MS = 5 * 60_000;
// The page arms its expiry timer slightly after the expiry.
const PAST_EXPIRY_MS = EXPIRY_DELAY_MS + 1_000;

afterEach(() => {
  rs.useRealTimers();
});

async function chooseFilter(name: string) {
  const segment = await screen.findByRole("radio", { name }, WAIT);
  await act(async () => {
    fireEvent.click(segment);
  });
}

function tokenRow(prefix: string): HTMLElement | undefined {
  return within(screen.getByRole("list", { name: "Enrollment tokens" }))
    .getAllByRole("listitem")
    .find((row) => row.textContent?.includes(prefix));
}

describe("enrollment token expiry while the page is open", () => {
  test(
    "drops an expired token from the Active count and hides its Revoke action",
    async () => {
      // The fake clock follows the real one, so that rendering and the
      // Testing Library queries work, and can jump to the expiry.
      rs.useFakeTimers({
        toFake: ["Date", "setTimeout", "clearTimeout"],
        shouldAdvanceTime: true,
      });
      const transport = createMockTransport();
      const { token } = await createClient(
        DeviceService,
        transport,
      ).createEnrollmentToken({
        organizationId: MOCK_IDS.acme,
        ttl: { seconds: BigInt(EXPIRY_DELAY_MS / 1_000) },
      });

      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      await chooseFilter("Active (1)");
      const pending = tokenRow(token!.tokenPrefix) as HTMLElement;
      expect(pending.textContent).toContain("Not used");
      const revoke = within(pending).getByRole("button", {
        name: /^Revoke/,
      });
      await act(async () => {
        fireEvent.click(revoke);
      });
      const confirmation = await screen.findByRole("alertdialog", {}, WAIT);
      expect(
        within(confirmation).getByText(
          new RegExp(`Revoke token ${token!.tokenPrefix}`),
        ),
      ).toBeTruthy();

      await act(async () => {
        await rs.advanceTimersByTimeAsync(PAST_EXPIRY_MS);
      });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.getByRole("radio", { name: "Active (0)" })).toBeTruthy();
      expect(
        screen.queryByRole("list", { name: "Enrollment tokens" }),
      ).toBeNull();

      await chooseFilter("All tokens (2)");
      const expiredLive = tokenRow(token!.tokenPrefix) as HTMLElement;
      expect(expiredLive.textContent).toContain("Expired");
      expect(
        within(expiredLive).queryByRole("button", { name: /^Revoke/ }),
      ).toBeNull();

      // A reload shows the same view.
      cleanup();
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      await screen.findByRole("radio", { name: "Active (0)" }, WAIT);
      await chooseFilter("All tokens (2)");
      const expiredReload = tokenRow(token!.tokenPrefix) as HTMLElement;
      expect(expiredReload.textContent).toContain("Expired");
      expect(
        within(expiredReload).queryByRole("button", { name: /^Revoke/ }),
      ).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );
});
