// SPDX-License-Identifier: Apache-2.0
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

import {
  OVERVIEW_RUNNING_FIXTURE,
  OverviewRunningScenario,
} from "../../../../packages/console-sandrun/e2e/overview-running-fixture.ts";

describe("Overview running requests", () => {
  for (const [scenario, stateLabel, queued] of [
    [OverviewRunningScenario.Paused, "Paused", 0],
    [OverviewRunningScenario.ResumeQueued, "Waiting to resume", 1],
  ] as const) {
    test(`omits the running footnote with only a ${stateLabel} session`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ({ key, scenario }) => {
          sessionStorage.setItem(key, scenario);
          return null;
        },
        { key: OVERVIEW_RUNNING_FIXTURE, scenario },
      );
      await app.open("/orgs/acme/sandrun");

      await expect(screen.getByText("No request is waiting")).toBeVisible();
      await expect(
        screen.getByRole("button", "Waiting in queue 0", { exact: true }),
      ).toBeVisible();
      await expect(screen.getByText(/starting or running\./)).toBeHidden();
      await screen
        .getByRole("button", "Active requests 1", { exact: true })
        .tap();

      const table = screen.getByRole("table", "Requests");
      await expect(
        table.getByRole("cell", stateLabel, { exact: true }),
      ).toBeVisible();
      const cards = browser.locator(".dui-stat-card");
      await expect(
        cards
          .filter({ hasText: "Queued requests" })
          .getByText(String(queued), { exact: true }),
      ).toBeVisible();
      await expect(
        cards
          .filter({ hasText: "Running requests" })
          .getByText("0", { exact: true }),
      ).toBeVisible();
    });
  }

  test("counts live starting, running and pause transitions from WatchQueue", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(
      ({ key, scenario }) => {
        sessionStorage.setItem(key, scenario);
        return null;
      },
      {
        key: OVERVIEW_RUNNING_FIXTURE,
        scenario: OverviewRunningScenario.Paused,
      },
    );
    await app.open("/orgs/acme/sandrun");

    const note = screen.getByText("1 request is starting or running.", {
      exact: true,
    });
    await expect(screen.getByText("No request is waiting")).toBeVisible();
    await expect(note).toBeHidden();
    for (const [state, counted] of [
      [RequestState.RESUME_QUEUED, false],
      [RequestState.RESUMING, true],
      [RequestState.RUNNING, true],
      [RequestState.PAUSING, true],
      [RequestState.PAUSED, false],
      [RequestState.STARTING, true],
    ] as const) {
      await browser.evaluate((state) => {
        if (!window.setSandRunQueueSessionState) {
          throw new Error("WatchQueue fixture is not ready");
        }
        window.setSandRunQueueSessionState(state);
        return null;
      }, state);
      if (counted) {
        await expect(note).toBeVisible();
      } else {
        await expect(note).toBeHidden();
      }
    }
  });

  test("counts the running GitHub job and keeps the waiting row and Requests summaries distinct", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(
      ({ key, scenario }) => {
        sessionStorage.setItem(key, scenario);
        return null;
      },
      {
        key: OVERVIEW_RUNNING_FIXTURE,
        scenario: OverviewRunningScenario.Mixed,
      },
    );
    await app.open("/orgs/acme/sandrun");

    const waiting = screen.getByRole("table", "Waiting requests");
    await expect(waiting.getByRole("cell", "queued-job")).toBeVisible();
    await expect(waiting.getByRole("row")).toHaveCount(2);
    await expect(
      screen.getByRole("button", "Waiting in queue 1", { exact: true }),
    ).toBeVisible();
    await expect(
      screen.getByText("1 request is starting or running.", { exact: true }),
    ).toBeVisible();
    await screen
      .getByRole("button", "Active requests 3", { exact: true })
      .tap();

    const cards = browser.locator(".dui-stat-card");
    await expect(
      cards
        .filter({ hasText: "Queued requests" })
        .getByText("2", { exact: true }),
    ).toBeVisible();
    await expect(
      cards
        .filter({ hasText: "Running requests" })
        .getByText("1", { exact: true }),
    ).toBeVisible();
  });
});
