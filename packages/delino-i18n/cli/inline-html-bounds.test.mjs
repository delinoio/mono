// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");
const rejects = (source, target) =>
  assert.throws(
    () => validateTranslation(source, target, true),
    /protected links/u,
  );

test("an apparent tag never spans two table cells", () => {
  // The first cell opens a quote that only the second cell closes. An
  // unescaped `|` ends the cell first, so the tag is text and the link in the
  // second cell is a link.
  const table = (cell) => `| ${cell} |\n| --- | --- |\n| a | b |\n`;
  const source = table('<span title="left | [Guide](/guide) ">');
  assert.equal(localize(source), source.replace("(/guide)", "(/ko/guide)"));
  rejects(source, source.replace("(/guide)", "(/other)"));
  validateTranslation(source, source, true);
  // The same text in a table row after the delimiter row.
  const row =
    '| a | b |\n| --- | --- |\n| <span title="x | [Guide](/guide) "> | c |\n';
  assert.equal(localize(row), row.replace("(/guide)", "(/ko/guide)"));
  // A tag in the paragraph before the table cannot reach into the table.
  const before =
    '<span title="x\n| a | b |\n| --- | --- |\n| [Guide](/guide) ">\n';
  assert.equal(localize(before), before.replace("(/guide)", "(/ko/guide)"));
});

test("a tag inside one table cell stays protected", () => {
  for (const cell of [
    '<span title="[Guide](/guide)">x</span>',
    // An escaped separator stays inside the cell and inside the attribute.
    '<span title="a \\| [Guide](/guide)">x</span>',
    "<span title='a \\| [Guide](/guide)'>x</span>",
  ]) {
    const source = `| ${cell} | [Real](/real) |\n| --- | --- |\n`;
    assert.equal(localize(source), source.replace("(/real)", "(/ko/real)"));
    validateTranslation(source, source.replace("Real", "Actual"), true);
  }
  // Outside a table, a pipe is an ordinary attribute character.
  const prose = 'a <span title="x | [Guide](/guide)">b</span> [Real](/real)\n';
  assert.equal(localize(prose), prose.replace("(/real)", "(/ko/real)"));
});

test("inline code never completes an invalid tag", () => {
  // A backtick cannot be in an unquoted attribute value, so the text is no
  // tag. Masking the code span with a filler character used to make it one.
  for (const source of [
    '<span title=`x` data-note="[Guide](/guide)">\n',
    '> <span title=`x`\n> data-note="[Guide](/guide)">\n',
    '| <span title=`x` data-note="[Guide](/guide)"> | b |\n| --- | --- |\n',
  ]) {
    assert.equal(localize(source), source.replace("(/guide)", "(/ko/guide)"));
    rejects(source, source.replace("(/guide)", "(/other)"));
    validateTranslation(source, source, true);
  }
  // Links in and after the code stay as the code scanner reads them.
  const code = 'a `<span title="[Guide](/guide)">` [Real](/real)\n';
  assert.equal(localize(code), code.replace("(/real)", "(/ko/real)"));
  const after = "<span title=`x`>[Guide](/guide)\n";
  assert.equal(localize(after), after.replace("(/guide)", "(/ko/guide)"));
});

test("a genuine tag with a quoted attribute stays protected", () => {
  for (const source of [
    'a <span title="[Guide](/guide)">b</span> [Real](/real)\n',
    "a <span title='`x`' data-note=\"[Guide](/guide)\">b</span> [Real](/real)\n",
    'a <span title="`x` [Guide](/guide)">b</span> [Real](/real)\n',
  ])
    assert.equal(localize(source), source.replace("(/real)", "(/ko/real)"));
});
