// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";

import { translationInstructions } from "./instructions.mjs";

test("the instructions name the polite form of each language", () => {
  const project = { sourceLang: "en", context: "A test app." };
  const forms = {
    ko: "합니다",
    ja: "です/ます",
    "zh-Hans": '"您"',
    es: '"usted"',
    fr: '"vous"',
    de: '"Sie"',
    "pt-BR": '"você"',
  };
  for (const [lang, form] of Object.entries(forms)) {
    const instructions = translationInstructions(project, {
      lang,
      label: lang,
    });
    assert.match(
      instructions,
      /polite or formal form of the target language: /,
      lang,
    );
    assert.ok(instructions.includes(form), lang);
    assert.ok(instructions.includes("Context: A test app."), lang);
  }
});

test("Korean instructions include every contracted form of address", () => {
  const instructions = translationInstructions(
    { sourceLang: "en" },
    { lang: "ko", label: "한국어" },
  );

  for (const form of ["합니다", "-습니까", "-시겠습니까", "-세요", "해요"]) {
    assert.ok(instructions.includes(form), form);
  }
});

test("a language without a defined form still gets the general rule", () => {
  const instructions = translationInstructions(
    { sourceLang: "en" },
    { lang: "it", label: "Italiano" },
  );
  assert.match(
    instructions,
    /polite or formal form of the target language\. Labels/,
  );
  assert.doesNotMatch(instructions, /Context:/);
});

test("the instructions keep the number of code spans and links", () => {
  const instructions = translationInstructions(
    { sourceLang: "en" },
    { lang: "ko", label: "한국어" },
  );
  assert.match(
    instructions,
    /Use each code span and each link exactly as many times as the source does\./,
  );
});
