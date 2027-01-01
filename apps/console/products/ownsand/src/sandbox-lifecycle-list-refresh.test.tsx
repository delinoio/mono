// SPDX-License-Identifier: Apache-2.0
// A list read that started before a sandbox lifecycle change or device
// removal must not replace the list refreshed after that change.
import { afterEach, beforeEach, expect, test } from "@rstest/core";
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
import { createQueryClient } from "./api.ts";
import { shortIdText } from "./components/ui.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { snapshotListOptions, templateListOptions } from "./snapshot-lists.ts";
import {
  onFixtureTeardown,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const SANDBOXES_PATH = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const SANDBOX_PATH = `${SANDBOXES_PATH}/${MOCK_IDS.runningSandbox}`;
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DEVICE_PATH = `${DEVICES_PATH}/${MOCK_IDS.buildBox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * A control plane that holds PauseSandbox until the test completes it, and
 * optionally holds the first ListSandboxes response with the earlier running
 * row.
 */
function pauseRaceTransport(holdFirstList: boolean) {
  const mock = createMockTransport();
  let releasePause!: () => void;
  // Workaround: the console tsconfig lib lacks Promise.withResolvers.
  // Remove this wrapper when the lib target includes ES2024.
  const pauseGate = new Promise<void>((resolve) => {
    releasePause = resolve;
  });
  let releaseList!: () => void;
  // Workaround: the console tsconfig lib lacks Promise.withResolvers.
  // Remove this wrapper when the lib target includes ES2024.
  const listGate = new Promise<void>((resolve) => {
    releaseList = resolve;
  });
  const counts: Record<string, number> = {};
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      counts[method.name] = (counts[method.name] ?? 0) + 1;
      if (method.name === "PauseSandbox") {
        await pauseGate;
        return mock.unary(method, ...rest);
      }
      if (
        method.name === "ListSandboxes" &&
        holdFirstList &&
        counts[method.name] === 1
      ) {
        // Read now, so the reply predates the pause.
        const stale = await mock.unary(method, ...rest);
        await listGate;
        return stale;
      }
      return mock.unary(method, ...rest);
    },
  };
  onFixtureTeardown(() => {
    releasePause();
    releaseList();
  });
  return { transport, counts, releasePause, releaseList };
}

function sandboxRow(): HTMLElement {
  const row = screen
    .getByRole("link", { name: shortIdText(MOCK_IDS.runningSandbox) })
    .closest("tr");
  expect(row).not.toBeNull();
  return row!;
}

for (const cached of [false, true]) {
  test(
    cached
      ? "a cached sandbox list refreshes after Pause"
      : "an uncached sandbox list replaces a read that predates Pause",
    async () => {
      const race = pauseRaceTransport(!cached);
      const queryClient = createQueryClient();
      if (cached) {
        renderConsole(SANDBOXES_PATH, {
          transport: race.transport,
          queryClient,
        });
        fireEvent.click(
          await screen.findByRole(
            "link",
            { name: shortIdText(MOCK_IDS.runningSandbox) },
            WAIT,
          ),
        );
        await waitFor(
          () => expect(window.location.pathname).toBe(SANDBOX_PATH),
          WAIT,
        );
      } else {
        renderConsole(SANDBOX_PATH, {
          transport: race.transport,
          queryClient,
        });
      }

      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Pause" }, WAIT),
        );
      });
      await waitFor(() => expect(race.counts.PauseSandbox).toBe(1), WAIT);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("link", { name: "Go to sandboxes" }, WAIT),
        );
      });
      await screen.findByRole("heading", { name: "Sandboxes", level: 1 }, WAIT);

      if (!cached) {
        await waitFor(() => expect(race.counts.ListSandboxes).toBe(1), WAIT);
        await act(async () => {
          race.releasePause();
        });
        await waitFor(() => expect(race.counts.ListSandboxes).toBe(2), WAIT);
        await waitFor(
          () => expect(within(sandboxRow()).getByText("Paused")).toBeTruthy(),
          WAIT,
        );
        await act(async () => {
          race.releaseList();
        });
        await settle(100);
        expect(race.counts.ListSandboxes).toBe(2);
        expect(within(sandboxRow()).getByText("Paused")).toBeTruthy();
      } else {
        await waitFor(() => expect(race.counts.ListSandboxes).toBe(1), WAIT);
        await act(async () => {
          race.releasePause();
        });
        await waitFor(() => expect(race.counts.ListSandboxes).toBe(2), WAIT);
        await waitFor(
          () => expect(within(sandboxRow()).getByText("Paused")).toBeTruthy(),
          WAIT,
        );
      }
    },
    TEST_SETUP_MS + 20_000,
  );
}

/**
 * A control plane whose first snapshot and template list reads answer late
 * with the lists from before the device removal.
 */
function removalRaceTransport() {
  const mock = createMockTransport({ userId: ADMIN });
  const counts: Record<string, number> = {};
  const releases: Array<() => void> = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      counts[method.name] = (counts[method.name] ?? 0) + 1;
      if (
        (method.name === "ListSnapshots" || method.name === "ListTemplates") &&
        counts[method.name] === 1
      ) {
        // Read now, so the reply predates the removal.
        const stale = await mock.unary(method, ...rest);
        // Workaround: the console tsconfig lib lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        await new Promise<void>((resolve) => {
          releases.push(resolve);
        });
        return stale;
      }
      return mock.unary(method, ...rest);
    },
  };
  const releaseLists = () => {
    for (const release of releases.splice(0)) release();
  };
  onFixtureTeardown(releaseLists);
  return { transport, counts, releaseLists };
}

test(
  "removing a device replaces pending snapshot and template list reads",
  async () => {
    const race = removalRaceTransport();
    const queryClient = createQueryClient();
    void queryClient.prefetchInfiniteQuery(
      snapshotListOptions(race.transport, MOCK_IDS.acme, "management"),
    );
    void queryClient.prefetchInfiniteQuery(
      templateListOptions(race.transport, MOCK_IDS.acme, "management"),
    );
    renderConsole(DEVICE_PATH, {
      transport: race.transport,
      queryClient,
      userId: ADMIN,
    });
    await waitFor(() => {
      expect(race.counts.ListSnapshots).toBe(1);
      expect(race.counts.ListTemplates).toBe(1);
    }, WAIT);

    fireEvent.click(
      await screen.findByRole("button", { name: "Remove device" }, WAIT),
    );
    const dialog = await screen.findByRole("alertdialog", {}, WAIT);
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Remove device" }),
      );
    });
    await waitFor(
      () => expect(window.location.pathname).toBe(DEVICES_PATH),
      WAIT,
    );
    await settle(50);

    // The first snapshot and template reads are still pending. They must not
    // replace the lists refreshed after the removal.
    fireEvent.click(
      await screen.findByRole("link", { name: "Snapshots" }, WAIT),
    );
    await waitFor(() => expect(race.counts.ListSnapshots).toBe(2), WAIT);
    await waitFor(() => expect(race.counts.ListTemplates).toBe(2), WAIT);
    expect(
      await screen.findByRole("radio", { name: "Snapshots (0)" }, WAIT),
    ).toBeTruthy();
    expect(
      await screen.findByRole("radio", { name: "Templates (0)" }, WAIT),
    ).toBeTruthy();
    expect(await screen.findByText("No snapshots", {}, WAIT)).toBeTruthy();

    await act(async () => {
      race.releaseLists();
    });
    await settle(100);
    expect(race.counts.ListSnapshots).toBe(2);
    expect(race.counts.ListTemplates).toBe(2);
    expect(screen.getByRole("radio", { name: "Snapshots (0)" })).toBeTruthy();
    expect(screen.getByText("No snapshots")).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: "Templates (0)" }));
    expect(await screen.findByText("No templates", {}, WAIT)).toBeTruthy();
  },
  TEST_SETUP_MS + 20_000,
);
