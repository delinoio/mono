// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const { locales } = JSON.parse(
  await readFile(new URL("./i18n/locales.json", import.meta.url), "utf8"),
);

function permissionNames(text) {
  return Array.from(text.matchAll(/`([^`]+)`/gu), ([, name]) => name).sort();
}

for (const { lang } of locales) {
  test(`workspace backup guides list both permissions in ${lang}`, async () => {
    const root = new URL(`./docs/${lang}/guide/gateway/`, import.meta.url);
    const [cli, backup] = await Promise.all([
      readFile(new URL("cli.md", root), "utf8"),
      readFile(new URL("backup-upgrade.md", root), "utf8"),
    ]);
    const cliPermissions = cli.match(
      /^\| `backup\.create`\s*\|([^|]*)\|/mu,
    )?.[1];
    const archiveIntro = backup.match(
      /^## [^\r\n]+ \{#archive\}\r?\n\r?\n([^\r\n]+)/mu,
    )?.[1];
    assert.ok(
      cliPermissions,
      "Missing backup.create permissions in the CLI table",
    );
    assert.ok(archiveIntro, "Missing the workspace archive introduction");
    const expected = ["manage_keys", "view"];
    assert.deepEqual(
      {
        cli: permissionNames(cliPermissions),
        backup: permissionNames(archiveIntro),
      },
      { cli: expected, backup: expected },
    );
  });
}
