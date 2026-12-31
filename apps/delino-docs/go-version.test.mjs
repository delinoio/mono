// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

// The OwnSand guides that build from the sources of this repository.
const guides = [
  "quickstart",
  "larger-linux-image",
  "macos-devices",
  "windows-devices",
];

test("OwnSand guides name the minimum Go version of go.mod", async () => {
  const goMod = await readFile(
    new URL("../../go.mod", import.meta.url),
    "utf8",
  );
  const minimum = goMod.match(/^go (\S+)$/mu)?.[1];
  assert.ok(minimum, "go directive in go.mod");
  for (const { lang } of registry.locales) {
    for (const name of guides) {
      const page = await readFile(
        new URL(`./docs/${lang}/guide/ownsand/${name}.md`, import.meta.url),
        "utf8",
      );
      const versions = Array.from(
        page.matchAll(/\bGo (\d+(?:\.\d+)+)/gu),
        (match) => match[1],
      );
      assert.ok(versions.length > 0, `${lang}/${name} names a Go version`);
      for (const version of versions) {
        assert.equal(version, minimum, `${lang}/${name}`);
      }
    }
  }
});
