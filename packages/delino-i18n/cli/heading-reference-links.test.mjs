// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { validateTranslation } from "./catalog.mjs";
import { scanMarkdown } from "./markdown-code.mjs";

const definition = "\n\n[guide]: /guide\n";
const accepts = (source, target) =>
  validateTranslation(source + definition, target + definition, true);
const rejects = (source, target) =>
  assert.throws(
    () => accepts(source, target),
    /protected heading IDs/u,
    `${source} -> ${target}`,
  );

test("an ID cannot move into a resolved reference label", () => {
  const source = "## [Install][guide] {#install}";
  accepts(source, "## [Installer][guide] {#install}");
  for (const target of [
    "## [Installer {#install}][guide]",
    "## [Installer {#install}][GUIDE]",
    "## [**Installer** {#install}][guide]",
  ])
    rejects(source, target);
  // Image labels, Setext headings and quoted headings resolve in the same way.
  rejects("## ![Logo][guide] {#install}", "## ![Logo {#install}][guide]");
  rejects(
    "[Install][guide] {#install}\n---",
    "[Installer {#install}][guide]\n---",
  );
  rejects(
    "> ## [Install][guide] {#install}",
    "> ## [Installer {#install}][guide]",
  );
});

test("a literal marker in a resolved label is not a protected ID", () => {
  accepts("## [Set {#a}][guide]", "## [Définir {#b}][guide]");
  accepts("## [Set {#a}][guide]", "## [Définir][guide]");
  // Both labels are defined, so a translation can change the marker.
  const definitions = "\n\n[Set {#a}]: /a\n[Set {#b}]: /a\n";
  for (const [source, target] of [
    ["> ## [Set {#a}]", "> ## [Set {#b}]"],
    ["> ## [Set {#a}][]", "> ## [Set {#b}][]"],
    ["[Set {#a}]\n---", "[Set {#b}]\n---"],
  ])
    validateTranslation(source + definitions, target + definitions, true);
});

test("an unresolved reference keeps the direct text ID rules", () => {
  const source = "## [Install][nope] {#install}";
  accepts(source, "## [Installer {#install}][nope]");
  rejects("## [Install][nope {#a}]", "## [Install][nope {#b}]");
  rejects("## [Set {#a}]", "## [Set {#b}]");
  // The second label has no definition, so the first one forms no link.
  rejects("## [Set {#a}][missing]", "## [Set {#b}][missing]");
});

test("a column 0 heading does not resolve a label that holds its ID", () => {
  // Rspress writes `\\{#` into the heading line, so the label no longer matches
  // the definition and `{#a}` is the explicit ID.
  const definitions = "\n\n[Set {#a}]: /a\n[Set {#b}]: /a\n";
  for (const [source, target] of [
    ["## [Set {#a}]", "## [Set {#b}]"],
    ["## [Set {#a}][]", "## [Set {#b}][]"],
  ])
    assert.throws(
      () =>
        validateTranslation(source + definitions, target + definitions, true),
      /protected heading IDs/u,
    );
  // Only a definition that writes the escape matches.
  const ids = (label) =>
    scanMarkdown("## [Set {#a}][]\n", 0, () => (written) => written === label)
      .headings[0].ids;
  assert.deepEqual(ids("Set {#a}"), ["{#a}"]);
  assert.deepEqual(ids("Set \\{#a}"), []);
});

test("a link inside a reference label keeps the outer brackets literal", () => {
  const source = "## [see [inner](/x) {#a}][guide]";
  rejects(source, "## [see [inner](/x) {#b}][guide]");
});
