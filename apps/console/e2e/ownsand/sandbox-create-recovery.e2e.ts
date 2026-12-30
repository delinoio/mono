// SPDX-License-Identifier: Apache-2.0
// Recovery of a create request whose dialog was dismissed before its outcome.
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "../../../../packages/console-ownsand/e2e/dialog-exit.ts";

const SANDBOXES = "/orgs/acme/ownsand/sandboxes";

describe("sandbox create recovery after dismissal", () => {
  for (const colorScheme of ["light", "dark"] as const) {
    test(`retries the dismissed request with its key in ${colorScheme} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      const creates = () =>
        browser.evaluate(
          () =>
            JSON.parse(
              sessionStorage.getItem("ownsand-e2e-creates") ?? "[]",
            ) as { request: string; sandboxId: string }[],
        );
      await browser.emulateMedia({ colorScheme });
      await app.open("/");
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-create-response", "held-lost");
        return true;
      });
      await app.open(SANDBOXES);

      const opener = screen.getByRole("button", "Create sandbox");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const labels = dialog.getByLabel("Labels");
      await opener.tap();
      await labels.fill("team=dismissed-create");
      await dialog.getByLabel("vCPUs").fill("3");
      await dialog.getByRole("button", "Create").tap();
      await expect.poll(async () => (await creates()).length).toBe(1);
      await dialog.getByRole("button", "Cancel").tap();
      await expect(dialog).toBeHidden();
      // The committed request now loses its reply.
      await browser.evaluate(() => {
        window.dispatchEvent(new Event("ownsand-e2e-release-create"));
        return true;
      });

      // The list shows the committed sandbox without a reload or a second
      // create.
      await expect(screen.getByText("team=dismissed-create")).toHaveCount(1);
      expect(await creates()).toHaveLength(1);

      // The closing modal's backdrop swallows taps until its exit ends.
      await waitForDialogExit(browser);
      await opener.tap();
      await expect(dialog.getByRole("status")).toContainText(
        "was never confirmed",
      );
      await expect(labels).toHaveValue("");
      await expect(dialog.getByRole("button", "Create")).toBeEnabled();
      // Wait for the entrance transition before the visual record.
      await expect
        .poll(() =>
          browser.evaluate(
            () =>
              document
                .querySelector('[role="dialog"]')!
                .getAnimations({ subtree: true }).length,
          ),
        )
        .toBe(0);
      await app.screenshot(`sandbox-create-recovery-offer-${colorScheme}`);

      await dialog.getByRole("button", "Review earlier request").tap();
      await expect(labels).toHaveValue("team=dismissed-create");
      await expect(labels).toBeDisabled();
      await expect(dialog.getByLabel("vCPUs")).toHaveValue("3");
      await expect(dialog.getByRole("alert")).toContainText(
        "The sandbox may have been created.",
      );
      // The reviewed request keeps the keyboard focus inside the dialog, on the
      // explanation. Check the containment too: the text of `document.body`
      // includes the alert text, so the text alone also passes on lost focus.
      expect(
        await browser.evaluate(() => {
          const focused = document.activeElement;
          return focused?.closest('[role="dialog"]') ? focused.textContent : "";
        }),
      ).toContain("The sandbox may have been created.");
      await app.screenshot(`sandbox-create-recovery-review-${colorScheme}`);

      await dialog.getByRole("button", "Retry original request").tap();
      const [first] = await creates();
      await expect(browser).toHaveURL(`${SANDBOXES}/${first!.sandboxId}`);
      // The replay sent the same request, including its idempotency key.
      expect(await creates()).toEqual([first, first]);
      expect(first!.request).toContain("idempotencyKey");
      await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
      await expect(screen.getByText("team=dismissed-create")).toHaveCount(1);
      await app.screenshot(`sandbox-create-recovery-list-${colorScheme}`);
    });
  }
});
