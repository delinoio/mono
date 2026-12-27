// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import yaml from "js-yaml";
import { localizeLinks } from "./catalog.mjs";
import { validateDocumentLinks } from "./markdown-translation.mjs";

const page = (frontmatter) => `---\n${frontmatter}\n---\nBody\n`;
const localize = (frontmatter, preserved) =>
  localizeLinks(page(frontmatter), "ko", "en", preserved);

// Every frontmatter below is valid YAML, so a document that parses is what the
// renderer reads.
const valid = (frontmatter) => {
  yaml.load(frontmatter);
  return frontmatter;
};

const PROPERTIES = [
  "",
  "&key ",
  "!!str ",
  "&key !!str ",
  "!!str &key ",
  "!<tag:yaml.org,2002:str> ",
];

test("a quoted flow key keeps its identity after node properties", () => {
  for (const property of PROPERTIES)
    for (const quote of ['"', "'"]) {
      const frontmatter = valid(
        `hero: {${property}${quote}link${quote}:/guide}`,
      );
      assert.equal(
        localize(frontmatter),
        page(frontmatter.replace("/guide", "/ko/guide")),
        frontmatter,
      );
    }
  // After a comma, a line break and a comment as well.
  for (const frontmatter of [
    valid('hero: {text: a, &key "link":/guide}'),
    valid('hero: {text: a,\n  !!str "link":/guide}'),
    valid('hero: [{&a !!str "link":/guide}]'),
  ])
    assert.equal(
      localize(frontmatter),
      page(frontmatter.replace("/guide", "/ko/guide")),
      frontmatter,
    );
});

test("a quoted key with properties that is not a link stays unchanged", () => {
  for (const frontmatter of [
    valid('hero: {&key "other":/guide}'),
    valid('hero: {!!str "other":/guide}'),
    // A quoted key outside an entry start is text of a value.
    valid('hero: {a: b, c: "link":/guide}'.replace('"link":/guide', "x")),
  ])
    assert.equal(localize(frontmatter), page(frontmatter), frontmatter);
  // Plain scalar text that holds a quoted key without a space stays text.
  const text = valid('description: x &a "link":/guide');
  assert.equal(localize(text), page(text));
});

test("brackets inside a decorated quoted flow string open no collection", () => {
  for (const property of PROPERTIES)
    for (const value of ['"a[b"', "'a[b'", '"a]b"', '"a{b"', "'a}b'"]) {
      const frontmatter = valid(
        `tags: [${property}${value} ]\ndescription: |\n  link: /inner\nhero:\n  link: /guide`,
      );
      assert.equal(
        localize(frontmatter),
        page(
          frontmatter
            .replace("  link: /inner", "  link: \u0000")
            .replace("link: /guide", "link: /ko/guide"),
        ).replace("link: \u0000", "link: /inner"),
        frontmatter,
      );
    }
  // A genuine sibling link in the same collection is the only one that moves.
  const sibling = valid(
    'tags: [!!str "a[b", {link: /guide}]\ndescription: |\n  link: /inner',
  );
  assert.equal(
    localize(sibling),
    page(sibling.replace("{link: /guide}", "{link: /ko/guide}")),
  );
  // A comment between the property and the string.
  const comment = valid('tags: [!!str # note\n  "a[b" ]\nd: |\n  link: /inner');
  assert.equal(localize(comment), page(comment));
});

test("route-like text in a decorated flow string is not a link entry", () => {
  for (const property of PROPERTIES)
    for (const quote of ['"', "'"]) {
      const description = `${quote}text, link: /not-a-route text${quote}`;
      const frontmatter = valid(
        `flow: {description: ${property}${description}, link: /guide}`,
      );
      assert.equal(
        localize(frontmatter),
        page(frontmatter.replace(", link: /guide}", ", link: /ko/guide}")),
        frontmatter,
      );
    }
  const sequence = valid("flow: [&desc 'a, link: /x', {link: /guide}]");
  assert.equal(
    localize(sequence),
    page(sequence.replace("{link: /guide}", "{link: /ko/guide}")),
  );
  // The route check reads the same entries.
  const checked = page(
    "flow: {description: !!str 'text, link: /not-a-route', link: /guide}",
  );
  validateDocumentLinks(checked, new Set(["/guide"]), "index.md");
  assert.throws(
    () => validateDocumentLinks(checked, new Set(), "index.md"),
    /Unknown document route in index\.md: \/guide$/u,
  );
});

test("a flow collection after a compact mapping in an explicit value is read", () => {
  const preserved = new Set(["/guide"]);
  for (const frontmatter of [
    valid("? hero\n: actions: [{link: /guide}]"),
    valid("? hero\n: actions: {link: /guide}"),
    valid("? hero\n: {link: /guide}"),
    valid("- ? hero\n  : actions: [{link: /guide}]"),
  ]) {
    assert.equal(
      localize(frontmatter, preserved),
      page(frontmatter),
      frontmatter,
    );
    assert.equal(
      localize(frontmatter),
      page(frontmatter.replace("/guide", "/ko/guide")),
      frontmatter,
    );
  }
  // An ordinary mapping behaves the same way.
  const ordinary = valid("hero:\n  actions: [{link: /guide}]");
  assert.equal(localize(ordinary, preserved), page(ordinary));
  assert.equal(
    localize(ordinary),
    page(ordinary.replace("/guide", "/ko/guide")),
  );
  // Another route is localized while the preserved one stays.
  const mixed = valid("? hero\n: actions: [{link: /guide}, {link: /other}]");
  assert.equal(
    localize(mixed, preserved),
    page(mixed.replace("/other", "/ko/other")),
  );
  // A block scalar after the compact mapping stays prose.
  const scalar = valid(
    "? hero\n: actions: [a]\ndescription: |\n  link: /inner",
  );
  assert.equal(localize(scalar), page(scalar));
});
