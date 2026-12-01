// SPDX-License-Identifier: Apache-2.0
import { type Browser, test, type WebFixtures } from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { PROFILE_INTEGRATION_FIXTURE } from "./profile-integration-fixture.ts";

const missingIntegration =
  "You cannot save this profile because its agent integration is missing.";

type Fixtures = WebFixtures & Pick<TestFixtures, "screen">;

async function openIntegrationFixture(
  { app, browser, screen }: Fixtures,
  mode: "claude" | "missing" | "repeat" | "cycle",
  page: "profiles" | "integrations",
) {
  await app.open("/");
  await screen.getByRole("button", "Sign in with Delino").tap();
  await browser.evaluate(
    ({ key, mode }) => {
      sessionStorage.setItem(key, mode);
      return null;
    },
    { key: PROFILE_INTEGRATION_FIXTURE, mode },
  );
  await app.open(`/orgs/${MOCK_IDS.acme}/${page}`);
}

async function openProfile(
  fixtures: Fixtures,
  mode: "claude" | "missing" | "cycle",
) {
  await openIntegrationFixture(fixtures, mode, "profiles");
  const { screen } = fixtures;
  const row = screen
    .getByRole("listitem")
    .filter({ hasText: "claude-linux ·" });
  await row.getByRole("button", "Edit").tap();
  return screen.getByRole("dialog", "Edit claude-linux");
}

const activeContinuations = (browser: Browser) =>
  browser.evaluate(
    () => window.sandrunProfileIntegrationFixture?.continuations.active() ?? [],
  );

async function waitForContinuation(browser: Browser) {
  await expect
    .poll(async () => (await activeContinuations(browser)).length)
    .toBe(1);
  const [continuation] = await activeContinuations(browser);
  return continuation!;
}

async function releasePage(browser: Browser, id: number, fail = false) {
  await browser.evaluate(
    ({ id, fail }) => {
      window.sandrunProfileIntegrationFixture!.continuations.release(id, fail);
      return null;
    },
    { id, fail },
  );
}

async function submitForm(browser: Browser) {
  await browser.evaluate(() => {
    const form = document.querySelector('[role="dialog"] form');
    if (!(form instanceof HTMLFormElement))
      throw new Error("Expected the edit form");
    form.requestSubmit();
    return null;
  });
}

const updateCount = (browser: Browser) =>
  browser.evaluate(
    () => window.sandrunProfileIntegrationFixture!.updates.length,
  );

test("blocks profile updates until a failed integration page is retried", async ({
  app,
  browser,
  screen,
}) => {
  const dialog = await openProfile({ app, browser, screen }, "claude");
  const save = dialog.getByRole("button", "Save changes");
  const name = dialog.getByLabel("Name");
  await name.fill("claude-retry");
  await expect(save).toBeDisabled();
  await submitForm(browser);
  expect(await updateCount(browser)).toBe(0);

  await releasePage(browser, (await waitForContinuation(browser)).id, true);
  const retry = dialog.getByRole("button", "Try again");
  await expect(retry).toBeVisible();
  await expect(dialog.getByText(missingIntegration)).toBeHidden();
  await expect(save).toBeDisabled();
  await submitForm(browser);
  expect(await updateCount(browser)).toBe(0);
  await app.screenshot("profile-integration-continuation-retry");

  await retry.tap();
  await releasePage(browser, (await waitForContinuation(browser)).id);
  await expect(name).toHaveValue("claude-retry");
  await expect(save).toBeEnabled();
  await save.tap();
  await expect(
    screen.getByText("claude-retry · Agent session · Linux"),
  ).toBeVisible();
  expect(await updateCount(browser)).toBe(1);
});

test("explains why a profile with a missing saved integration cannot be saved", async ({
  app,
  browser,
  screen,
}) => {
  const dialog = await openProfile({ app, browser, screen }, "missing");
  const notice = dialog.getByRole("alert").getByText(missingIntegration);
  const save = dialog.getByRole("button", "Save changes");
  await expect(save).toBeDisabled();
  await expect(notice).toBeHidden();

  await releasePage(browser, (await waitForContinuation(browser)).id);
  await expect(notice).toBeVisible();
  await expect(save).toBeDisabled();
  await submitForm(browser);
  expect(await updateCount(browser)).toBe(0);
  await app.screenshot("profile-saved-integration-missing");
});

test("releases only the new profile integration continuation after navigation", async ({
  app,
  browser,
  screen,
}) => {
  await openIntegrationFixture({ app, browser, screen }, "claude", "profiles");
  const first = await waitForContinuation(browser);
  await screen.getByRole("link", "Overview", { exact: true }).tap();
  await expect.poll(() => activeContinuations(browser)).toEqual([]);

  await screen.getByRole("link", "Runner profiles").tap();
  const replacement = await waitForContinuation(browser);
  expect(replacement.key).toBe(first.key);
  expect(replacement.id).not.toBe(first.id);
  await screen
    .getByRole("listitem")
    .filter({ hasText: "claude-linux ·" })
    .getByRole("button", "Edit")
    .tap();
  const dialog = screen.getByRole("dialog", "Edit claude-linux");
  const save = dialog.getByRole("button", "Save changes");
  await dialog.getByLabel("Name").fill("claude-after-navigation");
  await expect(save).toBeDisabled();
  expect(await activeContinuations(browser)).toEqual([replacement]);
  await app.screenshot("profile-integration-replacement-pending");

  await releasePage(browser, replacement.id);
  await expect(save).toBeEnabled();
  expect(await activeContinuations(browser)).toEqual([]);
  await save.tap();
  await expect(
    screen.getByText("claude-after-navigation · Agent session · Linux"),
  ).toBeVisible();
  await app.screenshot("profile-integration-replacement-released");
});

const incompleteList = "The agent integration list is incomplete.";

const cycleTokens = (browser: Browser) =>
  browser.evaluate(
    () => window.sandrunAgentIntegrationCycleFixture!.pageTokens,
  );

async function repairIntegrationList(browser: Browser) {
  await browser.evaluate(() => {
    window.sandrunAgentIntegrationCycleFixture!.repair();
    return null;
  });
}

for (const mode of ["repeat", "cycle"] as const) {
  test(`stops an agent integration token ${mode} and retries the rejected page`, async ({
    app,
    browser,
    screen,
  }) => {
    await openIntegrationFixture(
      { app, browser, screen },
      mode,
      "integrations",
    );
    const section = screen.getByRole("region", "Agent integrations");
    const alert = section.getByRole("alert").getByText(incompleteList);
    const list = section.getByRole("list", "Agent integrations");
    const codex = list.getByText("codex-prod · OpenAI Codex");
    const claude = list.getByText("claude-team · Claude Code");
    const initialTokens = mode === "repeat" ? ["", "1"] : ["", "1", "2"];

    await expect(alert).toBeVisible();
    await expect(list.getByRole("listitem")).toHaveCount(
      mode === "repeat" ? 1 : 2,
    );
    await expect(codex).toHaveCount(1);
    await expect(list.getByText("Rejected integration")).toHaveCount(0);
    expect(await cycleTokens(browser)).toEqual(initialTokens);
    await app.screenshot(`agent-integrations-token-${mode}`);
    expect(await cycleTokens(browser)).toEqual(initialTokens);

    await repairIntegrationList(browser);
    await section.getByRole("button", "Try again").tap();
    await expect(claude).toHaveCount(1);
    await expect(alert).toBeHidden();
    await expect(list.getByRole("listitem")).toHaveCount(2);
    expect(await cycleTokens(browser)).toEqual([
      ...initialTokens,
      ...(mode === "repeat" ? ["1", "2"] : ["2"]),
    ]);
    await app.screenshot(`agent-integrations-token-${mode}-recovered`);
  });
}

test("keeps an agent-session profile draft until the integration list recovers from a token cycle", async ({
  app,
  browser,
  screen,
}) => {
  const dialog = await openProfile({ app, browser, screen }, "cycle");
  const alert = dialog.getByRole("alert").getByText(incompleteList);
  const save = dialog.getByRole("button", "Save changes");
  const name = dialog.getByLabel("Name");
  const updates = () =>
    browser.evaluate(
      () => window.sandrunAgentIntegrationCycleFixture!.updates.length,
    );

  await expect(alert).toBeVisible();
  await name.fill("claude-cycle-retry");
  await expect(save).toBeDisabled();
  await expect(dialog.getByText(missingIntegration)).toBeHidden();
  await submitForm(browser);
  expect(await updates()).toBe(0);
  expect(await cycleTokens(browser)).toEqual(["", "1", "2"]);
  await app.screenshot("profile-integration-token-cycle");

  await repairIntegrationList(browser);
  await dialog.getByRole("button", "Try again").tap();
  await expect(alert).toBeHidden();
  await expect(name).toHaveValue("claude-cycle-retry");
  await expect(save).toBeEnabled();
  expect(await cycleTokens(browser)).toEqual(["", "1", "2", "2"]);
  await app.screenshot("profile-integration-token-cycle-recovered");
  await save.tap();
  await expect(
    screen.getByText("claude-cycle-retry · Agent session · Linux"),
  ).toBeVisible();
  expect(await updates()).toBe(1);
});
