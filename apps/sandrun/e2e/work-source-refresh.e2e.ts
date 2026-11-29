// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { waitForDialogExit } from "./dialog-exit.ts";

describe("first work-source setup", () => {
  for (const mode of ["agent", "github-overview", "github-list"] as const) {
    for (const rejected of [false, true]) {
      test(`${mode}: ${rejected ? "rejected" : "successful"} write`, async ({
        app,
        browser,
        screen,
      }) => {
        const overview = `/orgs/${MOCK_IDS.globex}`;
        const state = () =>
          browser.evaluate(() => window.workSourceRefresh.state());
        await app.open("/");
        await screen.getByRole("button", "Sign in with Delino").tap();
        await expect(
          screen.getByRole("heading", "Organizations"),
        ).toBeVisible();
        await app.open(`/work-source-refresh-fixture.html?mode=${mode}`);

        if (mode === "agent") {
          await screen.getByRole("button", "Create agent integration").tap();
          const dialog = screen.getByRole(
            "dialog",
            "Create an agent integration",
          );
          await dialog
            .getByLabel("Name", { exact: true })
            .fill("first-integration");
          await dialog
            .getByLabel("Environment key", { exact: true })
            .fill("fixture-key");
          await dialog.getByRole("button", "Create integration").tap();
          await expect
            .poll(async () => (await state()).writeStarted)
            .toBe(true);
          await browser.keyboard.press("Escape");
          await waitForDialogExit(browser);
          await screen.getByRole("link", "Overview", { exact: true }).tap();
        } else {
          await screen.getByRole("combobox", "SandRun organization").tap();
          await screen.getByRole("option", "Globex (admin)").tap();
          await screen.getByRole("button", "Link installation").tap();
          await expect
            .poll(async () => (await state()).writeStarted)
            .toBe(true);
          await screen.getByRole("link", "SandRun").tap();
          await screen.getByRole("link", "Globex Admin").tap();
          if (mode === "github-list") {
            await screen
              .getByRole("link", "Integrations", { exact: true })
              .tap();
          }
        }

        await browser.evaluate(() => {
          window.workSourceRefresh.startOtherRead();
          return null;
        });
        await expect.poll(async () => (await state()).otherAborted).toBe(false);
        await expect.poll(async () => (await state()).readCount).toBe(1);
        const historyLength = await browser.evaluate(
          () => window.history.length,
        );
        await browser.evaluate((fail) => {
          window.workSourceRefresh.finishWrite(fail);
          return null;
        }, rejected);
        await expect
          .poll(async () => (await state()).writeStatus)
          .toBe(rejected ? "error" : "success");

        const expected =
          mode === "github-list"
            ? rejected
              ? screen.getByText("No GitHub organization is connected")
              : screen.getByText("github-org-51000001", { exact: false })
            : screen.getByRole(
                "link",
                rejected
                  ? "Connect GitHub or create an agent integration"
                  : "Create a runner profile",
              );

        if (!rejected) await expect(expected).toBeVisible();
        expect(await state()).toMatchObject({
          readCount: rejected ? 1 : 2,
          readReleased: false,
          readAborted: !rejected,
          otherAborted: false,
        });
        await browser.evaluate(() => {
          window.workSourceRefresh.releaseFirstRead();
          window.workSourceRefresh.releaseOtherRead();
          return null;
        });
        await expect.poll(async () => (await state()).readReleased).toBe(true);
        await expect(expected).toBeVisible();
        await expect(browser).toHaveURL(
          mode === "github-list" ? `${overview}/integrations` : overview,
        );
        expect(await browser.evaluate(() => window.history.length)).toBe(
          historyLength,
        );
        await app.screenshot(
          `first-work-source-${mode}-${rejected ? "rejected" : "successful"}`,
        );
      });
    }
  }
});
