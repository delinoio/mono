// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";
import { validateDocumentLinks } from "./markdown-translation.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");
const validateRoutes = (text, routes) =>
  validateDocumentLinks(text, new Set(routes), "page.md");

test("a label line before an HTML block stays paragraph text", () => {
  const source = "Intro.\n\n[a]:\n</div>\n\nSee [x](/guide).\n";
  const expected = "Intro.\n\n[a]:\n</div>\n\nSee [x](/ko/guide).\n";
  assert.equal(localize(source), expected);
  assert.equal(localize(source).split("\n")[3], "</div>");
  validateRoutes(source, ["/guide"]);
  // The raw HTML block is not a definition destination in the translation.
  validateTranslation(
    source,
    source.replace("</div>", '</div class="note">'),
    true,
  );
  // Up to three leading spaces and a trailing attribute still start the block.
  for (const tag of [" </div>", "   </div>", '</div class="note">']) {
    const variant = `Intro.\n\n[a]:\n${tag}\n\nSee [x](/guide).\n`;
    assert.equal(
      localize(variant),
      variant.replace("(/guide)", "(/ko/guide)"),
      tag,
    );
    validateRoutes(variant, ["/guide"]);
  }
});

test("a title that crosses a block boundary leaves the destination-only definition", () => {
  const source = 'Intro.\n\n[a]: /guide\n"title\n# Heading\nend"\n\nSee [a].\n';
  assert.equal(
    localize(source),
    'Intro.\n\n[a]: /ko/guide\n"title\n# Heading\nend"\n\nSee [a].\n',
  );
  validateRoutes(source, ["/guide"]);
  assert.throws(
    () => validateRoutes(source, []),
    /Unknown document route in page\.md: \/guide/u,
  );
});

test("a destination that starts an HTML block forms no destination-only definition", () => {
  const source = "Intro.\n\n[a]:\n</p>\n\nSee [a].\n";
  assert.equal(localize(source), source);
  validateRoutes(source, []);
});

test("a definition whose destination continues its paragraph keeps localizing", () => {
  const source = "Intro.\n\n[a]:\n/guide\n\nSee [x](/guide).\n";
  const localized = "Intro.\n\n[a]:\n/ko/guide\n\nSee [x](/ko/guide).\n";
  assert.equal(localize(source), localized);
  validateRoutes(source, ["/guide"]);
  validateRoutes(localized, ["/ko/guide"]);
});

test("a blank line between the label and the HTML block keeps both unchanged", () => {
  const source = "Intro.\n\n[a]:\n\n</div>\n\nSee [x](/guide).\n";
  assert.equal(localize(source), source.replace("(/guide)", "(/ko/guide)"));
  validateRoutes(source, ["/guide"]);
});

test("a closing tag that does not interrupt the paragraph stays a definition destination", () => {
  const source = "Intro.\n\n[a]:\n</span>\n\nSee [x](/guide).\n";
  assert.equal(
    localize(source),
    "Intro.\n\n[a]:\n</ko/span>\n\nSee [x](/ko/guide).\n",
  );
  assert.throws(
    () => validateRoutes(source, ["/guide"]),
    /Unknown document route in page\.md: \/span/u,
  );
});

test("a heading after a label line interrupts the paragraph", () => {
  const source = "Intro.\n\n[a]:\n# Heading\n\nSee [x](/guide).\n";
  assert.equal(localize(source), source.replace("(/guide)", "(/ko/guide)"));
  validateRoutes(source, ["/guide"]);
});

test("a definition whose destination names a missing route still fails validation", () => {
  const source = "Intro.\n\n[a]:\n/missing\n";
  assert.throws(
    () => validateRoutes(source, ["/guide"]),
    /Unknown document route in page\.md: \/missing/u,
  );
});
