// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { describe, it } from "node:test";

import { glossary, glossaryViolations } from "./glossary.mjs";

const languages = ["ko", "ja", "zh-Hans", "es", "fr", "de", "pt-BR"];
const words = (source, translation, lang) =>
  glossaryViolations(source, translation, lang).map(({ word }) => word);

describe("glossary", () => {
  it("has one word for every language in every entry", () => {
    assert.equal(new Set(glossary.map(({ id }) => id)).size, glossary.length);
    for (const entry of glossary) {
      assert.deepEqual(Object.keys(entry.terms), languages, entry.id);
      assert.doesNotThrow(() => new RegExp(entry.match, "iu"), entry.id);
    }
  });

  it("reports an avoided word only when the English text has the term", () => {
    assert.deepEqual(words("Delete the sandbox.", "删除沙盒。", "zh-Hans"), [
      "沙盒",
    ]);
    assert.deepEqual(words("Delete the file.", "删除沙盒。", "zh-Hans"), []);
  });

  it("ignores code, placeholders, identifiers and product names", () => {
    const source = "Start the gateway and open the sandbox snapshot.";
    for (const translation of [
      "```sh\ngateway start\n```",
      "~~~sh\ngateway start\n~~~~",
      "> ```sh\n> gateway start\n> ```",
      "- Ejecute:\n\n  ````sh\n  gateway start\n  `````",
      "Ejecute:\n\n    gateway start",
      "Ejecute `gateway start`.",
      "Abra [la guía](/es/guide/gateway).",
      "Instantánea {snapshot} en delino-gateway.",
      "Abra Delino Gateway y la Gateway.",
    ])
      assert.deepEqual(words(source, translation, "es"), [], translation);
    assert.deepEqual(words(source, "Inicie el gateway.", "es"), ["gateway"]);
  });

  it("ignores a link destination on the next line", () => {
    const source = "Open the [guide](\n/guide/snapshot).";
    const reference = "Open the [guide][g].\n\n[g]:\n/guide/snapshot";
    for (const [english, translation] of [
      [`A snapshot. ${source}`, "Abra la [guía](\n/es/guide/snapshot)."],
      [
        `A snapshot. ${reference}`,
        "Abra la [guía][g].\n\n[g]:\n/es/guide/snapshot",
      ],
    ])
      assert.deepEqual(words(english, translation, "es"), [], translation);
    assert.deepEqual(
      words("A snapshot.", "Un [snapshot](\n/es/guide/snapshot).", "es"),
      ["snapshot"],
    );
  });

  it("checks the prose between two code blocks", () => {
    const translation = "```sh\na\n````\n\nInicie el gateway.\n\n```sh\nb\n```";
    assert.deepEqual(words("Start the gateway.", translation, "es"), [
      "gateway",
    ]);
  });

  it("allows a listed compound", () => {
    const source = "Use a computer.";
    assert.deepEqual(words(source, "使用笔记本电脑。", "zh-Hans"), []);
    assert.deepEqual(words(source, "使用电脑。", "zh-Hans"), ["电脑"]);
  });
});
