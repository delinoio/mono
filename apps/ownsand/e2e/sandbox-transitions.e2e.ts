// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import {
  SandboxEndReason,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import {
  SANDBOX_DELETE_FIXTURE,
  SandboxDeleteOutcome,
} from "./sandbox-delete-mock.ts";
import { SandboxTransitionOutcome } from "./sandbox-transition-mock.ts";

const sandboxPage = test.extend<{
  openSandbox(
    sandboxId: string,
    outcome?: SandboxTransitionOutcome,
  ): Promise<void>;
}>({
  openSandbox: async ({ app, browser, screen }, use) => {
    await use(async (sandboxId, outcome) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      if (outcome !== undefined) {
        await browser.evaluate((value) => {
          sessionStorage.setItem("ownsand-e2e-sandbox-transition", value);
          return true;
        }, outcome);
      }
      await app.open(`/orgs/${MOCK_IDS.acme}/sandboxes/${sandboxId}`);
    });
  },
});

describe("sandbox transitions", () => {
  for (const method of ["pauseSandbox", "resumeSandbox"] as const) {
    test(`${method} reports an offline device and preserves the record`, async ({
      app,
      browser,
    }) => {
      await app.open("/sandbox-offline.html");

      const result = await browser.evaluate(
        (action) => window.tryOfflineSandboxTransition(action),
        method,
      );

      expect(result).toEqual({
        code: Code.Unavailable,
        message: "the sandbox's device is offline",
        state: SandboxState.UNREACHABLE,
        lastKnownState: SandboxState.RUNNING,
        recordUnchanged: true,
      });
    });
  }

  test("removing an offline device clears its sandbox's last known state", async ({
    app,
    browser,
  }) => {
    await app.open("/sandbox-offline.html");

    const result = await browser.evaluate(() =>
      window.removeOfflineSandboxDevice(),
    );

    expect(result.before).toEqual({
      state: SandboxState.UNREACHABLE,
      lastKnownState: SandboxState.RUNNING,
    });
    const endTimeMs = result.detail?.endTimeMs;
    if (endTimeMs == null) throw new Error("GetSandbox returned no end time");
    expect(endTimeMs).toBeGreaterThanOrEqual(result.startedAt);
    expect(endTimeMs).toBeLessThanOrEqual(result.finishedAt);
    const ended = {
      state: SandboxState.DELETED,
      endReason: SandboxEndReason.DEVICE_REMOVED,
      endTimeMs,
      hasLastKnownState: false,
    };
    expect(result.detail).toEqual(ended);
    expect(result.includeEnded).toEqual(ended);
    expect(result.onlyDeleted).toEqual(ended);
    expect(result.inDefaultList).toBe(false);
  });

  for (const {
    action,
    nextAction,
    sandboxId,
    initialState,
    finalState,
    completion,
  } of [
    {
      action: "Pause",
      nextAction: "Resume",
      sandboxId: MOCK_IDS.runningSandbox,
      initialState: "Running",
      finalState: "Paused",
      completion: "The sandbox is paused.",
    },
    {
      action: "Resume",
      nextAction: "Pause",
      sandboxId: MOCK_IDS.pausedSandbox,
      initialState: "Paused",
      finalState: "Running",
      completion: "The sandbox is running.",
    },
  ]) {
    const requested = `${action} requested. Check the sandbox status.`;
    const evidence = action.toLowerCase();

    sandboxPage(
      `shows completion when ${action} is confirmed`,
      async ({ app, openSandbox, screen }) => {
        await openSandbox(sandboxId);
        await screen.getByRole("button", action).tap();

        const notifications = screen.getByRole("region", "Notifications");
        await expect(notifications.getByText(completion)).toBeVisible();
        await expect(screen.getByText(finalState)).toBeVisible();
        await expect(screen.getByRole("button", nextAction)).toBeVisible();
        await app.screenshot(`sandbox-${evidence}-confirmed`);
      },
    );

    sandboxPage(
      `shows a request notice when ${action} returns no sandbox`,
      async ({ app, openSandbox, screen }) => {
        await openSandbox(sandboxId, SandboxTransitionOutcome.Missing);
        await screen.getByRole("button", action).tap();

        // Scope the notice to the visible Notifications region. A live
        // announcement of the same text can briefly match a page-wide locator.
        const notifications = screen.getByRole("region", "Notifications");
        await expect(notifications.getByText(requested)).toBeVisible();
        await expect(notifications.getByText(completion)).toBeHidden();
        await expect(screen.getByText(initialState)).toBeVisible();
        await expect(screen.getByRole("button", action)).toBeVisible();
        await app.screenshot(`sandbox-${evidence}-missing`);
      },
    );

    sandboxPage(
      `keeps the existing error when ${action} is rejected`,
      async ({ app, openSandbox, screen }) => {
        await openSandbox(sandboxId, SandboxTransitionOutcome.Rejected);
        await screen.getByRole("button", action).tap();

        await expect(
          screen.getByText(
            "OwnSand is not available right now. Try again in a moment.",
          ),
        ).toBeVisible();
        await expect(screen.getByText(requested)).toBeHidden();
        await expect(screen.getByText(completion)).toBeHidden();
        await expect(screen.getByRole("button", action)).toBeVisible();
        await app.screenshot(`sandbox-${evidence}-rejected`);
      },
    );

    sandboxPage(
      `shows ${nextAction} when ${action} is unconfirmed but finishes`,
      async ({ app, openSandbox, screen }) => {
        await openSandbox(sandboxId, SandboxTransitionOutcome.Unconfirmed);
        await screen.getByRole("button", action).tap();

        await expect(
          screen.getByText(
            "OwnSand is not available right now. Try again in a moment.",
          ),
        ).toBeVisible();
        await expect(screen.getByText(finalState)).toBeVisible();
        await expect(screen.getByRole("button", nextAction)).toBeVisible();
        await expect(screen.getByRole("button", action)).toBeHidden();
        await app.screenshot(`sandbox-${evidence}-unconfirmed`);
      },
    );

    sandboxPage(
      `waits for the response and refresh when ${action} returns the previous state`,
      async ({ app, browser, openSandbox, screen }) => {
        await openSandbox(sandboxId, SandboxTransitionOutcome.Pending);
        const button = screen.getByRole("button", action);
        await button.tap();
        await expect(button).toHaveAttribute("aria-busy", "true");

        async function release(phase: "mutation" | "refresh") {
          await browser.evaluate((heldPhase) => {
            if (
              sessionStorage.getItem("ownsand-e2e-sandbox-held") !== heldPhase
            ) {
              throw new Error(`No held sandbox ${heldPhase}`);
            }
            window.dispatchEvent(
              new Event(`ownsand-e2e-release-sandbox-${heldPhase}`),
            );
            return true;
          }, phase);
        }

        await expect(button).toBeFocused();
        await browser.keyboard.press("Enter");
        await release("mutation");
        await expect
          .poll(() =>
            browser.evaluate(() =>
              sessionStorage.getItem("ownsand-e2e-sandbox-held"),
            ),
          )
          .toBe("refresh");
        await expect(button).toHaveAttribute("aria-busy", "true");
        const notifications = screen.getByRole("region", "Notifications");
        await expect(notifications.getByText(requested)).toBeHidden();
        await expect(button).toBeFocused();
        await browser.keyboard.press("Space");
        await app.screenshot(`sandbox-${evidence}-refreshing`);

        await release("refresh");
        await expect(notifications.getByText(requested)).toBeVisible();
        await expect(notifications.getByText(completion)).toBeHidden();
        await expect(screen.getByText(initialState)).toBeVisible();
        await expect(button).toBeVisible();
        expect(
          await browser.evaluate(() =>
            sessionStorage.getItem("ownsand-e2e-sandbox-transition-count"),
          ),
        ).toBe("1");
        await app.screenshot(`sandbox-${evidence}-pending`);
      },
    );
  }
});

const sandboxDeletePage = test.extend<{
  deletion: {
    confirm(outcome: SandboxDeleteOutcome): Promise<void>;
    setPollAction: Window["sandboxDeleteFixture"]["setPollAction"];
    counts(): Promise<ReturnType<Window["sandboxDeleteFixture"]["readCounts"]>>;
  };
}>({
  deletion: async ({ app, browser, screen }, use) => {
    await use({
      async confirm(outcome) {
        await app.open("/");
        await screen.getByRole("button", "Sign in with Delino").tap();
        await expect(
          screen.getByRole("link", "Acme Robotics Owner"),
        ).toBeVisible();
        await browser.evaluate(
          ({ key, value }) => {
            sessionStorage.setItem(key, value);
            return true;
          },
          { key: SANDBOX_DELETE_FIXTURE, value: outcome },
        );
        await app.open(
          `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
        );
        await expect(
          screen.getByText("Running", { exact: true }),
        ).toBeVisible();
        await expect(screen.getByRole("link", "build-box-1")).toBeVisible();
        await screen.getByRole("button", "Delete", { exact: true }).tap();
        await screen.getByRole("button", "Delete sandbox").tap();
      },
      async setPollAction(action) {
        await browser.evaluate((next) => {
          window.sandboxDeleteFixture.setPollAction(next);
          return true;
        }, action);
      },
      counts: () =>
        browser.evaluate(() => window.sandboxDeleteFixture.readCounts()),
    });
  },
});

describe("sandbox deletion reconciliation", () => {
  sandboxDeletePage(
    "allows a manual retry after the deadline if the sandbox is still running",
    async ({ app, deletion, screen }) => {
      await deletion.confirm(SandboxDeleteOutcome.StillRunning);

      await expect(
        screen.getByText("Something went wrong. Try again."),
      ).toBeVisible();
      await expect(screen.getByText("Running", { exact: true })).toBeVisible();
      const retry = screen.getByRole("button", "Delete sandbox");
      await expect(retry).toBeEnabled();
      expect(await deletion.counts()).toMatchObject({
        deletes: 1,
        detailReadsAfterDelete: 1,
      });
      await app.screenshot("delete-deadline-running");

      await retry.tap();
      await expect
        .poll(async () => (await deletion.counts()).detailReadsAfterDelete)
        .toBe(2);
      expect((await deletion.counts()).deletes).toBe(2);
    },
  );

  for (const outcome of [
    SandboxDeleteOutcome.Immediate,
    SandboxDeleteOutcome.Delayed,
  ]) {
    sandboxDeletePage(
      `refreshes device allocation after a delete deadline with ${outcome} completion`,
      async ({ app, deletion, screen }) => {
        await deletion.confirm(outcome);

        if (outcome === SandboxDeleteOutcome.Delayed) {
          await expect(
            screen.getByText("Deleting", { exact: true }),
          ).toBeVisible();
          expect((await deletion.counts()).detailReadsAfterDelete).toBe(1);
          await app.screenshot("delete-deadline-deleting");
          await deletion.setPollAction("settle");
        }

        await expect(
          screen.getByText("Deleted", { exact: true }),
        ).toBeVisible();
        await expect(screen.getByRole("button", "Delete sandbox")).toBeHidden();
        await expect
          .poll(async () => (await deletion.counts()).allocatedVcpus)
          .toBe(8);
        expect((await deletion.counts()).deletes).toBe(1);
        if (outcome === SandboxDeleteOutcome.Immediate) {
          expect((await deletion.counts()).detailReadsAfterDelete).toBe(1);
        } else {
          expect(
            (await deletion.counts()).detailReadsAfterDelete,
          ).toBeGreaterThan(1);
        }
        await app.screenshot(`delete-deadline-${outcome}-completed`);

        await screen.getByRole("link", "Devices", { exact: true }).tap();
        await expect(
          screen.getByRole("cell", "8 of 24 (16 × 1.5)", { exact: true }),
        ).toBeVisible();
        await app.screenshot(`delete-deadline-${outcome}-allocation`);
      },
    );
  }

  test("shows a pending delete in the list right after a delete deadline", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate(
      ({ key, value }) => {
        sessionStorage.setItem(key, value);
        return true;
      },
      { key: SANDBOX_DELETE_FIXTURE, value: SandboxDeleteOutcome.Delayed },
    );
    // Load the list first and navigate inside the app, so the list is cached
    // and still fresh when the page returns to it.
    await app.open(`/orgs/${MOCK_IDS.acme}/sandboxes`);
    await screen.getByRole("link", "0193a000…00a1").tap();
    await screen.getByRole("button", "Delete", { exact: true }).tap();
    await screen.getByRole("button", "Delete sandbox").tap();
    await expect(screen.getByText("Deleting", { exact: true })).toBeVisible();
    expect(
      await browser.evaluate(() => window.sandboxDeleteFixture.readCounts()),
    ).toMatchObject({ deletes: 1, detailReadsAfterDelete: 1 });
    // A tap during the closing transition of the dialog does not navigate.
    await expect(screen.getByRole("alertdialog")).toBeHidden();
    await app.screenshot("delete-deadline-detail-deleting");

    await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
    await expect(
      screen.getByRole("heading", "Sandboxes", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByText("Deleting", { exact: true })).toBeVisible();
    await app.screenshot("delete-deadline-list-deleting");
  });

  sandboxDeletePage(
    "refreshes allocation when a list poll confirms deletion after a failed poll",
    async ({ app, deletion, screen }) => {
      await deletion.confirm(SandboxDeleteOutcome.Accepted);
      await expect(screen.getByText("Deleting", { exact: true })).toBeVisible();
      await expect(screen.getByRole("button", "Delete sandbox")).toBeHidden();
      const detailReads = (await deletion.counts()).deviceReads;
      await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
      await screen.getByRole("checkbox", "Show ended sandboxes").tap();
      await expect(screen.getByText("Deleting", { exact: true })).toBeVisible();
      await expect
        .poll(async () => (await deletion.counts()).deviceReads)
        .toBeGreaterThan(detailReads);
      const beforePoll = (await deletion.counts()).deviceReads;
      expect((await deletion.counts()).allocatedVcpus).toBe(10);

      await deletion.setPollAction("fail");
      const refreshError = screen.getByText(/The last refresh failed/);
      await expect(refreshError).toBeVisible();
      await expect(screen.getByText("Deleting", { exact: true })).toBeVisible();
      expect((await deletion.counts()).deviceReads).toBe(beforePoll);
      await app.screenshot("delete-list-poll-failed");

      await deletion.setPollAction("settle");
      await expect(refreshError).toBeHidden();
      await expect(screen.getByText("Deleting", { exact: true })).toBeHidden();
      await expect(screen.getByRole("link", "0193a000…00a1")).toBeVisible();
      await expect
        .poll(async () => (await deletion.counts()).allocatedVcpus)
        .toBe(8);
      expect((await deletion.counts()).deletes).toBe(1);
      await app.screenshot("delete-list-settled");

      await screen.getByRole("link", "Devices", { exact: true }).tap();
      await expect(
        screen.getByRole("cell", "8 of 24 (16 × 1.5)", { exact: true }),
      ).toBeVisible();
      await app.screenshot("delete-list-allocation");
    },
  );

  for (const changeFilter of [false, true]) {
    sandboxDeletePage(
      `does not infer completion from ${changeFilter ? "a different filter" : "a missing row"}`,
      async ({ app, deletion, screen }) => {
        await deletion.confirm(SandboxDeleteOutcome.Accepted);
        await expect(
          screen.getByText("Deleting", { exact: true }),
        ).toBeVisible();
        await expect(screen.getByRole("button", "Delete sandbox")).toBeHidden();
        const detailReads = (await deletion.counts()).deviceReads;
        await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
        await expect(
          screen.getByRole("heading", "Sandboxes", { level: 1 }),
        ).toBeVisible();
        await expect(
          screen.getByText("Deleting", { exact: true }),
        ).toBeVisible();
        await expect
          .poll(async () => (await deletion.counts()).deviceReads)
          .toBeGreaterThan(detailReads);
        const beforePoll = (await deletion.counts()).deviceReads;

        if (changeFilter) {
          await deletion.setPollAction("settle-on-deleted-filter");
          await screen.getByRole("combobox", "State").tap();
          await screen.getByRole("option", "Deleted").tap();
          await expect(screen.getByRole("link", "0193a000…00a1")).toBeVisible();
        } else {
          await deletion.setPollAction("settle");
          await expect(screen.getByRole("link", "0193a000…00a1")).toBeHidden();
        }

        await expect(
          screen.getByText("Deleting", { exact: true }),
        ).toBeHidden();
        expect((await deletion.counts()).deviceReads).toBe(beforePoll);
        await app.screenshot(
          changeFilter
            ? "delete-list-filter-change"
            : "delete-list-missing-row",
        );
        await screen.getByRole("link", "Devices", { exact: true }).tap();
        await expect(
          screen.getByRole("cell", "10 of 24 (16 × 1.5)", { exact: true }),
        ).toBeVisible();
      },
    );
  }
});
