// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { Code } from "@connectrpc/connect";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";
import { waitForDialogExit } from "../../../../packages/console-sandrun/e2e/dialog-exit.ts";

useModuleFixture("sandrun");

for (const [scenario, next] of [
  ["removed", undefined],
  ["changed", MOCK_IDS.ownsandNorthwind],
  ["recreated", MOCK_IDS.ownsandAcme],
] as const) {
  test(`blocks stale OwnSand key replacement when the link is ${scenario}`, async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open("/ownsand-replacement-fixture.html");

    const replace = screen.getByRole("button", "Replace API key");
    await replace.tap();
    const dialog = screen.getByRole("dialog", "Replace the API key");
    const input = dialog.getByLabel("OwnSand API key");
    const submit = dialog.getByRole("button", "Replace key");
    await input.fill("osk_stale_fixture");

    const wasEnabled = await browser.evaluate((next) => {
      const fixture = window.sandrunOwnSandReplacementFixture;
      const submit = document.querySelector<HTMLButtonElement>(
        '[role="dialog"] button[type="submit"]',
      )!;
      fixture.cacheRefresh(next ?? undefined);
      // Submit in the same turn as the cache write, before React renders.
      const wasEnabled = !submit.disabled;
      submit.form!.requestSubmit(submit);
      return wasEnabled;
    }, next ?? null);
    expect(wasEnabled).toBe(true);
    await expect(
      dialog.getByText("The OwnSand link changed.", { exact: false }),
    ).toBeVisible();
    // Check the synthetic field without returning its value.
    expect(
      await browser.evaluate(
        () =>
          document.querySelector<HTMLInputElement>(
            '[role="dialog"] input[type="password"]',
          )?.value === "",
      ),
    ).toBe(true);
    await expect(input).toBeDisabled();
    await expect(submit).toBeDisabled();
    expect(
      await browser.evaluate(
        () => window.sandrunOwnSandReplacementFixture.writes,
      ),
    ).toEqual([]);
    // The stale submit must not send any request, so no replacement attempt
    // with the old link ID reaches the server either.
    expect(
      await browser.evaluate(
        () => window.sandrunOwnSandReplacementFixture.replacements,
      ),
    ).toEqual([]);
    await app.screenshot(`ownsand-replacement-${scenario}-blocked`);
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();

    if (next === undefined) {
      await expect(screen.getByRole("button", "Link OwnSand")).toBeVisible();
    } else {
      await waitForDialogExit(browser);
      await replace.tap();
      await input.fill("osk_current_fixture");
      await submit.tap();
      await expect(dialog).toBeHidden();
      expect(
        await browser.evaluate(
          () => window.sandrunOwnSandReplacementFixture.writes,
        ),
      ).toEqual([next]);
      // Only the retry from the reopened dialog reaches the server.
      expect(
        await browser.evaluate(
          () => window.sandrunOwnSandReplacementFixture.replacements,
        ),
      ).toEqual([
        await browser.evaluate(
          () => window.sandrunOwnSandReplacementFixture.replacementId,
        ),
      ]);
      await app.screenshot(`ownsand-replacement-${scenario}-completed`);
    }
  });
}

for (const [scenario, next] of [
  ["removed", null],
  ["recreated", MOCK_IDS.ownsandAcme],
] as const) {
  test(`recovers when a stale cache submits a replacement for a ${scenario} link`, async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open("/ownsand-replacement-fixture.html");

    await screen.getByRole("button", "Replace API key").tap();
    const dialog = screen.getByRole("dialog", "Replace the API key");
    const input = dialog.getByLabel("OwnSand API key");
    const submit = dialog.getByRole("button", "Replace key");
    await input.fill("osk_stale_fixture");
    await browser.evaluate((target) => {
      window.sandrunOwnSandReplacementFixture.changeWithoutRefresh(
        target ?? undefined,
      );
      return null;
    }, next);
    await submit.tap();

    await expect(
      dialog.getByText("Close this dialog and start again", { exact: false }),
    ).toBeVisible();
    await expect(input).toBeDisabled();
    await expect(submit).toBeDisabled();
    const outcome = await browser.evaluate(() => {
      const fixture = window.sandrunOwnSandReplacementFixture;
      return {
        attempts: fixture.replacements,
        writes: fixture.writes,
        currentLinkId: fixture.currentLinkId(),
        replacementId: fixture.replacementId,
        keyCleared:
          document.querySelector<HTMLInputElement>(
            '[role="dialog"] input[type="password"]',
          )?.value === "",
      };
    });
    expect(outcome).toEqual({
      attempts: [MOCK_IDS.ownsandAcmeLink],
      writes: [],
      currentLinkId: next === null ? null : outcome.replacementId,
      replacementId: outcome.replacementId,
      keyCleared: true,
    });
    await app.screenshot(`ownsand-replacement-${scenario}-conflict`);

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    if (next === null) {
      await expect(screen.getByRole("button", "Link OwnSand")).toBeVisible();
    } else {
      await waitForDialogExit(browser);
      await screen.getByRole("button", "Replace API key").tap();
      await input.fill("osk_current_fixture");
      await submit.tap();
      await expect(dialog).toBeHidden();
      expect(
        await browser.evaluate(
          () => window.sandrunOwnSandReplacementFixture.replacements,
        ),
      ).toEqual([MOCK_IDS.ownsandAcmeLink, outcome.replacementId]);
      await app.screenshot("ownsand-replacement-conflict-recovered");
    }
  });
}

test("permits OwnSand key replacement after a refresh of the same link", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  await app.open("/ownsand-replacement-fixture.html");

  await screen.getByRole("button", "Replace API key").tap();
  const dialog = screen.getByRole("dialog", "Replace the API key");
  const input = dialog.getByLabel("OwnSand API key");
  const submit = dialog.getByRole("button", "Replace key");
  await input.fill("osk_current_fixture");
  await browser.evaluate(async () => {
    await window.sandrunOwnSandReplacementFixture.refreshLink();
    return null;
  });
  await expect(input).toBeEnabled();
  await expect(submit).toBeEnabled();
  await submit.tap();
  await expect(dialog).toBeHidden();
  expect(
    await browser.evaluate(
      () => window.sandrunOwnSandReplacementFixture.replacements,
    ),
  ).toEqual([MOCK_IDS.ownsandAcmeLink]);
  await app.screenshot("ownsand-replacement-same-link");
});

test("rejects a conditional OwnSand key replacement for another destination", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  await app.open("/ownsand-replacement-fixture.html");
  await expect(screen.getByRole("button", "Replace API key")).toBeVisible();

  const send = (organizationId: string, linkId: string) =>
    browser.evaluate(
      ({ organizationId, linkId }) =>
        window.sandrunOwnSandReplacementFixture.sendReplacement(
          organizationId,
          linkId,
        ),
      { organizationId, linkId },
    );
  const log = () =>
    browser.evaluate(() => {
      const { replacements, writes } = window.sandrunOwnSandReplacementFixture;
      return { replacements, writes };
    });

  expect(await send(MOCK_IDS.ownsandNorthwind, MOCK_IDS.ownsandAcmeLink)).toBe(
    Code.FailedPrecondition,
  );
  expect(await log()).toEqual({
    replacements: [MOCK_IDS.ownsandAcmeLink],
    writes: [],
  });

  expect(await send(MOCK_IDS.ownsandAcme, MOCK_IDS.ownsandAcmeLink)).toBeNull();
  expect(await log()).toEqual({
    replacements: [MOCK_IDS.ownsandAcmeLink, MOCK_IDS.ownsandAcmeLink],
    writes: [MOCK_IDS.ownsandAcme],
  });

  // A stale link ID is rejected even with the current destination.
  expect(await send(MOCK_IDS.ownsandAcme, MOCK_IDS.ownsandNorthwindLink)).toBe(
    Code.FailedPrecondition,
  );
  expect((await log()).writes).toEqual([MOCK_IDS.ownsandAcme]);
});

test("binds OwnSand unlink to the link shown when confirmation opens", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  await app.open("/ownsand-replacement-fixture.html");

  const remove = screen.getByRole("button", "Remove link", { exact: true });
  await remove.tap();
  const dialog = screen.getByRole("alertdialog", "Remove the OwnSand link?");
  await expect(dialog).toBeVisible();
  await browser.evaluate((organizationId) => {
    window.sandrunOwnSandReplacementFixture.changeWithoutRefresh(
      organizationId,
    );
    return null;
  }, MOCK_IDS.ownsandAcme);
  await dialog.getByRole("button", "Remove link").tap();
  await expect(
    dialog.getByText("the OwnSand link changed; refresh and try again"),
  ).toBeVisible();
  expect(
    await browser.evaluate(
      () => window.sandrunOwnSandReplacementFixture.removals,
    ),
  ).toEqual([
    {
      organizationId: MOCK_IDS.acme,
      expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
    },
  ]);
  await app.screenshot("ownsand-unlink-stale");

  await browser.evaluate(async () => {
    await window.sandrunOwnSandReplacementFixture.refreshLink();
    return null;
  });
  await expect(dialog).toBeHidden();
  await waitForDialogExit(browser);
  await remove.tap();
  await dialog.getByRole("button", "Remove link").tap();
  await expect(screen.getByText("OwnSand is not linked")).toBeVisible();
  const { removals, replacementId } = await browser.evaluate(() => {
    const { removals, replacementId } = window.sandrunOwnSandReplacementFixture;
    return { removals, replacementId };
  });
  expect(removals).toEqual([
    {
      organizationId: MOCK_IDS.acme,
      expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
    },
    { organizationId: MOCK_IDS.acme, expectedOwnsandLinkId: replacementId },
  ]);
  await app.screenshot("ownsand-unlink-fresh");
});

test("explains that a removal in progress blocks OwnSand key replacement", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  await app.open("/ownsand-replacement-fixture.html");

  await screen.getByRole("button", "Replace API key").tap();
  const dialog = screen.getByRole("dialog", "Replace the API key");
  const input = dialog.getByLabel("OwnSand API key");
  const submit = dialog.getByRole("button", "Replace key");
  await input.fill("osk_removing_fixture");
  await browser.evaluate(() => {
    window.sandrunOwnSandReplacementFixture.failNextWrite("removing");
    return null;
  });
  await submit.tap();

  await expect(
    dialog.getByText("SandRun is removing the OwnSand link", { exact: false }),
  ).toBeVisible();
  await expect(input).toBeDisabled();
  await expect(submit).toBeDisabled();
  // Check the synthetic field without returning its value.
  expect(
    await browser.evaluate(
      () =>
        document.querySelector<HTMLInputElement>(
          '[role="dialog"] input[type="password"]',
        )?.value === "",
    ),
  ).toBe(true);
  expect(
    await browser.evaluate(() => ({
      expected: window.sandrunOwnSandReplacementFixture.replacements,
      createOnly: window.sandrunOwnSandReplacementFixture.createOnlyRequests,
    })),
  ).toEqual({ expected: [MOCK_IDS.ownsandAcmeLink], createOnly: [false] });
  await app.screenshot("ownsand-replacement-removal-in-progress");
});

test("reports a competing link when the first OwnSand link request is create-only", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  await app.open("/ownsand-replacement-fixture.html");

  // An admin opens the form while the organization has no link.
  await browser.evaluate(() => {
    window.sandrunOwnSandReplacementFixture.cacheRefresh(undefined);
    return null;
  });
  await screen.getByRole("button", "Link OwnSand").tap();
  const dialog = screen.getByRole("dialog", "Link OwnSand");
  await dialog.getByLabel("OwnSand organization ID").fill(MOCK_IDS.ownsandAcme);
  const input = dialog.getByLabel("OwnSand API key");
  const submit = dialog.getByRole("button", "Link");
  await input.fill("osk_first_link_fixture");
  // Another admin links the organization before this form submits.
  await browser.evaluate(() => {
    window.sandrunOwnSandReplacementFixture.failNextWrite("existing");
    return null;
  });
  await submit.tap();

  await expect(
    dialog.getByText("already has an OwnSand link", { exact: false }),
  ).toBeVisible();
  await expect(input).toBeDisabled();
  await expect(submit).toBeDisabled();
  expect(
    await browser.evaluate(
      () => window.sandrunOwnSandReplacementFixture.createOnlyRequests,
    ),
  ).toEqual([true]);
  await app.screenshot("ownsand-link-competing-link");
  await browser.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(screen.getByRole("button", "Replace API key")).toBeVisible();
});
