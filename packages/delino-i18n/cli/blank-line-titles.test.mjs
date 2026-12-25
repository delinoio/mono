// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");

test("a definition title with a blank line leaves the line as paragraph text", () => {
  for (const [open, close] of [
    ['"', '"'],
    ["'", "'"],
    ["(", ")"],
  ])
    for (const eol of ["\n", "\r\n", "\r"])
      for (const blank of ["", "  ", "\t"]) {
        const source = `[x]: /d ${open}unterminated${eol}${blank}${eol}see [a](/b) and ${close}${eol}`;
        assert.equal(localize(source), source.replace("(/b)", "(/ko/b)"));
      }
  for (const source of [
    '[x]: /d "title\n\nmore"\n',
    "[x]: /d (title\n\nmore)\n",
  ])
    assert.equal(localize(source), source);
});

test("a quote marker alone is a blank line inside a block quote title", () => {
  for (const source of [
    '> [x]: /d "a\n>\n> see [a](/b) "\n',
    '> > [x]: /d "a\n> >  \n> > see [a](/b) "\n',
    '- > [x]: /d "a\n  >\n  > see [a](/b) "\n',
  ])
    assert.equal(localize(source), source.replace("(/b)", "(/ko/b)"));
});

test("a title that only spans lines keeps its definition", () => {
  for (const source of [
    '[x]: /d "title\nmore"\n',
    "[x]: /d 'title\r\nmore'\r\n",
    "[x]: /d (title\nmore)\n",
    '[x]: /d "title\n\\"more\\""\n',
    '> [x]: /d "title\n> more"\n',
    '> [x]: /d "title\nmore"\n',
  ])
    assert.equal(localize(source), source.replace("/d", "/ko/d"));
  assert.equal(
    localize('[x]: /d "title"\n\nsee [a](/b)\n'),
    '[x]: /ko/d "title"\n\nsee [a](/ko/b)\n',
  );
});

test("a blank line after the destination drops only the later title", () => {
  const source = '[x]: /d\n"a\n\nsee [a](/b) "\n';
  assert.equal(
    localize(source),
    source.replace("/d", "/ko/d").replace("(/b)", "(/ko/b)"),
  );
});

test("an inline link title with a blank line forms no link", () => {
  assert.equal(
    localize('[a](/b "x\n\ny") and [c](/e)\n'),
    '[a](/b "x\n\ny") and [c](/ko/e)\n',
  );
  assert.equal(
    localize('[a](/b "x\ny") and [c](/e)\n'),
    '[a](/ko/b "x\ny") and [c](/ko/e)\n',
  );
});

test("validation protects a link after a title with a blank line", () => {
  const source = '[x]: /d "unterminated\n\nsee [a](/b) and "\n';
  for (const target of [
    source.replace("/b", "/CHANGED"),
    source.replace("[a](/b)", "a"),
  ])
    assert.throws(
      () => validateTranslation(source, target, true),
      /Translation changed protected links/u,
    );
});
