// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { validateTranslation } from "./catalog.mjs";
import { scanMarkdown } from "./markdown-code.mjs";

const ids = (heading) => scanMarkdown(`${heading}\n`).headings[0].ids;
const validate = (source, target) =>
  validateTranslation(`${source}\n`, `${target}\n`, true);
const rejectsHeadingIds = (source, target) =>
  assert.throws(
    () => validate(source, target),
    /Translation changed protected heading IDs\./u,
    `${source} -> ${target}`,
  );

test("an inline link destination or title marker is not an explicit heading ID", () => {
  assert.deepEqual(ids("## [Guide](/guide{#extra})"), []);
  assert.deepEqual(ids('## [Guide](/guide "tip {#extra}")'), []);
  assert.deepEqual(ids('## [Guide](/guide "tip {#extra}") {#real}'), [
    "{#real}",
  ]);
});

test("a translation can change an inline link title marker in a heading without a direct ID", () => {
  for (const [source, target] of [
    ['## [Guide](/guide "tip")', '## [Guide](/guide "tip {#extra}")'],
    ['## [Guide](/guide "tip {#extra}")', '## [Guide](/guide "tip")'],
    ['## [Guide](/guide "tip {#extra}")', '## [Guide](/guide "tip {#other}")'],
  ])
    validate(source, target);
});

test("a translation cannot move a direct heading ID into an inline link label or title", () => {
  const source = '## [Guide](/guide "tip") {#real}';
  rejectsHeadingIds(source, '## [Guide {#real}](/guide "tip")');
  rejectsHeadingIds(source, '## [Guide](/guide "tip {#real}")');
  assert.throws(() => validate(source, '## [Guide](/guide{#real} "tip")'));
});

test("a translation cannot add a link title marker before a direct heading ID on a column 0 ATX heading", () => {
  const source = '## [Guide](/guide "tip") {#real}';
  rejectsHeadingIds(source, '## [Guide](/guide "tip {#extra}") {#real}');
});
