// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";

import { localizeLinks } from "./catalog.mjs";
import { validateDocumentLinks } from "./markdown-translation.mjs";

const routes = new Set(["/guide"]);
const localize = (text) => localizeLinks(text, "ko", "en");

test("a reference label does not consume a following raw HTML block", () => {
  const source = "Intro.\n\n[a]:\n</div>\n\nSee [x](/guide).\n";
  const expected = source.replace("(/guide)", "(/ko/guide)");

  assert.equal(localize(source), expected);
  assert.doesNotThrow(() => validateDocumentLinks(source, routes, "page.md"));
});

test("reference definitions keep paragraph and HTML boundaries", () => {
  const control = "Intro.\n\n[a]:\n/guide\n\nSee [x](/guide).\n";
  assert.equal(
    localize(control),
    "Intro.\n\n[a]:\n/ko/guide\n\nSee [x](/ko/guide).\n",
  );
  assert.doesNotThrow(() => validateDocumentLinks(control, routes, "page.md"));

  const blankLine = "Intro.\n\n[a]:\n\n</div>\n\nSee [x](/guide).\n";
  assert.equal(
    localize(blankLine),
    blankLine.replace("(/guide)", "(/ko/guide)"),
  );
  assert.doesNotThrow(() =>
    validateDocumentLinks(blankLine, routes, "page.md"),
  );

  const inlineTag = "Intro.\n\n[a]:\n</span>\n\nSee [x](/guide).\n";
  assert.equal(
    localize(inlineTag),
    inlineTag
      .replace("</span>", "</ko/span>")
      .replace("(/guide)", "(/ko/guide)"),
  );
  assert.throws(
    () => validateDocumentLinks(inlineTag, routes, "page.md"),
    /Unknown document route in page\.md: \/span/u,
  );

  const missingRoute = "Intro.\n\n[a]:\n/missing\n";
  assert.throws(
    () => validateDocumentLinks(missingRoute, routes, "page.md"),
    /Unknown document route in page\.md: \/missing/u,
  );
});
