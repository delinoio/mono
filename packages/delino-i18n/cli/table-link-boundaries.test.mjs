// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import test from "node:test";

import { localizeLinks, validateTranslation } from "./catalog.mjs";
import { validateDocumentLinks } from "./markdown-translation.mjs";

test("inline link labels and destinations stay within one GFM table cell", () => {
  const split = "| [a | b](/guide) |\n| --- | --- |\n| 1 | 2 |\n";
  assert.equal(localizeLinks(split, "ko", "en"), split);
  assert.doesNotThrow(() =>
    validateDocumentLinks(split, new Set(["/"]), "page.md"),
  );

  const splitDestination = "| [a](/guide | b) |\n| --- | --- |\n| 1 | 2 |\n";
  assert.equal(localizeLinks(splitDestination, "ko", "en"), splitDestination);
  assert.doesNotThrow(() =>
    validateDocumentLinks(splitDestination, new Set(["/"]), "page.md"),
  );

  const valid = "| [a \\| b](/guide) | c |\n| --- | --- |\n| 1 | 2 |\n";
  const localized = valid.replace("(/guide)", "(/ko/guide)");
  assert.equal(localizeLinks(valid, "ko", "en"), localized);
  assert.throws(
    () =>
      validateTranslation(valid, valid.replace("(/guide)", "(/other)"), true),
    /protected/u,
  );

  const paragraph = "[a | b](/guide)";
  assert.equal(localizeLinks(paragraph, "ko", "en"), "[a | b](/ko/guide)");

  const multiline = "[a\nb](/guide)";
  const localizedMultiline = "[a\nb](/ko/guide)";
  assert.equal(localizeLinks(multiline, "ko", "en"), localizedMultiline);
  assert.throws(
    () =>
      validateTranslation(
        multiline,
        multiline.replace("(/guide)", "(/other)"),
        true,
      ),
    /protected/u,
  );
});
