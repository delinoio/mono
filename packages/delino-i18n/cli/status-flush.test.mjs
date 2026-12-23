// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtemp, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { fingerprint, writeJson } from "./catalog.mjs";

// Holds every stdout write back for a while, as a full pipe does. A forced exit
// drops the held write, and normal completion delivers it.
const delayedStdout = `
  const write = process.stdout.write.bind(process.stdout);
  process.stdout.write = (...args) => {
    setTimeout(() => write(...args), 50);
    return false;
  };
  globalThis.fetch = () => {
    throw new Error("Provider unavailable");
  };
`;

test("translate delivers the no-work status through a delayed stdout sink", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "delino-localization-flush-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const home = join(root, "home");
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
  });
  await writeJson(join(root, "i18n/messages/en.json"), { greeting: "Hello" });
  await writeJson(join(root, "i18n/messages/ko.json"), {
    greeting: "Translated",
  });
  await writeJson(join(root, "i18n/state.json"), {
    ko: { "messages/greeting": fingerprint("Hello") },
  });

  for (const language of [undefined, "ko"]) {
    const result = spawnSync(
      process.execPath,
      [
        "--import",
        `data:text/javascript,${encodeURIComponent(delayedStdout)}`,
        fileURLToPath(new URL("./cli.mjs", import.meta.url)),
        "translate",
        ...(language ? [language] : []),
      ],
      { cwd: root, encoding: "utf8", env: { HOME: home, USERPROFILE: home } },
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stderr, "");
    assert.ok(result.stdout.endsWith("\n"), "the status line is complete");
    assert.deepEqual(result.stdout.slice(0, -1).split("\n").map(JSON.parse), [
      {
        event: "translations_up_to_date",
        result: "passed",
        ...(language ? { language } : {}),
        units: 0,
      },
    ]);
  }
  // No registration or token store was created, so authentication never ran.
  await assert.rejects(stat(home), { code: "ENOENT" });
});
