// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  test(`${lang} lists the public OwnSand agent service commands`, async () => {
    const page = await readFile(
      new URL(`./docs/${lang}/guide/ownsand/agent.md`, import.meta.url),
      "utf8",
    );
    const commands = Array.from(
      page.matchAll(/^\|\s*`ownsand-agent service ([^`]+)`\s*\|/gm),
      (match) => match[1],
    );
    assert.deepEqual(commands.sort(), ["install", "print"]);
  });

  test(`${lang} documents browser approval and unattended enrollment`, async () => {
    const guide = (name) =>
      readFile(
        new URL(`./docs/${lang}/guide/ownsand/${name}.md`, import.meta.url),
        "utf8",
      );
    const section = (await guide("agent"))
      .split("### enroll\n")[1]
      ?.split("\n### ")[0];
    assert.ok(section);
    for (const flag of ["--browser", "--token-stdin", "--token-file"]) {
      assert.ok(section.includes("`" + flag + "`"), flag);
    }
    for (const name of ["quickstart", "macos-devices", "windows-devices"]) {
      const page = await guide(name);
      const command =
        name === "windows-devices"
          ? ".\\ownsand-agent.exe enroll"
          : "sudo ownsand-agent enroll";
      const paragraphs = page.split(/\n\s*\n/u);
      const index = paragraphs.findIndex((text) => text.includes(command));
      assert.ok(index > 0, name);
      // The approval window must be visible next to the command on every platform.
      assert.match(
        paragraphs[index + (name === "quickstart" ? 1 : -1)],
        /10/u,
        name,
      );
    }
  });
}
