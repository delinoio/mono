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

test("BYOA docs show how to opt in to persistent Codex rules on the host", async () => {
  const flag = "`--allow-codex-persistent-rules`";
  const denyFlag = "`--deny-codex-persistent-rules`";
  for (const language of languages) {
    const guide = new URL(`./docs/${language}/guide/byoa/`, import.meta.url);
    const commands = await readFile(
      new URL("command-reference.md", guide),
      "utf8",
    );
    for (const command of ["run", "serve"]) {
      const section = commands
        .split(`## byoa ${command}\n`)[1]
        ?.split("\n## ")[0];
      const flagRow = section
        ?.split("\n")
        .find((line) => line.startsWith(`| ${flag}`));
      assert.ok(flagRow, `${language} byoa ${command} flag`);
      if (command === "serve") {
        assert.ok(
          section?.split("\n").some((line) => line.startsWith(`| ${denyFlag}`)),
          `${language} byoa serve compatibility flag`,
        );
      }
    }
    const protocol = await readFile(new URL("protocol.md", guide), "utf8");
    assert.ok(
      protocol.includes(flag) && protocol.includes(denyFlag),
      `${language} protocol host policy`,
    );
    const tauri = await readFile(new URL("tauri.md", guide), "utf8");
    assert.ok(
      tauri.includes("`allow_codex_persistent_rules()`") &&
        tauri.includes(flag) &&
        tauri.includes(denyFlag),
      `${language} Tauri policy and command flag`,
    );
  }
});
