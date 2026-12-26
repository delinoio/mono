// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");

test("a dotless i label does not resolve to an ASCII i definition", () => {
  for (const [definition, reference] of [
    ["I", "ı"],
    ["i", "ı"],
    ["ı", "I"],
    ["ı", "i"],
  ]) {
    const source = `![Icon][${definition}] and [Read][${reference}]\n\n[${definition}]: /icon.svg\n`;
    assert.equal(localize(source), source);
    // The unresolved reference is prose, so a translation can rewrite it.
    validateTranslation(
      source,
      `![아이콘][${definition}] 그리고 읽기\n\n[${definition}]: /icon.svg\n`,
      true,
    );
  }
});

test("dotless and ASCII i labels keep their own definitions", () => {
  assert.equal(
    localize(
      "![Icon][I] and [Read][ı]\n\n[I]: /icon.svg\n[ı]: /dotless\n[i]: /later\n",
    ),
    "![Icon][I] and [Read][ı]\n\n[I]: /icon.svg\n[ı]: /ko/dotless\n[i]: /ko/later\n",
  );
  assert.throws(
    () =>
      validateTranslation(
        "[a][ı] [b][i]\n\n[ı]: /dotless\n[i]: /dotted\n",
        "[a][i] [b][ı]\n\n[ı]: /dotless\n[i]: /dotted\n",
        true,
      ),
    /protected links/u,
  );
});

test("case-fold aliases still name one definition", () => {
  // An ASCII `i` reference is a link use of the `I` definition, so the path is
  // a document route.
  assert.equal(
    localize("![Icon][I] and [Read][i]\n\n[I]: /guide\n"),
    "![Icon][I] and [Read][i]\n\n[I]: /ko/guide\n",
  );
  for (const [definition, reference] of [
    ["STRASSE", "Straße"],
    ["KIRMIZI  KAPI", "kirmizi kapi"],
    ["kapı", "KAPı"],
    ["İ", "i̇"],
  ])
    assert.equal(
      localize(
        `![a][${definition}] [b][${reference}]\n\n[${definition}]: /a\n`,
      ),
      `![a][${definition}] [b][${reference}]\n\n[${definition}]: /ko/a\n`,
    );
});
