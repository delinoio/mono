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

test("BYOA guides document host controls for permanent Codex rules", async () => {
  for (const language of languages) {
    const guide = new URL(`./docs/${language}/guide/byoa/`, import.meta.url);
    const [commands, tauri, go, security] = await Promise.all(
      ["command-reference.md", "tauri.md", "go.md", "security.md"].map((page) =>
        readFile(new URL(page, guide), "utf8"),
      ),
    );
    const flags = commands.match(/^\| `--allow-codex-persistent-rules`/gmu);
    assert.equal(flags?.length, 2, `${language} run and serve flag rows`);
    assert.match(
      tauri,
      /^\| `allow_codex_persistent_rules\(\)`/mu,
      `${language} Tauri policy method`,
    );
    assert.match(
      tauri,
      /`--allow-codex-persistent-rules`/u,
      `${language} Tauri compatibility`,
    );
    assert.match(
      go,
      /^\| `AllowCodexPersistentRules`.*`false`/mu,
      `${language} Go field and default`,
    );
    assert.match(
      security,
      /`allow_codex_persistent_rules\(\)`/u,
      `${language} security boundary for the Rust opt-in`,
    );
  }
});
