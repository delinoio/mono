// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";

const validate = (source, target) => validateTranslation(source, target, true);

test("a full reference second label stops at a blank line", () => {
  const source = "[Link][\n\nguide]\n\n[guide]: /guide\n";
  // `[Link][` and `guide]` are plain text, so both can change freely.
  validate(source, source.replace("guide]", "different]"));
  validate(source, source.replace("[Link][", "Link"));
  // The definition stays a route even though no reference uses it.
  assert.equal(
    localizeLinks(source, "ko", "en"),
    source.replace("/guide", "/ko/guide"),
  );
});

test("a full reference second label can continue on the next paragraph line", () => {
  const source = "[Link][\nguide]\n\n[guide]: /guide\n";
  // The labels can change, but the resolved reference cannot disappear.
  validate(source, source.replace("[Link]", "Read"));
  assert.throws(
    () => validate(source, source.replace("[Link][\nguide]", "[Link]")),
    /protected links/u,
  );
});

test("a full reference second label stops at other Markdown blocks", () => {
  for (const marker of ["# Heading", "- item", "***", "<!-- note -->"]) {
    const source = `[Link][\n${marker}\nguide]\n\n[${marker} guide]: /guide\n`;
    validate(source, source.replace("guide]", "different]"));
  }
});

test("a fenced code block between the two labels forms no reference", () => {
  const source =
    "[Link][\n```\ncode\n```\nguide]\n\n[``` code ``` guide]: /guide\n";
  validate(source, source.replace("guide]", "different]"));
});
