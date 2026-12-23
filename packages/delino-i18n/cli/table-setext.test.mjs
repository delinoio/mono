// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { validateTranslation } from "./catalog.mjs";
import { scanMarkdown } from "./markdown-code.mjs";

const headings = (text) => scanMarkdown(text).headings;
const levels = (text) => headings(text).map(({ level }) => level);
const table = "| a | b |\n| - | - |\n| 1 | 2 |\n";

test("a table before a thematic break is no Setext heading", () => {
  const source = `# Title\n\n${table}---\n\nText\n`;
  const target = "# 제목\n\n| 가 | 나 |\n| - | - |\n| 1 | 2 |\n\n---\n\n본문\n";
  assert.deepEqual(levels(source), [1]);
  assert.deepEqual(levels(target), [1]);
  validateTranslation(source, target, true);
  assert.deepEqual(levels(`# Title\n\n${table}\n---\n`), [1]);
});

test("table rows make no heading and no explicit ID", () => {
  for (const underline of ["---", "===", "=", "--", "-", "- "]) {
    for (const eol of ["\n", "\r\n"]) {
      const source = `| a | b {#x} |\n| - | - |\n| 1 | 2 {#y} |\n${underline}\n`;
      assert.deepEqual(headings(source.replaceAll("\n", eol)), [], underline);
    }
  }
  for (const source of [
    "| a | b |\n| - | - |\n---\n",
    "Example {#x}\n:---\n===\n",
    `Intro {#x}\n${table}===\n`,
    `${table}===\n---\n`,
    `${table}===\nrow\n---\n`,
    `${table}    code {#x}\n---\n`,
    "> a|b\n> -|-\n> ===\n",
    "> a|b\n> -|-\n> 1|2\n> ---\n",
    "> a|b\n> -|-\nlazy\n> ===\n",
    "- a|b\n  -|-\n  ===\n",
    "- a|b\n  -|-\n  1|2\n  ---\n",
  ])
    assert.deepEqual(headings(source), [], source);
});

test("Setext headings keep their level and explicit ID", () => {
  for (const [source, level] of [
    ["Intro {#intro}\n---\n", 2],
    ["Intro {#intro}\n===\n", 1],
    ["> Intro {#intro}\n> ---\n", 2],
    ["> Intro {#intro}\n> ===\n", 1],
    ["- Intro {#intro}\n  ---\n", 2],
    ["- Intro {#intro}\n  ===\n", 1],
    // A delimiter row with another cell count makes no table.
    ["a|b|c {#intro}\n-|-\n---\n", 2],
    // Text that follows a table and a line outside it is a paragraph again.
    [`${table}---\nIntro {#intro}\n===\n`, 1],
    [`${table}    code {#x}\nIntro {#intro}\n---\n`, 2],
    ["> a|b {#x}\n> -|-\nlazy\n> Intro {#intro}\n> ===\n", 1],
    ["- a|b {#x}\n  -|-\nIntro {#intro}\n  ===\n", 1],
  ])
    assert.deepEqual(headings(source), [{ level, ids: ["{#intro}"] }], source);
});

test("an indented line after a `===` table row stays protected code", () => {
  const source = `${table}===\n    run --all\n`;
  assert.throws(
    () => validateTranslation(source, source.replace("--all", "--one"), true),
    /protected code/u,
  );
});
