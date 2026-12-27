// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

// The "Show more" buttons of the snapshot and template lists render the
// visible text `common.showMore` and set an accessible name from
// `snapshots.showMore` or `templates.showMore` so that the two buttons
// differ. A speech-input user says the visible text, so the accessible name
// must contain it (WCAG 2.5.3 Label in Name). Every registered catalog is
// checked, not only the ones that had a mismatch.
type Catalog = Record<string, string>;

function readJson<T>(relative: string): T {
  return JSON.parse(
    readFileSync(new URL(relative, import.meta.url), "utf8"),
  ) as T;
}

// Case and whitespace differences do not change what a speaker says.
function normalize(text: string): string {
  return text.normalize("NFKC").toLocaleLowerCase().replace(/\s+/g, " ").trim();
}

const { locales } = readJson<{ locales: { lang: string }[] }>(
  "../i18n/locales.json",
);

describe.each(locales.map((locale) => locale.lang))(
  "show more accessible names (%s)",
  (lang) => {
    const catalog = readJson<Catalog>(`../i18n/messages/${lang}.json`);
    const visible = normalize(catalog["common.showMore"]);

    test.each(["snapshots.showMore", "templates.showMore"])(
      "%s contains the visible label",
      (key) => {
        expect(normalize(catalog[key])).toContain(visible);
      },
    );

    test("the snapshot and template names differ", () => {
      expect(normalize(catalog["snapshots.showMore"])).not.toBe(
        normalize(catalog["templates.showMore"]),
      );
    });
  },
);
