// SPDX-License-Identifier: Apache-2.0

import { type Browser, describe, test, type WebFixtures } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";
import {
  PROFILE_DELETION_CASES,
  PROFILE_DELETION_FIXTURE,
  PROFILE_DELETION_PENDING_RUNNERS,
  PROFILE_DELETION_READ_ERROR,
  PROFILE_DELETION_WRITE_ERROR,
} from "../../products/sandrun/e2e/profile-deletion-fixture.ts";
import { CONTRASTING_RUNNER_FIXTURE } from "../../products/sandrun/e2e/profile-filter-fixture.ts";
import { PROFILE_SAVE_FIXTURE } from "../../products/sandrun/e2e/profile-integration-fixture.ts";
import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import { SETUP_GUIDANCE_FIXTURE } from "../../products/sandrun/e2e/setup-guidance-fixture.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";

import { ACME, NORTHWIND } from "./seed-data.ts";

async function enableProfileSaveRecorder(browser: Browser) {
  await browser.evaluate((key) => {
    sessionStorage.setItem(key, "enabled");
    return null;
  }, PROFILE_SAVE_FIXTURE);
}

function profileSaveAttempts(browser: Browser) {
  return browser.evaluate(() => {
    const fixture = window.sandrunProfileSaveFixture;
    if (!fixture) throw new Error("Expected the runner profile save recorder");
    const counts = (profile: (typeof fixture.creates)[number]["profile"]) => {
      const resources = profile?.resources;
      return resources
        ? {
            vcpuCount: resources.vcpuCount,
            memoryMib: String(resources.memoryMib),
            diskGib: String(resources.diskGib),
          }
        : null;
    };
    const duration = (value?: { seconds: bigint; nanos: number }) =>
      value ? { seconds: String(value.seconds), nanos: value.nanos } : null;
    return {
      creates: fixture.creates.map((request) => ({
        ...counts(request.profile),
        idleTtl: duration(request.profile?.idleTtl),
        maxTtl: duration(request.profile?.maxTtl),
      })),
      updates: fixture.updates.map((request) => ({
        resources: counts(request.profile),
        mask: request.updateMask?.paths ?? null,
      })),
    };
  });
}

function measureProfileTitle(profileName: string) {
  const list = document.querySelector('ul[aria-label="Runner profiles"]');
  const title = Array.from(list?.querySelectorAll(".list-title") ?? []).find(
    (element) => element.textContent?.startsWith(profileName + " ·"),
  );
  const column = title?.closest(".list-main");
  const actions = Array.from(
    title?.closest("li")?.querySelectorAll(".list-actions button") ?? [],
    (button) => button.getBoundingClientRect(),
  );
  const name = title?.firstChild;
  if (!list || !title || !column || !name) {
    throw new Error("Missing runner profile title for " + profileName);
  }

  const range = document.createRange();
  const fragments = () =>
    Array.from(range.getClientRects()).filter((rect) => rect.width > 0);
  range.setStart(name, 0);
  range.setEnd(name, profileName.length);
  const nameLines = new Set(fragments().map((rect) => rect.top)).size;
  range.selectNodeContents(title);
  const titleFragments = fragments();
  const fits = (bounds: DOMRect) =>
    titleFragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const root = document.documentElement;

  return {
    text: title.textContent,
    nameLines,
    titleLines: new Set(titleFragments.map((rect) => rect.top)).size,
    fitsTextColumn: fits(column.getBoundingClientRect()),
    fitsList: fits(list.getBoundingClientRect()),
    // Compare each button, not the action group, because a button can
    // overflow the group and cover the title. Rows without management actions
    // have no button and pass.
    clearsActions: titleFragments.every((rect) =>
      actions.every(
        (action) =>
          rect.right <= action.left ||
          rect.left >= action.right ||
          rect.bottom <= action.top ||
          rect.top >= action.bottom,
      ),
    ),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

function measureProfileWorkspace(profileName: string) {
  const list = document.querySelector('ul[aria-label="Runner profiles"]');
  const title = Array.from(list?.querySelectorAll(".list-title") ?? []).find(
    (element) => element.textContent?.startsWith(profileName + " ·"),
  );
  const text = title?.closest(".list-main");
  const code = text?.querySelector("code");
  if (!list || !text || !code) {
    throw new Error("Missing runner profile workspace for " + profileName);
  }

  const range = document.createRange();
  range.selectNodeContents(code);
  const fragments = Array.from(range.getClientRects()).filter(
    (rect) => rect.width > 0 && rect.height > 0,
  );
  const fits = (bounds: DOMRect) =>
    fragments.every(
      (rect) =>
        rect.left >= bounds.left &&
        rect.right <= bounds.right &&
        rect.top >= bounds.top &&
        rect.bottom <= bounds.bottom,
    );
  const root = document.documentElement;

  return {
    path: code.textContent,
    display: getComputedStyle(code).display,
    fragmentCount: fragments.length,
    fitsTextColumn: fits(text.getBoundingClientRect()),
    fitsList: fits(list.getBoundingClientRect()),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

describe("runner profile deletion refresh", () => {
  describe("cross-organization caches", () => {
    useModuleFixture("sandrun");
    for (const scenario of PROFILE_DELETION_CASES) {
      test(`refreshes ${scenario.page} after profile cleanup`, async ({
        app,
        browser,
        screen,
      }) => {
        await app.open("/");
        await screen.getByRole("button", "Sign in with Delino").tap();
        await browser.evaluate((key) => {
          sessionStorage.setItem(key, "success");
          return null;
        }, PROFILE_DELETION_FIXTURE);
        await app.open(`/orgs/${ACME}/${scenario.route}`);

        const table = screen.getByRole("table", scenario.page);
        const row = table.getByRole("row").filter({ hasText: scenario.row });
        const busy = table
          .getByRole("row")
          .filter({ hasText: "0193b000…00f1" });
        const pendingRunners =
          scenario.route === "runners"
            ? PROFILE_DELETION_PENDING_RUNNERS.map(({ runnerId, label }) => ({
                row: table.getByRole("row").filter({ hasText: runnerId }),
                label,
              }))
            : [];
        const showEnded = screen.getByRole(
          "checkbox",
          `Show ended ${scenario.page.toLowerCase()}`,
        );
        const action = row.getByRole("button", scenario.action);
        const listLink = screen.getByRole("link", scenario.page);
        const organization = screen.getByRole("combobox", "Organization");
        await expect(action).toBeVisible();
        if (scenario.route === "runners") {
          await expect(busy.getByRole("cell", "Busy")).toBeVisible();
        }
        for (const pending of pendingRunners) {
          await expect(
            pending.row.getByRole("cell", pending.label),
          ).toBeVisible();
        }
        await showEnded.tap();
        await expect(action).toBeVisible();
        await showEnded.tap();
        await expect(action).toBeVisible();
        if (scenario.route === "requests") {
          await organization.tap();
          await screen.getByRole("option", "Northwind Labs").tap();
          await expect
            .poll(() =>
              browser.evaluate(
                (organizationId) =>
                  window.sandrunProfileDeletionFixture?.reads.filter(
                    (read) => read.organizationId === organizationId,
                  ).length ?? null,
                NORTHWIND,
              ),
            )
            .toBe(1);
          await organization.tap();
          await screen.getByRole("option", "Acme Robotics").tap();
          await expect(action).toBeVisible();
        }

        await screen.getByRole("link", "Runner profiles").tap();
        const profile = screen
          .getByRole("list", "Runner profiles")
          .getByRole("listitem")
          .filter({ hasText: `${scenario.profile} ·` });
        await profile.getByRole("button", `Delete ${scenario.profile}`).tap();
        const dialog = screen.getByRole(
          "alertdialog",
          `Delete ${scenario.profile}?`,
        );
        await dialog.getByRole("button", "Delete profile").tap();
        await expect(dialog).toBeHidden();
        await waitForDialogExit(browser);
        await expect(profile).toBeHidden();
        await listLink.tap();
        await expect
          .poll(() =>
            browser.evaluate(
              () => window.sandrunProfileDeletionFixture?.readPending ?? null,
            ),
          )
          .toBe(true);
        await expect(
          screen.getByRole("status", `Loading ${scenario.page.toLowerCase()}`),
        ).toBeVisible();
        await expect(row).toHaveCount(0);
        await expect(action).toHaveCount(0);
        await app.screenshot(`profile-deletion-${scenario.route}-pending`);

        const rejectRead = scenario.route === "requests";
        await browser.evaluate((reject) => {
          window.sandrunProfileDeletionFixture?.releaseRead(reject);
          return null;
        }, rejectRead);
        if (rejectRead) {
          await expect(
            screen.getByText(PROFILE_DELETION_READ_ERROR),
          ).toBeVisible();
          await expect(row).toHaveCount(0);
          await expect(action).toHaveCount(0);
          await screen.getByRole("button", "Try again").tap();
        }
        const defaultContent =
          scenario.route === "dev-sessions"
            ? screen.getByText("No dev sessions")
            : table;
        await expect(defaultContent).toBeVisible();
        await expect(row).toHaveCount(0);
        for (const pending of pendingRunners) {
          await expect(pending.row).toHaveCount(0);
        }
        if (scenario.route === "runners") {
          await expect(busy.getByRole("cell", "Busy")).toBeVisible();
        }

        await showEnded.tap();
        await expect(row.getByRole("cell", scenario.ended)).toBeVisible();
        await expect(row.getByRole("cell", scenario.reason)).toBeVisible();
        await expect(action).toHaveCount(0);
        for (const pending of pendingRunners) {
          await expect(pending.row.getByRole("cell", "Deleted")).toBeVisible();
          await expect(pending.row.getByRole("cell", "Clean up")).toBeVisible();
        }
        await app.screenshot(`profile-deletion-${scenario.route}-history`);
        const acmeReads = await browser.evaluate(
          ({ method, organizationId }) =>
            window.sandrunProfileDeletionFixture?.reads
              .filter(
                (read) =>
                  read.method === method &&
                  read.organizationId === organizationId,
              )
              .map((read) => read.includeEnded) ?? null,
          { method: scenario.method, organizationId: ACME },
        );
        expect(acmeReads).toEqual(
          rejectRead
            ? [false, true, false, false, true]
            : [false, true, false, true],
        );
        if (scenario.route === "requests") {
          await organization.tap();
          await screen.getByRole("option", "Northwind Labs").tap();
          await expect(browser).toHaveURL(
            `/orgs/${NORTHWIND}/${scenario.route}`,
          );
          await expect(screen.getByText("No requests match")).toBeVisible();
          const reads = await browser.evaluate(
            (id) =>
              window.sandrunProfileDeletionFixture?.reads.filter(
                (read) => read.organizationId === id,
              ).length ?? null,
            NORTHWIND,
          );
          expect(reads).toBe(1);
        }
      });
    }
  });

  test("keeps the cached list when profile deletion fails", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "reject");
      return null;
    }, PROFILE_DELETION_FIXTURE);
    await app.open("/orgs/acme/sandrun/requests");
    const action = screen
      .getByRole("table", "Requests")
      .getByRole("row")
      .filter({ hasText: "0193b000…00e1" })
      .getByRole("button", `Cancel request ${MOCK_IDS.queuedJob}`);
    await expect(action).toBeVisible();
    await screen.getByRole("link", "Runner profiles").tap();
    await screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" })
      .getByRole("button", "Delete linux-build")
      .tap();
    const dialog = screen.getByRole("alertdialog", "Delete linux-build?");
    await dialog.getByRole("button", "Delete profile").tap();
    await expect(dialog.getByText(PROFILE_DELETION_WRITE_ERROR)).toBeVisible();
    await dialog.getByRole("button", "Cancel").tap();
    await waitForDialogExit(browser);
    await screen.getByRole("link", "Requests").tap();
    await expect(action).toBeVisible();
    const reads = await browser.evaluate(
      () => window.sandrunProfileDeletionFixture?.reads.length ?? null,
    );
    expect(reads).toBe(1);
  });
});

describe("runner profiles", () => {
  for (const [role, slug] of [
    ["owner", "acme"],
    ["admin", "globex"],
    ["member", "northwind"],
  ] as const) {
    test(`wraps a long runner profile name for an organization ${role} at 320 px`, async ({
      app,
      browser,
      screen,
    }) => {
      const name = "w".repeat(40);
      await browser.setViewport({ width: 320, height: 844 });
      await app.open(`/orgs/${slug}/sandrun/profiles`);

      if (role !== "member") {
        await screen.getByRole("button", "Create runner profile").tap();
        const create = screen.getByRole("dialog", "Create a runner profile");
        await create.getByLabel("Name").tap();
        await browser.keyboard.type(name);
        await create.getByRole("button", "Create profile").tap();
        await expect(create).toBeHidden();
        await waitForDialogExit(browser);
        // At 320 px the success toast covers the card actions at the bottom of
        // the taller GitHub job profile card. Dismiss it like a keyboard user.
        const toast = screen
          .getByRole("region", { name: "Notifications" })
          .getByText(`Runner profile ${name} created.`);
        await expect(toast).toBeVisible();
        await browser.keyboard.press("F6");
        await browser.keyboard.press("Escape");
        await expect(toast).toBeHidden();
      }

      const row = screen
        .getByRole("list", "Runner profiles")
        .getByRole("listitem")
        .filter({ hasText: name + " ·" });
      await expect(row).toBeVisible();
      const layout = await browser.evaluate(measureProfileTitle, name);
      expect(layout.text).toBe(name + " · GitHub job · Linux");
      expect(layout.nameLines).toBeGreaterThan(1);
      expect(layout.fitsTextColumn).toBe(true);
      expect(layout.fitsList).toBe(true);
      expect(layout.clearsActions).toBe(true);
      expect(layout.documentFits).toBe(true);

      const edit = row.getByRole("button", "Edit " + name);
      const remove = row.getByRole("button", "Delete " + name);
      if (role === "member") {
        await expect(edit).toBeHidden();
        await expect(remove).toBeHidden();
        return;
      }

      await edit.tap();
      const editDialog = screen.getByRole("dialog", "Edit " + name);
      await expect(editDialog).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(editDialog).toBeHidden();
      await waitForDialogExit(browser);

      await remove.tap();
      const deleteDialog = screen.getByRole(
        "alertdialog",
        "Delete " + name + "?",
      );
      await expect(deleteDialog).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(deleteDialog).toBeHidden();
    });
  }

  test("keeps a short runner profile title on one line at 1024 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/orgs/acme/sandrun/profiles");

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    await expect(row.getByRole("button", "Edit linux-build")).toBeVisible();
    await expect(row.getByRole("button", "Delete linux-build")).toBeVisible();
    expect(await browser.evaluate(measureProfileTitle, "linux-build")).toEqual({
      text: "linux-build · GitHub job · Linux",
      nameLines: 1,
      titleLines: 1,
      fitsTextColumn: true,
      fitsList: true,
      clearsActions: true,
      documentFits: true,
    });
  });

  test("rejects a line feed in a workspace path and keeps intentional spaces", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await enableProfileSaveRecorder(browser);
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();
    const create = screen.getByRole("dialog", "Create a runner profile");
    await create.getByLabel("Name").tap();
    await browser.keyboard.type("multiline-dev");
    await create.getByRole("combobox", "Workload kind").tap();
    await screen.getByRole("option", "Dev session", { exact: true }).tap();
    await create.getByRole("combobox", "Source").tap();
    await screen.getByRole("option", "OwnSand template", { exact: true }).tap();
    await create.getByLabel("Template ID").tap();
    await browser.keyboard.type("0193a000-0000-7000-8000-0000000000c9");
    const path = create.getByLabel("Workspace path");
    const invalid =
      "Use valid Unicode and remove control characters from the workspace path.";

    await path.fill("/home/build\noutputs");
    await expect(create.getByText(invalid)).toBeVisible();
    await expect(path).toHaveAttribute("aria-invalid", "true");
    await expect(path).toHaveValue("");
    await create.getByRole("button", "Create profile").tap();
    await expect(create.getByText(invalid)).toBeVisible();
    await expect(create).toBeVisible();
    expect((await profileSaveAttempts(browser)).creates).toEqual([]);

    await path.fill("/home/build outputs");
    await expect(create.getByText(invalid)).toBeHidden();
    await expect(path).toHaveValue("/home/build outputs");
    await create.getByRole("button", "Create profile").tap();
    await expect(create).toBeHidden();
    await waitForDialogExit(browser);
    const createdPaths = await browser.evaluate(
      () =>
        window.sandrunProfileSaveFixture?.creates.map(
          (request) => request.profile?.workspacePath ?? null,
        ) ?? null,
    );
    expect(createdPaths).toEqual(["/home/build outputs"]);
    await app.screenshot("runner-profile-multiline-workspace-path");
  });

  test("validates template IDs and saves a corrected template profile", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();
    const create = screen.getByRole("dialog", "Create a runner profile");
    await create.getByLabel("Name").tap();
    await browser.keyboard.type("template-id-check");
    await create.getByRole("combobox", "Source").tap();
    await screen.getByRole("option", "OwnSand template", { exact: true }).tap();
    const createTemplate = create.getByLabel("Template ID");
    await createTemplate.tap();
    await browser.keyboard.type("not-a-uuid");
    await create.getByRole("button", "Create profile").tap();
    const invalid = "Enter a valid UUID v7 for the template ID.";
    await expect(create.getByText(invalid)).toBeVisible();
    await expect(createTemplate).toHaveAttribute("aria-invalid", "true");
    await browser.keyboard.press("Escape");
    await expect(create).toBeHidden();
    await waitForDialogExit(browser);
    await expect(
      screen.getByText("template-id-check · GitHub job · Linux"),
    ).toBeHidden();

    // Saved Windows profiles are rejected by the API, so use a supported
    // profile and switch its source to a template.
    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    const openEdit = profile.getByRole("button", "Edit linux-build");
    await openEdit.tap();
    const edit = screen.getByRole("dialog", "Edit linux-build");
    await edit.getByRole("combobox", "Source").tap();
    await screen.getByRole("option", "OwnSand template", { exact: true }).tap();
    const editTemplate = edit.getByLabel("Template ID");
    const save = edit.getByRole("button", "Save changes");
    await editTemplate.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("0193a000-0000-7000-4000-0000000000c9");
    await save.tap();
    await expect(edit.getByText(invalid)).toBeVisible();
    await expect(editTemplate).toHaveAttribute("aria-invalid", "true");
    await editTemplate.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type(" 0193A000-0000-7000-8000-0000000000C9 ");
    await save.tap();
    await expect(edit).toBeHidden();
    await waitForDialogExit(browser);
    await openEdit.tap();
    await expect(editTemplate).toHaveValue(
      "0193a000-0000-7000-8000-0000000000c9",
    );
  });

  for (const { slug, mode, nextAction, scenario } of [
    {
      slug: "northwind",
      mode: "with-work-source",
      nextAction: "Create a runner profile",
      scenario: "member",
    },
    {
      slug: "acme",
      mode: "with-work-source",
      nextAction: "Create a runner profile",
      scenario: "owner",
    },
    {
      slug: "northwind",
      mode: "without-work-sources",
      nextAction: "Connect GitHub for Actions",
      scenario: "member without a work source",
    },
  ] as const) {
    test(`shows the empty profile state (${scenario})`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ({ key, mode }) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        { key: SETUP_GUIDANCE_FIXTURE, mode },
      );
      const organizationPath = `/orgs/${slug}/sandrun`;
      await app.open(organizationPath);
      await expect(
        screen
          .getByRole("region", "Set up SandRun")
          .getByRole("link", nextAction),
      ).toBeVisible();
      await screen.getByRole("link", "Runner profiles").tap();
      await expect(screen.getByText("No runner profiles")).toBeVisible();

      const create = screen.getByRole("button", "Create runner profile");
      if (scenario === "owner") {
        await create.tap();
        await expect(
          screen.getByRole("dialog", "Create a runner profile"),
        ).toBeVisible();
      } else if (scenario === "member") {
        await expect(
          screen.getByText("Ask an admin to create a runner profile."),
        ).toBeVisible();
        await expect(
          screen.getByText("Next step: create a runner profile.", {
            exact: false,
          }),
        ).toBeHidden();
        await expect(screen.getByRole("link", nextAction)).toBeHidden();
        await expect(create).toBeHidden();
      } else {
        await expect(screen.getByRole("link", nextAction)).toHaveAttribute(
          "href",
          `${organizationPath}/integrations`,
        );
      }
    });
  }
  test("wraps a long dev workspace path for a member at 320 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 844 });
    await app.open("/orgs/northwind/sandrun/profiles");

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "linux-dev ·" });
    await expect(row).toBeVisible();
    await expect(row.getByRole("button", "Edit linux-dev")).toBeHidden();
    await expect(row.getByRole("button", "Delete linux-dev")).toBeHidden();

    const layout = await browser.evaluate(measureProfileWorkspace, "linux-dev");
    expect(layout.path).toBe("/home/dev/" + "x".repeat(180) + "/sentinel");
    expect(layout.fragmentCount).toBeGreaterThan(1);
    expect(layout.fitsTextColumn).toBe(true);
    expect(layout.fitsList).toBe(true);
    expect(layout.documentFits).toBe(true);
  });

  test("keeps a short workspace path inline with owner actions at 1024 px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 844 });
    await app.open("/orgs/acme/sandrun/profiles");

    const row = screen
      .getByRole("list", "Runner profiles")
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" });
    await expect(row.getByRole("button", "Edit windows-dev")).toBeVisible();
    await expect(row.getByRole("button", "Delete windows-dev")).toBeVisible();

    expect(
      await browser.evaluate(measureProfileWorkspace, "windows-dev"),
    ).toEqual({
      path: "C:\\work",
      display: "inline",
      fragmentCount: 1,
      fitsTextColumn: true,
      fitsList: true,
      documentFits: true,
    });
  });

  describe("in-place organization switching", () => {
    useModuleFixture("sandrun");
    test("uses a later profile across pages and refreshes after profile changes", async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "enabled");
        return null;
      }, CONTRASTING_RUNNER_FIXTURE);
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(`/orgs/${ACME}/profiles`);

      const profiles = screen.getByRole("list", "Runner profiles");
      const laterProfile = profiles.getByRole("listitem").filter({
        hasText: "linux-build ·",
      });
      await expect(laterProfile).toBeVisible();
      await expect(
        laterProfile.getByRole("button", "Delete linux-build"),
      ).toBeVisible();
      expect(
        await browser.evaluate(
          () =>
            document.querySelectorAll('ul[aria-label="Runner profiles"] > li')
              .length,
        ),
      ).toBe(201);

      await laterProfile.getByRole("button", "Edit linux-build").tap();
      const edit = screen.getByRole("dialog", "Edit linux-build");
      await edit.getByLabel("Name").tap();
      await browser.keyboard.press("ControlOrMeta+A");
      await browser.keyboard.type("linux-build-renamed");
      await edit.getByRole("button", "Save changes").tap();
      await expect(laterProfile).toBeHidden();
      await waitForDialogExit(browser);

      // The rows of All profiles: the seeded Requests hold two renamed-profile
      // rows next to a windows-dev row, and the added Runners
      // hold two renamed-profile runners next to a linux-check one. The header
      // row counts as one row.
      for (const [page, all] of [
        ["Requests", 4],
        ["Runners", 4],
      ] as const) {
        await screen.getByRole("link", page).tap();
        const table = screen.getByRole("table", page);
        const renamed = table.getByRole("cell", "linux-build-renamed", {
          exact: true,
        });
        await expect(renamed).toHaveCount(2);
        await expect(
          table.getByRole("cell", "linux-check", { exact: true }),
        ).toHaveCount(page === "Requests" ? 0 : 1);
        await expect(table.getByRole("row")).toHaveCount(all);

        const filter = screen.getByRole("combobox", "Runner profile");
        await filter.tap();
        await screen.getByRole("option", "linux-build-renamed").tap();
        await expect(filter).toContainText("linux-build-renamed");
        await expect(table.getByRole("row")).toHaveCount(3);
        await expect(renamed).toHaveCount(2);
        await expect(
          table.getByRole("cell", "linux-check", { exact: true }),
        ).toHaveCount(0);
        await expect(
          table.getByRole("cell", "windows-dev", { exact: true }),
        ).toHaveCount(0);
      }
      await screen.getByRole("link", "Overview").tap();
      await expect(screen.getByRole("table", "Waiting requests")).toContainText(
        "linux-build-renamed",
      );

      await screen.getByRole("link", "Runner profiles").tap();
      await screen.getByRole("combobox", "Organization").tap();
      await screen.getByRole("option", "Northwind Labs").tap();
      await expect(profiles).toContainText("mac-build");
      await expect(profiles).not.toContainText("linux-build-renamed");

      await screen.getByRole("combobox", "Organization").tap();
      await screen.getByRole("option", "Acme Robotics").tap();
      const renamedProfile = profiles.getByRole("listitem").filter({
        hasText: "linux-build-renamed ·",
      });
      await renamedProfile
        .getByRole("button", "Delete linux-build-renamed")
        .tap();
      await screen
        .getByRole("alertdialog", "Delete linux-build-renamed?")
        .getByRole("button", "Delete profile")
        .tap();
      await expect(renamedProfile).toBeHidden();
      await expect(
        profiles
          .getByRole("listitem")
          .filter({ hasText: "fixture-linux-197 ·" }),
      ).toBeVisible();
      await waitForDialogExit(browser);

      for (const page of ["Requests", "Runners"]) {
        await screen.getByRole("link", page).tap();
        await expect(browser).toHaveURL(`/orgs/${ACME}/${page.toLowerCase()}`);
        const table = screen.getByRole("table", page);
        await expect(table).toContainText("0193b000…00b1");
        await expect(table).not.toContainText("linux-build-renamed");
        const filter = screen.getByRole("combobox", "Runner profile");
        await expect(filter).toContainText("All profiles");
        await filter.tap();
        await expect(
          screen.getByRole("option", "linux-build-renamed"),
        ).toBeHidden();
        await browser.keyboard.press("Escape");
      }
      await screen.getByRole("link", "Runner profiles").tap();

      await screen.getByRole("button", "Create runner profile").tap();
      const create = screen.getByRole("dialog", "Create a runner profile");
      await create.getByLabel("Name").tap();
      await browser.keyboard.type("new-linux");
      await create.getByRole("button", "Create profile").tap();
      await expect(
        profiles.getByRole("listitem").filter({ hasText: "new-linux ·" }),
      ).toBeVisible();
    });
  });

  test("closes the runner profile editor after an unchanged save", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await enableProfileSaveRecorder(browser);
    await app.open("/orgs/acme/sandrun/profiles");

    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    await profile.getByRole("button", "Edit linux-build").tap();
    const dialog = screen.getByRole("dialog", "Edit linux-build");
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    await expect(profile).toBeVisible();
    await expect((await profileSaveAttempts(browser)).updates).toEqual([]);
    await app.screenshot("runner-profile-unchanged-save");
  });

  test("lets the user retry an edit when a runner profile name already exists", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");

    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    await profile.getByRole("button", "Edit linux-build").tap();
    const dialog = screen.getByRole("dialog", "Edit linux-build");
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("linux-check");
    await dialog.getByRole("button", "Save changes").tap();

    await expect(dialog).toBeVisible();
    await expect(
      dialog.getByText("a runner profile with this name already exists"),
    ).toBeVisible();
    await expect(profile.getByLabel("runs-on label of linux-build")).toHaveText(
      "sandrun-linux-build",
    );
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("linux-build-retry");
    await dialog.getByLabel("Memory (MiB)").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("12288");
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    await expect(
      screen.getByLabel("runs-on label of linux-build-retry"),
    ).toHaveText("sandrun-linux-build-retry");
    await expect(
      screen.getByRole("listitem").filter({ hasText: "linux-build-retry ·" }),
    ).toContainText("4 vCPU · 12,288 MiB · 64 GiB");
  });

  test("validates whole milliseconds on click and Enter", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const setDuration = async (label: string, value: string) => {
      await dialog.getByLabel(label).tap();
      await browser.keyboard.press("ControlOrMeta+A");
      await browser.keyboard.type(value);
    };
    await dialog.getByLabel("Name").tap();
    await browser.keyboard.type("precise-linux");
    const message = dialog.getByText("Enter a duration in whole milliseconds.");
    await setDuration("Idle TTL (minutes)", "1.000001");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(message).toBeVisible();
    await expect(dialog.getByLabel("Idle TTL (minutes)")).toHaveAttribute(
      "aria-invalid",
      "true",
    );

    // Exponents on either side of the former exponent cutoff still hide a
    // fraction of a millisecond from Number, so each field must reject them.
    for (const label of [
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ]) {
      for (const draft of ["1.5e-1000", "1.5e-1001"]) {
        await setDuration(label, draft);
        await dialog.getByRole("button", "Create profile").tap();
        await expect(message).toBeVisible();
        await expect(dialog.getByLabel(label)).toHaveAttribute(
          "aria-invalid",
          "true",
        );
      }
      await setDuration(label, "1");
    }

    await setDuration("Idle TTL (minutes)", "0.005");
    await setDuration("Maximum TTL (hours)", "0.0002");
    await setDuration("Maximum queue wait (minutes)", "1.000001");
    await browser.keyboard.press("Enter");
    await expect(message).toBeVisible();
    await expect(
      dialog.getByLabel("Maximum queue wait (minutes)"),
    ).toHaveAttribute("aria-invalid", "true");

    await setDuration("Maximum queue wait (minutes)", "0.005");
    await browser.keyboard.press("Enter");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await expect(
      screen.getByLabel("runs-on label of precise-linux"),
    ).toHaveText("sandrun-precise-linux");

    const row = screen
      .getByRole("listitem")
      .filter({ hasText: "precise-linux ·" });
    await expect(row).toContainText("queue wait at most 300 ms");
    await app.screenshot("runner-profile-millisecond-duration");
    await row.getByRole("button", "Edit precise-linux").tap();
    const edit = screen.getByRole("dialog", "Edit precise-linux");
    await expect(edit.getByLabel("Idle TTL (minutes)")).toHaveValue("0.005");
    await expect(edit.getByLabel("Maximum TTL (hours)")).toHaveValue("0.0002");
    await expect(edit.getByLabel("Maximum queue wait (minutes)")).toHaveValue(
      "0.005",
    );
  });

  test("clears the idle TTL error when only the maximum TTL is corrected", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const setDuration = async (label: string, value: string) => {
      await dialog.getByLabel(label).tap();
      await browser.keyboard.press("ControlOrMeta+A");
      await browser.keyboard.type(value);
    };
    const idleError = dialog.getByText(
      "The idle TTL must not be longer than the maximum TTL.",
    );
    // The name stays blank, so an unrelated error must survive the correction.
    const nameError = dialog.getByText("Use 1 to 40 lowercase letters", {
      exact: false,
    });
    await setDuration("Idle TTL (minutes)", "60");
    await setDuration("Maximum TTL (hours)", "0.5");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(idleError).toBeVisible();
    await expect(dialog.getByLabel("Idle TTL (minutes)")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    await expect(nameError).toBeVisible();

    // A value that still breaks the comparison keeps the error.
    await setDuration("Maximum TTL (hours)", "0.75");
    await expect(idleError).toBeVisible();

    await setDuration("Maximum TTL (hours)", "2");
    await expect(idleError).toBeHidden();
    await expect(dialog.getByLabel("Idle TTL (minutes)")).not.toHaveAttribute(
      "aria-invalid",
      "true",
    );
    await expect(nameError).toBeVisible();
    await app.screenshot("runner-profile-idle-ttl-error-cleared");
  });

  for (const mode of ["create", "edit"] as const) {
    test(`rejects invalid warm count drafts in ${mode} mode`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/orgs/acme/sandrun/profiles");

      const creating = mode === "create";
      const row = screen.getByRole("listitem").filter({
        hasText: creating ? "warm-count-check ·" : "linux-build ·",
      });
      if (creating) {
        await screen.getByRole("button", "Create runner profile").tap();
      } else {
        await row.getByRole("button", "Edit linux-build").tap();
      }
      const dialog = screen.getByRole(
        "dialog",
        creating ? "Create a runner profile" : "Edit linux-build",
      );
      if (creating) await dialog.getByLabel("Name").fill("warm-count-check");
      const submit = dialog.getByRole(
        "button",
        creating ? "Create profile" : "Save changes",
      );
      const warmCount = dialog.getByLabel("Warm count");
      const rangeError = dialog.getByText("Enter a warm count from 0 to 10.");
      const wholeNumberError = dialog.getByText(
        "Enter a whole number for the warm count.",
      );

      for (const [draft, action, error] of [
        ["11", "tab", rangeError],
        ["11", "click", rangeError],
        ["1.5", "enter", wholeNumberError],
        ["", "enter", rangeError],
      ] as const) {
        await warmCount.fill(draft);
        if (action === "tab") {
          await browser.keyboard.press("Tab");
          await expect(warmCount).toHaveValue(draft);
        }
        if (action === "enter") {
          await browser.keyboard.press("Enter");
        } else {
          await submit.tap();
        }
        await expect(error).toBeVisible();
        await expect(warmCount).toHaveValue(draft);
        await expect(warmCount).toHaveAttribute("aria-invalid", "true");
      }

      const boundary = creating ? "10" : "0";
      const outwardArrow = creating ? "ArrowUp" : "ArrowDown";
      await warmCount.fill(boundary);
      await browser.keyboard.press(outwardArrow);
      await expect(warmCount).toHaveValue(boundary);
      await dialog
        .getByRole("button", creating ? "Decrease" : "Increase")
        .tap();
      await expect(warmCount).toHaveValue(creating ? "9" : "1");
      await warmCount.tap();
      await browser.keyboard.press(outwardArrow);
      await expect(warmCount).toHaveValue(boundary);
      await expect(rangeError).toBeHidden();
      await expect(wholeNumberError).toBeHidden();

      await submit.tap();
      await expect(dialog).toBeHidden();
      await expect(row).toContainText(
        `· ${boundary} warm per active GitHub installation ·`,
      );
    });

    test(`rejects invalid resources and saves corrected values in ${mode} mode`, async ({
      app,
      screen,
      browser,
    }) => {
      await app.open("/");
      await enableProfileSaveRecorder(browser);
      await app.open("/orgs/acme/sandrun/profiles");

      const creating = mode === "create";
      const row = screen.getByRole("listitem").filter({
        hasText: creating ? "bounds-test ·" : "linux-build ·",
      });
      if (creating) {
        await screen.getByRole("button", "Create runner profile").tap();
      } else {
        await row.getByRole("button", "Edit linux-build").tap();
      }
      const dialog = screen.getByRole(
        "dialog",
        creating ? "Create a runner profile" : "Edit linux-build",
      );
      const submit = dialog.getByRole(
        "button",
        creating ? "Create profile" : "Save changes",
      );
      const setField = async (label: string, value: string) => {
        await dialog.getByLabel(label).tap();
        await browser.keyboard.press("ControlOrMeta+A");
        await browser.keyboard.type(value);
      };
      // A diagnostic must render inside the container of the field it
      // describes, so a message that lands on another field fails here.
      const fieldDiagnostic = (label: string, message: string) =>
        browser
          .locator(".dui-text-field")
          .filter({ has: screen.getByLabel(label) })
          .getByText(message, { exact: true });
      if (creating) await setField("Name", "bounds-test");

      const vcpus = dialog.getByLabel("vCPUs");
      await setField("vCPUs", "0");
      await browser.keyboard.press("Tab");
      await submit.tap();
      await expect(
        fieldDiagnostic("vCPUs", "Enter at least 1 vCPU."),
      ).toBeVisible();
      await expect(vcpus).toHaveAttribute("aria-invalid", "true");
      await expect(vcpus).toHaveValue("0");
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });

      await setField("vCPUs", "1.5");
      await browser.keyboard.press("Enter");
      await expect(
        fieldDiagnostic(
          "vCPUs",
          "Enter a whole number of vCPUs from 1 to 1,024.",
        ),
      ).toBeVisible();
      await expect(vcpus).toHaveAttribute("aria-invalid", "true");
      await expect(vcpus).toHaveValue("1.5");
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });

      const resources = [
        [
          "vCPUs",
          "1.0000000000000001",
          "3000000000",
          "1.024e+3",
          "Enter a whole number of vCPUs from 1 to 1,024.",
        ],
        [
          "Memory (MiB)",
          "16777216.000000001",
          "10000000000000000000",
          "16777216.000",
          "Enter a whole number of MiB from 1 to 16,777,216.",
        ],
        [
          "Disk (GiB)",
          "1048576.0000000001",
          "1048577",
          "104857600e-2",
          "Enter a whole number of GiB from 1 to 1,048,576.",
        ],
      ] as const;
      for (const [label, fraction] of resources) {
        await setField(label, fraction);
        await expect(dialog.getByLabel(label)).toHaveValue(fraction);
      }
      await submit.tap();
      for (const [label, fraction, , , message] of resources) {
        await expect(dialog.getByLabel(label)).toHaveValue(fraction);
        await expect(dialog.getByLabel(label)).toHaveAttribute(
          "aria-invalid",
          "true",
        );
        await expect(fieldDiagnostic(label, message)).toBeVisible();
      }
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });
      await app.screenshot(`runner-profile-${mode}-fraction-errors`);

      for (const [label, , oversized] of resources) {
        await setField(label, oversized);
      }
      await submit.tap();
      for (const [label, , , , message] of resources) {
        await expect(dialog.getByLabel(label)).toHaveAttribute(
          "aria-invalid",
          "true",
        );
        await expect(fieldDiagnostic(label, message)).toBeVisible();
      }
      await expect(
        dialog.getByText("Something went wrong. Try again."),
      ).toBeHidden();
      await expect(await profileSaveAttempts(browser)).toEqual({
        creates: [],
        updates: [],
      });

      for (const [label, , , maximum] of resources) {
        const value = creating ? maximum : "10e-1";
        await setField(label, value);
        await expect(dialog.getByLabel(label)).toHaveValue(value);
      }
      if (creating) {
        await setField("Idle TTL (minutes)", "60");
        await setField("Maximum TTL (hours)", "1");
      }
      await submit.tap();

      await expect(dialog).toBeHidden();
      await expect(row).toContainText(
        creating
          ? "1,024 vCPU · 16,777,216 MiB · 1,048,576 GiB"
          : "1 vCPU · 1 MiB · 1 GiB",
      );
      await expect(await profileSaveAttempts(browser)).toEqual(
        creating
          ? {
              creates: [
                {
                  vcpuCount: 1024,
                  memoryMib: "16777216",
                  diskGib: "1048576",
                  idleTtl: { seconds: "3600", nanos: 0 },
                  maxTtl: { seconds: "3600", nanos: 0 },
                },
              ],
              updates: [],
            }
          : {
              creates: [],
              updates: [
                {
                  resources: { vcpuCount: 1, memoryMib: "1", diskGib: "1" },
                  mask: [
                    "resources.vcpu_count",
                    "resources.memory_mib",
                    "resources.disk_gib",
                  ],
                },
              ],
            },
      );
      await app.screenshot(`runner-profile-${mode}-resources-saved`);
    });
  }
});

describe("focus after closing the profile forms", () => {
  /** Focuses a button inside `scope`, as Tab would. */
  async function focusButton(
    browser: WebFixtures["browser"],
    name: string,
    scope = "main",
  ) {
    await browser.evaluate(
      ({ name, scope }: { name: string; scope: string }) => {
        Array.from(document.querySelectorAll<HTMLElement>(`${scope} button`))
          .find((button) => button.textContent === name)
          ?.focus();
        return null;
      },
      { name, scope },
    );
  }

  for (const form of [
    {
      path: "profiles",
      list: "Runner profiles",
      create: "Create runner profile",
      title: "Create a runner profile",
    },
  ]) {
    test(`returns focus to the ${form.path} form opener`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`/orgs/acme/sandrun/${form.path}`);
      const create = screen.getByRole("button", form.create);
      await expect(create).toBeVisible();
      const createDialog = screen.getByRole("dialog", form.title);

      await focusButton(browser, form.create);
      await browser.keyboard.press("Enter");
      await expect(createDialog).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(createDialog).toBeHidden();
      await expect(create).toBeFocused();
      await app.screenshot(`${form.path}-create-focus-after-escape`);
      await waitForDialogExit(browser);

      const list = screen.getByRole("list", form.list);
      const edit = list
        .getByRole("listitem")
        .first()
        .getByRole("button", "Edit linux-build");
      await focusButton(browser, "Edit", `ul[aria-label="${form.list}"]`);
      await expect(edit).toBeFocused();
      await browser.keyboard.press("Enter");
      const editDialog = screen.getByRole("dialog");
      await expect(editDialog).toBeVisible();
      await editDialog.getByRole("button", "Cancel").tap();
      await expect(editDialog).toBeHidden();
      await expect(edit).toBeFocused();
      await waitForDialogExit(browser);

      await browser.keyboard.press("Enter");
      await expect(editDialog).toBeVisible();
      await editDialog.getByRole("button", "Save changes").tap();
      await expect(editDialog).toBeHidden();
      await expect(edit).toBeFocused();
      await app.screenshot(`${form.path}-edit-focus-after-save`);
    });
  }
});
