// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";

const localize = (source) => localizeLinks(source, "zz", "en");

// An ATX heading is its own block, so a `](` at its end opens no destination
// on the next line.
const plainText = [
  "## Install [pnpm](\n/guide) first\n",
  "### Install [pnpm](\n/guide) first\n",
  "## Install [pnpm]( \n/guide) first\n",
  "## Install [pnpm](\t\n/guide) first\n",
  "## Install [pnpm](\r\n/guide) first\r\n",
  "- ## Install [pnpm](\n  /guide) first\n",
  "> ## Install [pnpm](\n/guide) first\n",
  "> ## Install [pnpm](\n> /guide) first\n",
  '## Install [pnpm](\n/guide "T")\n',
  // The destination is in the heading, but the closing parenthesis is not.
  "## Install [pnpm](/guide\n) first\n",
  '## Install [pnpm](/guide "a\nb") first\n',
  // Other block boundaries.
  "Install [pnpm](\n---\n/guide) first\n",
  "Install [pnpm](\n***\n/guide) first\n",
  "## Install [pnpm](\n\n/guide) first\n",
];

test("text after a heading's link opener is not localized", () => {
  for (const source of plainText) assert.equal(localize(source), source);
});

test("the translation check accepts that text unchanged", () => {
  // `check` and `translate` compare a generated page with the localized source.
  for (const source of plainText)
    validateTranslation(localize(source), source, true);
});

test("a shortcut reference before that opener stays a link", () => {
  const definition = "\n\n[pnpm]: /pnpm\n";
  const source = `## Install [pnpm](\n/guide) first${definition}`;
  assert.equal(
    localize(source),
    "## Install [pnpm](\n/guide) first\n\n[pnpm]: /zz/pnpm\n",
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        `## Install pnpm(\n/guide) first${definition}`,
        true,
      ),
    /protected links/u,
  );
});

test("a marker in that label is a protected heading ID", () => {
  assert.throws(
    () =>
      validateTranslation(
        "## Install [pnpm {#a}](\n/guide)\n",
        "## Install [pnpm {#b}](\n/guide)\n",
        true,
      ),
    /protected heading IDs/u,
  );
});

test("links inside one block are still localized", () => {
  for (const [source, expected] of [
    ["Install [pnpm](\n/guide) first\n", "Install [pnpm](\n/zz/guide) first\n"],
    [
      "Install [pnpm](\n    /guide) first\n",
      "Install [pnpm](\n    /zz/guide) first\n",
    ],
    [
      'Install [pnpm](/guide\n"T"\n) first\n',
      'Install [pnpm](/zz/guide\n"T"\n) first\n',
    ],
    [
      "## Install [pnpm](/guide) first\n",
      "## Install [pnpm](/zz/guide) first\n",
    ],
    // The closing parenthesis is the last character of the block.
    [
      "## Install [pnpm](/guide)\nfirst\n",
      "## Install [pnpm](/zz/guide)\nfirst\n",
    ],
    // A paragraph that a Setext underline turns into a heading is one block.
    ["Install [pnpm](\n/guide)\n---\n", "Install [pnpm](\n/zz/guide)\n---\n"],
  ])
    assert.equal(localize(source), expected);
});
