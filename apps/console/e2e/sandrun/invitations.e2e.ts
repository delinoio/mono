// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";
import {
  MEMBERSHIP_INVITATION_FIXTURE,
  MEMBERSHIP_INVITATION_ID,
  MEMBERSHIP_INVITATION_SECRET,
} from "../../products/sandrun/e2e/membership-invitation-fixture.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";

import { ACME, CONTOSO, GLOBEX, INVITATION_SECRET } from "./seed-data.ts";

describe("invitations", () => {
  useModuleFixture("sandrun");
  const invitationPath = "/invitations/accept";
  const recoveryNotice = "You may have joined the organization.";
  const invalidInvitationNotice =
    "This item was not found, or you no longer have access to it.";
  const followUpSecret = "sri_follow_up_invitation";

  for (const { mode, response } of [
    { mode: "missing", response: "an omitted organization" },
    { mode: "empty", response: "an empty organization ID" },
    { mode: "whitespace", response: "a whitespace-only organization ID" },
  ]) {
    test(`offers Organizations after an incomplete invitation response with ${response}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await expect(screen.getByRole("link", "Contoso Member")).toBeHidden();
      await screen
        .getByLabel("Invitation link or secret")
        .fill(INVITATION_SECRET);
      await screen.getByRole("button", "Continue").tap();
      await browser.evaluate((mode) => {
        sessionStorage.setItem("sandrun-e2e-invitation-response", mode);
        return null;
      }, mode);

      const join = screen.getByRole("button", "Join organization");
      await join.tap();

      const alert = screen.getByRole("main").getByRole("alert");
      await expect(alert).toHaveText(recoveryNotice);
      await expect(browser).toHaveURL(invitationPath);
      await expect(join).toHaveCount(0);
      await expect(screen.getByLabel("Invitation link or secret")).toHaveCount(
        0,
      );
      await app.screenshot(`invitation-recovery-${mode}`);

      await screen.getByRole("link", "Go to your organizations").tap();
      await expect(browser).toHaveURL("/");
      await expect(screen.getByRole("link", "Contoso Member")).toBeVisible();
    });
  }

  test("restores the form from a replacement link after invitation recovery", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`${invitationPath}#secret=${INVITATION_SECRET}`);
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-invitation-response", "missing");
      return null;
    });
    const join = screen.getByRole("button", "Join organization");
    await join.tap();
    await expect(screen.getByText(recoveryNotice)).toBeVisible();

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, followUpSecret);

    await expect(browser).toHaveURL(invitationPath);
    await expect(screen.getByText(recoveryNotice)).toHaveCount(0);
    await expect(screen.getByLabel("Invitation link or secret")).toBeFocused();
    await expect(join).toBeEnabled();
    await join.tap();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeVisible();
  });

  test("keeps a reopened invitation pending until its original request settles", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`${invitationPath}#secret=${INVITATION_SECRET}`);
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-invitation-response", "held");
      return null;
    });
    const join = screen.getByRole("button", "Join organization");
    await join.tap();
    await expect
      .poll(() =>
        browser.evaluate(() =>
          sessionStorage.getItem("sandrun-e2e-invitation-held"),
        ),
      )
      .toBe("true");

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, followUpSecret);
    await expect(join).toBeEnabled();
    await join.tap();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeVisible();
    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, INVITATION_SECRET);
    await expect(browser).toHaveURL(invitationPath);
    await expect(join).toBeDisabled();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toHaveCount(0);
    await app.screenshot("reopened-invitation-pending");
    await browser.evaluate(async () => {
      window.dispatchEvent(new Event("sandrun-e2e-release-invitation"));
      // Let the successful response and its cache refresh settle.
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      return null;
    });

    await expect(browser).toHaveURL(invitationPath);
    await expect(screen.getByText(recoveryNotice)).toHaveCount(0);
    await expect(join).toBeEnabled();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toHaveCount(0);
    await screen.getByRole("link", "SandRun", { exact: true }).tap();
    await expect(screen.getByRole("link", "Contoso Member")).toBeVisible();
  });

  test("revokes an admin's invitation when the owner removes that admin", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, MEMBERSHIP_INVITATION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await screen.getByRole("link", "Members").tap();
    await expect(screen.getByText("sri_ada_…")).toBeVisible();

    const admin = screen.getByRole("listitem").filter({ hasText: "Ada Park" });
    await admin.getByRole("button", "Remove", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", "Remove Ada Park (mock-user-ada)?", {
        exact: true,
      })
      .getByRole("button", "Remove member")
      .tap();
    await waitForDialogExit(browser);
    await expect(screen.getByText("No pending invitations")).toBeVisible();
    await app.screenshot("invitations-after-creator-removal");

    await screen.getByRole("link", "Audit events").tap();
    const revocations = screen
      .getByRole("table", "Audit events")
      .getByRole("row")
      .filter({ hasText: "Invitation revoked" });
    await expect(revocations).toHaveCount(1);
    await expect(revocations).toContainText(MEMBERSHIP_INVITATION_ID);
    await app.screenshot("invitation-revocation-audit");
  });

  test("shows the canceled dev session after leaving and rejoining an organization", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, MEMBERSHIP_INVITATION_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    const queue = screen.getByRole("table", "Waiting requests");
    await expect(queue).toContainText("Dev session");
    await screen.getByRole("link", "Members").tap();

    await screen.getByRole("button", "Invite someone").tap();
    await screen.getByRole("button", "Create link").tap();
    const invitation = screen.getByRole("dialog", "Your invitation link");
    await expect(invitation).toBeVisible();
    const link = await browser.evaluate(
      () =>
        (
          document.querySelector(
            'textarea[aria-label="Invitation link"]',
          ) as HTMLTextAreaElement | null
        )?.value ?? "",
    );
    expect(link).toContain("/invitations/accept#secret=");
    await invitation.getByRole("button", "Done").tap();
    await expect(invitation).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Settings").tap();
    await screen.getByRole("combobox", "New owner").tap();
    await screen
      .getByRole("option", "Ada Park (mock-user-ada)", { exact: true })
      .tap();
    await screen.getByRole("button", "Transfer", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", "Make Ada Park (mock-user-ada) the owner?")
      .getByRole("button", "Transfer ownership")
      .tap();
    await expect(
      screen.getByRole("heading", "Transfer ownership"),
    ).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Members").tap();
    await screen.getByRole("button", "Leave organization").tap();
    await screen
      .getByRole("alertdialog", "Leave this organization?")
      .getByRole("button", "Leave organization")
      .tap();
    await expect(browser).toHaveURL("/");
    await expect(
      screen.getByRole("link", "Northwind Labs Member"),
    ).toBeVisible();
    await expect(screen.getByRole("link", /Acme Robotics/)).toBeHidden();
    await waitForDialogExit(browser);

    await screen.getByLabel("Invitation link or secret").tap();
    await browser.keyboard.type(link);
    await screen.getByRole("button", "Continue").tap();
    const join = screen.getByRole("button", "Join organization");
    await join.tap();
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeVisible();
    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, MEMBERSHIP_INVITATION_SECRET);
    await expect(
      screen.getByRole("alert").getByText(invalidInvitationNotice),
    ).toBeHidden();
    await join.tap();
    await expect(browser).toHaveURL(`/orgs/${ACME}`);
    await expect(queue).toContainText("GitHub job");
    await expect(queue).not.toContainText("Dev session");
    await app.screenshot("queue-after-membership-rejoin");

    await screen.getByRole("link", "Dev sessions").tap();
    await screen.getByRole("checkbox", "Show ended dev sessions").tap();
    const sessions = screen.getByRole("table", "Dev sessions");
    const canceled = sessions
      .getByRole("row")
      .filter({ hasText: "msvc build" });
    await expect(canceled).toContainText("Canceled");
    await expect(canceled).toContainText("Member removed");
    const ended = sessions
      .getByRole("row")
      .filter({ hasText: "compiler check" });
    await expect(ended).toContainText("Session TTL ended");
    await app.screenshot("dev-sessions-after-membership-rejoin");
  });

  test("accepts the replacement invitation after a fragment-only navigation", async ({
    app,
    screen,
    browser,
  }) => {
    const path = "/invitations/accept?source=fixture";
    const firstSecret = "sri_fixture_a";
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`${path}#secret=${firstSecret}`);

    const join = screen.getByRole("button", "Join organization");
    const invalid = screen.getByText(
      "This item was not found, or you no longer have access to it.",
    );
    await expect(browser).toHaveURL(path);
    await join.tap();
    await expect(invalid).toBeVisible();

    await browser.evaluate((secret) => {
      window.location.hash = `secret=${secret}`;
      return null;
    }, INVITATION_SECRET);

    await expect(browser).toHaveURL(path);
    await expect(invalid).toBeHidden();
    await join.tap();

    await expect(browser).toHaveURL(`/orgs/${CONTOSO}`);
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      "Contoso",
    );
  });

  test("clears a failed acceptance when the user edits the invitation", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open("/invitations/accept#secret=sri_fixture_a");

    const join = screen.getByRole("button", "Join organization");
    const invalid = screen.getByText(
      "This item was not found, or you no longer have access to it.",
    );
    await join.tap();
    await expect(invalid).toBeVisible();
    await expect(join).toBeEnabled();
    await join.tap();
    await expect(invalid).toBeVisible();

    await screen.getByLabel("Invitation link or secret").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type(INVITATION_SECRET);

    await expect(invalid).toBeHidden();
    await join.tap();
    await expect(browser).toHaveURL(`/orgs/${CONTOSO}`);
  });

  test("accepts an invitation link and removes the secret from the address", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    const input = screen.getByLabel("Invitation link or secret");
    const toggle = screen.getByRole("button", "Show invitation");
    const maskedInput = browser.locator('main form input[type="password"]');
    const revealedInput = browser.locator('main form input[type="text"]');
    await expect(maskedInput).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-pressed", "false");

    await input.tap();
    await browser.keyboard.type("not a valid secret");
    await toggle.tap();
    await expect(revealedInput).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-pressed", "true");
    await toggle.tap();
    await expect(maskedInput).toBeVisible();

    await toggle.tap();
    await input.tap();
    await browser.keyboard.press("Enter");
    // The live region can still announce the error after the field clears it.
    const error = screen
      .getByRole("region", "Join with an invitation")
      .getByText("Paste the whole invitation link or the secret.");
    await expect(error).toBeVisible();
    await expect(maskedInput).toBeVisible();
    await expect(toggle).toHaveAttribute("aria-pressed", "false");

    await input.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await expect(error).toBeHidden();
    await browser.keyboard.type(
      `https://sandrun.delino.io/invitations/accept#secret=${INVITATION_SECRET}`,
    );
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL("/invitations/accept");
    await expect(maskedInput).toBeVisible();
    await screen.getByRole("button", "Join organization").tap();

    await expect(browser).toHaveURL(`/orgs/${CONTOSO}`);
    await expect(screen.getByRole("navigation", "Organization")).toContainText(
      "Contoso",
    );
    await expect(screen.getByRole("combobox", "Organization")).toContainText(
      "Contoso",
    );
    await screen.getByRole("combobox", "Organization").tap();
    await expect(screen.getByRole("option", "Contoso")).toBeVisible();

    await browser.keyboard.press("Escape");
    await screen.getByRole("link", "SandRun", { exact: true }).tap();
    await expect(browser).toHaveURL(/\/$/);
    await expect(screen.getByRole("link", "Contoso Member")).toBeVisible();
  });

  test("an expired invitation link keeps the user on the invitation page", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/invitations/accept#secret=${INVITATION_SECRET}`);
    const join = screen.getByRole("button", "Join organization");
    await expect(join).toBeVisible();

    // Advance the clock after the mock creates its seeded invitation.
    await browser.evaluate(() => {
      const later = Date.now() + 7 * 24 * 60 * 60 * 1000;
      Date.now = () => later;
      return null;
    });
    await join.tap();

    await expect(
      screen.getByText(
        "This item was not found, or you no longer have access to it.",
      ),
    ).toBeVisible();
    await expect(browser).toHaveURL("/invitations/accept");
  });
});

describe("stale invitation revoke", () => {
  useModuleFixture("sandrun");
  for (const failRefresh of [false, true]) {
    test(
      failRefresh
        ? "retries the invitation read after a rejected revoke and failed refresh"
        : "refreshes pending invitations from page one after a rejected revoke",
      async ({ app, browser, screen }) => {
        await app.open("/");
        await browser.evaluate(() => {
          sessionStorage.setItem("sandrun-e2e-invitation-revoke", "true");
          return null;
        });
        await screen.getByRole("button", "Sign in with Delino").tap();
        const globex = screen.getByRole("link", "Globex Admin");
        await expect(globex).toBeVisible();
        await app.open(`/orgs/${GLOBEX}`);
        const members = screen.getByRole("link", "Members");
        await expect(members).toBeVisible();
        const staleId = await browser.evaluate(
          (organizationId) =>
            window.sandrunInvitationRevokeFixture!.seed(organizationId),
          GLOBEX,
        );
        await members.tap();
        const list = screen.getByRole("list", "Pending invitations");
        const stale = list
          .getByRole("listitem")
          .filter({ hasText: "Member invitation" });
        const pending = list
          .getByRole("listitem")
          .filter({ hasText: "Admin invitation" });
        await expect(stale).toBeVisible();
        await expect(pending).toBeVisible();

        await browser.evaluate(
          async ({ organizationId, invitationId, failRefresh }) => {
            await window.sandrunInvitationRevokeFixture!.stale(
              organizationId,
              invitationId,
              failRefresh,
            );
            return null;
          },
          { organizationId: GLOBEX, invitationId: staleId, failRefresh },
        );
        await stale.getByRole("button", "Revoke").tap();
        await expect(
          screen
            .getByRole("listitem")
            .filter({ hasText: "only a pending invitation can be revoked" }),
        ).toBeVisible();
        // Wait for the toast to slide into the viewport before capturing it.
        await expect
          .poll(() =>
            browser.evaluate(() => {
              const toast = document.querySelector(".dui-toast");
              return (
                toast != null &&
                toast.getBoundingClientRect().bottom <= window.innerHeight
              );
            }),
          )
          .toBe(true);

        if (failRefresh) {
          const notice = screen.getByText(/The last refresh failed/);
          await expect(notice).toBeVisible();
          await expect(stale).toBeVisible();
          await app.screenshot("stale-invitation-refresh-failed");
          await screen.getByRole("button", "Try again").tap();
          await expect(notice).toBeHidden();
        }
        await expect(stale).toBeHidden();
        await expect(pending).toBeVisible();
        expect(
          await browser.evaluate(() => {
            const { listRequests, revokeRequests } =
              window.sandrunInvitationRevokeFixture!;
            return { listRequests, revokeRequests };
          }),
        ).toEqual({
          listRequests: Array.from({ length: failRefresh ? 2 : 1 }, () => ({
            organizationId: GLOBEX,
            pageToken: "",
          })),
          revokeRequests: [{ organizationId: GLOBEX, invitationId: staleId }],
        });
        await app.screenshot(
          failRefresh
            ? "stale-invitation-read-retried"
            : "stale-invitation-removed",
        );
      },
    );
  }
});
