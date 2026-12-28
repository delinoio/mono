// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks } from "./catalog.mjs";
import { validateDocumentLinks } from "./markdown-translation.mjs";

const front = (lines, eol = "\n") => ["---", ...lines, "---", ""].join(eol);

const separateValues = (link, tick) => [
  "pageType: home",
  "hero:",
  "  actions:",
  `    - text: 'Read ${tick}Guide'`,
  `      link: ${link}`,
  `      details: '${tick}Documentation'`,
];

test("backticks in separate frontmatter values do not hide a link", () => {
  const shapes = {
    block: (link) => separateValues(link, "`"),
    control: (link) => separateValues(link, ""),
    flow: (link) => [
      `actions: [{ text: 'Read \`Guide', link: ${link}, details: '\`Docs' }]`,
    ],
    "plain values": (link) => [
      "text: Read `Guide",
      `link: ${link}`,
      "details: Docs` here",
    ],
    "double-quoted values": (link) => [
      'text: "Read `Guide"',
      `link: "${link}"`,
      'details: "`Documentation"',
    ],
    "comments around values": (link) => [
      "# Opens ` here",
      "text: Guide",
      `link: ${link}`,
      "# and closes ` here",
    ],
    "quote that the mask would remove": (link) => [
      "text: Press ` once",
      "details: '` twice '",
      `link: ${link}`,
    ],
  };
  for (const [name, shape] of Object.entries(shapes))
    for (const eol of ["\n", "\r\n"])
      assert.equal(
        localizeLinks(front(shape("/guide"), eol), "ko", "en"),
        front(shape("/ko/guide"), eol),
        `${name} ${JSON.stringify(eol)}`,
      );
});

test("a code span inside one frontmatter value keeps its quote from the link scan", () => {
  const source = (link) =>
    front(["text: Press ` ' ` to quote", `link: ${link}`]);
  assert.equal(
    localizeLinks(source("/guide"), "ko", "en"),
    source("/ko/guide"),
  );
});

test("kept routes and body code stay unchanged next to separate backticks", () => {
  // `loadProject` preserves explicit locale routes and English-only routes.
  const preserved = new Set(["/only-english", "/ko/guide"]);
  for (const link of ["/only-english", "/ko/guide", "https://example.test/a"]) {
    const source = front(separateValues(link, "`"));
    assert.equal(localizeLinks(source, "ko", "en", preserved), source, link);
  }
  const body = "Use `[code](/guide)` and `\n[code](/guide)`.\n";
  const source = `${front(separateValues("/guide", "`"))}${body}`;
  assert.equal(
    localizeLinks(source, "ko", "en", preserved),
    `${front(separateValues("/ko/guide", "`"))}${body}`,
  );
});

// Each row is a written `link` value with a code span and the route it names.
const codeSpanValues = [
  ["/a/`b`", "/a/`b`"],
  ["/a/`b c`", "/a/`b c`"],
  ['"/a/`b`"', "/a/`b`"],
  ["'/a/`b`'", "/a/`b`"],
  ['"/a/`\\"`"', '/a/`"`'],
];

const codeSpanDocuments = (written) => [
  front([`link: ${written}`]),
  front([`link: ${written}`], "\r\n"),
  front(["link:", `  ${written}`]),
  front([`actions: [{ link: ${written} }]`]),
];

test("a code span inside a link value keeps its written spelling", () => {
  for (const [written] of codeSpanValues) {
    const localized = written.replace("/a/", "/ko/a/");
    const expected = codeSpanDocuments(localized);
    for (const [index, source] of codeSpanDocuments(written).entries())
      assert.equal(localizeLinks(source, "ko", "en"), expected[index], source);
  }
});

test("the route check reads a code span inside a link value", () => {
  for (const [written, route] of codeSpanValues)
    for (const source of codeSpanDocuments(written)) {
      validateDocumentLinks(source, new Set([route]), "p.md");
      assert.throws(
        () => validateDocumentLinks(source, new Set(["/a"]), "p.md"),
        {
          message: `Unknown document route in p.md: ${written.replace(/^["']|["']$/gu, "")}`,
        },
        source,
      );
    }
});

test("a kept route with a code span stays unchanged", () => {
  const preserved = new Set(["/a/`b`"]);
  for (const source of codeSpanDocuments("/a/`b`"))
    assert.equal(localizeLinks(source, "ko", "en", preserved), source);
});

test("a link key inside a code span is not a field", () => {
  const source = front(["details: Write `link: /a/b` here"]);
  assert.equal(localizeLinks(source, "ko", "en"), source);
  validateDocumentLinks(source, new Set(), "p.md");
});
