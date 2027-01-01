// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

const SESSION_ENDED = "Your session ended. Sign in again.";
const WAIT = { timeout: 10_000 };

// Two page renders in happy-dom can exceed the 5-second default on a busy runner.
rs.setConfig({ testTimeout: 30_000 });
const ended = () => new ConnectError("the session ended", Code.Unauthenticated);

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

const click = (element: HTMLElement) =>
  act(async () => {
    fireEvent.click(element);
  });

/** Renders the snapshots page with `extra` more ready snapshots. */
async function snapshotsPage(extra = 0) {
  const held = holdingTransport(["ExportSnapshot"]);
  const client = createClient(SnapshotService, held.transport);
  const ids: string[] = [MOCK_IDS.snapshot];
  for (let i = 0; i < extra; i++) {
    const { snapshot } = await client.createSnapshot({
      organizationId: MOCK_IDS.acme,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    ids.push(snapshot!.snapshotId);
  }
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport: held.transport,
  });
  await screen.findByRole("list", { name: "Snapshots" }, WAIT);
  await settle(60);
  const exportButton = (id: string) =>
    screen.getByRole("button", { name: `Export snapshot ${shortIdText(id)}` });
  const exportCalls = () => held.calls.ExportSnapshot ?? [];
  const started = async (count: number) =>
    waitFor(() => expect(exportCalls()).toHaveLength(count), WAIT);
  return { ids, exportButton, exportCalls, started };
}

const settleCall = (
  calls: ReturnType<typeof holdingTransport>["calls"][string],
  index: number,
  error?: ConnectError,
) =>
  act(async () => {
    calls[index]!.settle(error);
    await new Promise((resolve) => setTimeout(resolve, 30));
  });

describe("sign-in notice after a direct action", () => {
  test("a successful manual export retry clears the notice", async () => {
    const page = await snapshotsPage();
    await click(page.exportButton(page.ids[0]!));
    await page.started(1);
    await settleCall(page.exportCalls(), 0, ended());
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(screen.getByRole("list", { name: "Snapshots" })).toBeTruthy();

    await click(page.exportButton(page.ids[0]!));
    await page.started(2);
    // The notice stays until the retry completes: nothing replays by itself.
    expect(screen.queryByText(SESSION_ENDED)).toBeTruthy();
    await settleCall(page.exportCalls(), 1);
    await waitFor(() => expect(screen.queryByText(SESSION_ENDED)).toBeNull());
    expect(
      (
        await screen.findAllByText(
          `Export already complete for snapshot ${shortIdText(page.ids[0]!)}.`,
          {},
          WAIT,
        )
      ).length,
    ).toBeGreaterThan(0);
    expect(page.exportCalls()).toHaveLength(2);
  });

  test("a successful policy save clears the notice and the failed save keeps the draft", async () => {
    const held = holdingTransport(["UpdateAgentVersionPolicy"]);
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, {
      transport: held.transport,
    });
    const policy = within(
      await screen.findByRole("region", { name: "Agent version policy" }, WAIT),
    );
    const hold = await policy.findByRole("radio", { name: "Hold updates" });
    await click(hold);
    await click(policy.getByRole("button", { name: "Save policy" }));
    await waitFor(
      () => expect(held.calls.UpdateAgentVersionPolicy).toHaveLength(1),
      WAIT,
    );
    await settleCall(held.calls.UpdateAgentVersionPolicy!, 0, ended());
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(hold.getAttribute("aria-checked")).toBe("true");

    await click(policy.getByRole("button", { name: "Save policy" }));
    await waitFor(
      () => expect(held.calls.UpdateAgentVersionPolicy).toHaveLength(2),
      WAIT,
    );
    await settleCall(held.calls.UpdateAgentVersionPolicy!, 1);
    await waitFor(() => expect(screen.queryByText(SESSION_ENDED)).toBeNull());
    expect(
      (await screen.findAllByText("Agent version policy saved.", {}, WAIT))
        .length,
    ).toBeGreaterThan(0);
  });

  // Attempt 1 is the first row and attempt 2 the second. The newer attempt
  // decides, whatever the order of the completions.
  test.each([
    { newer: "fails", release: [0, 1], notice: true },
    { newer: "fails", release: [1, 0], notice: true },
    { newer: "succeeds", release: [0, 1], notice: false },
    { newer: "succeeds", release: [1, 0], notice: false },
  ] as const)(
    "two exports whose newer attempt $newer, released in order $release, leave notice=$notice",
    async ({ newer, release, notice }) => {
      const page = await snapshotsPage(1);
      await click(page.exportButton(page.ids[0]!));
      await click(page.exportButton(page.ids[1]!));
      await page.started(2);
      const calls = page.exportCalls();
      const failing = newer === "fails" ? 1 : 0;
      for (const index of release) {
        await settleCall(calls, index, index === failing ? ended() : undefined);
      }
      await settle(60);
      expect(screen.queryByText(SESSION_ENDED) !== null).toBe(notice);
    },
  );

  test("a completion from an earlier visit does not reach the next visit", async () => {
    const page = await snapshotsPage();
    await click(page.exportButton(page.ids[0]!));
    await page.started(1);

    await click(screen.getByRole("link", { name: "Members" }));
    await screen.findByRole("heading", { name: "Members" }, WAIT);
    await click(screen.getByRole("link", { name: "Snapshots" }));
    await screen.findByRole("list", { name: "Snapshots" }, WAIT);
    await settleCall(page.exportCalls(), 0, ended());
    await settle(60);
    expect(screen.queryByText(SESSION_ENDED)).toBeNull();
    expect(screen.getByRole("list", { name: "Snapshots" })).toBeTruthy();
  });
});
