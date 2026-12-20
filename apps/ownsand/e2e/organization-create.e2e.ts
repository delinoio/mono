// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "./dialog-exit.ts";

const incompleteReply = /The organization may have been created/;

const organizationCreate = test.extend<{
  createSubmittedOrganization(reply: string, name: string): Promise<void>;
}>({
  createSubmittedOrganization: async ({ app, browser, screen }, use) => {
    await use(async (reply, name) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate((response) => {
        sessionStorage.setItem(
          "ownsand-e2e-organization-create-reply",
          response,
        );
        return null;
      }, reply);
      await screen.getByRole("button", "Create organization").tap();
      await browser.keyboard.type(name);
      await screen.getByRole("button", "Create", { exact: true }).tap();
    });
  },
});

describe("incomplete organization creation replies", () => {
  for (const reply of ["missing-organization", "empty-id"]) {
    organizationCreate(
      `keeps the form open when the response contains ${reply}`,
      async ({ app, browser, screen, createSubmittedOrganization }) => {
        await createSubmittedOrganization(reply, "Fabrikam");

        const dialog = screen.getByRole("dialog", "Create an organization");
        await expect(dialog.getByLabel("Organization name")).toHaveValue(
          "Fabrikam",
        );
        await expect(dialog.getByText(incompleteReply)).toBeVisible();
        await expect(
          dialog.getByText(/check the organization list/),
        ).toBeVisible();
        await expect(browser).toHaveURL("/");
        await app.screenshot(`organization-create-${reply}`);

        await dialog.getByRole("button", "Cancel").tap();
        await waitForDialogExit(browser);
        await expect(screen.getByRole("link", "Fabrikam Owner")).toBeVisible();
        expect(
          await browser.evaluate(() =>
            sessionStorage.getItem("ownsand-e2e-organization-create-count"),
          ),
        ).toBe("1");
        await app.screenshot(`organization-list-after-${reply}`);
      },
    );
  }

  organizationCreate(
    "refreshes after dismissal without changing a newer dialog",
    async ({ app, browser, screen, createSubmittedOrganization }) => {
      await createSubmittedOrganization(
        "late-missing-organization",
        "Fabrikam",
      );
      const dialog = screen.getByRole("dialog", "Create an organization");
      await expect(dialog.getByRole("button", "Create")).toBeDisabled();
      expect(
        await browser.evaluate(() =>
          sessionStorage.getItem("ownsand-e2e-organization-create-count"),
        ),
      ).toBe("1");
      await browser.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);

      await screen.getByRole("button", "Create organization").tap();
      await browser.keyboard.type("New draft");
      await browser.evaluate(() => {
        window.dispatchEvent(
          new Event("ownsand-e2e-release-organization-create"),
        );
        return null;
      });

      // Wait for the refresh due to the first request before checking the new form.
      await expect(screen.getByText("Fabrikam", { exact: true })).toBeVisible();
      await expect(dialog.getByLabel("Organization name")).toHaveValue(
        "New draft",
      );
      await expect(dialog.getByText(incompleteReply)).toBeHidden();
      await expect(browser).toHaveURL("/");
      await app.screenshot("organization-create-newer-draft");
    },
  );
});

test("shows the initial billing deadline after organization creation", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  const deadline = await browser.evaluate(() => {
    Date.now = () => Date.UTC(2026, 10, 20, 12);
    return new Date(Date.UTC(2026, 10, 23, 12)).toLocaleString("en-US", {
      dateStyle: "medium",
      timeStyle: "short",
    });
  });

  await screen.getByRole("button", "Create organization").tap();
  const dialog = screen.getByRole("dialog", "Create an organization");
  await dialog.getByLabel("Organization name").fill("Fabrikam");
  await dialog.getByRole("button", "Create", { exact: true }).tap();

  await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+\/sandboxes$/);
  const banner = screen.getByRole("region", "This organization is blocked");
  await expect(
    banner.getByText("No billing account is linked to this organization."),
  ).toBeVisible();
  await expect(
    banner.getByText(
      `Unless billing is fixed, the organization is suspended on ${deadline} and its running sandboxes are paused.`,
      { exact: false },
    ),
  ).toBeVisible();
  await app.screenshot("organization-create-billing-deadline");
});

describe("display name byte limits", () => {
  const mixedBoundary = `${"한".repeat(33)}A`;
  const overlongMultibyte = "한".repeat(34);

  test("validates before creating an organization and submits the trimmed boundary", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-organization-create-reply", "record");
      return null;
    });
    await screen.getByRole("button", "Create organization").tap();
    const dialog = screen.getByRole("dialog", "Create an organization");
    const name = dialog.getByLabel("Organization name");
    const submit = dialog.getByRole("button", "Create", { exact: true });

    await name.fill(overlongMultibyte);
    await submit.tap();
    await expect(
      dialog.getByText("Enter a name of at most 100 bytes."),
    ).toBeVisible();
    expect(
      await browser.evaluate(() =>
        sessionStorage.getItem("ownsand-e2e-organization-create-count"),
      ),
    ).toBeNull();
    await app.screenshot("organization-name-over-byte-limit");

    await name.fill(`  ${mixedBoundary}  `);
    await expect(
      dialog.getByText("Enter a name of at most 100 bytes."),
    ).toBeHidden();
    await submit.tap();
    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+\/sandboxes$/);
    expect(
      await browser.evaluate(() => ({
        name: sessionStorage.getItem("ownsand-e2e-organization-create-name"),
        count: sessionStorage.getItem("ownsand-e2e-organization-create-count"),
      })),
    ).toEqual({ name: mixedBoundary, count: "1" });
  });

  for (const target of ["organization", "apiKey", "template"] as const) {
    test(`validates ${target} names and stores only valid names in the mock`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/display-name.html");
      await expect(
        screen.getByText("Display name RPC fixture ready"),
      ).toBeVisible();
      const create = (name: string) =>
        browser.evaluate(
          ({ target, name }) => window.displayNameFixture.create(target, name),
          { target, name },
        );
      const names = () =>
        browser.evaluate(
          (target) => window.displayNameFixture.list(target),
          target,
        );
      const initial = await names();
      // The mock stores a valid name exactly as sent, padding included.
      const accepted = ["a".repeat(100), mixedBoundary, "  Padded  "];
      for (const name of accepted) {
        expect(await create(name)).toEqual({ name });
      }
      expect(await names()).toEqual([...initial, ...accepted]);

      // The byte limit applies to the raw name, so padding that pushes a
      // boundary-length name over 100 bytes is rejected without trimming.
      for (const name of [
        " ",
        "a".repeat(101),
        overlongMultibyte,
        `  ${mixedBoundary}  `,
      ]) {
        expect(await create(name)).toEqual({ code: Code.InvalidArgument });
        expect(await names()).toEqual([...initial, ...accepted]);
      }
    });
  }
});
