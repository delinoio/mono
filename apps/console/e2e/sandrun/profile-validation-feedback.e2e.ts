// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

async function enableWriteRecorder(browser: Browser) {
  await browser.evaluate(() => {
    sessionStorage.setItem("sandrun.profileSaveFixture", "enabled");
    return null;
  });
}

type WorkspaceErrorLayout = {
  focusedTag: string;
  errorText: string;
  errorLinked: boolean;
  inputVisible: boolean;
  errorVisible: boolean;
  errorVisibleHeight: number;
  errorHeight: number;
  limitVisible: boolean;
  updates: number;
};

function measureWorkspaceError(
  browser: Browser,
): Promise<WorkspaceErrorLayout> {
  return browser.evaluate(() => {
    const dialog = document.querySelector<HTMLElement>('[role="dialog"]');
    const focused = document.activeElement;
    if (!dialog || !(focused instanceof HTMLElement)) {
      throw new Error("Missing dialog or focused input");
    }
    const describedBy = (focused.getAttribute("aria-describedby") ?? "")
      .split(/\s+/)
      .filter(Boolean);
    const error = describedBy
      .map((id) => document.getElementById(id))
      .find(
        (element): element is HTMLElement =>
          element instanceof HTMLElement &&
          element.classList.contains("dui-text-field-error") &&
          (element.textContent?.trim() ?? "") !== "",
      );
    if (!error) throw new Error("Missing linked error");
    const dialogBox = dialog.getBoundingClientRect();
    const style = getComputedStyle(dialog);
    const visibleTop = dialogBox.top + dialog.clientTop;
    const visibleBottom = visibleTop + dialog.clientHeight;
    const contentLeft =
      dialogBox.left + dialog.clientLeft + Number.parseFloat(style.paddingLeft);
    const contentRight =
      dialogBox.left +
      dialog.clientLeft +
      dialog.clientWidth -
      Number.parseFloat(style.paddingRight);
    const inputBox = focused.getBoundingClientRect();
    const errorRange = document.createRange();
    errorRange.selectNodeContents(error);
    const errorFragments = Array.from(errorRange.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    const errorBox = error.getBoundingClientRect();
    const insideVertically = (rect: DOMRect) =>
      rect.top >= visibleTop - 0.5 && rect.bottom <= visibleBottom + 0.5;
    const insideHorizontally = (rect: DOMRect) =>
      rect.left >= contentLeft - 0.5 && rect.right <= contentRight + 0.5;
    const text = error.textContent ?? "";
    const limitIndex = text.indexOf("255");
    let limitVisible = false;
    if (limitIndex >= 0) {
      const textNode = Array.from(error.childNodes).find(
        (node) => node.nodeType === Node.TEXT_NODE,
      );
      if (textNode) {
        const limitRange = document.createRange();
        const offset = textNode.textContent?.indexOf("255") ?? -1;
        if (offset >= 0) {
          limitRange.setStart(textNode, offset);
          limitRange.setEnd(textNode, offset + 3);
          const limitRect = limitRange.getBoundingClientRect();
          limitVisible =
            insideVertically(limitRect) && insideHorizontally(limitRect);
        }
      }
    }
    return {
      focusedTag: focused.tagName,
      errorText: text.trim(),
      errorLinked: true,
      inputVisible: insideVertically(inputBox) && insideHorizontally(inputBox),
      errorVisible:
        errorFragments.length > 0 &&
        errorFragments.every(
          (rect) => insideVertically(rect) && insideHorizontally(rect),
        ),
      errorVisibleHeight: Math.max(
        0,
        Math.min(errorBox.bottom, visibleBottom) -
          Math.max(errorBox.top, visibleTop),
      ),
      errorHeight: errorBox.height,
      limitVisible,
      updates: window.sandrunProfileSaveFixture?.updates.length ?? -1,
    };
  });
}

describe("runner profile validation feedback", () => {
  test("drops the lifetime error of the previous workload kind", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const maxTtl = dialog.getByLabel("Maximum TTL (hours)");
    const message = dialog.getByText("Enter a maximum TTL greater than zero.");
    const kind = dialog.getByRole("combobox", "Workload kind");
    await dialog.getByLabel("Name").fill("workload-switch");
    await maxTtl.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(message).toBeVisible();

    await kind.tap();
    await screen.getByRole("option", "Dev session", { exact: true }).tap();
    await expect(message).toBeHidden();
    await expect(maxTtl).not.toHaveAttribute("aria-invalid", "true");
    // Focus scrolls the field into view for the screenshot.
    await maxTtl.tap();
    await app.screenshot("dev-session-blank-max-ttl-without-error");

    await kind.tap();
    await screen.getByRole("option", "GitHub job", { exact: true }).tap();
    await expect(message).toBeHidden();
    await maxTtl.tap();
    await app.screenshot("github-job-after-switch-without-error");
  });

  test("reveals the first invalid field after a submit on a short phone", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 720 });
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const name = dialog.getByLabel("Name");
    const nameMessage = dialog.getByText("Use 1 to 40 lowercase letters", {
      exact: false,
    });
    const submit = dialog.getByRole("button", "Create profile");
    // The tap scrolls the dialog to its end, far below the Name field.
    await submit.tap();
    await expect(name).toBeFocused();
    await expect(name).toBeInViewport();
    await expect(nameMessage).toBeInViewport();
    await app.screenshot("phone-failed-submit-shows-name-error");
    await name.fill("phone-profile");
    await expect(nameMessage).toBeHidden();
    await expect(name).not.toHaveAttribute("aria-invalid", "true");
    await app.screenshot("phone-corrected-name-without-error");

    // A field further down that is the only invalid one, submitted with Enter.
    const queueWait = dialog.getByLabel("Maximum queue wait (minutes)");
    await queueWait.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await name.tap();
    await browser.keyboard.press("Enter");
    await expect(queueWait).toBeFocused();
    await expect(queueWait).toBeInViewport();
    await expect(
      dialog.getByText("Enter a maximum queue wait greater than zero."),
    ).toBeInViewport();
    await app.screenshot("phone-failed-submit-shows-queue-wait-error");
  });

  test("shows a duplicate profile name error on a short screen after Enter", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 500 });
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", { name: "Create runner profile" }).tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const name = dialog.getByLabel("Name");
    const conflict = dialog.getByText(
      "a runner profile with this name already exists",
    );
    await name.fill("linux-check");
    await name.tap();
    await browser.keyboard.press("Enter");
    await expect(conflict).toBeVisible();
    await expect(conflict).toBeInViewport();
    await expect(name).toBeFocused();
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await app.screenshot("short-screen-profile-name-conflict");
  });

  test("keeps a pasted name longer than 40 characters and exposes the limit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const name = dialog.getByLabel("Name");
    const intended = "a".repeat(43) + "-suffix";
    // Copy the text in the field itself, so that the paste is a real one and
    // the browser applies the field's length restriction to it.
    await name.fill(intended);
    await name.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("ControlOrMeta+C");
    await browser.keyboard.press("Backspace");
    await browser.keyboard.press("ControlOrMeta+V");
    await expect(name).toHaveValue(intended);
    await expect(
      dialog.getByText(
        "Lowercase kebab-case, 1 to 40 characters. A GitHub job profile gets the runs-on label sandrun-<name>.",
      ),
    ).toBeVisible();
    await app.screenshot("pasted-overlong-profile-name-kept");

    await dialog.getByRole("button", { name: "Create profile" }).tap();
    await expect(
      dialog.getByText("Use 1 to 40 lowercase letters", { exact: false }),
    ).toBeVisible();
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await app.screenshot("pasted-overlong-profile-name-rejected");
  });

  test("focuses an invalid picker of a saved profile", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 720 });
    await app.open("/orgs/acme/sandrun/profiles");
    await screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" })
      .getByRole("button", "Edit windows-dev")
      .tap();

    // A saved Windows guest shows no selection and fails the save.
    const dialog = screen.getByRole("dialog", "Edit windows-dev");
    await dialog.getByRole("button", "Save changes").tap();
    const guestOs = dialog.getByRole("combobox", "Guest OS");
    await expect(guestOs).toBeFocused();
    await expect(guestOs).toBeInViewport();
    await app.screenshot("phone-failed-save-shows-guest-os-error");
  });

  for (const { lang, edit, source, templateOption, templateId, save, path } of [
    {
      lang: "de",
      edit: "linux-check bearbeiten",
      source: "Quelle",
      templateOption: "OwnSand-Vorlage",
      templateId: "Vorlagen-ID",
      save: "Änderungen speichern",
      path: "Pfad zum Arbeitsbereich",
    },
    {
      lang: "fr",
      edit: "Modifier linux-check",
      source: "Source",
      templateOption: "Modèle OwnSand",
      templateId: "Identifiant du modèle",
      save: "Enregistrer les modifications",
      path: "Chemin de l’espace de travail",
    },
  ]) {
    test(`shows the workspace path error with the focused input on a short screen in ${lang}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 320, height: 280 });
      await app.open("/");
      await browser.evaluate((language) => {
        localStorage.setItem(
          "delino.language.selection",
          JSON.stringify({ lang: language, generation: 1 }),
        );
        return null;
      }, lang);
      await enableWriteRecorder(browser);
      await app.open("/orgs/acme/sandrun/profiles");
      const row = screen
        .getByRole("listitem")
        .filter({ hasText: "linux-check ·" });
      await row.getByRole("button", { name: edit }).tap();
      const dialog = screen.getByRole("dialog", { name: edit });
      await dialog.getByRole("combobox", { name: source }).tap();
      await screen.getByRole("option", { name: templateOption }).tap();
      await dialog
        .getByLabel(templateId)
        .fill("0193a000-0000-7000-8000-0000000000c9");
      await dialog.getByLabel(path).fill("/" + "é".repeat(150) + "/work");
      const submit = dialog.getByRole("button", { name: save });
      await submit.tap();
      await expect(dialog.getByLabel(path)).toHaveAttribute(
        "aria-invalid",
        "true",
      );
      await expect(dialog.getByLabel(path)).toBeFocused();

      const shortLayout = await measureWorkspaceError(browser);
      const shortContext = JSON.stringify(shortLayout);
      expect(shortLayout.focusedTag, shortContext).toBe("INPUT");
      expect(shortLayout.inputVisible, shortContext).toBe(true);
      expect(shortLayout.limitVisible, shortContext).toBe(true);
      expect(
        shortLayout.errorVisibleHeight / shortLayout.errorHeight,
        shortContext,
      ).toBeGreaterThan(0.5);
      expect(shortLayout.updates, shortContext).toBe(0);

      // A taller short screen can show the focused field and its entire error.
      await browser.setViewport({ width: 320, height: 470 });
      await submit.tap();
      const tallLayout = await measureWorkspaceError(browser);
      const tallContext = JSON.stringify(tallLayout);
      expect(tallLayout.inputVisible, tallContext).toBe(true);
      expect(tallLayout.errorVisible, tallContext).toBe(true);
      expect(tallLayout.limitVisible, tallContext).toBe(true);
      expect(tallLayout.updates, tallContext).toBe(0);
    });
  }
});
