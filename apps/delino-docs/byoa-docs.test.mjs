// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const languages = ["en", "ko", "ja", "zh-Hans", "es", "fr", "de", "pt-BR"];

test("BYOA docs show the current protocol version and execute directory warning", async () => {
  for (const language of languages) {
    const protocol = await readFile(
      new URL(`./docs/${language}/guide/byoa/protocol.md`, import.meta.url),
      "utf8",
    );
    assert.match(protocol, /`1\.1`/u, `${language} protocol version`);
  }

  const runs = await readFile(
    new URL("./docs/en/guide/byoa/runs.md", import.meta.url),
    "utf8",
  );
  assert.match(runs, /reported working directory/u);
  assert.match(runs, /outside the run directory/u);
  assert.match(runs, /direction-changing characters/u);
});
