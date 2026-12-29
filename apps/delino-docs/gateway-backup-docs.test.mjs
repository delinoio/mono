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

function cliPermissions(markdown, action) {
  const row = markdown
    .split("\n")
    .find((line) => line.startsWith(`| \`${action}\``));
  return permissionNames(row?.split("|")[2] ?? "");
}

function sectionIntroduction(markdown, anchor) {
  return (
    markdown
      .split(`{#${anchor}}`)[1]
      ?.trimStart()
      .split(/\r?\n\r?\n/u)[0] ?? ""
  );
}

for (const { lang } of locales) {
  test(`workspace backup guides distinguish creation and restore permissions in ${lang}`, async () => {
    const root = new URL(`./docs/${lang}/guide/gateway/`, import.meta.url);
    const [cli, backup, access] = await Promise.all([
      readFile(new URL("cli.md", root), "utf8"),
      readFile(new URL("backup-upgrade.md", root), "utf8"),
      readFile(new URL("access.md", root), "utf8"),
    ]);
    const accessPermissions = access.match(
      /^[^\r\n]*`backup\.create`[^\r\n]*/mu,
    )?.[0];
    assert.ok(
      accessPermissions,
      "Missing the access guide's backup permission note",
    );
    const [, accessCreate, accessRestore] = accessPermissions.split(
      /`backup\.(?:create|restore)`/u,
    );
    const create = ["manage_keys", "view"];
    const restore = ["manage", "manage_keys"];

    assert.deepEqual(
      {
        cli: cliPermissions(cli, "backup.create"),
        backup: permissionNames(sectionIntroduction(backup, "archive")),
        access: permissionNames(accessCreate ?? ""),
      },
      { cli: create, backup: create, access: create },
    );
    assert.deepEqual(
      {
        cli: cliPermissions(cli, "backup.restore"),
        backup: permissionNames(sectionIntroduction(backup, "restore")),
        access: permissionNames(accessRestore ?? ""),
      },
      { cli: restore, backup: restore, access: restore },
    );
  });

  test(`workspace backup guide describes token migration in ${lang}`, async () => {
    const backup = await readFile(
      new URL(
        `./docs/${lang}/guide/gateway/backup-upgrade.md`,
        import.meta.url,
      ),
      "utf8",
    );
    const migration = backup
      .split(/\r?\n\r?\n/u)
      .find((paragraph) => paragraph.includes("`DELINO_GATEWAY_TOKEN`"));
    assert.ok(migration, "Missing the backup token migration instructions");
    assert.deepEqual(
      [...new Set(permissionNames(migration))],
      ["DELINO_GATEWAY_TOKEN", "manage_keys", "service.create", "view"],
    );
  });
}
