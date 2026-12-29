// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const { locales } = JSON.parse(
  await readFile(new URL("./i18n/locales.json", import.meta.url), "utf8"),
);

function codeSpans(text) {
  return Array.from(text.matchAll(/`([^`]+)`/gu), ([, code]) => code).sort();
}

for (const { lang } of locales) {
  test(`Gateway inference guide documents service tier limits in ${lang}`, async () => {
    const guide = await readFile(
      new URL(`./docs/${lang}/guide/gateway/inference-api.md`, import.meta.url),
      "utf8",
    );
    const section = guide.split(" {#service-tiers}\n\n")[1]?.split("\n## ")[0];
    assert.ok(section, "Missing service tier instructions");

    const [accepted, refused] = section.trim().split("\n\n");
    assert.deepEqual(codeSpans(accepted), [
      "/v1/chat/completions",
      "/v1/messages",
      "/v1/responses",
      "auto",
      "auto",
      "default",
      "flex",
      "null",
      "on_demand",
      "service_tier",
      "standard_only",
    ]);
    assert.match(refused, /HTTP 400/u);
    assert.deepEqual(codeSpans(refused), [
      "fast",
      "invalid_request",
      "priority",
    ]);
  });
}
