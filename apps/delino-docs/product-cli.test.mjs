// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  for (const product of ["ownsand", "sandrun"]) {
    test(`${lang} ${product} CLI lists organizations without team administration commands`, async () => {
      const page = await readFile(
        new URL(`./docs/${lang}/guide/${product}/cli.md`, import.meta.url),
        "utf8",
      );
      assert.match(page, /`(?:delino ownsand )?org list`/);
      assert.doesNotMatch(
        page,
        /`(?:delino (?:ownsand|sandrun) )?(?:member|org (?:create|delete|transfer))\b/,
      );
    });
  }
}

for (const { lang } of registry.locales) {
  test(`${lang} registers one Delino MCP server and shows both Code Mode tools`, async () => {
    for (const guide of ["gateway/ai-agents", "sandrun/mcp"]) {
      const page = await readFile(
        new URL(`./docs/${lang}/guide/${guide}.md`, import.meta.url),
        "utf8",
      );
      assert.match(page, /delino mcp/);
      assert.doesNotMatch(page, /delino(?:-gateway| sandrun) mcp/);
      const examples = [...page.matchAll(/^```json\n(.*?)\n```/gms)].map(
        ([, code]) => JSON.parse(code),
      );
      const calls = examples.filter((entry) => entry.arguments?.code);
      assert.deepEqual(
        calls.map(({ name }) => name),
        ["search", "execute"],
      );
      if (guide === "sandrun/mcp") {
        const clients = examples.filter((entry) => entry.mcpServers);
        assert.equal(clients.length, 2);
        for (const { mcpServers } of clients) {
          assert.deepEqual(Object.keys(mcpServers), ["delino"]);
          assert.equal(mcpServers.delino.command, "delino");
          assert.deepEqual(mcpServers.delino.args.slice(0, 2), [
            "mcp",
            "--org",
          ]);
        }
        assert.match(
          page,
          /\[mcp_servers\.delino\]\ncommand = "delino"\nargs = \["mcp", "--org"/,
        );
      }
    }
  });
}
