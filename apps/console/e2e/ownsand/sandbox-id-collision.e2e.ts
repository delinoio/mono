// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForCompactTopBar } from "../compact-top-bar.ts";
import {
  FIRST_COLLIDING_SANDBOX_ID,
  SANDBOX_ID_COLLISION_FIXTURE,
  SECOND_COLLIDING_SANDBOX_ID,
} from "../../products/ownsand/e2e/sandbox-id-collision-fixture.ts";

type SandboxCardGeometry = {
  found: boolean;
  documentFits: boolean;
  linkFitsCard: boolean;
  linkFitsTitle: boolean;
  textFitsCard: boolean;
  linkOverlapsStatus: boolean;
  textOverlapsStatus: boolean;
};

/**
 * Measures the row of the colliding sandbox ID in the stacked card layout at
 * narrow widths and the ordinary table row on wider screens.
 */
function measureSandboxRow(
  browser: Browser,
  id: string,
): Promise<SandboxCardGeometry> {
  return browser.evaluate((sandboxId): SandboxCardGeometry => {
    const empty: SandboxCardGeometry = {
      found: false,
      documentFits: false,
      linkFitsCard: false,
      linkFitsTitle: false,
      textFitsCard: false,
      linkOverlapsStatus: false,
      textOverlapsStatus: false,
    };
    const region = document.querySelector('[aria-label="Sandbox list"]');
    if (!region) return empty;
    const link = Array.from(
      region.querySelectorAll<HTMLAnchorElement>(
        'td[data-card-slot="title"] a',
      ),
    ).find((candidate) => (candidate.textContent ?? "").trim() === sandboxId);
    const row = link?.closest("tr");
    const title = link?.closest("td");
    const status = row?.querySelector('td[data-card-slot="status"]');
    if (!link || !row || !title || !status) return empty;
    const linkBox = link.getBoundingClientRect();
    const titleBox = title.getBoundingClientRect();
    const statusBox = status.getBoundingClientRect();
    const rowBox = row.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(link);
    const textBoxes = Array.from(range.getClientRects()).filter(
      (box) => box.width > 0 && box.height > 0,
    );
    const fits = (inner: DOMRect, outer: DOMRect) =>
      inner.width > 0 &&
      inner.left >= outer.left - 0.5 &&
      inner.right <= outer.right + 0.5 &&
      inner.top >= outer.top - 0.5 &&
      inner.bottom <= outer.bottom + 0.5;
    const overlaps = (a: DOMRect, b: DOMRect) =>
      a.left < b.right - 0.5 &&
      a.right > b.left + 0.5 &&
      a.top < b.bottom - 0.5 &&
      a.bottom > b.top + 0.5;
    const documentElement = document.documentElement;
    return {
      found: true,
      documentFits: documentElement.scrollWidth <= documentElement.clientWidth,
      linkFitsCard: fits(linkBox, rowBox),
      linkFitsTitle: fits(linkBox, titleBox),
      textFitsCard: textBoxes.every((box) => fits(box, rowBox)),
      linkOverlapsStatus: overlaps(linkBox, statusBox),
      textOverlapsStatus: textBoxes.some((box) => overlaps(box, statusBox)),
    };
  }, id);
}

const collisionPage = test.extend<{ openList(): Promise<void> }>({
  openList: async ({ app, browser }, use) => {
    await use(async () => {
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "true");
        return true;
      }, SANDBOX_ID_COLLISION_FIXTURE);
      await app.open("/orgs/acme/ownsand/sandboxes");
    });
  },
});

describe("sandbox IDs with the same abbreviation", () => {
  collisionPage(
    "keeps both full-ID links inside their cards without horizontal scroll",
    async ({ browser, openList, screen }) => {
      await browser.setViewport({ width: 320, height: 844 });
      await openList();
      for (const id of [
        FIRST_COLLIDING_SANDBOX_ID,
        SECOND_COLLIDING_SANDBOX_ID,
      ]) {
        const link = screen.getByRole("link", { name: id });
        await expect(link).toBeVisible();
        await expect(link).toHaveText(id);
        await expect(link).toHaveAttribute(
          "href",
          `/orgs/acme/ownsand/sandboxes/${id}`,
        );
      }

      for (const width of [320, 360, 390, 640, 760]) {
        await browser.setViewport({ width, height: 844 });
        await waitForCompactTopBar(browser);
        for (const id of [
          FIRST_COLLIDING_SANDBOX_ID,
          SECOND_COLLIDING_SANDBOX_ID,
        ]) {
          const metrics = await measureSandboxRow(browser, id);
          expect(metrics, `Sandbox ${id} at ${width} px`).toEqual({
            found: true,
            documentFits: true,
            linkFitsCard: true,
            linkFitsTitle: true,
            textFitsCard: true,
            linkOverlapsStatus: false,
            textOverlapsStatus: false,
          });
        }
      }
    },
  );
});
