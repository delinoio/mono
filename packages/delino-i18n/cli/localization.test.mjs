// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import fs, {
  chmod,
  mkdir,
  mkdtemp,
  readFile,
  readdir,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import yaml from "js-yaml";
import {
  generateKeyPair,
  SignJWT,
  exportJWK,
  createLocalJWKSet,
  jwtVerify,
} from "jose";
import {
  authorizationUrl,
  callbackListener,
  ChatGPT,
  completedText,
  validateCallback,
  verifyIdentity,
} from "./chatgpt.mjs";
import {
  fingerprint,
  generate,
  inspect,
  loadProject,
  localizeLinks,
  parseConcurrency,
  validateTranslation,
  writeJson,
} from "./catalog.mjs";
import { scanMarkdown } from "./markdown-code.mjs";

async function temporary(t) {
  const directory = await mkdtemp(join(tmpdir(), "delino-localization-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  return directory;
}

async function project(t) {
  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
  });
  await writeJson(join(root, "i18n/messages/en.json"), {
    greeting: "Hello {name}",
  });
  await writeJson(join(root, "i18n/messages/ko.json"), {
    greeting: "Translated {name}",
  });
  await writeJson(join(root, "i18n/state.json"), {
    ko: { "messages/greeting": fingerprint("Hello {name}") },
  });
  return loadProject(root);
}

test("unchanged translations make no inference requests; changed sources are incremental", async (t) => {
  let data = await project(t);
  assert.deepEqual((await inspect(data)).issues, []);
  let calls = 0;
  const translate = async (_locale, input) => {
    calls++;
    return Object.fromEntries(
      Object.entries(input).map(([key, value]) => [key, `Translated ${value}`]),
    );
  };
  assert.equal(await generate(data, translate), 0);
  await writeJson(join(data.root, "i18n/messages/en.json"), {
    greeting: "Hello {name}",
    added: "New source",
  });
  data = await loadProject(data.root);
  assert.equal((await inspect(data)).pending.length, 1);
  assert.equal(await generate(data, translate), 1);
  assert.equal(calls, 1);
  const output = JSON.parse(
    await readFile(join(data.root, "i18n/messages/ko.json"), "utf8"),
  );
  assert.equal(output.greeting, "Translated {name}");
  assert.equal(output.added, "Translated New source");
  assert.deepEqual((await inspect(await loadProject(data.root))).issues, []);
});

test("failed catalog and state replacements leave readable JSON and can resume", async (t) => {
  const { root } = await project(t);
  const catalog = join(root, "i18n/messages/ko.json");
  const state = join(root, "i18n/state.json");
  await writeJson(catalog, { greeting: "Hand edited {name}" });
  await writeJson(join(root, "i18n/messages/en.json"), {
    greeting: "Hello {name}",
    added: "New source",
  });
  if (process.platform !== "win32") {
    await chmod(catalog, 0o640);
    await chmod(state, 0o660);
  }
  const originalCatalog = await readFile(catalog, "utf8");
  const originalState = await readFile(state, "utf8");
  const rename = fs.rename;
  const translate = async (_locale, input) => {
    assert.deepEqual(input, { "messages/added": "New source" });
    return { "messages/added": "Translated new source" };
  };

  for (const destination of [catalog, state]) {
    const injected = t.mock.method(fs, "rename", async (from, to) => {
      if (to === destination) throw new Error("Injected rename failure");
      await rename(from, to);
    });
    syncBuiltinESMExports();
    try {
      await assert.rejects(
        generate(await loadProject(root), translate),
        /Injected rename failure/u,
      );
    } finally {
      injected.mock.restore();
      syncBuiltinESMExports();
    }
    assert.equal(await readFile(state, "utf8"), originalState);
    if (destination === catalog) {
      assert.equal(await readFile(catalog, "utf8"), originalCatalog);
    } else {
      assert.deepEqual(JSON.parse(await readFile(catalog, "utf8")), {
        greeting: "Hand edited {name}",
        added: "Translated new source",
      });
    }
    assert.deepEqual((await readdir(join(root, "i18n/messages"))).sort(), [
      "en.json",
      "ko.json",
    ]);
    assert.deepEqual((await readdir(join(root, "i18n"))).sort(), [
      "locales.json",
      "messages",
      "state.json",
    ]);
  }

  assert.equal(await generate(await loadProject(root), translate), 1);
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  assert.deepEqual(JSON.parse(await readFile(catalog, "utf8")), {
    greeting: "Hand edited {name}",
    added: "Translated new source",
  });
  if (process.platform !== "win32") {
    assert.equal((await stat(catalog)).mode & 0o777, 0o640);
    assert.equal((await stat(state)).mode & 0o777, 0o660);
  }
});

test("translate reports zero work for current targets without provider access", async (t) => {
  const { root } = await project(t);
  const home = await temporary(t);
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const translate = (...args) =>
    spawnSync(
      process.execPath,
      [
        "--import",
        'data:text/javascript,globalThis.fetch=()=>{throw new Error("Provider unavailable")}',
        cli,
        "translate",
        ...args,
      ],
      { cwd: root, encoding: "utf8", env: { HOME: home, USERPROFILE: home } },
    );

  const expectCurrent = (language) => {
    const result = translate(...(language ? [language] : []));
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stderr, "");
    assert.deepEqual(result.stdout.trimEnd().split("\n").map(JSON.parse), [
      {
        event: "translations_up_to_date",
        result: "passed",
        ...(language ? { language } : {}),
        units: 0,
      },
    ]);
  };

  expectCurrent();
  const registryPath = join(root, "i18n/locales.json");
  const registry = JSON.parse(await readFile(registryPath, "utf8"));
  registry.locales.push({ lang: "fr", label: "French" });
  await writeJson(registryPath, registry);
  assert.deepEqual(
    (await inspect(await loadProject(root))).pending.map(
      ({ locale }) => locale.lang,
    ),
    ["fr"],
  );
  expectCurrent("ko");
  await assert.rejects(stat(join(home, ".config")), { code: "ENOENT" });

  const invalid = translate("en");
  assert.equal(invalid.status, 1);
  assert.equal(invalid.stdout, "");
  assert.deepEqual(JSON.parse(invalid.stderr), {
    event: "localization_failed",
    message: "Unknown target language.",
  });

  // A stray message under an unselected locale does not block a targeted run;
  // `check` and the all-locale run still report it.
  await writeJson(join(root, "i18n/messages/fr.json"), { obsolete: "Old" });
  expectCurrent("ko");
  const obsolete = translate();
  assert.equal(obsolete.status, 1);
  assert.equal(obsolete.stdout, "");
  const failure = JSON.parse(obsolete.stderr);
  assert.equal(failure.event, "localization_failed");
  assert.match(failure.message, /fr: obsolete translation messages\/obsolete/u);
  assert.match(
    (await inspect(await loadProject(root))).obsolete.join("\n"),
    /fr: obsolete translation messages\/obsolete/u,
  );

  // State of an unregistered locale is registry-wide and still blocks a targeted run.
  await rm(join(root, "i18n/messages/fr.json"));
  const statePath = join(root, "i18n/state.json");
  const state = JSON.parse(await readFile(statePath, "utf8"));
  state.de = { greeting: "stale" };
  await writeJson(statePath, state);
  const unregistered = translate("ko");
  assert.equal(unregistered.status, 1);
  assert.match(
    JSON.parse(unregistered.stderr).message,
    /de: obsolete translation state in i18n\/state\.json/u,
  );
});

test("targeted translate ignores a malformed catalog of another locale", async (t) => {
  const { root } = await project(t);
  const home = await temporary(t);
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const translate = (...args) =>
    spawnSync(
      process.execPath,
      [
        "--import",
        'data:text/javascript,globalThis.fetch=()=>{throw new Error("Provider unavailable")}',
        cli,
        "translate",
        ...args,
      ],
      { cwd: root, encoding: "utf8", env: { HOME: home, USERPROFILE: home } },
    );
  const registryPath = join(root, "i18n/locales.json");
  const registry = JSON.parse(await readFile(registryPath, "utf8"));
  registry.locales.push({ lang: "fr", label: "French" });
  await writeJson(registryPath, registry);
  const french = join(root, "i18n/messages/fr.json");

  for (const content of ["null", "{", "[]"]) {
    await writeFile(french, content);
    // The selected locale is current: no read of fr and no provider call.
    const targeted = translate("ko");
    assert.equal(targeted.status, 0, `${content}: ${targeted.stderr}`);
    assert.deepEqual(JSON.parse(targeted.stdout.trim()), {
      event: "translations_up_to_date",
      result: "passed",
      language: "ko",
      units: 0,
    });
    // The all-locale run and the check still read every catalog.
    assert.equal(translate().status, 1, content);
    assert.equal(
      await inspect(await loadProject(root)).then(
        () => 0,
        () => 1,
      ),
      1,
      content,
    );
  }

  // Targeted generation translates the selected locale beside a malformed catalog.
  await writeFile(french, "{");
  await writeJson(join(root, "i18n/messages/en.json"), {
    greeting: "Hello {name}",
    added: "New source",
  });
  const requested = [];
  assert.equal(
    await generate(
      await loadProject(root),
      async (locale, input) => {
        requested.push(locale.lang);
        return Object.fromEntries(
          Object.entries(input).map(([key, value]) => [key, `T ${value}`]),
        );
      },
      "ko",
    ),
    1,
  );
  assert.deepEqual(requested, ["ko"]);
  await assert.rejects(
    generate(await loadProject(root), async () => ({})),
    {
      name: "SyntaxError",
    },
  );

  // A malformed catalog of the selected locale still fails.
  await writeFile(french, "{");
  await writeFile(join(root, "i18n/messages/ko.json"), "[]");
  const selected = translate("ko");
  assert.equal(selected.status, 1);
  assert.equal(JSON.parse(selected.stderr).event, "localization_failed");
});

test("translate rejects an empty target language before any work", async (t) => {
  const { root } = await project(t);
  const home = await temporary(t);
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const translate = (...args) =>
    spawnSync(
      process.execPath,
      [
        "--import",
        'data:text/javascript,globalThis.fetch=()=>{throw new Error("Provider unavailable")}',
        cli,
        "translate",
        ...args,
      ],
      { cwd: root, encoding: "utf8", env: { HOME: home, USERPROFILE: home } },
    );
  const expectUnknown = () => {
    const result = translate("");
    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.deepEqual(JSON.parse(result.stderr), {
      event: "localization_failed",
      message: "Unknown target language.",
    });
  };

  // Current catalogs: an empty target must not report "up to date".
  expectUnknown();
  const registryPath = join(root, "i18n/locales.json");
  const registry = JSON.parse(await readFile(registryPath, "utf8"));
  registry.locales.push({ lang: "fr", label: "French" });
  await writeJson(registryPath, registry);
  // Pending catalogs: an empty target must not select every locale.
  expectUnknown();
  await assert.rejects(stat(join(home, ".config")), { code: "ENOENT" });

  const before = await readFile(join(root, "i18n/state.json"), "utf8");
  for (const lang of ["", null])
    await assert.rejects(
      generate(
        await loadProject(root),
        () => assert.fail("must not call inference"),
        lang,
      ),
      { message: "Unknown target language." },
    );
  assert.equal(await readFile(join(root, "i18n/state.json"), "utf8"), before);
  await assert.rejects(stat(join(root, "i18n/messages/fr.json")), {
    code: "ENOENT",
  });
});

test("argument-free commands reject stray arguments before credentials or network", async (t) => {
  const { root } = await project(t);
  const home = await temporary(t);
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const run = (...args) =>
    spawnSync(
      process.execPath,
      [
        "--import",
        'data:text/javascript,globalThis.fetch=()=>{throw new Error("Provider unavailable")}',
        cli,
        ...args,
      ],
      {
        cwd: root,
        encoding: "utf8",
        env: {
          HOME: home,
          USERPROFILE: home,
          XDG_CONFIG_HOME: join(home, "xdg"),
        },
      },
    );

  for (const command of ["check", "logout", "models", "profiles"]) {
    const result = run(command, "extra");
    assert.equal(result.status, 1, command);
    assert.equal(result.stdout, "", command);
    assert.deepEqual(JSON.parse(result.stderr), {
      event: "localization_failed",
      message: `Unexpected argument for ${command}.`,
    });
  }
  await assert.rejects(stat(join(home, ".config")), { code: "ENOENT" });
  await assert.rejects(stat(join(home, "xdg")), { code: "ENOENT" });

  // Controls: commands that take arguments still reach their own validation.
  const translate = run("translate", "en");
  assert.equal(translate.status, 1);
  assert.equal(
    JSON.parse(translate.stderr).message,
    "Unknown target language.",
  );
  const check = run("check");
  assert.equal(check.status, 0, check.stderr);
  const login = run("login", "missing-profile");
  assert.equal(login.status, 1);
  assert.equal(JSON.parse(login.stderr).message, "Unknown ChatGPT profile.");
});

test("offline check detects catalog whitespace changes and generation saves exact hashes", async (t) => {
  const { root } = await project(t);
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const original = "Hello {name}";
  const statePath = join(root, "i18n/state.json");
  assert.equal(check().status, 0);

  for (const greeting of [
    `\u00a0${original}`,
    original,
    `${original}\u00a0`,
    original,
    `${original}\r\nSecond line`,
    `${original}\nSecond line`,
  ]) {
    await writeJson(join(root, "i18n/messages/en.json"), { greeting });
    const stale = check();
    assert.equal(stale.status, 1, stale.stderr);
    assert.match(stale.stderr, /ko: messages\/greeting: source changed/u);
    assert.equal(
      await generate(await loadProject(root), async (_locale, input) => {
        assert.deepEqual(input, { "messages/greeting": greeting });
        return input;
      }),
      1,
    );
    const state = JSON.parse(await readFile(statePath, "utf8"));
    assert.equal(
      state.ko["messages/greeting"],
      createHash("sha256").update(greeting).digest("hex"),
    );
    const current = check();
    assert.equal(current.status, 0, current.stderr);
  }
});

test("offline check queues Markdown when the first content line becomes indented code", async (t) => {
  const { root, state } = await project(t);
  const sourcePath = join(root, "docs/en/index.md");
  const targetPath = join(root, "docs/ko/index.md");
  await mkdir(join(root, "docs/en"), { recursive: true });
  await mkdir(join(root, "docs/ko"), { recursive: true });
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });

  const paragraph = "Plain source paragraph.\n";
  const id = "docs/index.md";
  state.ko[id] = fingerprint(paragraph);
  await writeJson(join(root, "i18n/state.json"), state);
  await writeFile(targetPath, "번역된 문단입니다.\n");

  for (const source of [paragraph, " \t\r\nPlain source paragraph.\r\n"]) {
    await writeFile(sourcePath, source);
    const current = check();
    assert.equal(current.status, 0, current.stderr);
    assert.deepEqual((await inspect(await loadProject(root))).pending, []);
  }

  for (const source of [`    ${paragraph}`, `\n\t${paragraph}`]) {
    await writeFile(sourcePath, source);
    await writeFile(targetPath, source);
    const stale = check();
    assert.equal(stale.status, 1, stale.stdout);
    assert.match(stale.stderr, /ko: docs\/index\.md: source changed/u);
    assert.notEqual(fingerprint(source), state.ko[id]);
    assert.equal(
      fingerprint(source),
      fingerprint(source.replaceAll("\n", "\r\n")),
    );
    const { pending } = await inspect(await loadProject(root));
    assert.deepEqual(
      pending.map(({ locale, unit }) => [locale.lang, unit.id]),
      [["ko", id]],
    );
  }
});

test("missing, invalid and obsolete translations fail offline validation", async (t) => {
  const data = await project(t);
  await writeJson(join(data.root, "i18n/messages/ko.json"), {
    greeting: "Missing placeholder",
    obsolete: "Old",
  });
  const result = await inspect(data);
  assert.equal(result.pending.length, 1);
  assert.ok(
    result.issues.some((issue) => issue.includes("obsolete translation")),
  );
  await assert.rejects(
    generate(data, () => assert.fail("must not call inference")),
    /obsolete translation/u,
  );
});

test("non-object target catalogs and translation state fail before inference", async (t) => {
  const data = await project(t);
  const state = join(data.root, "i18n/state.json");
  const catalog = join(data.root, "i18n/messages/ko.json");
  const fingerprints = { "messages/greeting": fingerprint("Hello {name}") };
  const cases = [
    [catalog, [], /ko\.json: expected a JSON object/u],
    [catalog, null, /ko\.json: expected a JSON object/u],
    [state, [], /state\.json: expected a JSON object/u],
    [state, { ko: [] }, /state for ko must be a JSON object/u],
    [state, { ko: { "messages/greeting": 1 } }, /must be a string/u],
  ];
  for (const [path, value, message] of cases) {
    const original = await readFile(path, "utf8");
    await writeJson(path, value);
    await assert.rejects(
      async () =>
        generate(await loadProject(data.root), () =>
          assert.fail("must not call inference"),
        ),
      message,
    );
    await writeFile(path, original);
  }
  // Empty objects and absent files remain valid.
  await writeJson(state, { ko: {} });
  assert.equal((await inspect(await loadProject(data.root))).pending.length, 1);
  await rm(state);
  await writeJson(catalog, fingerprints);
  await rm(catalog);
  assert.equal((await inspect(await loadProject(data.root))).pending.length, 1);
});

test("registries require English before reading the source catalog", async (t) => {
  const { root } = await project(t);
  const path = join(root, "i18n/locales.json");
  const registry = JSON.parse(await readFile(path, "utf8"));
  const englishOnlyKey = "englishOnly";
  const englishCatalog = {
    greeting: "Hello {name}",
    [englishOnlyKey]: "English-only text",
  };
  await writeJson(join(root, "i18n/messages/en.json"), englishCatalog);
  await writeJson(path, {
    ...registry,
    sourceOnly: { messages: [englishOnlyKey] },
  });
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  await rm(join(root, "i18n/messages/ko.json"));
  for (const settings of [{}, { sourceOnly: { messages: [englishOnlyKey] } }]) {
    await writeJson(path, { ...registry, ...settings, sourceLang: "ko" });
    await assert.rejects(
      loadProject(root),
      /Registry source language must be en/u,
    );
  }
});

test("removed locales require explicit cleanup of translation state", async (t) => {
  const { root } = await project(t);
  const registryPath = join(root, "i18n/locales.json");
  const statePath = join(root, "i18n/state.json");
  const removedCatalogPath = join(root, "i18n/messages/pt-BR.json");
  const registry = JSON.parse(await readFile(registryPath, "utf8"));
  registry.locales.push({ lang: "pt-BR", label: "Portuguese" });
  await writeJson(registryPath, registry);
  await generate(await loadProject(root), async (_locale, input) => input);
  const previousProject = await loadProject(root);
  assert.deepEqual((await inspect(previousProject)).issues, []);
  const originalState = await readFile(statePath, "utf8");
  const removedCatalog = await readFile(removedCatalogPath, "utf8");

  registry.locales.pop();
  await writeJson(registryPath, registry);
  const result = await inspect(await loadProject(root));
  assert.equal(result.issues.length, 1);
  assert.match(
    result.issues[0],
    /^pt-BR: obsolete translation state in i18n\/state\.json/u,
  );
  assert.deepEqual(result.pending, []);
  await assert.rejects(
    generate(
      previousProject,
      () => assert.fail("must not call inference"),
      "ko",
    ),
    /pt-BR: obsolete translation state/u,
  );
  assert.equal(await readFile(statePath, "utf8"), originalState);
  assert.equal(await readFile(removedCatalogPath, "utf8"), removedCatalog);

  const { ko } = JSON.parse(originalState);
  await writeJson(statePath, { ko });
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("source plural forms require an other fallback", async (t) => {
  const { root } = await project(t);
  const sourcePath = join(root, "i18n/messages/en.json");
  for (const category of ["zero", "one", "two", "few", "many"]) {
    await writeJson(sourcePath, {
      [`billing.calls.${category}`]: "{count} call",
    });
    await assert.rejects(
      loadProject(root),
      /Source plural group "billing\.calls" requires "billing\.calls\.other"\./u,
    );
  }

  const messages = {
    "billing.calls.one": "{count} call",
    "billing.calls.other": "{count} calls",
    "billing.requests.other": "{count} requests",
    "billing.status.other": "Other",
    "billing.title": "Billing",
  };
  await writeJson(sourcePath, messages);
  const data = await loadProject(root);
  assert.equal(data.units.length, Object.keys(messages).length);
});

test("new locales use registry entries and reject traversal or duplicate languages", async (t) => {
  const data = await project(t);
  const path = join(data.root, "i18n/locales.json");
  const registry = JSON.parse(await readFile(path, "utf8"));
  registry.locales.push(
    { lang: "pt-BR", label: "Portuguese" },
    { lang: "zh-Hans", label: "Simplified Chinese" },
  );
  await writeJson(path, registry);
  const next = await loadProject(data.root);
  const translate = async (_locale, input) => input;
  assert.equal(await generate(next, translate, "pt-BR"), 1);
  assert.equal(await generate(next, translate, "zh-Hans"), 1);
  assert.deepEqual((await inspect(await loadProject(data.root))).issues, []);
  registry.locales.push({ lang: "../../secret", label: "Invalid" });
  await writeJson(path, registry);
  await assert.rejects(loadProject(data.root), /Invalid or duplicate/u);
  registry.locales.pop();
  registry.locales.push(registry.locales[0]);
  await writeJson(path, registry);
  await assert.rejects(loadProject(data.root), /Invalid or duplicate/u);
});

test("registry rejects case-equivalent language tags before reading catalogs", async (t) => {
  for (const [first, second] of [
    ["pt-BR", "pt-br"],
    ["pt-br", "pt-BR"],
    ["pt-BR", "pt-BR"],
    ["PT-BR", "pt-br"],
    ["pt-br", "PT-BR"],
    ["PT-BR", "Pt-Br"],
  ]) {
    const root = await temporary(t);
    // No catalogs exist: the registry check must fail before any read.
    await writeJson(join(root, "i18n/locales.json"), {
      sourceLang: "en",
      locales: [
        { lang: "en", label: "English" },
        { lang: first, label: "Portuguese" },
        { lang: second, label: "Portuguese" },
      ],
    });
    await assert.rejects(loadProject(root), /Invalid or duplicate/u);
  }
});

test("registry keeps the written spelling of one mixed-case tag", async (t) => {
  const data = await project(t);
  const path = join(data.root, "i18n/locales.json");
  const registry = JSON.parse(await readFile(path, "utf8"));
  registry.locales.push({ lang: "pt-br", label: "Portuguese" });
  await writeJson(path, registry);
  const next = await loadProject(data.root);
  assert.equal(
    await generate(next, async (_locale, input) => input, "pt-br"),
    1,
  );
  await readFile(join(data.root, "i18n/messages/pt-br.json"), "utf8");
  assert.deepEqual((await inspect(await loadProject(data.root))).issues, []);
});

test("registry accepts an uppercase primary subtag and keeps its spelling", async (t) => {
  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "PT-BR", label: "Portuguese" },
    ],
  });
  await writeJson(join(root, "i18n/messages/en.json"), { greeting: "Hello" });
  const data = await loadProject(root);
  assert.deepEqual(
    data.locales.map((locale) => locale.lang),
    ["en", "PT-BR"],
  );
  assert.equal(
    await generate(data, async (_locale, input) => input, "PT-BR"),
    1,
  );
  await readFile(join(root, "i18n/messages/PT-BR.json"), "utf8");
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("registry still rejects malformed primary subtags and non-en source", async (t) => {
  for (const lang of ["P", "PTBR", "P1-BR", "PT_BR", "PT-", "../PT", "en/PT"]) {
    const root = await temporary(t);
    await writeJson(join(root, "i18n/locales.json"), {
      sourceLang: "en",
      locales: [
        { lang: "en", label: "English" },
        { lang, label: "Invalid" },
      ],
    });
    await assert.rejects(loadProject(root), /Invalid|Unknown/u, lang);
  }
  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "EN",
    locales: [{ lang: "EN", label: "English" }],
  });
  await assert.rejects(loadProject(root), /source language must be en/u);
});

test("registry rejects fr-FR-fr before reading catalogs", async (t) => {
  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "fr-FR-fr", label: "French" },
    ],
  });
  await assert.rejects(loadProject(root), {
    message: "Invalid language tag in registry: fr-FR-fr",
  });
});

test("registry rejects tags that Intl cannot use before reading catalogs", async (t) => {
  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "en-12", label: "Invalid" },
    ],
  });
  await writeJson(join(root, "i18n/messages/en-12.json"), {
    greeting: "Hello",
  });
  await assert.rejects(loadProject(root), {
    message: "Invalid language tag in registry: en-12",
  });
});

test("failed inference or invalid output does not write translations or fingerprints", async (t) => {
  const data = await project(t);
  await writeJson(join(data.root, "i18n/messages/en.json"), {
    greeting: "Changed {name}",
  });
  const next = await loadProject(data.root);
  const statePath = join(data.root, "i18n/state.json");
  const catalogPath = join(data.root, "i18n/messages/ko.json");
  const before = await readFile(statePath, "utf8");
  const catalogBefore = await readFile(catalogPath, "utf8");
  await assert.rejects(
    generate(next, async () => ({ "messages/greeting": "No placeholder" })),
    /placeholders/u,
  );
  await assert.rejects(
    generate(next, async () => ({ unrelated: "Bad" })),
    /keys/u,
  );
  await assert.rejects(
    generate(next, async () => {
      throw new Error("Usage limit");
    }),
    /Usage limit/u,
  );
  assert.equal(await readFile(statePath, "utf8"), before);
  assert.equal(await readFile(catalogPath, "utf8"), catalogBefore);
});

test("Markdown protects code, placeholders, links, heading structure and YAML semantics", () => {
  const source =
    "---\npageType: home\nhero:\n  text: Hello\n  actions:\n    - theme: brand\n      text: Guide\n      link: /guide/\n---\n# Title\n\n[Guide](/guide/) `code` {name}\n\n```js\nconst a = 1;\n```\n";
  const target = source
    .replace("Hello", "Translated")
    .replace("# Title", "# Translated");
  validateTranslation(source, target, true);
  for (const [from, to] of [
    ["`code`", "`changed`"],
    ["a = 1", "a = 2"],
    ["pageType: home", "pageType: doc"],
    ["{name}", "{other}"],
    ["](/guide/)", "](/elsewhere/)"],
    ["# Title", "## Title"],
  ]) {
    assert.throws(
      () => validateTranslation(source, source.replace(from, to), true),
      /protected/u,
    );
  }
  const localized = localizeLinks(target, "ko", "en");
  assert.ok(localized.includes("](/ko/guide/)"));
  assert.ok(localized.includes("link: /ko/guide/"));
  validateTranslation(localizeLinks(source, "ko", "en"), localized, true);
  assert.equal(
    localizeLinks(
      "[External](https://example.com) [CDN](//example.com)",
      "ko",
      "en",
    ),
    "[External](https://example.com) [CDN](//example.com)",
  );
  assert.equal(
    localizeLinks(
      "`[Literal](/path/)`\n\n```md\n[Literal](/path/)\n```\n",
      "ko",
      "en",
    ),
    "`[Literal](/path/)`\n\n```md\n[Literal](/path/)\n```\n",
  );
});

test("code spans pair within one GFM table cell and never across cells or rows", () => {
  const spans = (text) =>
    scanMarkdown(text).code.map((range) => text.slice(range.start, range.end));

  // An unmatched backtick in one cell never pairs with the next cell's span.
  const split = "| Text | Code |\n| --- | --- |\n| Prefix ` | `one` |\n";
  assert.deepEqual(spans(split), ["`one`"]);
  validateTranslation(split, split.replace("Prefix", "Translated"), true);
  assert.throws(
    () => validateTranslation(split, split.replace("one", "two"), true),
    /protected code spans/u,
  );
  // A link-like text inside the real code span keeps its literal destination.
  const literal =
    "| Text | Code |\n| --- | --- |\n| Prefix ` | `[code](/example)` |\n";
  assert.equal(localizeLinks(literal, "ko", "en"), literal);

  // Three cells: backticks that straddle two cells stay prose, an escaped
  // pipe stays inside its cell and its span stays code.
  const three =
    "| a | b | c |\n| --- | --- | --- |\n| x ` | y ` | `a \\| b` |\n";
  assert.deepEqual(spans(three), ["`a \\| b`"]);
  validateTranslation(three, three.replace("y", "w"), true);
  assert.throws(
    () => validateTranslation(three, three.replace("a \\|", "c \\|"), true),
    /protected code spans/u,
  );

  // Adjacent rows never pair across the row boundary, and a header or a row
  // without outer pipes splits the same way.
  const rows = "a | b\n--|--\nx ` | y\n`p` | z `\n";
  assert.deepEqual(spans(rows), ["`p`"]);
  assert.deepEqual(spans("| a |\n| - |\n| `x |\n| y` |\n"), []);

  // A table inside a block quote or list item and after paragraph lines.
  assert.deepEqual(spans("> | a | b |\n> | - | - |\n> | ` | `x` |\n"), ["`x`"]);
  assert.deepEqual(spans("- | a | b |\n  | - | - |\n  | ` | `x` |\n"), ["`x`"]);
  assert.deepEqual(spans("intro `one\n| a | b |\n| - | - |\n| ` | `x` |\n"), [
    "`x`",
  ]);
  assert.deepEqual(spans("intro `one`\n| a | b |\n| - | - |\n| ` | `x` |\n"), [
    "`one`",
    "`x`",
  ]);

  // Controls: a multi-line paragraph pairs across lines, and a header with a
  // different cell count from its delimiter row is a paragraph, not a table.
  assert.deepEqual(spans("| a ` | b |\n| x ` | y |\n"), ["` | b |\n| x `"]);
  assert.deepEqual(spans("| a | b |\n| - |\n| x ` | y ` |\n"), ["` | y `"]);
  assert.deepEqual(spans("one ` two\n\nthree ` four"), []);
});

test("one-column GFM tables need no pipe in the header or delimiter row", () => {
  const spans = (text) =>
    scanMarkdown(text).code.map((range) => text.slice(range.start, range.end));
  const rows = "| Unmatched ` delimiter |\n| `[code](/guide)` |\n";
  for (const head of [
    "| Example |\n:---\n",
    "Example\n|:---|\n",
    "Example\n| --- |\n",
    "Example\n---|\n",
    "Example\n:---\n",
    "Example\n---:\n",
    "Example\n  :---:\n",
    "intro\nExample\n:---\n",
  ]) {
    const source = head + rows;
    assert.deepEqual(spans(source), ["`[code](/guide)`"], head);
    assert.equal(localizeLinks(source, "ko", "en"), source, head);
    validateTranslation(source, source.replace("delimiter", "repère"), true);
    assert.throws(
      () =>
        validateTranslation(
          source,
          source.replace("[code]", "[changed]"),
          true,
        ),
      /protected code spans/u,
      head,
    );
  }
  // Body rows need no pipe either, also in a block quote and a list item.
  assert.deepEqual(spans("Example\n:---\nx `\n`y`\n"), ["`y`"]);
  assert.deepEqual(spans("> Example\n> :---\n> x `\n> `y`\n"), ["`y`"]);
  assert.deepEqual(spans("- Example\n  :---\n  x `\n  `y`\n"), ["`y`"]);

  // A lazy or indented line ends the table, so a span after it pairs across
  // lines again.
  for (const text of [
    "> Example\n> :---\nx ` y\nz `\n",
    "Example\n:---\nrow\n    x ` y\nz `\n",
  ])
    assert.deepEqual(spans(text), ["` y\nz `"], text);
  // Controls: these are not tables, so a span still pairs across lines. A
  // header row cannot be indented by four or more columns, a delimiter row
  // cannot be lazy or indented, and its cell count must match the header.
  for (const text of [
    "intro\n    Example\n:---\nx ` y\nz `\n",
    "Example\n    :---\nx ` y\nz `\n",
    "> Example\n:---\nx ` y\nz `\n",
    "a | b\n:--\nx ` y\nz `\n",
  ])
    assert.deepEqual(spans(text), ["` y\nz `"], text);
  // A plain `---` line stays a Setext underline.
  for (const text of ["Example\n---\n", "| Example |\n---\n"]) {
    const scan = scanMarkdown(text);
    assert.deepEqual(
      scan.headings.map(({ level }) => level),
      [2],
      text,
    );
  }
});

test("Markdown protects full inline destinations, definitions and autolinks", () => {
  for (const link of [
    "[Guide](https://example.test/guide_(notes)/original)",
    "[Guide](https://example.test/guide_(a(b))/original)",
    String.raw`[Guide](https://example.test/guide\)/original "A title with ())")`,
    "[Guide](<https://example.test/guide_(notes)/original> 'Title')",
    "[Guide](/original)",
    "![Guide](/original)",
    "[![Guide](</original>)](/guide)",
    "[Guide][ref]\n\n[ref]: https://example.test/original",
    "[Guide] <https://example.test/original>",
  ]) {
    const translated = link.replace("[Guide]", "[Translated]");
    validateTranslation(link, translated, true);
    assert.throws(
      () =>
        validateTranslation(
          link,
          translated.replace("/original", "/changed"),
          true,
        ),
      /protected links/u,
      link,
    );
  }
});

test("Markdown protects email and URI autolink destinations of any scheme", () => {
  for (const [link, changed] of [
    ["<support@example.test>", "<other@example.test>"],
    ["<mailto:support@example.test>", "<mailto:other@example.test>"],
    ["<ftp://example.test/file>", "<ftp://example.test/other>"],
    ["<tel:+15550100>", "<tel:+15550199>"],
    ["<urn:isbn:0451450523>", "<urn:isbn:0451450524>"],
    ["<HTTPS://example.test/a>", "<HTTPS://example.test/b>"],
  ]) {
    const source = `Contact ${link} today.`;
    const translated = `오늘 ${link}에 연락하세요.`;
    validateTranslation(source, translated, true);
    // Substitution, removal and duplication fail.
    for (const target of [
      `오늘 ${changed}에 연락하세요.`,
      "오늘 연락하세요.",
      `오늘 ${link} ${link}에 연락하세요.`,
    ])
      assert.throws(
        () => validateTranslation(source, target, true),
        /protected links/u,
        target,
      );
  }
});

test("Markdown autolink scanning leaves HTML markup, comments, code and prose alone", () => {
  for (const source of [
    // Ordinary HTML markup and a comment with angle-bracket text.
    'Use <span class="note">text</span> and <br> here.',
    "Text <!-- <not a link> --> more.",
    // Not an autolink: a space, no scheme, no colon or no address.
    "Write <a b> or <x:> or <1:abc> or <@example.test> or <a@> here.",
    "Compare 1 < 2 and 3 > 2.",
    // Protected code spans stay protected.
    "Write `<support@example.test>` literally.",
  ]) {
    validateTranslation(source, source.replace("Write", "Schreibe"), true);
  }
  // An angle-bracket address inside a code span is code, so it stays unchanged.
  assert.throws(
    () =>
      validateTranslation(
        "Write `<support@example.test>` here.",
        "Write `<other@example.test>` here.",
        true,
      ),
    /code spans/u,
  );
  // Text that is not an autolink can change freely.
  validateTranslation("Use <a b> here.", "Use <c d> here.", true);
});

function assertLinksProtected(source, target, changed) {
  validateTranslation(source, target, true);
  assert.throws(
    () => validateTranslation(source, changed, true),
    /Translation changed protected links\./u,
    changed,
  );
}

test("Markdown protects reference definitions indented by up to three spaces", () => {
  for (const indent of ["", " ", "  ", "   "]) {
    assertLinksProtected(
      `[Guide][ref]\n\n${indent}[ref]: /guide/original.md\n`,
      `[Translated][ref]\n\n${indent}[ref]: /guide/original.md\n`,
      `[Guide][ref]\n\n${indent}[ref]: /guide/changed.md\n`,
    );
  }
  // Four spaces start an indented code block, which has its own protection.
  const code = "[Guide][ref]\n\n    [ref]: /guide/original.md\n";
  assert.throws(
    () => validateTranslation(code, code.replace("original", "changed"), true),
    /Translation changed protected code blocks\./u,
  );
  const fenced = "```md\n[ref]: /guide/original.md\n```\n";
  assert.throws(
    () =>
      validateTranslation(fenced, fenced.replace("original", "changed"), true),
    /Translation changed protected code blocks\./u,
  );
});

test("Markdown protects the whole angle-bracket reference destination", () => {
  const source = '[Guide][ref]\n\n[ref]: </guide/name one> "Guide title"\n';
  validateTranslation(
    source,
    source.replace("[Guide]", "[Translated]").replace("Guide title", "Titre"),
    true,
  );
  for (const [from, to] of [
    ["name one", "name two"],
    ["/guide/", "/other/"],
    ["one>", "one two>"],
    ["name", "different"],
  ]) {
    assert.throws(
      () => validateTranslation(source, source.replace(from, to), true),
      /Translation changed protected links\./u,
      to,
    );
  }
  const inline = "[Guide](</guide/name one>)";
  assertLinksProtected(
    inline,
    "[Translated](</guide/name one>)",
    inline.replace("one", "two"),
  );
});

test("Markdown accepts translated inline link titles and protects the destination", () => {
  for (const destination of [
    "/guide",
    "</guide/name one>",
    "https://example.test/guide",
  ]) {
    const source = `[Guide](${destination} "Read the guide")`;
    validateTranslation(
      source,
      `[Guide](${destination} "Lire le guide")`,
      true,
    );
    validateTranslation(source, `[Guide](${destination})`, true);
    validateTranslation(
      source,
      `[Guide](${destination} 'Lire (le) guide')`,
      true,
    );
    const changed = destination.replace("guide", "other");
    for (const target of [
      `[Guide](${changed} "Read the guide")`,
      `[Guide](${changed} "Lire le guide")`,
      `[Guide](${changed})`,
    ]) {
      assert.throws(
        () => validateTranslation(source, target, true),
        /Translation changed protected links\./u,
        target,
      );
    }
  }
  // A title without a destination change is prose, so bare URLs in it stay checked.
  assert.throws(
    () =>
      validateTranslation(
        '[Guide](/guide "See https://example.test/a")',
        '[Guide](/guide "Voir https://example.test/b")',
        true,
      ),
    /Translation changed protected bare URLs\./u,
  );
});

test("Markdown keeps inline links and images as the same kind of node", () => {
  const link = "Read [the guide](https://example.test/guide).";
  validateTranslation(
    link,
    "Lire [le guide](https://example.test/guide).",
    true,
  );
  validateTranslation(
    link,
    "[Lire le guide](https://example.test/guide).",
    true,
  );
  for (const target of [
    "Lire le guide](https://example.test/guide).",
    "Lire ![le guide](https://example.test/guide).",
    "Lire [le guide(https://example.test/guide).",
    "Lire le guide.",
  ]) {
    assert.throws(
      () => validateTranslation(link, target, true),
      /Translation changed protected links\./u,
      target,
    );
  }
  const image = "See ![the chart](/chart.png).";
  validateTranslation(image, "Voir ![le graphique](/chart.png).", true);
  for (const target of [
    "Voir [le graphique](/chart.png).",
    "Voir le graphique](/chart.png).",
  ]) {
    assert.throws(
      () => validateTranslation(image, target, true),
      /Translation changed protected links\./u,
      target,
    );
  }
  // An image nested in a link label keeps both nodes.
  const nested = "[![Logo](</logo.png>)](/guide)";
  validateTranslation(nested, "[![Logotype](</logo.png>)](/guide)", true);
  for (const target of [
    "[![Logo](</logo.png>)](/other)",
    "[![Logo](</other.png>)](/guide)",
    "![![Logo](</logo.png>)](/guide)",
    "![Logo](</logo.png>)](/guide)",
  ]) {
    assert.throws(
      () => validateTranslation(nested, target, true),
      /Translation changed protected links\./u,
      target,
    );
  }
});

test("Markdown links do not contain links, so an outer literal destination stays prose", () => {
  // CommonMark: when a link forms, every earlier `[` opener goes inactive, so
  // the outer `(/not-a-link/)` is literal text and only the inner link counts.
  const source = "See [see [inner](/guide/)](/not-a-link/) end.\n";
  assert.equal(
    localizeLinks(source, "fr", "en"),
    "See [see [inner](/fr/guide/)](/not-a-link/) end.\n",
  );
  // The literal outer path can change; the real inner link cannot.
  validateTranslation(
    source,
    "Voir [voir [interne](/guide/)](/autre/) fin.\n",
    true,
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        "Voir [voir [interne](/other/)](/not-a-link/) fin.\n",
        true,
      ),
    /Translation changed protected links\./u,
  );
  // Every earlier `[` opener goes inactive, not only the nearest one.
  assert.equal(
    localizeLinks("[a [b [c](/c/)](/b/)](/a/)", "fr", "en"),
    "[a [b [c](/fr/c/)](/b/)](/a/)",
  );
  // A reference link also deactivates earlier `[` openers, and an inactive
  // opener's `]` is not a shortcut or collapsed reference either.
  for (const label of ["[inner]", "[inner][]", "[inner][inner]"]) {
    assert.equal(
      localizeLinks(`[see ${label}](/not/)\n\n[inner]: /guide/\n`, "fr", "en"),
      `[see ${label}](/not/)\n\n[inner]: /fr/guide/\n`,
    );
  }
  validateTranslation(
    "[see [inner]](/not/)\n\n[inner]: /guide/\n",
    "[voir [inner]](/autre/)\n\n[inner]: /guide/\n",
    true,
  );
  // Sibling links, and an image or a link inside an image, keep their nodes.
  assert.equal(
    localizeLinks("[a](/a/) [b](/b/)", "fr", "en"),
    "[a](/fr/a/) [b](/fr/b/)",
  );
  assert.equal(
    localizeLinks("[![img](/i.png)](/p/) [x ![i](/i.png)](/q/)", "fr", "en"),
    "[![img](/i.png)](/fr/p/) [x ![i](/i.png)](/fr/q/)",
  );
  assert.equal(
    localizeLinks("![alt [inner](/guide/)](/img.png)", "fr", "en"),
    "![alt [inner](/fr/guide/)](/img.png)",
  );
  assert.equal(
    localizeLinks("[a ![b](/b.png) [c](/c/)](/a/)", "fr", "en"),
    "[a ![b](/b.png) [c](/fr/c/)](/a/)",
  );
});

test("Markdown treats an escaped closing bracket before a parenthesis as prose", () => {
  validateTranslation(
    "A literal bracket \\](notes) is here.",
    "Crochet littéral \\](remarques).",
    true,
  );
  validateTranslation(
    "An escaped \\[ and [the guide](/guide) with a literal \\](x).",
    "Un \\[ échappé et [le guide](/guide) avec \\](y).",
    true,
  );
  // A bracket in a code span cannot open a link.
  validateTranslation("`[` and ](/a) text", "`[` et ](/b) texte", true);
  // An opener-less `](...)` in the target does not match a source link.
  assert.throws(
    () =>
      validateTranslation(
        "Read [the guide](/guide).",
        "Lire \\[le guide](/guide).",
        true,
      ),
    /Translation changed protected links\./u,
  );
});

test("Markdown validates the destination that each reference link resolves to", () => {
  const definitions = "\n\n[guide]: /guide\n[other]: /other\n";
  const rejected = (source, target) =>
    assert.throws(
      () => validateTranslation(source, target, true),
      /Translation changed protected links\./u,
      target,
    );
  // A display label can change in every reference form.
  for (const [source, target] of [
    ["[guide][guide]", "[manuel][guide]"],
    ["[guide][Guide]", "[manuel][  GUIDE ]"],
    ["[guide][]", "[guide][]"],
    ["[guide][guide]", "[guide]"],
    ["[guide]", "[guide]"],
    ["![guide][guide]", "![manuel][guide]"],
    ["[Read the guide][guide] then [other]", "[Lire][guide] puis [other]"],
  ])
    validateTranslation(source + definitions, target + definitions, true);
  // A reference that stops resolving or resolves elsewhere is rejected.
  for (const [source, target] of [
    ["[guide][guide]", "[guide][manuel]"],
    ["[guide][guide]", "[guide][other]"],
    ["[guide][guide]", "guide"],
    ["[guide][guide]", "![guide][guide]"],
    ["[guide][guide]", "[guide](/other)"],
    ["[guide]", "[manuel]"],
    ["[guide][]", "[manuel][]"],
    ["[a][guide] [b][other]", "[a][other] [b][guide]"],
  ])
    rejected(source + definitions, target + definitions);
  // Renaming a label in the definition and in each use keeps the target.
  validateTranslation(
    "[guide][guide]\n\n[guide]: /guide\n",
    "[manuel][manuel]\n\n[manuel]: /guide\n",
    true,
  );
  rejected(
    "[guide][guide]\n\n[guide]: /guide\n",
    "[guide][guide]\n\n[manuel]: /guide\n",
  );
  rejected(
    "[guide][guide]\n\n[guide]: /guide\n",
    "[guide][guide]\n\n[guide]: /other\n",
  );
  // Brackets without a definition are plain text on both sides.
  validateTranslation(
    "Use [x] or [a][b] and [c][].\n",
    "Utiliser [y] ou [d][e] et [f][].\n",
    true,
  );
  validateTranslation(
    "- [ ] todo\n- [x] done\n",
    "- [ ] à faire\n- [x] fait\n",
    true,
  );
  // Definitions in code are not definitions.
  validateTranslation(
    "[guide]\n\n```md\n[guide]: /guide\n```\n",
    "[manuel]\n\n```md\n[guide]: /guide\n```\n",
    true,
  );
  // A first label that does not resolve leaves a later reference intact.
  validateTranslation(
    "[a][b][guide]" + definitions,
    "[c][d][guide]" + definitions,
    true,
  );
  rejected("[a][b][guide]" + definitions, "[c][d][other]" + definitions);
});

test("Markdown matches reference labels with CommonMark case folding", () => {
  const rejected = (source, target) =>
    assert.throws(
      () => validateTranslation(source, target, true),
      /Translation changed protected links\./u,
      target,
    );
  const definition = "\n\n[Straße]: /guide\n";
  // `STRASSE` resolves to the `Straße` definition in every reference form.
  for (const use of [
    "Read [STRASSE].",
    "Read [guide][STRASSE].",
    "Read [STRASSE][].",
    "Read ![STRASSE].",
  ]) {
    rejected(use + definition, "Lire strasse." + definition);
    validateTranslation(
      use + definition,
      use.replace("STRASSE", "Straße") + definition,
      true,
    );
  }
  // The destination still has to match.
  rejected(
    "Read [STRASSE].\n\n[Straße]: /guide\n",
    "Lire [Straße].\n\n[Straße]: /other\n",
  );
  // Whitespace runs and the capital sharp s fold to the same identifier.
  validateTranslation(
    "Read [ẞ  a\tb].\n\n[ss a b]: /guide\n",
    "Lire [SS A\nB].\n\n[ss a b]: /guide\n",
    true,
  );
  rejected(
    "Read [ẞ  a\tb].\n\n[ss a b]: /guide\n",
    "Lire ẞ a b.\n\n[ss a b]: /guide\n",
  );
  // The first of several equivalent definitions wins.
  const twice = "\n\n[Straße]: /first\n[STRASSE]: /second\n";
  validateTranslation("[strasse]" + twice, "[Straße]" + twice, true);
  rejected(
    "[strasse]" + twice,
    "[strasse]" + twice.replace("/first", "/second"),
  );
  // Labels that differ after folding stay different.
  rejected("[guide]\n\n[guide]: /guide\n", "[guide]\n\n[guidf]: /guide\n");
});

test("generation and offline check preserve bare URLs in messages, Markdown and frontmatter", async (t) => {
  const { root } = await project(t);
  const url = "https://example.test/guide?q=1#start";
  const otherUrl = "http://[::1]:8080/FAQ_(notes)";
  const english = `Visit ${url} and (${otherUrl}).`;
  const korean = `먼저 「${otherUrl}」, 다음은 (${url})!`;
  const markdown = (description, body, route) =>
    [
      "---",
      `description: "${description}"`,
      "---",
      "",
      body,
      "",
      `[Guide](${route}) [External](https://example.test/explicit)`,
      "",
      "`https://example.test/code`",
      "",
    ].join("\n");
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const sourcePage = join(root, "docs/en/guide.md");
  const targetPage = join(root, "docs/ko/guide.md");
  const targetCatalog = join(root, "i18n/messages/ko.json");
  const state = join(root, "i18n/state.json");
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const generateKorean = async (message, description, body) =>
    generate(await loadProject(root), async (_locale, input) =>
      "messages/greeting" in input
        ? { "messages/greeting": message }
        : { "docs/guide.md": markdown(description, body, "/guide/") },
    );

  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(sourcePage, markdown(english, english, "/guide/"));
  await writeJson(join(root, "i18n/messages/en.json"), { greeting: english });
  const before = await Promise.all(
    [targetCatalog, state].map((path) => readFile(path, "utf8")),
  );
  const invalidTranslations = [
    korean.replace("/guide?", "/other?"),
    korean.replace("q=1", "q=2"),
    korean.replace("#start", "#end"),
    korean.replace(url, "생략"),
    `${korean} ${url}`,
  ];
  for (const invalid of invalidTranslations) {
    await assert.rejects(
      generateKorean(invalid, invalid, korean),
      /protected bare URLs/u,
    );
    await assert.rejects(
      generateKorean(invalid, korean, invalid),
      /protected bare URLs/u,
    );
  }
  await assert.rejects(stat(targetPage), { code: "ENOENT" });
  assert.deepEqual(
    await Promise.all(
      [targetCatalog, state].map((path) => readFile(path, "utf8")),
    ),
    before,
  );

  assert.equal(await generateKorean(korean, korean, korean), 2);
  const currentPage = markdown(korean, korean, "/ko/guide/");
  assert.equal(await readFile(targetPage, "utf8"), currentPage);
  const current = check();
  assert.equal(current.status, 0, current.stderr);

  for (const invalid of invalidTranslations) {
    for (const [message, description, body] of [
      [invalid, korean, korean],
      [korean, invalid, korean],
      [korean, korean, invalid],
    ]) {
      await writeJson(targetCatalog, { greeting: message });
      await writeFile(targetPage, markdown(description, body, "/ko/guide/"));
      const failed = check();
      assert.equal(failed.status, 1, failed.stdout);
      assert.match(failed.stderr, /Translation changed protected bare URLs/u);
    }
  }
});

test("a bare URL that fills its line keeps its trailing query and fragment characters", () => {
  const rejected = (source, target, markdown = false) =>
    assert.throws(
      () => validateTranslation(source, target, markdown),
      /Translation changed protected bare URLs\./u,
    );
  const page = (description, body = "Body") =>
    `---\ndescription: "${description}"\n---\n\n${body}\n`;
  for (const [source, target] of [
    [
      "https://example.test/search?q=stop!",
      "https://example.test/search?q=stop?",
    ],
    [
      "https://example.test/search?q=stop!",
      "https://example.test/search?q=stop",
    ],
    [
      "https://example.test/search?q=stop!",
      "https://example.test/search?q=stop.",
    ],
    ["https://example.test/page#top.", "https://example.test/page#top"],
    ["https://example.test/a?b=c;", "https://example.test/a?b=c"],
    ["https://example.test/a?b=c'", "https://example.test/a?b=c"],
    ["https://example.test/a?b=c)", "https://example.test/a?b=c"],
  ]) {
    // Catalog value, Markdown line and frontmatter field.
    rejected(source, target);
    rejected(`  ${source}  `, target);
    rejected(`Intro\n\n${source}\n`, `Intro\n\n${target}\n`, true);
    rejected(page(source), page(target), true);
  }
  // An unchanged URL that fills its line stays valid, even when the text
  // around it changes.
  validateTranslation(
    "https://example.test/a?b=c!",
    "https://example.test/a?b=c!",
  );
  validateTranslation(
    "Intro\n\nhttps://example.test/a?b=c!\n",
    "Introduction\n\nhttps://example.test/a?b=c!\n",
    true,
  );
  // Inside prose, sentence punctuation around an unchanged URL can change.
  for (const [source, target] of [
    ["See https://example.test/a?b=c.", "Voir https://example.test/a?b=c!"],
    ["See https://example.test/a?b=c!", "https://example.test/a?b=c Voir"],
    ["(https://example.test/a?b=c)", "Voir https://example.test/a?b=c."],
    ["https://example.test/a?b=c, then", "Puis https://example.test/a?b=c;"],
  ])
    validateTranslation(source, target);
  validateTranslation(
    "See https://example.test/a?b=c.\n",
    "Voir https://example.test/a?b=c!\n",
    true,
  );
  // A changed query inside prose still fails.
  rejected(
    "See https://example.test/a?b=c.",
    "Voir https://example.test/a?b=d.",
  );
});

test("a standalone URL with Unicode punctuation is compared whole", () => {
  const rejected = (source, target, markdown = false) =>
    assert.throws(
      () => validateTranslation(source, target, markdown),
      /Translation changed protected bare URLs\./u,
    );
  const page = (description, body = "Body") =>
    `---\ndescription: "${description}"\n---\n\n${body}\n`;
  const url = "https://example.test/案内。初回?tab=first";
  for (const changed of [
    "https://example.test/案内。再訪?tab=first",
    "https://example.test/案内。初回?tab=second",
    "https://example.test/案内",
  ]) {
    // Catalog value, Markdown line and frontmatter field.
    rejected(url, changed);
    rejected(`  ${url}  `, changed);
    rejected(`Intro\n\n${url}\n`, `Intro\n\n${changed}\n`, true);
    rejected(page(url), page(changed), true);
  }
  validateTranslation(url, url);
  validateTranslation(`Intro\n\n${url}\n`, `Introduction\n\n${url}\n`, true);
  validateTranslation(page(url), page(url), true);
  // A URL followed by prose punctuation or text keeps the prose behavior.
  validateTranslation(
    "See https://example.test/a。 now",
    "Voir https://example.test/a。",
  );
  rejected(
    "See https://example.test/a。 now",
    "Voir https://example.test/b。 now",
  );
});

test("generation and offline check apply the same protected link rules", async (t) => {
  const { root } = await project(t);
  const sourcePage = join(root, "docs/en/guide.md");
  const targetPage = join(root, "docs/ko/guide.md");
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const page = (inline, reference, definition) =>
    ["# Guide", "", inline, "", reference, "", definition, ""].join("\n");
  const source = page(
    '[Guide](/guide/ "Read the guide")',
    "[Docs][docs]",
    "   [docs]: <https://example.test/docs page> 'Docs'",
  );
  const translated = page(
    '[안내](/guide/ "안내 읽기")',
    "[문서][docs]",
    "   [docs]: <https://example.test/docs page> '문서'",
  );
  const invalid = [
    translated.replace("[안내]", "안내"),
    translated.replace("[안내]", "![안내]"),
    translated.replace("[문서][docs]", "[문서][missing]"),
    translated.replace("[문서][docs]", "[문서]"),
    translated.replace("docs page", "docs other"),
    translated.replace("/guide/", "/other/"),
  ];
  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(sourcePage, source);
  const translate = (output) => async (_locale, input) =>
    "docs/guide.md" in input || !("messages/greeting" in input)
      ? { "docs/guide.md": output }
      : { "messages/greeting": "Translated {name}" };
  for (const output of invalid) {
    await assert.rejects(
      generate(await loadProject(root), translate(output)),
      /Translation changed protected links\./u,
      output,
    );
    await assert.rejects(stat(targetPage), { code: "ENOENT" });
  }
  assert.equal(
    await generate(await loadProject(root), translate(translated)),
    1,
  );
  const expected = translated.replace("](/guide/", "](/ko/guide/");
  assert.equal(await readFile(targetPage, "utf8"), expected);
  const current = check();
  assert.equal(current.status, 0, current.stderr);
  for (const output of invalid) {
    await writeFile(targetPage, output.replace("](/guide/", "](/ko/guide/"));
    const failed = check();
    assert.equal(failed.status, 1, output);
    assert.match(failed.stderr, /Translation changed protected links/u, output);
  }
});

test("generation and offline check match reference labels with CommonMark case folding", async (t) => {
  const { root } = await project(t);
  const sourcePage = join(root, "docs/en/guide.md");
  const targetPage = join(root, "docs/ko/guide.md");
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const page = (use) =>
    ["# Guide", "", use, "", "[Straße]: /guide", ""].join("\n");
  const source = page("Read [STRASSE].");
  // The same link under another spelling is accepted; dropping it is not.
  const translated = page("안내 [Straße] 읽기.");
  const invalid = page("안내 STRASSE 읽기.");
  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(sourcePage, source);
  const translate = (output) => async (_locale, input) =>
    "docs/guide.md" in input || !("messages/greeting" in input)
      ? { "docs/guide.md": output }
      : { "messages/greeting": "Translated {name}" };
  await assert.rejects(
    generate(await loadProject(root), translate(invalid)),
    /Translation changed protected links\./u,
  );
  await assert.rejects(stat(targetPage), { code: "ENOENT" });
  assert.equal(
    await generate(await loadProject(root), translate(translated)),
    1,
  );
  const current = check();
  assert.equal(current.status, 0, current.stderr);
  await writeFile(targetPage, invalid.replace("/guide", "/ko/guide"));
  const failed = check();
  assert.equal(failed.status, 1);
  assert.match(failed.stderr, /Translation changed protected links/u);
});

test("offline check preserves the sequence of Markdown heading levels", async (t) => {
  const { root } = await project(t);
  const sourcePath = join(root, "docs/en/index.md");
  const targetPath = join(root, "docs/ko/index.md");
  await mkdir(join(root, "docs/en"), { recursive: true });
  await mkdir(join(root, "docs/ko"), { recursive: true });
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const fence = "   ~~~md\n   # Example\n   Example\n   ===\n   ~~~\n";
  const source = `${fence}---\n\nTitle\n===\n\n   ## Section\n\n### Details\n\n> # Setup\n`;
  await writeFile(sourcePath, source);
  await writeJson(join(root, "i18n/state.json"), {
    ko: {
      "messages/greeting": fingerprint("Hello {name}"),
      "docs/index.md": fingerprint(source),
    },
  });

  // Moving the thematic break and fence must not change the heading sequence.
  const target = `제목\n===\n\n   ## 구역\n\n### 세부 정보\n\n> # 설치\n\n${fence}* * *\n`;
  await writeFile(targetPath, target);
  const valid = check();
  assert.equal(valid.status, 0, valid.stderr);
  assert.match(valid.stdout, /translations_checked/u);

  for (const [from, to] of [
    ["제목\n===", "제목\n---"],
    ["> # 설치", "> ## 설치"],
    ["   ## 구역", "   ### 구역"],
    ["\n### 세부 정보", "\n## 세부 정보"],
    ["   ## 구역\n\n### 세부 정보", "   ### 구역\n\n## 세부 정보"],
  ]) {
    await writeFile(targetPath, target.replace(from, to));
    const invalid = check();
    assert.equal(invalid.status, 1, invalid.stdout);
    assert.match(
      invalid.stderr,
      /Translation changed protected heading structure/u,
    );
  }
});

test("empty frontmatter ends at its first delimiter", () => {
  for (const eol of ["\n", "\r\n"]) {
    const doc = (heading, prose) =>
      ["---", "---", `${heading} Title`, "", prose, "", "---", "", "Rule"]
        .join(eol)
        .concat(eol);
    const source = doc("#", "Text");
    validateTranslation(source, doc("#", "Translated"), true);
    assert.throws(
      () => validateTranslation(source, doc("##", "Text"), true),
      /protected heading structure/u,
    );
  }
  // Controls: nonempty frontmatter and no frontmatter behave as before.
  const filled = "---\ntitle: Hi\n---\n# Title\n\n---\n\nText\n";
  validateTranslation(filled, filled.replace("Text", "Translated"), true);
  assert.throws(
    () =>
      validateTranslation(filled, filled.replace("# Title", "## Title"), true),
    /protected heading structure/u,
  );
  const plain = "# Title\n\n---\n\nText\n";
  assert.throws(
    () =>
      validateTranslation(plain, plain.replace("# Title", "## Title"), true),
    /protected heading structure/u,
  );
});

test("offline check rejects a changed heading level after empty frontmatter", async (t) => {
  const { root } = await project(t);
  const sourcePath = join(root, "docs/en/index.md");
  const targetPath = join(root, "docs/ko/index.md");
  await mkdir(join(root, "docs/en"), { recursive: true });
  await mkdir(join(root, "docs/ko"), { recursive: true });
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const source = "---\n---\n# Title\n\nText\n\n---\n\nRule\n";
  await writeFile(sourcePath, source);
  await writeJson(join(root, "i18n/state.json"), {
    ko: {
      "messages/greeting": fingerprint("Hello {name}"),
      "docs/index.md": fingerprint(source),
    },
  });

  await writeFile(targetPath, source.replace("Text", "텍스트"));
  const valid = check();
  assert.equal(valid.status, 0, valid.stderr);

  await writeFile(targetPath, source.replace("# Title", "## Title"));
  const invalid = check();
  assert.equal(invalid.status, 1, invalid.stdout);
  assert.match(
    invalid.stderr,
    /Translation changed protected heading structure/u,
  );
});

test("Markdown counts empty ATX headings and multiline Setext headings", () => {
  const source = "##\r\n\r\nFirst line\r\nSecond line\r\n  -\r\n";
  validateTranslation(source, "  ## 제목\n\n두 줄\n제목\n  ---\n", true);
  assert.throws(
    () =>
      validateTranslation(source, "##\n\nFirst line\nSecond line\n  =\n", true),
    /protected heading structure/u,
  );
  validateTranslation(
    "    # Example\n\n> Quote\n---\n",
    "    # Example\n\n- Item\n---\n",
    true,
  );
});

test("Markdown preserves heading levels in quotes and list items", () => {
  for (const [source, translated, invalid] of [
    ["> # Setup", "> # Installation", "> ## Installation"],
    ["> Setup\n> ===", "> Installation\n> ===", "> Installation\n> ---"],
    ["- # Setup", "- # Installation", "- ## Installation"],
    [
      "100. Item\n\n     # Setup",
      "100. Élément\n\n     # Installation",
      "100. Élément\n\n     ## Installation",
    ],
    ["> - > # Setup", "> - > # Installation", "> - > ## Installation"],
    ["- Setup\n  ===", "- Installation\n  ===", "- Installation\n  ---"],
    [
      "> Setup\ncontinued\n> ===",
      "> Installation\nsuite\n> ===",
      "> Installation\nsuite\n> ---",
    ],
  ]) {
    const fence = "\n\n> - ~~~\n>   ## Literal\n>   ~~~\n";
    validateTranslation(source + fence, translated + fence, true);
    assert.throws(
      () => validateTranslation(source + fence, invalid + fence, true),
      /Translation changed protected heading structure/u,
    );
  }
});

test("Markdown preserves explicit heading IDs in document order", () => {
  const source =
    "## Install `{#literal}` {#install} ##\n\n> Setup {#setup}\n> ===\n";
  const translated =
    "## Installer `{#literal}` {#install} ##\n\n> Démarrage {#setup}\n> ===\n";
  validateTranslation(source, translated, true);
  for (const invalid of [
    translated.replace("{#install}", "{#installer}"),
    translated.replace(" {#install}", ""),
    translated
      .replace("{#install}", "{#setup}")
      .replace(/\{#setup\}(?=\n)/u, "{#install}"),
  ]) {
    assert.throws(
      () => validateTranslation(source, invalid, true),
      /Translation changed protected heading IDs/u,
    );
  }
  validateTranslation("See {#example}.", "Voir {#exemple}.", true);
  assert.equal(
    localizeLinks("[Install](/guide#install)\n", "fr", "en"),
    "[Install](/fr/guide#install)\n",
  );
});

// Rspress 2.1.3 reads `{#id}` only from a direct text child of the heading and
// flattens the text of emphasis, strong, strikethrough and link labels, so a
// marker inside one of them is not an explicit anchor.
test("Markdown rejects moving an explicit heading ID into emphasis", () => {
  const source = "## Install {#install}\n";
  for (const wrapped of [
    "## **Installer {#install}**\n",
    "## *Installer {#install}*\n",
    "## _Installer {#install}_\n",
    "## ***Installer {#install}***\n",
    "## ~~Installer {#install}~~\n",
  ])
    assert.throws(
      () => validateTranslation(source, wrapped, true),
      /Translation changed protected heading IDs/u,
      wrapped,
    );
  assert.throws(
    () =>
      validateTranslation(
        "## [Install](/guide) {#install}\n",
        "## [Installer {#install}](/guide)\n",
        true,
      ),
    /Translation changed protected heading IDs/u,
  );
  validateTranslation(
    "## [Install](/guide) {#install}\n",
    "## [Installer](/guide) {#install}\n",
    true,
  );
  // An ID in direct text keeps the anchor, next to emphasis or after it.
  for (const direct of [
    "## **Installer** {#install}\n",
    "## *Install* er {#install}\n",
    "## Installer **maintenant** {#install}\n",
  ])
    validateTranslation(source, direct, true);
  validateTranslation(
    "## `*` Install {#install}\n",
    "## `*` **Installer** {#install}\n",
    true,
  );
  // An ID that the source already wraps stays wrapped, and a literal marker in
  // code or a delimiter that does not pair never hides a direct ID.
  validateTranslation(
    "## **Install {#install}**\n",
    "## **Installer {#install}**\n",
    true,
  );
  validateTranslation(
    "## snake_case_name {#install}\n",
    "## nom_en_serpent {#install}\n",
    true,
  );
  validateTranslation(
    "## a ** b {#install}\n",
    "## un ** deux {#install}\n",
    true,
  );
  validateTranslation(
    "## **Install `x**` {#install}\n",
    "## **Installer `x**` {#install}\n",
    true,
  );
});

test("generation and route checks preserve indented Markdown code", async (t) => {
  const { root } = await project(t);
  const sourcePath = join(root, "docs/en/index.md");
  const targetPath = join(root, "docs/ko/index.md");
  const source = [
    "# Setup",
    "",
    "    make install",
    "",
    "\t[Literal](/not-a-route)",
    "",
    "> - Example",
    ">",
    ">       [Nested literal](/another-example)",
    ">",
    ">   [Nested link](/#setup)",
    "",
    "-",
    "",
    "    [After empty item](/after-empty-item)",
    "",
    "Read on:",
    "    [Continued paragraph](/#setup)",
    "",
    "[Visible](/#setup)",
    "",
  ].join("\r\n");
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
    sourceOnly: {},
  });
  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(sourcePath, source);
  const data = await loadProject(root);
  await assert.rejects(
    generate(data, async () => ({
      "docs/index.md": source.replace("make install", "make remove"),
    })),
    /Translation changed protected code blocks/u,
  );
  await assert.rejects(readFile(targetPath), { code: "ENOENT" });
  assert.equal(await generate(data, async (_locale, input) => input), 1);
  assert.equal(
    await readFile(targetPath, "utf8"),
    source.replaceAll("](/#setup)", "](/ko/#setup)"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("generation and the offline check protect indented and nested Markdown fences", async (t) => {
  const { root } = await project(t);
  const sourcePath = join(root, "docs/en/index.md");
  const targetPath = join(root, "docs/ko/index.md");
  await mkdir(join(root, "docs/en"), { recursive: true });
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  const containers = [
    { intro: "", opener: "", padding: "" },
    { intro: "", opener: " ", padding: " " },
    { intro: "", opener: "  ", padding: "  " },
    { intro: "", opener: "   ", padding: "   " },
    { intro: "100. List item\n\n", opener: "     ", padding: "     " },
    { intro: "> Quotation\n>\n", opener: ">   ", padding: "> " },
    { intro: "", opener: "> - > ", padding: ">   > " },
  ];
  const before = "[Before](/guide/)\n\n";
  const localizedBefore = "[Before](/ko/guide/)\n\n";
  const after = "[After](/guide_(notes)/original)\n";
  const blocks = [];
  for (const { intro, opener, padding } of containers) {
    for (const marker of ["```", "~~~"]) {
      const opening = marker + marker[0];
      const line = `${padding}value = 1`;
      const block = [
        `${opener}${opening}md`,
        line,
        `${padding}# Literal heading`,
        `${padding}[Literal](/guide/)`,
        `${padding}${marker}`,
        `${padding}[Still literal](/guide/)`,
        `${padding}${opening}${marker[0]}  `,
      ].join("\r\n");
      blocks.push({ text: `${intro}${block}\n\n`, line });
    }
  }
  const prose = [before, ...blocks.map(({ text }) => text), after].join("");
  const expected = prose
    .replace(before, localizedBefore)
    .replace(after, "[After](/ko/guide_(notes)/original)\n");
  await writeFile(sourcePath, prose);
  assert.equal(
    await generate(await loadProject(root), async (_locale, input) => input),
    1,
  );
  assert.equal(await readFile(targetPath, "utf8"), expected);
  const intact = check();
  assert.equal(intact.status, 0, intact.stderr);

  let offset = localizedBefore.length;
  for (const { text, line } of blocks) {
    const changed = text.replace(line, line.replace("1", "2"));
    await writeFile(
      targetPath,
      expected.slice(0, offset) +
        changed +
        expected.slice(offset + text.length),
    );
    const invalid = check();
    assert.equal(invalid.status, 1, invalid.stderr);
    assert.match(invalid.stderr, /Translation changed protected code blocks/u);
    offset += text.length;
  }

  await writeFile(targetPath, expected.replace("/original)", "/changed)"));
  const invalidLink = check();
  assert.equal(invalidLink.status, 1, invalidLink.stderr);
  assert.match(invalidLink.stderr, /Translation changed protected links/u);
});

test("generation and the offline check preserve multiline spans after escaped backticks", async (t) => {
  const { root } = await project(t);
  const sourcePath = join(root, "docs/en/index.md");
  const targetPath = join(root, "docs/ko/index.md");
  const source = [
    "An escaped \\` precedes `first line",
    "literal one [Example](/guide/)`.",
    "",
    "An escaped \\``` leaves a two-backtick opener",
    "literal two [Example](/guide/) ` \\``.",
    "",
    "See [Guide](/guide/).",
    "",
  ].join("\n");
  const expected = source.replace("[Guide](/guide/)", "[Guide](/ko/guide/)");
  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(sourcePath, source);
  assert.equal(
    await generate(await loadProject(root), async (_locale, input) => input),
    1,
  );
  assert.equal(await readFile(targetPath, "utf8"), expected);

  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const check = () =>
    spawnSync(process.execPath, [cli, "check"], {
      cwd: root,
      encoding: "utf8",
    });
  for (const line of ["literal one", "literal two"]) {
    await writeFile(targetPath, expected.replace(line, "changed"));
    const invalid = check();
    assert.equal(invalid.status, 1, invalid.stderr);
    assert.match(invalid.stderr, /Translation changed protected code spans/u);
  }
  await writeFile(targetPath, expected);
  const intact = check();
  assert.equal(intact.status, 0, intact.stderr);
});

test("fenced boundaries isolate multiline code spans and adjacent prose", () => {
  const source = [
    "Unmatched ` [Before](/guide/)",
    "~~~md",
    "`[Literal](/guide/)",
    "# Literal heading",
    "~~~~",
    "[After](/guide/)",
    "",
    "Inline ``[Multiline]",
    "[Still literal](/guide/) ` literal`` and [Prose](/guide/).",
  ].join("\n");
  const localized = source
    .replace("[Before](/guide/)", "[Before](/ko/guide/)")
    .replace("[After](/guide/)", "[After](/ko/guide/)")
    .replace("[Prose](/guide/)", "[Prose](/ko/guide/)");
  assert.equal(localizeLinks(source, "ko", "en"), localized);
  assert.throws(
    () =>
      validateTranslation(
        source,
        source.replace("literal``", "changed``"),
        true,
      ),
    /protected code spans/u,
  );

  const headings = "   ~~~\n## Literal\n   ~~~\n";
  validateTranslation(headings + "# Before\n", "# After\n" + headings, true);

  const unclosedQuote = "> ~~~md\n> [Literal](/guide/)\n[After](/guide/)\n";
  assert.equal(
    localizeLinks(unclosedQuote, "ko", "en"),
    unclosedQuote.replace("[After](/guide/)", "[After](/ko/guide/)"),
  );
});

test("HTML comment blocks cannot open Markdown fences", () => {
  const comment = "> <!--\n> ~~~\n> # Hidden\n> -->\n";
  const fence = "~~~md\n<!-- literal\n[Literal](/example)\n~~~\n";
  const source = comment + "[Guide](/guide) and `command`.\n\n" + fence;
  const translated = source.replace("[Guide]", "[Manuel]");
  validateTranslation(source, translated, true);
  assert.equal(
    localizeLinks(translated, "fr", "en"),
    translated.replace("[Manuel](/guide)", "[Manuel](/fr/guide)"),
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        translated.replace("literal", "changed"),
        true,
      ),
    /protected code blocks/u,
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        translated.replace("`command`", "`changed`"),
        true,
      ),
    /protected code spans/u,
  );
});

// The text of an HTML comment is not Markdown, so a link-like text inside it is
// not a link: nothing localizes, route-checks or protects it. The real link
// next to the comment keeps all three.
const COMMENT_LINKS = [
  ["block comment", "<!-- [draft](/not-a-page) -->\n\n[Guide](/guide)\n"],
  [
    "multiline block comment",
    "<!--\n[draft](/not-a-page)\n[ref]: /not-a-page\n<https://example.test/a>\n-->\n\n[Guide](/guide)\n",
  ],
  [
    "block comment in a quote",
    "> <!--\n> [draft](/not-a-page)\n> -->\n\n[Guide](/guide)\n",
  ],
  [
    "comment after the paragraph text",
    "Intro text\n<!-- [draft](/not-a-page) -->\n[Guide](/guide)\n",
  ],
  [
    "inline comment",
    "Text <!-- [draft](/not-a-page) --> and [Guide](/guide).\n",
  ],
  [
    "inline comment with backticks",
    "Text <!-- `[draft](/not-a-page) --> and [Guide](/guide) and `code`.\n",
  ],
  [
    "inline comment in a heading",
    "# Title <!-- [draft](/not-a-page) --> [Guide](/guide)\n",
  ],
];

test("HTML comment text is excluded from link scanning and routing", () => {
  for (const [name, text] of COMMENT_LINKS) {
    const localized = localizeLinks(text, "ko", "en");
    assert.equal(
      localized,
      text.replace("[Guide](/guide)", "[Guide](/ko/guide)"),
      name,
    );
    // The comment link is prose, so a translation can change or drop it.
    validateTranslation(text, text.replace("/not-a-page", "/other"), true);
    // The link next to the comment stays protected.
    assert.throws(
      () =>
        validateTranslation(text, text.replace("(/guide)", "(/other)"), true),
      /protected links/u,
      name,
    );
  }
});

// The lines of a CommonMark HTML block are raw HTML, so link-like text there
// is no link. Each case holds `[draft](/not-a-page)` inside a block and the
// real link `[Guide](/guide)` outside it.
const HTML_BLOCK_LINKS = [
  [
    "closing tag before the blank line",
    "<div>\n```\n</div>\n[draft](/not-a-page)\n\n# Title\n\n[Guide](/guide)\n",
  ],
  [
    "references and autolinks",
    "<div>\n[draft](/not-a-page)\n[ref]: /not-a-page\n<https://example.test/a>\n\n[Guide](/guide)\n",
  ],
  [
    "block that interrupts a paragraph",
    "[Guide](/guide)\n<section>\n[draft](/not-a-page)\n",
  ],
  [
    "whitespace-only blank line",
    "<div>\n[draft](/not-a-page)\n \t \n[Guide](/guide)\n",
  ],
  ["block quote exit", "> <div>\n> [draft](/not-a-page)\n[Guide](/guide)\n"],
  ["list exit", "- <div>\n  [draft](/not-a-page)\n[Guide](/guide)\n"],
  [
    "blank line in a list item",
    "- <div>\n  [draft](/not-a-page)\n\n  [Guide](/guide)\n",
  ],
  ["end of file", "[Guide](/guide)\n\n<div>\n[draft](/not-a-page)"],
  [
    "script with a blank line",
    "<script>\n\n[draft](/not-a-page)\n</script>\n[Guide](/guide)\n",
  ],
  [
    "text after a closing tag on its line",
    "<pre></pre> [draft](/not-a-page)\n[Guide](/guide)\n",
  ],
  ["processing instruction", "<?x\n[draft](/not-a-page) ?>\n[Guide](/guide)\n"],
  ["declaration", "<!X\n[draft](/not-a-page) >\n[Guide](/guide)\n"],
  ["CDATA", "<![CDATA[\n[draft](/not-a-page) ]]>\n[Guide](/guide)\n"],
  [
    "complete tag alone on its line",
    "<custom-el>\n[draft](/not-a-page)\n\n[Guide](/guide)\n",
  ],
];

test("link-like text inside a raw HTML block is not a link", () => {
  for (const [name, text] of HTML_BLOCK_LINKS) {
    assert.equal(
      localizeLinks(text, "ko", "en"),
      text.replace("[Guide](/guide)", "[Guide](/ko/guide)"),
      name,
    );
    validateTranslation(text, text.replace("/not-a-page", "/other"), true);
    assert.throws(
      () =>
        validateTranslation(text, text.replace("(/guide)", "(/other)"), true),
      /protected links/u,
      name,
    );
  }
  // `<divx>` is no block-level name. Followed by text it starts no block, and
  // alone on its line it cannot interrupt a paragraph.
  for (const text of [
    "<divx> [Guide](/guide)\n",
    "text\n<divx>\n[Guide](/guide)\n",
  ])
    assert.equal(
      localizeLinks(text, "ko", "en"),
      text.replace("(/guide)", "(/ko/guide)"),
      text,
    );
  // A heading, a link and a fence after the block keep their rules.
  const after =
    "<div>\n```\n[draft](/not-a-page)\n\n# Title {#id}\n\n[Guide](/guide)\n\n```md\n[Literal](/example)\n```\n";
  validateTranslation(after, after.replace("Title", "Titre"), true);
  assert.equal(
    localizeLinks(after, "ko", "en"),
    after.replace("(/guide)", "(/ko/guide)"),
  );
  assert.throws(
    () => validateTranslation(after, after.replace("{#id}", "{#other}"), true),
    /protected (heading IDs|placeholders)/u,
  );
  assert.throws(
    () => validateTranslation(after, after.replace("Literal", "Changed"), true),
    /protected code blocks/u,
  );
});

test("the route check skips link-like text inside a raw HTML block", async (t) => {
  const { root } = await project(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
    sourceOnly: {},
  });
  await mkdir(join(root, "docs/en"), { recursive: true });
  const source =
    "# Setup\n\n<div>\n[draft](/not-a-page)\n</div>\n\n[Home](/)\n";
  await writeFile(join(root, "docs/en/index.md"), source);
  assert.equal(
    await generate(await loadProject(root), async (_locale, input) => input),
    1,
  );
  assert.equal(
    await readFile(join(root, "docs/ko/index.md"), "utf8"),
    source.replace("[Home](/)", "[Home](/ko/)"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("comment-like text in an inline HTML tag starts no comment", () => {
  const source =
    'Read <span title="<!-- example">this</span> [Guide](/guide) <!-- real comment -->.';
  assert.equal(
    localizeLinks(source, "ko", "en"),
    source.replace("(/guide)", "(/ko/guide)"),
  );
  validateTranslation(source, source.replace("Read", "Lire"), true);
  assert.throws(
    () =>
      validateTranslation(source, source.replace("(/guide)", "(/other)"), true),
    /protected links/u,
  );
  // A tag that spans lines, a tag in a heading and an escaped `<` start no
  // comment either, and neither does a `<!--` inside a code span.
  for (const text of [
    "a <span\ntitle='<!--'> [Guide](/guide) <!-- [draft](/not-a-page) -->\n",
    '# <a title="<!--">T</a> [Guide](/guide) <!-- [draft](/not-a-page) -->\n',
    "a \\<!-- [Guide](/guide) -->\n",
    "Text `<!--` [Guide](/guide) <!-- [draft](/not-a-page) -->\n",
  ]) {
    assert.equal(
      localizeLinks(text, "ko", "en"),
      text.replace("(/guide)", "(/ko/guide)"),
      text,
    );
    validateTranslation(text, text.replace("/not-a-page", "/other"), true);
  }
  // A real comment that holds a tag stays one comment.
  const comment =
    'Text <!-- <b title="-->"> [Guide](/guide) <!-- <i> [draft](/not-a-page) -->\n';
  assert.equal(
    localizeLinks(comment, "ko", "en"),
    comment.replace("(/guide)", "(/ko/guide)"),
  );
});

test("link text after a comment still pairs and brackets in it do not", () => {
  const text =
    "Before <!-- [ --> [Guide](/guide)\n\nBefore <!-- ] --> [a](/example)\n";
  assert.equal(
    localizeLinks(text, "ko", "en"),
    "Before <!-- [ --> [Guide](/ko/guide)\n\nBefore <!-- ] --> [a](/ko/example)\n",
  );
  // `<!-->` and `<!--->` are complete comments, so a later `-->` closes nothing
  // and the link after them stays a link. A block comment line holds HTML up
  // to its end, so a link after `-->` on that line is not a link.
  const short = "A <!--> [Guide](/guide) <!---> [a](/example) -->\n";
  assert.equal(
    localizeLinks(short, "ko", "en"),
    "A <!--> [Guide](/ko/guide) <!---> [a](/ko/example) -->\n",
  );
  const line = "<!-- note --> [Guide](/guide)\n\n[a](/example)\n";
  assert.equal(
    localizeLinks(line, "ko", "en"),
    "<!-- note --> [Guide](/guide)\n\n[a](/ko/example)\n",
  );
  // A comment-like text inside a code span or fence is code, not a comment.
  const code =
    "`<!--` [Guide](/guide) `-->`\n\n```\n<!--\n```\n\n[a](/example)\n";
  assert.equal(
    localizeLinks(code, "ko", "en"),
    code
      .replace("(/guide)", "(/ko/guide)")
      .replace("(/example)", "(/ko/example)"),
  );
});

test("inline code spans stay within Markdown blocks", () => {
  for (const lines of [
    ["# Before `", "[Guide](/guide)", "## After `"],
    ["- Before `", "- [Guide](/guide)", "- After `"],
    ["Before `", "---", "[Guide](/guide)", "# After `"],
    ["> Before `", "---", "[Guide](/guide)", "After `"],
    ["Before `", "* * *", "[Guide](/guide)", "After `"],
  ]) {
    const source = lines.join("\r\n");
    const translated = source.replace("[Guide]", "[Manuel]");
    validateTranslation(source, translated, true);
    assert.equal(
      localizeLinks(translated, "fr", "en"),
      translated.replace("[Manuel](/guide)", "[Manuel](/fr/guide)"),
    );
  }
  const multiline =
    "> Inline `command\r\ncontinuation [Literal](/example)`\r\n> ===\r\n";
  assert.equal(localizeLinks(multiline, "fr", "en"), multiline);
  assert.throws(
    () =>
      validateTranslation(
        multiline,
        multiline.replace("continuation", "suite"),
        true,
      ),
    /protected code spans/u,
  );
});

test("link with title containing one backtick followed by a real code span", () => {
  const source = 'See [a](/shared "has ` tick") and `code` here.';
  assert.equal(
    localizeLinks(source, "ko", "en"),
    'See [a](/ko/shared "has ` tick") and `code` here.',
  );
  validateTranslation(source, source.replace("See", "Voir"), true);
  assert.throws(
    () =>
      validateTranslation(source, source.replace("/shared", "/other"), true),
    /protected links/u,
  );
  assert.throws(
    () =>
      validateTranslation(source, source.replace("`code`", "`other`"), true),
    /protected code spans/u,
  );
  // A backtick in an angle destination or a parenthesized title is not a span.
  const destination = "See [a](</a`b> 'x`y') and `code` here.";
  assert.equal(
    localizeLinks(destination, "ko", "en"),
    "See [a](</ko/a`b> 'x`y') and `code` here.",
  );
  assert.throws(
    () =>
      validateTranslation(
        destination,
        destination.replace("`code`", "`z`"),
        true,
      ),
    /protected code spans/u,
  );
  // Code spans in link text keep precedence, and bracket text in a real span
  // does not form a link.
  const control = 'Run `[a](/shared "x`)` then [b](/shared) done.';
  assert.equal(
    localizeLinks(control, "ko", "en"),
    'Run `[a](/shared "x`)` then [b](/ko/shared) done.',
  );
  const text = 'A [x `y](/shared "t`") z';
  assert.equal(localizeLinks(text, "ko", "en"), text);
});

// A route is the destination that a Markdown renderer makes of the written
// spelling, and the localizer keeps the written spelling.
test("route identity reads Markdown escapes, character references and percent escapes", () => {
  const cases = [
    ["/a\\(b\\)c", "/a(b)c"],
    ["/a&amp;b", "/a&b"],
    ["/a&#38;b", "/a&b"],
    ["/a&#x26;b", "/a&b"],
    ["/a&lpar;b&rpar;c", "/a(b)c"],
    ["/pricing/100%", "/pricing/100%"],
    ["/pricing/100%25", "/pricing/100%"],
    ["/a%20b", "/a b"],
    // A backslash before `&` keeps the `&amp;` text, so it names another route.
    ["/a\\&amp;b", "/a&amp;b"],
    // A reference that the table or the syntax does not know stays literal.
    ["/a&unknown;b", "/a&unknown;b"],
    // An invalid UTF-8 percent run stays literal instead of throwing.
    ["/a%FFb", "/a%FFb"],
    // The renderer reads a numeric reference to a NUL as U+FFFD.
    ["/a&#0;b", "/a�b"],
  ];
  for (const [written, route] of cases) {
    const preserved = new Set([route]);
    for (const link of [
      `[A](${written})`,
      `[A](<${written}>)`,
      `[A]: ${written}\n`,
      `[A]: <${written}>\n`,
      `[A](${written}?q=1#top "T")`,
    ]) {
      assert.equal(localizeLinks(link, "ko", "en", preserved), link, link);
      assert.equal(
        localizeLinks(link, "ko", "en"),
        link.replace(written, `/ko${written}`),
        link,
      );
    }
  }
  // A route that the escapes do not reach is localized with its spelling kept.
  const unknown = "[A](/other\\(b\\)) [B](/other&amp;b) [C](/pricing/100%)";
  assert.equal(
    localizeLinks(unknown, "ko", "en", new Set(["/a(b)c", "/a&b"])),
    "[A](/ko/other\\(b\\)) [B](/ko/other&amp;b) [C](/ko/pricing/100%)",
  );
  assert.equal(
    localizeLinks("[A](/a\\(b\\)c)", "ko", "en", new Set(["/a\\(b\\)c"])),
    "[A](/ko/a\\(b\\)c)",
  );
  // A frontmatter value is YAML, not Markdown: only percent escapes decode.
  const yamlLink = "---\nhero:\n  actions:\n    - { link: /a&amp;b }\n---\n";
  assert.equal(
    localizeLinks(yamlLink, "ko", "en", new Set(["/a&b"])),
    yamlLink.replace("/a&amp;b", "/ko/a&amp;b"),
  );
  assert.equal(
    localizeLinks(yamlLink, "ko", "en", new Set(["/a&amp;b"])),
    yamlLink,
  );
});

test("a double-quoted YAML link is classified by its decoded value", () => {
  const front = (link) =>
    `---\nhero:\n  actions:\n    - { link: ${link} }\n---\n`;
  for (const slash of ["/", "\\/", "\\x2f", "\\u002f", "\\U0000002f"]) {
    const source = front(`"${slash}guide?q=1#part"`);
    assert.equal(
      localizeLinks(source, "ko", "en"),
      front(`"/ko${slash}guide?q=1#part"`),
      slash,
    );
    // The preserved route is compared in decoded form.
    assert.equal(
      localizeLinks(source, "ko", "en", new Set(["/guide"])),
      source,
      slash,
    );
  }
  // An escaped quote does not end the scalar, so the route is still found.
  assert.equal(
    localizeLinks(front('"\\/a\\"b"'), "ko", "en"),
    front('"/ko\\/a\\"b"'),
  );
  // A protocol-relative value, escaped or not, and an invalid escape are not
  // document routes.
  for (const link of ['"//host/a"', '"\\/\\/host/a"', '"\\x2f\\x2fhost"']) {
    assert.equal(localizeLinks(front(link), "ko", "en"), front(link), link);
  }
  assert.equal(
    localizeLinks(front('"\\/a\\q"'), "ko", "en"),
    front('"\\/a\\q"'),
  );
});

test("literal backticks in link destinations stay in the localized destination", () => {
  for (const [source, localized] of [
    ["[A](/`a`)", "[A](/ko/`a`)"],
    ["[A](</`a`>)", "[A](</ko/`a`>)"],
    ["[A](/a`b`c)", "[A](/ko/a`b`c)"],
    ["[A](</a`b`c>)", "[A](</ko/a`b`c>)"],
    ["[A]: </`a`>\n", "[A]: </ko/`a`>\n"],
    // A real code span stays code, so the link inside it is not rewritten.
    ["`[A](/guide)` [B](/guide)", "`[A](/guide)` [B](/ko/guide)"],
  ]) {
    const result = localizeLinks(source, "ko", "en");
    assert.equal(result, localized, source);
    assert.equal(result.includes("\u0000"), false, source);
  }
});

test("link destination scanning composes with reference definitions", () => {
  // A reference definition that starts a paragraph keeps being localized,
  // while a backtick in a later inline link title does not open a code span.
  const source =
    '[ref]: /shared "t`x"\n\nSee [a](/shared "has ` tick") and `code` here.';
  const expected =
    '[ref]: /ko/shared "t`x"\n\nSee [a](/ko/shared "has ` tick") and `code` here.';
  assert.equal(localizeLinks(source, "ko", "en"), expected);
  validateTranslation(source, source.replace("See", "Voir"), true);
  assert.throws(
    () =>
      validateTranslation(source, source.replace("`code`", "`other`"), true),
    /protected code spans/u,
  );
});

test("a bare reference destination with an unmatched parenthesis is prose", () => {
  // CommonMark requires balanced unescaped parentheses in a bare destination.
  for (const line of ["[guide]: /guide)", "[guide]: /guide("]) {
    const source = `${line}\n`;
    assert.equal(localizeLinks(source, "ko", "en"), source);
    validateTranslation(source, source, true);
  }
  for (const [line, expected] of [
    ["[guide]: /guide_(v2)", "[guide]: /ko/guide_(v2)"],
    ["[guide]: /guide\\(", "[guide]: /ko/guide\\("],
    ["[guide]: /guide\\)", "[guide]: /ko/guide\\)"],
    ["[guide]: </guide(>", "[guide]: </ko/guide(>"],
  ]) {
    assert.equal(localizeLinks(`${line}\n`, "ko", "en"), `${expected}\n`);
  }
});

test("a reference definition title never pairs with a code span delimiter after it", () => {
  // The title backtick is literal text, so the span in the next line stays
  // protected: changing its code fails and translating the prose passes.
  const source = '[help]: /filename "tick ` example"\nRun `first.exe`.';
  assert.throws(
    () =>
      validateTranslation(
        source,
        source.replace("first.exe", "second.exe"),
        true,
      ),
    /protected code spans/u,
  );
  validateTranslation(source, source.replace("Run", "Lance"), true);
  // Every title form behaves the same, also after a blank line and after a
  // run of definitions.
  for (const definition of [
    '[help]: /filename "tick ` example"',
    "[help]: /filename 'tick ` example'",
    "[help]: /filename (tick ` example)",
    '[help]: </file name> "tick ` example"',
    '[help]:\n  /filename\n  "tick ` example"',
    '[other]: /other\n[help]: /filename "tick ` example"',
    '> [help]: /filename "tick ` example"\n> Run `first.exe`.',
  ]) {
    const paragraph = definition.includes("Run `first.exe`")
      ? definition
      : `${definition}\nRun \`first.exe\`.`;
    assert.throws(
      () =>
        validateTranslation(
          paragraph,
          paragraph.replace("first.exe", "second.exe"),
          true,
        ),
      /protected code spans/u,
      definition,
    );
    validateTranslation(paragraph, paragraph.replace("Run", "Lance"), true);
  }
  // A line that is not a definition stays inline content, so its backtick
  // still pairs with the delimiter that follows it.
  const prose = 'Text\n[help]: /filename "tick ` example"\nRun `first.exe`.';
  validateTranslation(prose, prose.replace("first.exe", "second.exe"), true);
});

test("backticks in a reference definition title are literal text", () => {
  // The title text belongs to the definition, so a translated title with
  // other backtick content is accepted for every title delimiter.
  for (const [open, close] of [
    ['"', '"'],
    ["'", "'"],
    ["(", ")"],
  ]) {
    const source = `[help]: /help ${open}Call \`Settings\` now${close}\n\n[Help][help]`;
    const target = source.replace(
      "Call `Settings` now",
      "Abre `Configuración`",
    );
    validateTranslation(source, target, true);
    validateTranslation(source, source.replace("[Help]", "[Ayuda]"), true);
    assert.throws(
      () =>
        validateTranslation(source, source.replace("/help", "/other"), true),
      /protected links/u,
    );
  }
  // Code after the definition keeps its protection next to a translated title.
  const source = '[help]: /help "Call `Settings` now"\nRun `first.exe`.';
  const target = source.replace("Call `Settings` now", "Abre `Configuración`");
  validateTranslation(source, target, true);
  assert.throws(
    () =>
      validateTranslation(
        source,
        target.replace("first.exe", "second.exe"),
        true,
      ),
    /protected code spans/u,
  );
});

test("a backtick in an inline HTML tag never pairs with a code span delimiter", () => {
  // The quoted attribute backtick is part of the tag, so the span after the
  // tag stays protected: changing its code fails and translating prose passes.
  const source = 'x <a title="`">then</a> `a.exe`';
  assert.throws(
    () => validateTranslation(source, source.replace("a.exe", "b.exe"), true),
    /protected code spans/u,
  );
  validateTranslation(source, source.replace("then", "puis"), true);
  validateTranslation(source, source.replace("x <a", "y <a"), true);
  for (const tag of [
    '<a title="`">',
    "<a title='`'>",
    '<img alt="`" src="/a.png" />',
    '<span\n  data-x="`">',
    '<br class="a`b" data-y>',
    "<a data-x=y title='`'>",
    "</a >",
  ]) {
    const paragraph = `Before ${tag} then \`a.exe\` after.`;
    validateTranslation(paragraph, paragraph.replace("then", "puis"), true);
    if (tag.includes("`")) {
      assert.throws(
        () =>
          validateTranslation(
            paragraph,
            paragraph.replace("a.exe", "b.exe"),
            true,
          ),
        /protected code spans/u,
        tag,
      );
    }
  }
  // A closing tag takes no attributes, and a lone `<` is not a tag, so the
  // backtick pairs with the next delimiter as before.
  for (const [text, from, to] of [
    ['x </a title="`"> `a.exe`', '">', '"!>'],
    ["x <3 `a.exe` y", "a.exe", "b.exe"],
  ]) {
    assert.throws(
      () => validateTranslation(text, text.replace(from, to), true),
      /protected code spans/u,
      text,
    );
  }
  // A span that opens before the tag keeps its precedence over the tag.
  const spanFirst = 'Use `<a title="` and `x`.';
  assert.throws(
    () => validateTranslation(spanFirst, spanFirst.replace("`x`", "`y`"), true),
    /protected code spans/u,
  );
  validateTranslation(spanFirst, spanFirst.replace("Use", "Utilisez"), true);
  // Inline links and reference definitions keep their destination and title
  // protection next to an HTML tag.
  const mixed =
    'See <b title="`">[a](/shared "t`")</b> and `code`.\n\n[ref]: /shared "t`x"\n';
  validateTranslation(mixed, mixed.replace("See", "Voir"), true);
  assert.throws(
    () => validateTranslation(mixed, mixed.replace("`code`", "`other`"), true),
    /protected code spans/u,
  );
  assert.throws(
    () => validateTranslation(mixed, mixed.replace("/shared", "/other"), true),
    /protected links/u,
  );
});

test("a backtick in an autolink destination never pairs with a code span delimiter", () => {
  // The autolink destination holds a raw backtick that is part of the link, so
  // the code span after it stays protected: changing its code or the
  // destination fails and translating prose passes.
  const source = "<https://example.com/`x> Use `flag` here.";
  validateTranslation(source, source.replace("Use", "Utilisez"), true);
  validateTranslation(source, source.replace("here", "ici"), true);
  assert.throws(
    () =>
      validateTranslation(source, source.replace("`flag`", "`other`"), true),
    /protected code spans/u,
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        source.replace("example.com", "example.org"),
        true,
      ),
    /protected links/u,
  );
  // A backtick in an email or other URI autolink is skipped the same way.
  for (const autolink of ["<a`b@example.com>", "<mailto:a`b@example.com>"]) {
    const paragraph = `${autolink} Use \`flag\` here.`;
    validateTranslation(paragraph, paragraph.replace("Use", "Utilisez"), true);
    assert.throws(
      () =>
        validateTranslation(
          paragraph,
          paragraph.replace("`flag`", "`other`"),
          true,
        ),
      /protected code spans/u,
      autolink,
    );
  }
  // Control: an encoded backtick is not a delimiter either way.
  const encoded = "<https://example.com/%60x> Use `flag` here.";
  validateTranslation(encoded, encoded.replace("Use", "Utilisez"), true);
  assert.throws(
    () =>
      validateTranslation(encoded, encoded.replace("`flag`", "`other`"), true),
    /protected code spans/u,
  );
  // Angle-bracket text that is not an autolink (a space) is prose, so its
  // backtick still pairs with the next delimiter.
  const notAutolink = "<https://example.com/ `x> Use `flag` here.";
  assert.throws(
    () =>
      validateTranslation(
        notAutolink,
        notAutolink.replace("Use", "Utilisez"),
        true,
      ),
    /protected code spans/u,
  );
  // A span that opens before the autolink keeps its precedence, so the
  // autolink-like text inside it is code.
  const spanFirst = "Use `<https://example.com/` and `x`.";
  assert.throws(
    () => validateTranslation(spanFirst, spanFirst.replace("`x`", "`y`"), true),
    /protected code spans/u,
  );
  assert.throws(
    () =>
      validateTranslation(
        spanFirst,
        spanFirst.replace("example.com", "example.org"),
        true,
      ),
    /protected code spans/u,
  );
  validateTranslation(spanFirst, spanFirst.replace("Use", "Utilisez"), true);
});

// Every block scalar style holds a `link:` line as prose; the real link fields
// around them are the controls.
const BLOCK_SCALAR_FRONTMATTER = [
  "---",
  "pageType: home",
  "literal: |",
  "  Intro",
  "  link: /literal",
  "  # link: /literal-comment",
  "folded: >",
  "  link: /folded",
  "strip: |-",
  "  link: /strip",
  "keep: |+",
  "  link: /keep",
  "",
  "indent: |2",
  "    link: /indent",
  "foldedStrip: >-",
  "  link: /folded-strip",
  "commented: | # trailing comment",
  "  link: /commented",
  "tagged: !!str |",
  "  link: /tagged",
  "hero:",
  "  actions:",
  "    - text: Mapping",
  "      description: |",
  "        link: /sequence-mapping",
  "      link: /guide",
  "    - |",
  "      link: /sequence-scalar",
  "    - { text: Flow, link: /guide }",
  '    - { "link": "/guide" }',
  "  link: /guide # control after the scalars",
  "---",
  "# Home",
  "",
].join("\n");

test("YAML block scalar prose is not rewritten or validated as a link field", () => {
  const source = BLOCK_SCALAR_FRONTMATTER;
  const localized = localizeLinks(source, "ko", "en");
  // Only the real fields change, and the parsed prose is identical.
  assert.equal(
    localized,
    source
      .replace("      link: /guide\n", "      link: /ko/guide\n")
      .replace(
        "{ text: Flow, link: /guide }",
        "{ text: Flow, link: /ko/guide }",
      )
      .replace('{ "link": "/guide" }', '{ "link": "/ko/guide" }')
      .replace("link: /guide # control", "link: /ko/guide # control"),
  );
  const before = yaml.load(source.split("---\n")[1]);
  const after = yaml.load(localized.split("---\n")[1]);
  for (const key of [
    "literal",
    "folded",
    "strip",
    "keep",
    "indent",
    "foldedStrip",
    "commented",
    "tagged",
  ])
    assert.equal(after[key], before[key], key);
  assert.equal(after.hero.actions[0].description, "link: /sequence-mapping\n");
  assert.equal(after.hero.actions[1], "link: /sequence-scalar\n");
  assert.equal(after.hero.actions[0].link, "/ko/guide");
  assert.equal(after.hero.actions[2].link, "/ko/guide");
  assert.equal(after.hero.actions[3].link, "/ko/guide");
  assert.equal(after.hero.link, "/ko/guide");
  validateTranslation(localized, localized, true);
});

// A quote opens a YAML quoted scalar only where a scalar starts. A literal
// quote inside a plain scalar must not hide the link fields after it.
const PLAIN_QUOTE_DESCRIPTIONS = [
  "The symbol shows a single quote '",
  'The symbol shows a double quote "',
  "It's a 'plain' scalar with 'quotes'",
  "Mixed \" and ' marks",
  "Quote at end of text '",
];

test("a literal quote in a plain YAML scalar keeps later link fields localized", () => {
  for (const description of PLAIN_QUOTE_DESCRIPTIONS) {
    const source = `---\ndescription: ${description}\nlink: /guide\n---\n# Home\n`;
    // The input is valid YAML that reads the description as plain text.
    assert.equal(yaml.load(source.split("---\n")[1]).description, description);
    const localized = localizeLinks(source, "ko", "en");
    assert.equal(
      localized,
      source.replace("link: /guide", "link: /ko/guide"),
      description,
    );
    const after = yaml.load(localized.split("---\n")[1]);
    assert.equal(after.description, description);
    assert.equal(after.link, "/ko/guide");
  }
  // The same holds in sequence entries, nested mappings and flow mappings.
  const nested = [
    "---",
    "hero:",
    "  actions:",
    "    - text: Plain",
    "      description: The symbol shows a single quote '",
    "      link: /guide",
    "    - { text: Flow ', link: /guide }",
    "    - - nested ' item",
    "  link: /guide",
    "---",
    "",
  ].join("\n");
  const localizedNested = localizeLinks(nested, "ko", "en");
  assert.equal(
    localizedNested,
    nested.replaceAll("link: /guide", "link: /ko/guide"),
  );
  const parsed = yaml.load(localizedNested.split("---\n")[1]);
  assert.equal(parsed.hero.actions[0].link, "/ko/guide");
  assert.equal(parsed.hero.actions[1].link, "/ko/guide");
  assert.equal(parsed.hero.link, "/ko/guide");
});

test("actual quoted YAML scalars still hide link-like text and keep their links", () => {
  const source = [
    "---",
    "single: 'it''s a quote",
    "  link: /single-multiline",
    "  end'",
    'double: "multi',
    "  link: /double-multiline",
    '  end"',
    "tagged: !!str 'link: /tagged'",
    'anchored: &anchor "link: /anchored"',
    "list:",
    "  - 'link: /entry'",
    '  - "link: /entry-double"',
    "flow: ['a, link: /flow', \"b\", { k: 'link: /flow-map' }]",
    "'quoted key': 'link: /quoted-key'",
    "description: A plain value without a quote",
    "link: /guide",
    "---",
    "[Guide](/guide)",
    "",
  ].join("\n");
  assert.equal(
    localizeLinks(source, "ko", "en"),
    source
      .replace("link: /guide\n---", "link: /ko/guide\n---")
      .replace("[Guide](/guide)", "[Guide](/ko/guide)"),
  );
});

test("the controls without a literal quote keep localizing a following link", () => {
  // The control without the literal quote and the actual quoted value.
  for (const description of [
    "The symbol shows a single quote",
    "'The symbol shows a single quote'",
    '"The symbol shows a single quote"',
  ]) {
    const source = `---\ndescription: ${description}\nlink: /guide\n---\n`;
    assert.equal(
      localizeLinks(source, "ko", "en"),
      source.replace("link: /guide", "link: /ko/guide"),
      description,
    );
  }
});

test("Markdown frontmatter preserves sequence and mapping shapes", () => {
  const source = `---
features:
  - title: Fast
    link: https://example.com
    description: "Read https://example.test/guide"
    options:
      - {}
    badges: []
    metadata: {}
---
`;
  const target = source.replace("Fast", "빠름").replace("Read", "읽기");
  validateTranslation(source, target, true);
  for (const [from, to] of [
    ["- title: 빠름", "0:\n    title: 빠름"],
    ["- {}", "0: {}"],
    ["    badges: []\n", ""],
    ["metadata: {}", "metadata: []"],
    ["https://example.com", "https://example.org"],
  ]) {
    assert.throws(
      () => validateTranslation(source, target.replace(from, to), true),
      /protected frontmatter/u,
    );
  }
  assert.throws(
    () =>
      validateTranslation(
        source,
        target.replace(
          "https://example.test/guide",
          "https://example.test/help",
        ),
        true,
      ),
    /protected bare URLs/u,
  );
});

test("Markdown frontmatter compares mapping keys without regard to order", () => {
  const source = `---
title: Guide
description: Read the guide
hero:
  name: Start
  link: /guide
items:
  - title: First
    link: /first
  - title: Second
    link: /second
---
`;
  const reordered = `---
description: 가이드를 읽으세요
title: 가이드
items:
  - link: /first
    title: 첫째
  - link: /second
    title: 둘째
hero:
  link: /guide
  name: 시작
---
`;
  validateTranslation(source, reordered, true);
  for (const [from, to] of [
    ["title: 가이드\n", "title: 가이드\nextra: value\n"],
    ["title: 가이드\n", ""],
    ["  link: /guide\n", "  link: /guide\n  extra: value\n"],
    ["  link: /guide\n", "  link: /other\n"],
    [
      "  - link: /first\n    title: 첫째\n  - link: /second\n    title: 둘째\n",
      "  - link: /second\n    title: 둘째\n  - link: /first\n    title: 첫째\n",
    ],
    [
      "  - link: /first\n    title: 첫째\n  - link: /second\n    title: 둘째\n",
      "  link: /first\n  title: 첫째\n",
    ],
  ]) {
    assert.throws(
      () => validateTranslation(source, reordered.replace(from, to), true),
      /protected frontmatter/u,
    );
  }
});

test("Markdown frontmatter preserves timestamps and quoted dates", () => {
  const source = `---
title: News
date: 2026-11-28
quoted: "2026-11-28"
items:
  - updated: 2026-11-29
---
`;
  const target = source.replace("News", "소식");
  validateTranslation(source, target, true);
  for (const [from, to] of [
    ["date: 2026-11-28", "date: 2025-01-02"],
    ["date: 2026-11-28\n", ""],
    ["date: 2026-11-28", 'date: "2026-11-28"'],
    ['quoted: "2026-11-28"', "quoted: 2026-11-28"],
    ['quoted: "2026-11-28"', 'quoted: "2025-01-02"'],
    ["updated: 2026-11-29", "updated: 2026-11-30"],
    ["- updated: 2026-11-29", "- {}"],
  ]) {
    assert.throws(
      () => validateTranslation(source, target.replace(from, to), true),
      /protected frontmatter/u,
    );
  }
});

test("generation discovers new Markdown pages and detects missing translated pages", async (t) => {
  const data = await project(t);
  const source = "# Guide\n\nRead [Services](/services/).\n";
  await mkdir(join(data.root, "docs/en/guide"), { recursive: true });
  await writeFile(join(data.root, "docs/en/guide/start.md"), source);
  let next = await loadProject(data.root);
  assert.equal((await inspect(next)).pending.length, 1);
  await generate(next, async (_locale, input) =>
    Object.fromEntries(
      Object.entries(input).map(([key, value]) => [
        key,
        value.replace("# Guide", "# Translated"),
      ]),
    ),
  );
  const outputPath = join(data.root, "docs/ko/guide/start.md");
  assert.match(await readFile(outputPath, "utf8"), /\/ko\/services\//u);
  assert.deepEqual((await inspect(await loadProject(data.root))).issues, []);
  for (const formattedSource of [
    `\n${source}\n`,
    source.replaceAll("\n", "\r\n"),
  ]) {
    await writeFile(join(data.root, "docs/en/guide/start.md"), formattedSource);
    assert.deepEqual((await inspect(await loadProject(data.root))).issues, []);
  }
  await rm(outputPath);
  assert.equal((await inspect(await loadProject(data.root))).pending.length, 1);
});

test("generation preserves literal catalog paths and localizes Markdown links", async (t) => {
  const { root } = await project(t);
  await writeJson(join(root, "i18n/messages/en.json"), {
    greeting: "Hello {name}",
    settings: "link: /settings",
    percent: "link: /settings/%",
  });
  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(
    join(root, "docs/en/index.md"),
    "# Guide\n\n[Settings](/settings)\n",
  );

  const data = await loadProject(root);
  assert.equal(await generate(data, async (_locale, input) => input), 3);
  const catalog = JSON.parse(
    await readFile(join(root, "i18n/messages/ko.json"), "utf8"),
  );
  assert.equal(catalog.settings, "link: /settings");
  assert.equal(catalog.percent, "link: /settings/%");
  assert.equal(
    await readFile(join(root, "docs/ko/index.md"), "utf8"),
    "# Guide\n\n[Settings](/ko/settings)\n",
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("authorization uses stable host, PKCE and issued registration on return", () => {
  const transaction = {
    state: "random-state",
    nonce: "random-nonce",
    verifier: "random-verifier",
  };
  let url = new URL(
    authorizationUrl(
      {},
      "urn:uuid:host",
      "http://127.0.0.1:1234/auth/callback",
      transaction,
    ),
  );
  assert.equal(url.searchParams.get("client_id"), "dynamic_agent_client");
  assert.equal(url.searchParams.get("ext_agent_host_id"), "urn:uuid:host");
  assert.equal(url.searchParams.get("code_challenge_method"), "S256");
  assert.notEqual(url.searchParams.get("code_challenge"), transaction.verifier);
  assert.equal(url.searchParams.get("nonce"), transaction.nonce);
  url = new URL(
    authorizationUrl(
      { clientId: "issued", idToken: "hint" },
      "urn:uuid:host",
      "http://127.0.0.1:4321/auth/callback",
      transaction,
    ),
  );
  assert.equal(url.searchParams.get("client_id"), "issued");
  assert.equal(url.searchParams.has("agent_name_hint"), false);
  assert.equal(url.searchParams.get("id_token_hint"), "hint");
});

test("callback rejects mismatched state, denial, missing code and changed registration", () => {
  const callback = (query) =>
    new URL(`http://127.0.0.1/auth/callback?${query}`);
  assert.throws(
    () => validateCallback(callback("state=bad&code=c&client_id=issued"), "s"),
    /state/u,
  );
  assert.throws(
    () => validateCallback(callback("state=s&error=access_denied"), "s"),
    /declined/u,
  );
  assert.throws(
    () => validateCallback(callback("state=s&code=c"), "s"),
    /client ID/u,
  );
  assert.throws(
    () => validateCallback(callback("state=s&client_id=issued"), "s"),
    /code/u,
  );
  assert.throws(
    () =>
      validateCallback(
        callback("state=s&code=c&client_id=other"),
        "s",
        "issued",
      ),
    /client ID/u,
  );
  assert.deepEqual(
    validateCallback(callback("state=s&code=c"), "s", "issued"),
    { code: "c", clientId: "issued" },
  );
});

test("loopback callback receives consent once and rejects unrelated paths", async (t) => {
  const listener = await callbackListener("s", undefined, 1000);
  t.after(() => listener.close());
  assert.equal(
    (await fetch(listener.redirectUri.replace("/auth/callback", "/other")))
      .status,
    404,
  );
  assert.equal(
    (await fetch(`${listener.redirectUri}?state=s&code=c&client_id=issued`))
      .status,
    200,
  );
  assert.deepEqual(await listener.result, { code: "c", clientId: "issued" });
});

test("login validates identity before activation and reuses registered host across restarts", async (t) => {
  const directory = await temporary(t);
  let nonce;
  let host;
  const client = new ChatGPT({
    directory,
    fetcher: async () =>
      Response.json({
        access_token: "access",
        refresh_token: "refresh",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: "chatgpt.tokens.use.direct",
      }),
    verify: async (_token, id, actualNonce) => {
      assert.equal(id, "issued");
      assert.equal(actualNonce, nonce);
      return { sub: "subject" };
    },
  });
  await client.run(async (auth) => {
    await auth.login(undefined, {
      browser: async (link) => {
        const url = new URL(link);
        nonce = url.searchParams.get("nonce");
        await fetch(
          `${url.searchParams.get("redirect_uri")}?state=${url.searchParams.get("state")}&code=c&client_id=issued`,
        );
      },
    });
    host = auth.state.hostId;
    assert.equal(await auth.accessToken(), "access");
    if (process.platform !== "win32")
      assert.equal(
        (await stat(join(directory, "auth.json"))).mode & 0o777,
        0o600,
      );
  });
  await new ChatGPT({ directory }).run(async (auth) =>
    assert.equal(auth.state.hostId, host),
  );
});

test(
  "login exchanges the code while the browser opener is still running",
  { timeout: 5000 },
  async (t) => {
    const { promise: browserOpened, resolve: openBrowser } =
      Promise.withResolvers();
    const client = new ChatGPT({
      directory: await temporary(t),
      fetcher: async (_url, { body }) => {
        assert.equal(body.get("code"), "c");
        return Response.json({
          access_token: "access",
          id_token: "signed",
          token_type: "Bearer",
          expires_in: 3600,
          scope: "chatgpt.tokens.use.direct",
        });
      },
      verify: async () => ({ sub: "subject" }),
    });
    const login = client.run((auth) =>
      auth.login(undefined, {
        browser: (link) => {
          openBrowser(new URL(link));
          return new Promise(() => {});
        },
        callbackTimeoutMs: 3000,
      }),
    );
    const url = await browserOpened;
    const callback = new URL(url.searchParams.get("redirect_uri"));
    callback.search = new URLSearchParams({
      state: url.searchParams.get("state"),
      code: "c",
      client_id: "issued",
    });
    assert.equal((await fetch(callback)).status, 200);
    await login;
    await client.run(async (auth) => {
      assert.equal(await auth.accessToken(), "access");
    });
  },
);

test(
  "login timeout releases the lock while the browser opener is still running",
  { timeout: 5000 },
  async (t) => {
    const directory = await temporary(t);
    const client = new ChatGPT({ directory });
    let redirect;
    const { promise: opening, reject: rejectBrowser } = Promise.withResolvers();
    await assert.rejects(
      client.run((auth) =>
        auth.login(undefined, {
          browser: (link) => {
            redirect = new URL(link).searchParams.get("redirect_uri");
            return opening;
          },
          callbackTimeoutMs: 20,
        }),
      ),
      /sign-in timed out/u,
    );
    assert.ok(redirect);
    await assert.rejects(
      fetch(redirect),
      (error) => error.cause?.code === "ECONNREFUSED",
    );
    await new ChatGPT({ directory }).run(() => {});
    rejectBrowser(new Error("Late browser launch failure"));
  },
);

test("login reports a browser launch failure before the callback", async (t) => {
  const directory = await temporary(t);
  const client = new ChatGPT({ directory });
  const launchError = new Error("Browser launch failed");
  await assert.rejects(
    client.run((auth) =>
      auth.login(undefined, {
        browser: () => {
          throw launchError;
        },
        callbackTimeoutMs: 1000,
      }),
    ),
    launchError,
  );
  await new ChatGPT({ directory }).run(() => {});
});

async function sendLoginCallback(link, issuedClientId) {
  const authorization = new URL(link);
  const callback = new URL(authorization.searchParams.get("redirect_uri"));
  callback.searchParams.set("state", authorization.searchParams.get("state"));
  callback.searchParams.set("code", "c");
  if (issuedClientId) callback.searchParams.set("client_id", issuedClientId);
  assert.equal((await fetch(callback)).status, 200);
}

test("login retry reuses the registration saved before a failed exchange", async (t) => {
  const directory = await temporary(t);
  const options = {
    directory,
    verify: async () => ({ sub: "subject" }),
  };
  let host;
  const firstClient = new ChatGPT({
    ...options,
    fetcher: async () => new Response(null, { status: 503 }),
  });
  await assert.rejects(
    firstClient.run((auth) =>
      auth.login(undefined, {
        browser: async (link) => {
          const url = new URL(link);
          assert.equal(
            url.searchParams.get("client_id"),
            "dynamic_agent_client",
          );
          host = url.searchParams.get("ext_agent_host_id");
          await sendLoginCallback(link, "issued");
        },
        callbackTimeoutMs: 1000,
      }),
    ),
    /HTTP 503/u,
  );
  const pending = JSON.parse(
    await readFile(join(directory, "auth.json"), "utf8"),
  );
  assert.equal(pending.active, null);
  const [id] = Object.keys(pending.profiles);
  assert.deepEqual(pending.profiles, { [id]: { clientId: "issued" } });
  const retryClient = new ChatGPT({
    ...options,
    fetcher: async (_url, { body }) => {
      assert.equal(body.get("client_id"), "issued");
      return Response.json({
        access_token: "access",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: "chatgpt.tokens.use.direct",
      });
    },
  });
  await retryClient.run(async (auth) => {
    await auth.login(undefined, {
      browser: async (link) => {
        const url = new URL(link);
        assert.equal(url.searchParams.get("client_id"), "issued");
        assert.equal(url.searchParams.get("ext_agent_host_id"), host);
        await sendLoginCallback(link);
      },
      callbackTimeoutMs: 1000,
    });
    assert.equal(auth.state.active, id);
    assert.deepEqual(Object.keys(auth.state.profiles), [id]);
  });
});

// Loopback fixture for the active-profile rules of login. The fetcher answers
// the token exchange with the scope the test sets in `grant.scope`.
const IDENTITY_ONLY = "openid profile";
const PLAN_USAGE = "chatgpt.tokens.use.direct";

function loginFixture(directory, grant) {
  return new ChatGPT({
    directory,
    fetcher: async () =>
      Response.json({
        access_token: `access-${grant.name}`,
        refresh_token: "refresh",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: grant.scope,
      }),
    verify: async () => ({ sub: `subject-${grant.name}` }),
  });
}

const loginOptions = (issued) => ({
  browser: (link) => sendLoginCallback(link, issued),
  callbackTimeoutMs: 1000,
});

test("identity-only login --new keeps the authorized active profile and a later login activates it", async (t) => {
  const directory = await temporary(t);
  const grant = { name: "old", scope: PLAN_USAGE };
  let oldId;
  await loginFixture(directory, grant).run(async (auth) => {
    await auth.login(undefined, loginOptions("issued-old"));
    oldId = auth.state.active;
  });

  grant.name = "new";
  grant.scope = IDENTITY_ONLY;
  let newId;
  let retryId;
  await loginFixture(directory, grant).run(async (auth) => {
    await assert.rejects(
      auth.login("--new", loginOptions("issued-new")),
      ({ message }) => {
        const printed =
          /^Signed in, but ChatGPT plan usage was not granted for registration (\S+)\. Run pnpm i18n:login (\S+) and enable it\.$/u.exec(
            message,
          );
        assert.ok(printed, message);
        assert.equal(printed[2], printed[1]);
        retryId = printed[2];
        return true;
      },
    );
    newId = Object.keys(auth.state.profiles).find((key) => key !== oldId);
    assert.ok(newId);
    assert.equal(retryId, newId);
    assert.equal(auth.state.active, oldId);
  });

  // A separate instance reloads the persisted state.
  const reloaded = loginFixture(directory, grant);
  await reloaded.run(async (auth) => {
    assert.equal(auth.state.active, oldId);
    assert.deepEqual(auth.state.profiles[newId].scopes, ["openid", "profile"]);
    assert.equal(await auth.accessToken(), "access-old");
  });

  grant.scope = PLAN_USAGE;
  await reloaded.run(async (auth) => {
    await auth.login(retryId, loginOptions("issued-new"));
    assert.equal(auth.state.active, newId);
    assert.equal(await auth.accessToken(), "access-new");
  });
});

test("fully authorized login --new becomes active", async (t) => {
  const directory = await temporary(t);
  const grant = { name: "old", scope: PLAN_USAGE };
  let oldId;
  await loginFixture(directory, grant).run(async (auth) => {
    await auth.login(undefined, loginOptions("issued-old"));
    oldId = auth.state.active;
  });
  grant.name = "new";
  await loginFixture(directory, grant).run(async (auth) => {
    await auth.login("--new", loginOptions("issued-new"));
    assert.notEqual(auth.state.active, oldId);
    assert.equal(await auth.accessToken(), "access-new");
  });
});

test("identity-only login without a usable active profile becomes active", async (t) => {
  const directory = await temporary(t);
  const grant = { name: "first", scope: IDENTITY_ONLY };
  let firstId;
  await loginFixture(directory, grant).run(async (auth) => {
    await assert.rejects(
      auth.login(undefined, loginOptions("issued-first")),
      /plan usage was not granted/u,
    );
    firstId = auth.state.active;
    assert.ok(firstId);
    // The next plain login retries the same identity-only profile.
    await assert.rejects(
      auth.login(undefined, loginOptions("issued-first")),
      /plan usage was not granted/u,
    );
    assert.equal(auth.state.active, firstId);
    // An identity-only login --new does not displace an unusable active profile.
    await assert.rejects(
      auth.login("--new", loginOptions("issued-second")),
      /plan usage was not granted/u,
    );
    assert.notEqual(auth.state.active, firstId);
  });
});

test("login with multiple pending registrations requires a profile choice", async (t) => {
  const client = new ChatGPT({
    directory: await temporary(t),
    fetcher: async () =>
      Response.json({
        access_token: "access",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: "chatgpt.tokens.use.direct",
      }),
    verify: async () => ({ sub: "subject" }),
  });
  await client.run(async (auth) => {
    auth.state.profiles = {
      first: { clientId: "issued-first" },
      second: { clientId: "issued-second" },
    };
    const browser = t.mock.fn();
    await assert.rejects(
      auth.login(undefined, { browser, callbackTimeoutMs: 1000 }),
      /i18n:profiles.*i18n:login <profile-id>/u,
    );
    assert.equal(browser.mock.callCount(), 0);
    const openSecond = async (link) => {
      assert.equal(
        new URL(link).searchParams.get("client_id"),
        "issued-second",
      );
      await sendLoginCallback(link);
    };
    await auth.login("second", {
      browser: openSecond,
      callbackTimeoutMs: 1000,
    });
    assert.equal(auth.state.active, "second");
    await auth.login(undefined, {
      browser: openSecond,
      callbackTimeoutMs: 1000,
    });
    assert.equal(auth.state.active, "second");
    await auth.login("--new", {
      browser: async (link) => {
        assert.equal(
          new URL(link).searchParams.get("client_id"),
          "dynamic_agent_client",
        );
        await sendLoginCallback(link, "issued-new");
      },
      callbackTimeoutMs: 1000,
    });
    assert.deepEqual(Object.keys(auth.state.profiles), [
      "first",
      "second",
      auth.state.active,
    ]);
    assert.equal(auth.state.profiles[auth.state.active].clientId, "issued-new");
  });
});

test("token validation rejects missing identity, wrong account and identity-only permission", async (t) => {
  const client = new ChatGPT({
    directory: await temporary(t),
    verify: async () => ({ sub: "other" }),
  });
  const tokens = {
    access_token: "a",
    token_type: "Bearer",
    expires_in: 3600,
    scope: "openid",
  };
  await assert.rejects(
    client.applyTokens({ clientId: "issued" }, tokens, "nonce"),
    /ID token/u,
  );
  await assert.rejects(
    client.applyTokens(
      { clientId: "issued", subject: "original" },
      { ...tokens, id_token: "signed" },
      "nonce",
    ),
    /account/u,
  );
  await client.run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = { accessToken: "a", scopes: ["openid"] };
    await assert.rejects(auth.accessToken(), /authorize ChatGPT plan/u);
  });
});

test("ID token signature, issuer, audience, expiration, nonce and subject are verified", async () => {
  const { privateKey, publicKey } = await generateKeyPair("RS256");
  const key = {
    ...(await exportJWK(publicKey)),
    kid: "test-key",
    alg: "RS256",
  };
  const keys = createLocalJWKSet({ keys: [key] });
  const sign = async (overrides = {}) =>
    new SignJWT({
      sub: "subject",
      nonce: "nonce",
      iss: "https://auth.openai.com",
      aud: "issued",
      iat: Math.floor(Date.now() / 1000),
      exp: Math.floor(Date.now() / 1000) + 3600,
      ...overrides,
    })
      .setProtectedHeader({ alg: "RS256", kid: "test-key" })
      .sign(privateKey);
  const token = await sign();
  assert.equal(
    (await verifyIdentity(token, "issued", "nonce", keys)).sub,
    "subject",
  );
  for (const change of [
    { iss: "wrong" },
    { aud: "wrong" },
    { exp: 0 },
    { nonce: "wrong" },
    { sub: undefined },
  ])
    await assert.rejects(
      verifyIdentity(await sign(change), "issued", "nonce", keys),
    );
  const { publicKey: other } = await generateKeyPair("RS256");
  await assert.rejects(
    verifyIdentity(
      token,
      "issued",
      "nonce",
      createLocalJWKSet({
        keys: [{ ...(await exportJWK(other)), kid: "test-key", alg: "RS256" }],
      }),
    ),
  );
});

test("refresh rotates tokens atomically and lock excludes concurrent operations", async (t) => {
  const directory = await temporary(t);
  const client = new ChatGPT({
    directory,
    fetcher: async (_url, options) => {
      assert.equal(options.body.get("client_id"), "issued");
      assert.equal(options.body.get("refresh_token"), "old-refresh");
      return Response.json({
        access_token: "new-access",
        refresh_token: "new-refresh",
        token_type: "Bearer",
        expires_in: 3600,
      });
    },
  });
  await client.run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = {
      clientId: "issued",
      subject: "s",
      accessToken: "old-access",
      refreshToken: "old-refresh",
      expiresAt: 0,
      scopes: ["chatgpt.tokens.use.direct"],
    };
    await assert.rejects(
      new ChatGPT({ directory }).run(() => {}),
      /Another translation/u,
    );
    assert.equal(await auth.accessToken(), "new-access");
    const saved = JSON.parse(
      await readFile(join(directory, "auth.json"), "utf8"),
    );
    assert.equal(saved.profiles.id.refreshToken, "new-refresh");
    assert.ok(saved.profiles.id.expiresAt > Date.now());
  });
});

const REVOCATION_WARNING =
  "Signed out locally. Remote revocation was not confirmed. Disconnect the app in ChatGPT Settings: https://chatgpt.com/settings/usage";

async function seedSignedInProfile(directory) {
  await new ChatGPT({ directory }).run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = {
      clientId: "issued",
      subject: "s",
      email: "user@example.test",
      accessToken: "access",
      refreshToken: "refresh",
      expiresAt: Date.now() + 3_600_000,
      scopes: ["chatgpt.tokens.use.direct"],
    };
    await auth.save();
  });
}

const readAuth = async (directory) =>
  JSON.parse(await readFile(join(directory, "auth.json"), "utf8"));

const clearedProfile = {
  clientId: "issued",
  subject: "s",
  email: "user@example.test",
};

const isDiscovery = (url) =>
  String(url).endsWith("/.well-known/openid-configuration");
const discoveryResponse = () =>
  Response.json({
    revocation_endpoint: "https://auth.openai.com/oauth/revoke",
  });

test("logout still succeeds with one warning when revocation fails on every attempt", async (t) => {
  const directory = await temporary(t);
  await seedSignedInProfile(directory);
  const hostId = (await readAuth(directory)).hostId;
  let revocations = 0;
  const warnings = t.mock.method(console, "error", () => {});
  await new ChatGPT({
    directory,
    fetcher: async (url) => {
      if (isDiscovery(url)) return discoveryResponse();
      revocations++;
      return new Response("unavailable", { status: 503 });
    },
  }).run((auth) => auth.logout());
  assert.equal(revocations, 3);
  assert.deepEqual(
    warnings.mock.calls.map((call) => call.arguments),
    [[REVOCATION_WARNING]],
  );
  const saved = await readAuth(directory);
  assert.equal(saved.hostId, hostId);
  assert.equal(saved.active, "id");
  assert.deepEqual(saved.profiles.id, clearedProfile);
});

test("logout reports one warning when discovery fails or names a foreign endpoint", async (t) => {
  for (const discovery of [
    async () => new Response("unavailable", { status: 503 }),
    async () =>
      Response.json({ revocation_endpoint: "https://evil.example/revoke" }),
  ]) {
    const directory = await temporary(t);
    await seedSignedInProfile(directory);
    let revocations = 0;
    const warnings = t.mock.method(console, "error", () => {});
    await new ChatGPT({
      directory,
      fetcher: async (url) => {
        if (isDiscovery(url)) return discovery();
        revocations++;
        return new Response(null, { status: 200 });
      },
    }).run((auth) => auth.logout());
    assert.equal(revocations, 0);
    assert.deepEqual(
      warnings.mock.calls.map((call) => call.arguments),
      [[REVOCATION_WARNING]],
    );
    assert.deepEqual((await readAuth(directory)).profiles.id, clearedProfile);
    warnings.mock.restore();
  }
});

test("logout prints nothing when revocation is confirmed", async (t) => {
  const directory = await temporary(t);
  await seedSignedInProfile(directory);
  const bodies = [];
  const warnings = t.mock.method(console, "error", () => {});
  await new ChatGPT({
    directory,
    fetcher: async (url, options) => {
      if (isDiscovery(url)) return discoveryResponse();
      bodies.push(Object.fromEntries(options.body));
      return new Response(null, { status: 200 });
    },
  }).run((auth) => auth.logout());
  assert.deepEqual(bodies, [
    {
      token: "refresh",
      token_type_hint: "refresh_token",
      client_id: "issued",
    },
  ]);
  assert.equal(warnings.mock.callCount(), 0);
  assert.deepEqual((await readAuth(directory)).profiles.id, clearedProfile);
});

test("logout still rejects when the cleared profile cannot be saved", async (t) => {
  const directory = await temporary(t);
  await seedSignedInProfile(directory);
  const before = await readFile(join(directory, "auth.json"), "utf8");
  const warnings = t.mock.method(console, "error", () => {});
  const rename = fs.rename;
  const injected = t.mock.method(fs, "rename", async (from, to) => {
    if (to === join(directory, "auth.json"))
      throw new Error("Injected save failure");
    await rename(from, to);
  });
  syncBuiltinESMExports();
  try {
    await assert.rejects(
      new ChatGPT({
        directory,
        fetcher: async (url) =>
          isDiscovery(url)
            ? discoveryResponse()
            : new Response("unavailable", { status: 503 }),
      }).run((auth) => auth.logout()),
      /Injected save failure/u,
    );
  } finally {
    injected.mock.restore();
    syncBuiltinESMExports();
  }
  // The credentials stay on disk and no sign-out warning claims otherwise.
  assert.equal(warnings.mock.callCount(), 0);
  assert.equal(await readFile(join(directory, "auth.json"), "utf8"), before);
});

test("the logout command exits 0 with one warning after a failed revocation and 1 after a failed local save", async (t) => {
  const home = await temporary(t);
  const cwd = await temporary(t);
  const directory = join(home, ".config", "delino-translations");
  await seedSignedInProfile(directory);
  const seeded = await readFile(join(directory, "auth.json"), "utf8");
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const fetcher =
    'globalThis.fetch=async(url)=>String(url).endsWith("/.well-known/openid-configuration")?Response.json({revocation_endpoint:"https://auth.openai.com/oauth/revoke"}):new Response("unavailable",{status:503});';
  const failSave =
    'import fs from "node:fs/promises";import{syncBuiltinESMExports}from"node:module";const rename=fs.rename;fs.rename=async(from,to)=>{if(String(to).endsWith("auth.json"))throw new Error("Injected save failure");return rename(from,to)};syncBuiltinESMExports();';
  const run = (preload) =>
    spawnSync(
      process.execPath,
      [
        "--import",
        `data:text/javascript,${encodeURIComponent(preload)}`,
        cli,
        "logout",
      ],
      {
        cwd,
        encoding: "utf8",
        env: {
          HOME: home,
          USERPROFILE: home,
          XDG_CONFIG_HOME: join(home, "xdg"),
        },
      },
    );

  const failedSave = run(failSave + fetcher);
  assert.equal(failedSave.status, 1);
  assert.equal(failedSave.stdout, "");
  assert.deepEqual(JSON.parse(failedSave.stderr), {
    event: "localization_failed",
    message: "Injected save failure",
  });
  assert.equal(await readFile(join(directory, "auth.json"), "utf8"), seeded);

  const result = run(fetcher);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, "");
  assert.equal(result.stderr, `${REVOCATION_WARNING}\n`);
  assert.deepEqual((await readAuth(directory)).profiles.id, clearedProfile);
});

const LOCK_CONFLICT = /Another translation authentication operation/u;

async function heldLock(t) {
  const directory = await temporary(t);
  await mkdir(join(directory, "operation.lock"));
  return directory;
}

// Fails with the elapsed time when the lock wait gives up, so tests can bound it.
async function timeLockWait(directory, options, run = {}) {
  const started = performance.now();
  let error;
  try {
    await new ChatGPT({ directory, ...options }).run(() => "acquired", run);
  } catch (caught) {
    error = caught;
  }
  return { error, elapsed: performance.now() - started };
}

for (const [direction, offset] of [
  ["backward", -3_600_000],
  ["forward", 3_600_000],
]) {
  test(
    `lock wait keeps its bound when the wall clock jumps ${direction} while it waits`,
    { timeout: 20_000 },
    async (t) => {
      const directory = await heldLock(t);
      const realNow = Date.now;
      let jump = 0;
      // The wall clock steps by one hour in the middle of the wait, as after an
      // NTP step or a resume from suspend. The wait must not notice it.
      t.mock.method(Date, "now", () => realNow() + jump);
      setTimeout(() => (jump = offset), 100);
      const { error, elapsed } = await timeLockWait(
        directory,
        { lockWaitMs: 500 },
        { wait: true },
      );
      assert.match(error?.message ?? "", LOCK_CONFLICT);
      assert.ok(elapsed >= 500, `gave up early after ${elapsed} ms`);
      assert.ok(elapsed < 5_000, `waited too long: ${elapsed} ms`);
    },
  );
}

test("lock wait succeeds when the held lock clears within the budget", async (t) => {
  const directory = await heldLock(t);
  setTimeout(
    () => rm(join(directory, "operation.lock"), { recursive: true }),
    150,
  );
  const { error, elapsed } = await timeLockWait(
    directory,
    { lockWaitMs: 10_000 },
    { wait: true },
  );
  assert.equal(error, undefined);
  assert.ok(elapsed < 5_000, `waited too long: ${elapsed} ms`);
  await assert.rejects(
    stat(join(directory, "operation.lock")),
    { code: "ENOENT" },
    "the operation releases its own lock",
  );
});

test("operations that do not wait report a held lock immediately", async (t) => {
  const directory = await heldLock(t);
  const { error, elapsed } = await timeLockWait(
    directory,
    { lockWaitMs: 10_000 },
    { wait: false },
  );
  assert.match(error?.message ?? "", LOCK_CONFLICT);
  assert.ok(elapsed < 1_000, `did not fail immediately: ${elapsed} ms`);
});

function events(items, { split = 3, lineEnding = "\r\n" } = {}) {
  const body = items
    .map((item) => `data: ${JSON.stringify(item)}${lineEnding.repeat(2)}`)
    .join("");
  return streamResponse(body, split);
}

function streamResponse(body, split) {
  const bytes = new TextEncoder().encode(body);
  return new Response(
    new ReadableStream({
      start(controller) {
        for (let index = 0; index < bytes.length; index += split)
          controller.enqueue(bytes.slice(index, index + split));
        controller.close();
      },
    }),
  );
}
const completed = (text) => ({
  type: "response.completed",
  response: {
    status: "completed",
    output: [{ type: "message", content: [{ type: "output_text", text }] }],
  },
});

test("stream accepts LF, CRLF and CR with line endings and UTF-8 split across chunks", async () => {
  const translation = "Translation \uD55C\uAE00";
  for (const lineEnding of ["\n", "\r\n", "\r"]) {
    const body = [
      'data: {"type":"response.completed",',
      `data: "response":${JSON.stringify(completed(translation).response)}}`,
      "",
      "",
    ].join(lineEnding);
    assert.equal(await completedText(streamResponse(body, 1)), translation);
  }
});

test("stream waits for a blank line before dispatching a completed event", async () => {
  for (const lineEnding of ["", "\n", "\r\n", "\r"]) {
    const body = `data: ${JSON.stringify(completed("Translation"))}${lineEnding}`;
    await assert.rejects(
      completedText(streamResponse(body, 1)),
      /without response.completed/u,
    );
  }
});

test("stream falls back to output items when the completed event has empty output", async () => {
  assert.equal(
    await completedText(
      events(
        [
          {
            type: "response.output_item.done",
            item: {
              type: "message",
              content: [{ type: "output_text", text: "Item \uD55C\uAE00" }],
            },
          },
          {
            type: "response.completed",
            response: { status: "completed", output: [] },
          },
        ],
        { lineEnding: "\r", split: 1 },
      ),
    ),
    "Item \uD55C\uAE00",
  );
});

test("stream rejects truncation, errors after deltas, incomplete responses and refusals", async () => {
  await assert.rejects(
    completedText(
      events([{ type: "response.output_text.delta", delta: "Partial" }]),
    ),
    /without response.completed/u,
  );
  for (const type of ["response.failed", "response.incomplete", "error"])
    await assert.rejects(
      completedText(events([{ type }], { lineEnding: "\r", split: 1 })),
      /incomplete/u,
    );
  await assert.rejects(completedText(events([completed("")])), /empty/u);
  await assert.rejects(
    completedText(
      events([
        {
          type: "response.completed",
          response: {
            status: "completed",
            output: [{ content: [{ type: "refusal" }] }],
          },
        },
      ]),
    ),
    /declined/u,
  );
});

test("inference sends only public Responses requests with plan storage settings", async (t) => {
  const client = new ChatGPT({
    directory: await temporary(t),
    fetcher: async (url, options) => {
      assert.equal(url, "https://api.openai.com/v1/responses");
      const body = JSON.parse(options.body);
      assert.equal(body.store, false);
      assert.equal(body.stream, true);
      assert.deepEqual(body.input, [
        { role: "user", content: [{ type: "input_text", text: "Input" }] },
      ]);
      assert.equal(options.headers.Authorization, "Bearer access");
      return events([completed('{"message":"Translated"}')]);
    },
  });
  await client.run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = {
      accessToken: "access",
      scopes: ["chatgpt.tokens.use.direct"],
      expiresAt: Date.now() + 3600_000,
    };
    assert.equal(
      await auth.translate("account-model", "Input", "Instructions"),
      '{"message":"Translated"}',
    );
  });
});

test(
  "parallel requests reload auth and rotate an expired session only once",
  { timeout: 5000 },
  async (t) => {
    const directory = await temporary(t);
    await new ChatGPT({ directory }).run(async (auth) => {
      auth.state.active = "id";
      auth.state.profiles.id = {
        clientId: "issued",
        accessToken: "old-access",
        refreshToken: "old-refresh",
        expiresAt: 0,
        scopes: ["chatgpt.tokens.use.direct"],
      };
      await auth.save();
    });
    let refreshes = 0;
    let requests = 0;
    const bothStarted = Promise.withResolvers();
    const fetcher = async (url, options) => {
      if (url.endsWith("/oauth/token")) {
        refreshes++;
        assert.equal(options.body.get("refresh_token"), "old-refresh");
        return Response.json({
          access_token: "new-access",
          refresh_token: "new-refresh",
          token_type: "Bearer",
          expires_in: 3600,
        });
      }
      assert.equal(options.headers.Authorization, "Bearer new-access");
      if (++requests === 2) bothStarted.resolve();
      await bothStarted.promise;
      return events([completed("Translated")]);
    };
    const clients = [
      new ChatGPT({ directory, fetcher }),
      new ChatGPT({ directory, fetcher }),
    ];
    assert.deepEqual(
      await Promise.all(
        clients.map((client) =>
          client.translate("model", "input", "instructions"),
        ),
      ),
      ["Translated", "Translated"],
    );
    assert.equal(refreshes, 1);
    assert.equal(requests, 2);
    const state = JSON.parse(
      await readFile(join(directory, "auth.json"), "utf8"),
    );
    assert.equal(state.profiles.id.refreshToken, "new-refresh");
    // An existing inference client must observe subsequent account changes.
    await new ChatGPT({ directory }).run(async (auth) => {
      auth.state.profiles.id.accessToken = "changed-access";
      await auth.save();
    });
    assert.equal(await clients[0].accessToken(), "changed-access");
    assert.equal(clients[0].state, undefined);
  },
);

async function batchProject(t) {
  const data = await project(t);
  // Three catalog batches exercise bounded scheduling and shared-file writes.
  await writeJson(join(data.root, "i18n/messages/en.json"), {
    greeting: "Hello {name}",
    ...Object.fromEntries(
      Array.from({ length: 81 }, (_, index) => [
        `added${index}`,
        `Text ${index}`,
      ]),
    ),
  });
  return loadProject(data.root);
}

test("translate pins its registration across batches and lets a new run use the active registration", async (t) => {
  const installProvider = async (completed) => {
    const { appendFile } = await import("node:fs/promises");
    const { ChatGPT } = await import(process.env.TEST_CHATGPT_MODULE);
    const credentials = new ChatGPT();
    let batches = 0;
    globalThis.fetch = async (url, { body, headers }) => {
      const path = new URL(url).pathname;
      const authorization = headers.Authorization ?? body.get("refresh_token");
      await appendFile(
        process.env.TEST_REQUEST_LOG,
        `${path} ${authorization}\n`,
      );
      if (path === "/api/accounts/oauth/token") {
        return Response.json({
          access_token: "refreshed-first",
          refresh_token: "rotated-first",
          token_type: "Bearer",
          expires_in: 3600,
        });
      }
      if (path === "/v1/models") {
        return Response.json({
          models: [{ slug: "model", visibility: "list" }],
        });
      }
      if (path !== "/v1/responses") throw new Error("Unexpected request");
      if (++batches === 1 && authorization === "Bearer first") {
        await credentials.run(async (auth) => {
          auth.state.active = "second";
          if (process.env.TEST_REMOVE_PROFILE === "1") {
            delete auth.state.profiles.first;
          } else {
            auth.state.profiles.first.expiresAt = 0;
          }
          await auth.save();
        });
      }
      const input = JSON.parse(body).input[0].content[0].text;
      return new Response(`data: ${JSON.stringify(completed(input))}\n\n`);
    };
  };

  for (const remove of [false, true]) {
    await t.test(
      remove ? "removed registration" : "changed active registration",
      async (t) => {
        const { root } = await batchProject(t);
        const home = await temporary(t);
        const requestLog = join(home, "requests.log");
        const directory = join(home, ".config", "delino-translations");
        await new ChatGPT({ directory }).run(async (auth) => {
          auth.state.active = "first";
          for (const id of ["first", "second"]) {
            auth.state.profiles[id] = {
              clientId: id,
              accessToken: id,
              refreshToken: `refresh-${id}`,
              expiresAt: Date.now() + 3600_000,
              scopes: ["chatgpt.tokens.use.direct"],
            };
          }
          await auth.save();
        });
        const translate = () =>
          spawnSync(
            process.execPath,
            [
              "--import",
              `data:text/javascript,${encodeURIComponent(`await (${installProvider})(${completed});`)}`,
              fileURLToPath(new URL("./cli.mjs", import.meta.url)),
              "translate",
              "ko",
            ],
            {
              cwd: root,
              encoding: "utf8",
              timeout: 10_000,
              env: {
                HOME: home,
                USERPROFILE: home,
                TMPDIR: tmpdir(),
                TMP: tmpdir(),
                TEMP: tmpdir(),
                DELINO_TRANSLATION_CONCURRENCY: "1",
                TEST_CHATGPT_MODULE: new URL("./chatgpt.mjs", import.meta.url)
                  .href,
                TEST_REQUEST_LOG: requestLog,
                TEST_REMOVE_PROFILE: remove ? "1" : "0",
              },
            },
          );

        const first = translate();
        assert.equal(first.status, remove ? 1 : 0, first.error ?? first.stderr);
        assert.deepEqual(
          (await readFile(requestLog, "utf8")).trimEnd().split("\n"),
          [
            "/v1/models Bearer first",
            "/v1/responses Bearer first",
            ...(remove
              ? []
              : [
                  "/api/accounts/oauth/token refresh-first",
                  "/v1/responses Bearer refreshed-first",
                  "/v1/responses Bearer refreshed-first",
                ]),
          ],
        );
        if (remove) {
          assert.deepEqual(JSON.parse(first.stderr), {
            event: "localization_failed",
            message: "Run i18n:login and authorize ChatGPT plan usage first.",
          });
        } else {
          const sourcePath = join(root, "i18n/messages/en.json");
          const source = JSON.parse(await readFile(sourcePath, "utf8"));
          source.greeting = "Hi {name}";
          await writeJson(sourcePath, source);
        }
        await writeFile(requestLog, "");
        const next = translate();
        assert.equal(next.status, 0, next.error ?? next.stderr);
        assert.deepEqual(
          (await readFile(requestLog, "utf8")).trimEnd().split("\n"),
          [
            "/v1/models Bearer second",
            "/v1/responses Bearer second",
            ...(remove ? ["/v1/responses Bearer second"] : []),
          ],
        );
        assert.deepEqual((await inspect(await loadProject(root))).issues, []);
      },
    );
  }
});

test(
  "generation overlaps two requests and serializes catalog and state writes",
  { timeout: 5000 },
  async (t) => {
    const data = await batchProject(t);
    const catalogPath = join(data.root, "i18n/messages/ko.json");
    const statePath = join(data.root, "i18n/state.json");
    const secondStarted = Promise.withResolvers();
    const requested = [];
    let thirdStart;
    let requests = 0;
    let active = 0;
    let maximum = 0;
    const generation = generate(data, async (_locale, input) => {
      const number = ++requests;
      requested.push(Object.keys(input));
      if (number === 3) {
        // The third group starts only after both earlier batches completed, so
        // their results must already be published to the catalog and state.
        // Read the files synchronously so no later write can change them.
        thirdStart = {
          catalog: JSON.parse(readFileSync(catalogPath, "utf8")),
          state: JSON.parse(readFileSync(statePath, "utf8")),
        };
      }
      maximum = Math.max(maximum, ++active);
      if (number === 1) await secondStarted.promise;
      if (number === 2) secondStarted.resolve();
      active--;
      return Object.fromEntries(
        Object.entries(input).map(([key, value]) => [
          key,
          `Translated ${value}`,
        ]),
      );
    });
    assert.equal(await generation, 81);
    assert.equal(maximum, 2);
    assert.equal(requests, 3);
    assert.deepEqual(
      requested.map((keys) => keys.length),
      [40, 40, 1],
    );
    const firstGroup = [...requested[0], ...requested[1]].map((id) =>
      id.replace(/^messages\//u, ""),
    );
    const [pending] = requested[2];
    assert.equal(firstGroup.length, 80);
    assert.equal(
      firstGroup.includes(pending.replace(/^messages\//u, "")),
      false,
    );
    assert.notEqual(thirdStart, undefined);
    assert.deepEqual(
      Object.keys(thirdStart.catalog).sort(),
      ["greeting", ...firstGroup].sort(),
    );
    assert.deepEqual(
      Object.keys(thirdStart.state.ko).sort(),
      ["messages/greeting", ...requested[0], ...requested[1]].sort(),
    );
    assert.equal(pending in thirdStart.state.ko, false);
    assert.equal(
      pending.replace(/^messages\//u, "") in thirdStart.catalog,
      false,
    );
    assert.deepEqual((await inspect(await loadProject(data.root))).issues, []);
    const messages = JSON.parse(await readFile(catalogPath, "utf8"));
    assert.deepEqual(messages, {
      greeting: "Translated {name}",
      ...Object.fromEntries(
        Array.from({ length: 81 }, (_, index) => [
          `added${index}`,
          `Translated Text ${index}`,
        ]),
      ),
    });
  },
);

test("failed parallel batches preserve successful peers and resume remaining work", async (t) => {
  const data = await batchProject(t);
  let calls = 0;
  await assert.rejects(
    generate(data, async (_locale, input) => {
      if (++calls === 1) throw new Error("Usage limit");
      return Object.fromEntries(
        Object.entries(input).map(([key, value]) => [
          key,
          `Translated ${value}`,
        ]),
      );
    }),
    /Usage limit/u,
  );
  assert.equal(calls, 2);
  // The rejected first batch (added0..added39) must stay absent while the
  // successful second batch (added40..added79) persists its exact translations.
  const saved = JSON.parse(
    await readFile(join(data.root, "i18n/messages/ko.json"), "utf8"),
  );
  assert.deepEqual(saved, {
    greeting: "Translated {name}",
    ...Object.fromEntries(
      Array.from({ length: 40 }, (_, index) => [
        `added${index + 40}`,
        `Translated Text ${index + 40}`,
      ]),
    ),
  });
  let next = await loadProject(data.root);
  assert.equal((await inspect(next)).pending.length, 41);
  assert.equal(await generate(next, async (_locale, input) => input), 41);
  next = await loadProject(data.root);
  assert.deepEqual((await inspect(next)).issues, []);
});

test(
  "overlapping commands for one app are rejected while separate apps can translate",
  { timeout: 5000 },
  async (t) => {
    const first = await batchProject(t);
    const other = await batchProject(t);
    const started = Promise.withResolvers();
    const release = Promise.withResolvers();
    const result = await whilePaused(
      { entered: started.promise, release: release.resolve },
      generate(first, async (_locale, input) => {
        started.resolve();
        await release.promise;
        return input;
      }),
      async () => {
        await assert.rejects(
          generate(
            await loadProject(first.root),
            async (_locale, input) => input,
          ),
          /already running/u,
        );
        assert.equal(
          await generate(other, async (_locale, input) => input),
          81,
        );
      },
    );
    assert.equal(result.error, undefined);
    assert.deepEqual((await inspect(await loadProject(first.root))).issues, []);
  },
);

test("feature details and image alt text are translatable frontmatter fields", () => {
  const source = [
    "---",
    "pageType: home",
    "hero:",
    "  image:",
    "    src: /icon.svg",
    "    alt: Delino logo",
    "features:",
    "  - title: Fast",
    "    details: Runs quickly.",
    "---",
    "",
  ].join("\n");
  validateTranslation(
    source,
    source
      .replace("Delino logo", "Delino 로고")
      .replace("Fast", "빠름")
      .replace("Runs quickly.", "빠르게 실행됩니다."),
    true,
  );
  assert.throws(
    () =>
      validateTranslation(source, source.replace("/icon.svg", "/x.svg"), true),
    /frontmatter values/u,
  );
});

test("an unchanged blank translatable frontmatter field stays valid", () => {
  const frontmatterOf = (alt, text) =>
    [
      "---",
      "pageType: home",
      "hero:",
      `  text: ${text}`,
      "  image:",
      "    src: /icon.svg",
      `    alt: ${alt}`,
      "---",
      "",
    ].join("\n");
  // The blank alt text stays unchanged while another field is translated.
  for (const alt of ['""', '"  "']) {
    validateTranslation(
      frontmatterOf(alt, "Fast"),
      frontmatterOf(alt, "빠름"),
      true,
    );
  }
  // A nonempty alt text cannot become blank, whitespace or a non-string.
  for (const alt of ['""', '"  "', "null", "5", "[]"]) {
    assert.throws(
      () =>
        validateTranslation(
          frontmatterOf("Delino logo", "Fast"),
          frontmatterOf(alt, "빠름"),
          true,
        ),
      /Invalid translated frontmatter text/u,
      alt,
    );
  }
  // A blank alt text cannot change to different whitespace or a non-string.
  for (const alt of ['"   "', "null", "5"]) {
    assert.throws(
      () =>
        validateTranslation(
          frontmatterOf('""', "Fast"),
          frontmatterOf(alt, "빠름"),
          true,
        ),
      /Invalid translated frontmatter text/u,
      alt,
    );
  }
});

test("the registry context is optional and must be nonempty text", async (t) => {
  const root = await temporary(t);
  const registry = {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
  };
  await writeJson(join(root, "i18n/messages/en.json"), { greeting: "Hello" });
  await writeJson(join(root, "i18n/locales.json"), {
    ...registry,
    context: "Text of a web console.",
  });
  assert.equal((await loadProject(root)).context, "Text of a web console.");
  await writeJson(join(root, "i18n/locales.json"), {
    ...registry,
    context: " ",
  });
  await assert.rejects(loadProject(root), /context must be a nonempty string/u);
});

test("request concurrency defaults to two and accepts 1 to 8", async (t) => {
  assert.equal(parseConcurrency(undefined), 2);
  assert.equal(parseConcurrency(""), 2);
  assert.equal(parseConcurrency("6"), 6);
  for (const text of ["0", "9", "2.5", "two"])
    assert.throws(() => parseConcurrency(text), /from 1 to 8/u);

  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
  });
  await writeJson(
    join(root, "i18n/messages/en.json"),
    Object.fromEntries(
      Array.from({ length: 200 }, (_, index) => [
        `key${index}`,
        `Text ${index}`,
      ]),
    ),
  );
  let active = 0;
  let peak = 0;
  const translate = async (_locale, input) => {
    peak = Math.max(peak, ++active);
    await new Promise((resolve) => setTimeout(resolve, 5));
    active--;
    return input;
  };
  assert.equal(
    await generate(await loadProject(root), translate, undefined, 5),
    200,
  );
  assert.equal(peak, 5);
});

test("reference definitions localize bare and angle-enclosed root-relative destinations", () => {
  const source = [
    "[a]: /shared?ref=docs#start",
    "[b]: </shared?ref=docs#start>",
    "[c]: </ko/shared>",
    "[d]: https://example.test/shared",
    "[e]: <https://example.test/shared>",
    "[f]: </source-only#part>",
    "",
  ].join("\n");
  assert.equal(
    localizeLinks(source, "ko", "en", new Set(["/ko/shared", "/source-only"])),
    [
      "[a]: /ko/shared?ref=docs#start",
      "[b]: </ko/shared?ref=docs#start>",
      "[c]: </ko/shared>",
      "[d]: https://example.test/shared",
      "[e]: <https://example.test/shared>",
      "[f]: </source-only#part>",
      "",
    ].join("\n"),
  );
});

test("a reference-like line that continues a paragraph is prose, not a definition", () => {
  const source = "Keep this route example.\n[guide]: /guide/introduction\n";
  assert.equal(localizeLinks(source, "ko", "en"), source);
  // The prose can change, including its path, because nothing is protected.
  validateTranslation(
    source,
    "이 경로 예시를 유지하세요.\n[guide]: /ko/guide/introduction\n",
    true,
  );
  // A blank line starts a new paragraph, so the same line becomes a definition.
  const definition =
    "Keep this route example.\n\n[guide]: /guide/introduction\n";
  assert.equal(
    localizeLinks(definition, "ko", "en"),
    "Keep this route example.\n\n[guide]: /ko/guide/introduction\n",
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        "이 경로 예시를 유지하세요.\n\n[guide]: /guide/introduction\n",
        true,
      ),
    /Translation changed protected links\./u,
  );
  // Lazy continuation lines in a quote and in a list item are prose too.
  for (const prose of [
    "> Quoted route.\n[guide]: /guide\n",
    "- Item route.\n  [guide]: /guide\n",
    "Setext heading\n[guide]: /guide\n---\n",
  ])
    assert.equal(localizeLinks(prose, "ko", "en"), prose, prose);
});

// A regular expression that backtracks cannot be interrupted by a test timeout,
// so each case scans in a child process that is killed when it does not finish.
const timedScan = `
import { readFileSync } from "node:fs";
const { localizeLinks, validateTranslation } = await import(process.argv[1]);
const text = readFileSync(0, "utf8");
let started = performance.now();
const localized = localizeLinks(text, "ko", "en");
const localizeMs = performance.now() - started;
started = performance.now();
validateTranslation(text, text, true);
const validateMs = performance.now() - started;
process.stdout.write(JSON.stringify({ localized, localizeMs, validateMs }));
`;

for (const [name, source, expected = source] of [
  ["an open label in a list item", `- [a\n${"  word\n".repeat(40)}\nend\n`],
  ["an open label in a block quote", `> [a\n${"> word\n".repeat(40)}\nend\n`],
  ["an open label with tab indents", `- [a\n${"\tword\n".repeat(40)}\nend\n`],
  ["an open label with deep indents", `[a\n${"    word\n".repeat(40)}\nend\n`],
  ["an open label over many plain lines", `[a\n${"word\n".repeat(5000)}`],
  [
    "a wrapped inline link",
    `- [${Array.from({ length: 40 }, (_, i) => `word${i}`).join("\n  ")}](/guide)\n`,
    `- [${Array.from({ length: 40 }, (_, i) => `word${i}`).join("\n  ")}](/ko/guide)\n`,
  ],
  [
    "a reference definition in a block quote",
    `> [a\n${">   word\n".repeat(40)}> ]: /guide\n`,
    `> [a\n${">   word\n".repeat(40)}> ]: /ko/guide\n`,
  ],
  [
    "a table with many underline-shaped rows",
    `a|b\n-|-\n${"--\n".repeat(8_000)}`,
  ],
  [
    "an open definition title before such a table",
    `[a]: /guide "x\na|b\n-|-\n${"===\n".repeat(8_000)}`,
  ],
])
  test(`scanning ${name} finishes in bounded time`, () => {
    const child = spawnSync(
      process.execPath,
      [
        "--input-type=module",
        "--eval",
        timedScan,
        new URL("./catalog.mjs", import.meta.url).href,
      ],
      { encoding: "utf8", input: source, timeout: 10_000 },
    );
    assert.equal(child.signal, null, "the scan did not finish");
    assert.equal(child.status, 0, child.stderr);
    const { localized, localizeMs, validateMs } = JSON.parse(child.stdout);
    assert.equal(localized, expected);
    assert.ok(localizeMs < 1_000, `localizeLinks took ${localizeMs} ms`);
    assert.ok(validateMs < 1_000, `validateTranslation took ${validateMs} ms`);
  });

test("a reference-like line with trailing prose is prose, not a definition", () => {
  // CommonMark: only horizontal whitespace may follow the destination or the
  // title, so these lines are paragraphs. Nothing is localized or protected.
  for (const prose of [
    "[guide]: /guide incidental prose\n",
    "[guide]: </guide> incidental prose\n",
    '[guide]: /guide "Title" incidental prose\n',
    "[guide]: /guide 'Title' (note)\n",
    "> [guide]: /guide incidental prose\n",
    "- [guide]: /guide incidental prose\n",
  ])
    assert.equal(localizeLinks(prose, "ko", "en"), prose, prose);
  validateTranslation(
    "[guide]: /guide incidental prose\n",
    "[guide]: /ko/guide 부수적인 설명\n",
    true,
  );
  // A line with trailing prose does not hide the definition below it, and
  // valid definitions keep localizing, protecting and ignoring trailing blanks.
  assert.equal(
    localizeLinks(
      [
        "[a]: /guide incidental prose",
        "",
        "[b]: /guide",
        '[d]: /guide "Title"  ',
        "[e]: </guide>\t",
        "",
      ].join("\n"),
      "ko",
      "en",
    ),
    [
      "[a]: /guide incidental prose",
      "",
      "[b]: /ko/guide",
      '[d]: /ko/guide "Title"  ',
      "[e]: </ko/guide>\t",
      "",
    ].join("\n"),
  );
  assert.throws(
    () =>
      validateTranslation(
        '[guide]: /guide "Title"\n',
        '[guide]: /ko/guide "제목"\n',
        true,
      ),
    /Translation changed protected links\./u,
  );
  // A title that starts on a later line and does not end its line is dropped:
  // the destination alone stays a definition, and the title line is prose.
  assert.equal(
    localizeLinks('[guide]: /guide\n"Title" extra\n', "ko", "en"),
    '[guide]: /ko/guide\n"Title" extra\n',
  );
  assert.equal(
    localizeLinks('[guide]: /guide\n"Title"\n', "ko", "en"),
    '[guide]: /ko/guide\n"Title"\n',
  );
});

test("the offline check does not route-check a reference-like line with trailing prose", async (t) => {
  const { root } = await project(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
    sourceOnly: {},
  });
  await mkdir(join(root, "docs/en"), { recursive: true });
  const source = [
    "# Setup",
    "",
    "[guide]: /missing-route incidental prose",
    "",
    "[Visible](/#setup)",
    "",
  ].join("\n");
  await writeFile(join(root, "docs/en/index.md"), source);
  const data = await loadProject(root);
  assert.equal(await generate(data, async (_locale, input) => input), 1);
  assert.equal(
    await readFile(join(root, "docs/ko/index.md"), "utf8"),
    source.replace("](/#setup)", "](/ko/#setup)"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("a footnote definition is prose, not a link reference definition", () => {
  const source = "Read the guide[^1].\n\n[^1]: See the guide.\n";
  // The first word of the footnote text is no destination, so nothing is
  // protected and the translated text can change.
  validateTranslation(
    source,
    "가이드를 읽으세요[^1].\n\n[^1]: 가이드를 참고하세요.\n",
    true,
  );
  const route = "Route example[^1].\n\n[^1]: /guide is the page.\n";
  assert.equal(localizeLinks(route, "ko", "en"), route);
  validateTranslation(
    route,
    "경로 예시[^1].\n\n[^1]: /ko/guide 페이지입니다.\n",
    true,
  );
  // The same holds in a block quote and in a list item.
  for (const prose of [
    "> [^1]: /guide is the page.\n",
    "- [^1]: /guide is the page.\n",
  ])
    assert.equal(localizeLinks(prose, "ko", "en"), prose, prose);
  // A label with whitespace is not a footnote label, so it stays a definition.
  assert.equal(
    localizeLinks("[^a b]: /guide\n", "ko", "en"),
    "[^a b]: /ko/guide\n",
  );
  // Genuine links inside a footnote still protect and localize.
  assertLinksProtected(
    "Note[^1].\n\n[^1]: See [the guide](/guide/original.md).\n",
    "주석[^1].\n\n[^1]: [가이드](/guide/original.md)를 참고하세요.\n",
    "주석[^1].\n\n[^1]: [가이드](/guide/changed.md)를 참고하세요.\n",
  );
  assert.equal(
    localizeLinks("Note[^1].\n\n[^1]: See [the guide](/guide).\n", "ko", "en"),
    "Note[^1].\n\n[^1]: See [the guide](/ko/guide).\n",
  );
  // An ordinary definition next to a footnote keeps its protection.
  assertLinksProtected(
    "[Guide][ref][^1]\n\n[^1]: Prose.\n\n[ref]: /guide/original.md\n",
    "[가이드][ref][^1]\n\n[^1]: 본문.\n\n[ref]: /guide/original.md\n",
    "[가이드][ref][^1]\n\n[^1]: 본문.\n\n[ref]: /guide/changed.md\n",
  );
});

test("definitions that start a paragraph keep route prefixing and destination protection", () => {
  const prefixed = (destination) => destination.replace("/guide", "/ko/guide");
  for (const [name, source] of [
    ["document start", "[guide]: /guide/a\n"],
    ["after a blank line", "Text.\n\n[guide]: /guide/a\n"],
    ["after a heading", "# Heading\n[guide]: /guide/a\n"],
    ["after a fence", "```\ncode\n```\n[guide]: /guide/a\n"],
    ["after a thematic break", "Text.\n\n---\n[guide]: /guide/a\n"],
    ["indented by three spaces", "Text.\n\n   [guide]: /guide/a\n"],
    ["angle-bracket", "Text.\n\n[guide]: </guide/a b>\n"],
    ["titled", 'Text.\n\n[guide]: /guide/a "Title"\n'],
    ["multi-line", "Text.\n\n[guide]:\n  /guide/a\n  'Title'\n"],
  ]) {
    assert.equal(localizeLinks(source, "ko", "en"), prefixed(source), name);
    const changed = source.replace("/guide/a", "/guide/changed");
    assert.throws(
      () => validateTranslation(source, changed, true),
      /Translation changed protected links\./u,
      name,
    );
  }
});

test("consecutive definitions keep their destinations when prose follows", () => {
  const source = [
    "Intro.",
    "",
    "[one]: /guide/one",
    "[two]: </guide/two>",
    "[three]: /guide/three 'Title'",
    "Prose route.",
    "[four]: /guide/four",
    "",
  ].join("\n");
  assert.equal(
    localizeLinks(source, "ko", "en"),
    [
      "Intro.",
      "",
      "[one]: /ko/guide/one",
      "[two]: </ko/guide/two>",
      "[three]: /ko/guide/three 'Title'",
      "Prose route.",
      "[four]: /guide/four",
      "",
    ].join("\n"),
  );
  for (const label of ["one", "two", "three"])
    assert.throws(
      () =>
        validateTranslation(
          source,
          source.replace(`/guide/${label}`, "/guide/changed"),
          true,
        ),
      /Translation changed protected links\./u,
      label,
    );
  // The definition that prose interrupted has no protection.
  validateTranslation(source, source.replace("/guide/four", "/x"), true);
});

test("definitions in block quotes, list items and multi-line labels localize and stay protected", () => {
  const rejects = (source, target, name) =>
    assert.throws(
      () => validateTranslation(source, target, true),
      /Translation changed protected links\./u,
      name,
    );
  for (const [name, source, localized] of [
    [
      "multi-line label",
      "[Guide][setup guide]\n\n[setup\nguide]: /guide\n",
      "[Guide][setup guide]\n\n[setup\nguide]: /ko/guide\n",
    ],
    [
      "multi-line label indented by the second line",
      "[Guide][setup guide]\n\n[setup\n   guide]: /guide 'Title'\n",
      "[Guide][setup guide]\n\n[setup\n   guide]: /ko/guide 'Title'\n",
    ],
    [
      "block quote",
      "[Guide][setup guide]\n\n> [setup guide]: /guide\n",
      "[Guide][setup guide]\n\n> [setup guide]: /ko/guide\n",
    ],
    [
      "block quote with a query and fragment",
      "> [a]: /guide?x=1#y\n\n[a]\n",
      "> [a]: /ko/guide?x=1#y\n\n[a]\n",
    ],
    [
      "block quote without a space after the marker",
      ">[a]: </guide/a b> 'Title'\n\n[a]\n",
      ">[a]: </ko/guide/a b> 'Title'\n\n[a]\n",
    ],
    [
      "nested block quotes",
      "> > [a]: /guide\n\n[a]\n",
      "> > [a]: /ko/guide\n\n[a]\n",
    ],
    [
      "multi-line label in a block quote",
      "> [setup\n> guide]: /guide\n\n[setup guide]\n",
      "> [setup\n> guide]: /ko/guide\n\n[setup guide]\n",
    ],
    [
      "destination and title on quoted lines",
      "> [a]:\n> /guide\n> 'Title'\n\n[a]\n",
      "> [a]:\n> /ko/guide\n> 'Title'\n\n[a]\n",
    ],
    [
      "list item",
      "- [guide]: /guide/getting-started\n\nSee [guide].\n",
      "- [guide]: /ko/guide/getting-started\n\nSee [guide].\n",
    ],
    [
      "ordered list item",
      "1. [guide]: /guide\n\nSee [guide].\n",
      "1. [guide]: /ko/guide\n\nSee [guide].\n",
    ],
    [
      "list item in a block quote",
      "> - [guide]: /guide\n\nSee [guide].\n",
      "> - [guide]: /ko/guide\n\nSee [guide].\n",
    ],
    [
      "list item after a paragraph",
      "Text.\n- [guide]: /guide\n\nSee [guide].\n",
      "Text.\n- [guide]: /ko/guide\n\nSee [guide].\n",
    ],
    [
      "block quote after a paragraph",
      "Text.\n> [guide]: /guide\n\nSee [guide].\n",
      "Text.\n> [guide]: /ko/guide\n\nSee [guide].\n",
    ],
    [
      "top-level control",
      "[Guide][setup guide]\n\n[setup guide]: /guide\n",
      "[Guide][setup guide]\n\n[setup guide]: /ko/guide\n",
    ],
  ]) {
    assert.equal(localizeLinks(source, "ko", "en"), localized, name);
    rejects(source, source.replace("/guide", "/another"), name);
    // The label text and the case or spacing of the label can change.
    validateTranslation(source, source.replace("Guide", "안내"), true);
    // The localized output keeps the container marker, label and destination.
    validateTranslation(source, localized.replace("/ko/guide", "/guide"), true);
  }
});

test("quoted, listed and unquoted definitions resolve to the first definition of a label", () => {
  const source = [
    "[quoted]: /guide?x=1#y",
    "",
    "> [quoted]: /other",
    "",
    "> [only]: /guide/only",
    "",
    "[plain]: /guide/plain",
    "",
    "[quoted] [only] [plain]",
    "",
  ].join("\n");
  assert.equal(
    localizeLinks(source, "ko", "en"),
    [
      "[quoted]: /ko/guide?x=1#y",
      "",
      "> [quoted]: /ko/other",
      "",
      "> [only]: /ko/guide/only",
      "",
      "[plain]: /ko/guide/plain",
      "",
      "[quoted] [only] [plain]",
      "",
    ].join("\n"),
  );
  for (const [from, to] of [
    ["/guide?x=1#y", "/guide?x=2#y"],
    ["/guide/only", "/guide/changed"],
    ["/guide/plain", "/guide/changed"],
  ])
    assert.throws(
      () => validateTranslation(source, source.replace(from, to), true),
      /Translation changed protected links\./u,
      from,
    );
  // Both quoted definitions are definitions, so the shadowed one is protected.
  assert.throws(
    () => validateTranslation(source, source.replace("/other", "/x"), true),
    /Translation changed protected links\./u,
  );
  // Locale-excluded routes and explicit locale links keep their paths.
  const excluded = "> [a]: /source-only\n> [b]: /ko/guide\n\n[a] [b]\n";
  assert.equal(
    localizeLinks(excluded, "ko", "en", new Set(["/source-only", "/ko/guide"])),
    excluded,
  );
});

test("code and paragraph continuations in containers stay prose", () => {
  // Code is not a definition: the route stays and the code stays protected.
  for (const [name, code] of [
    ["fence in a block quote", "> ```\n> [a]: /guide\n> ```\n\n[a]\n"],
    ["tilde fence in a block quote", "> ~~~\n> [a]: /guide\n> ~~~\n\n[a]\n"],
    ["fence in a list item", "- ```\n  [a]: /guide\n  ```\n\n[a]\n"],
    ["top-level fence", "```\n[a]: /guide\n```\n\n[a]\n"],
    ["indented code", "Text.\n\n    [a]: /guide\n\n[a]\n"],
    ["indented code in a block quote", ">     [a]: /guide\n\n[a]\n"],
    ["inline code", "> `[a]: /guide`\n\n[a]\n"],
  ]) {
    assert.equal(localizeLinks(code, "ko", "en"), code, name);
    assert.throws(
      () => validateTranslation(code, code.replace("/guide", "/another"), true),
      /Translation changed protected code/u,
      name,
    );
  }
  // A continuation line or a broken label is prose: nothing is protected.
  for (const [name, prose] of [
    [
      "quoted paragraph continuation",
      "> Quoted route.\n> [a]: /guide\n\n[a]\n",
    ],
    ["lazy quoted continuation", "> Quoted route.\n[a]: /guide\n\n[a]\n"],
    ["list item continuation", "- Item route.\n  [a]: /guide\n\n[a]\n"],
    ["multi-line label ends at a blank line", "[a\n\nb]: /guide\n"],
    ["multi-line label ends at a quoted blank line", "> [a\n>\n> b]: /guide\n"],
  ]) {
    assert.equal(localizeLinks(prose, "ko", "en"), prose, name);
    validateTranslation(prose, prose.replace("/guide", "/another"), true);
  }
  // A definition inside a quote keeps being found after a quoted fence.
  assert.equal(
    localizeLinks(
      "> ```\n> [a]: /guide\n> ```\n>\n> [b]: /guide\n",
      "ko",
      "en",
    ),
    "> ```\n> [a]: /guide\n> ```\n>\n> [b]: /ko/guide\n",
  );
});

test("adjacent definitions after trailing whitespace localize and stay protected", () => {
  const uses = "\n[First][one] and [Second][two]\n";
  for (const [name, gap] of [
    ["no whitespace", ""],
    ["spaces", "  "],
    ["tab", "\t"],
    ["mixed whitespace", " \t "],
  ]) {
    for (const newline of ["\n", "\r\n"]) {
      const source = `[one]: /guide${gap}${newline}[two]: /other${newline}${newline}${uses}`;
      assert.equal(
        localizeLinks(source, "ko", "en"),
        source.replace("/guide", "/ko/guide").replace("/other", "/ko/other"),
        `${name} ${JSON.stringify(newline)}`,
      );
      assert.throws(
        () =>
          validateTranslation(
            source,
            source.replace("/other", "/another"),
            true,
          ),
        /Translation changed protected/u,
        `${name} ${JSON.stringify(newline)}`,
      );
    }
  }
  // A title-free definition that follows trailing whitespace on a quoted
  // line keeps the same behavior.
  const quoted = "> [one]: /guide  \n> [two]: /other\n\n[one] [two]\n";
  assert.equal(
    localizeLinks(quoted, "ko", "en"),
    quoted.replace("/guide", "/ko/guide").replace("/other", "/ko/other"),
  );
  // Prose after the destination still makes the line a paragraph, so its
  // continuation stays prose.
  const prose = "[one]: /guide text\n[two]: /other\n\n[one] [two]\n";
  assert.equal(localizeLinks(prose, "ko", "en"), prose);
});

test("definitions at any list item continuation depth localize and stay protected", () => {
  // Content after a wide marker, an ordered marker of two or more digits, a
  // marker with extra spaces and nested items sits four or more columns in.
  // CommonMark strips the item's content offset, so each is a definition.
  for (const [name, source] of [
    ["two-digit ordered marker", "10. [read][a]\n\n    [a]: /guide\n"],
    ["wide ordered marker", "1.  [read][a]\n\n    [a]: /guide\n"],
    ["wide bullet marker", "-   [read][a]\n\n    [a]: /guide\n"],
    ["nested bullets", "- one\n  - two\n\n    [a]: /guide\n\n[a]\n"],
    ["nested ordered items", "1. one\n   1. two\n\n      [a]: /guide\n\n[a]\n"],
    ["definition on the marker line", "10. [a]: /guide\n\n[a]\n"],
    [
      "second definition of the same item",
      "10. [a]: /guide\n    [b]: /guide\n\n[a] [b]\n",
    ],
    ["list item in a block quote", "> 10. one\n>\n>     [a]: /guide\n\n[a]\n"],
  ]) {
    const localized = localizeLinks(source, "ko", "en");
    assert.equal(
      localized,
      source.replaceAll("/guide", "/ko/guide"),
      `${name} localizes`,
    );
    assert.throws(
      () =>
        validateTranslation(
          source,
          source.replaceAll("/guide", "/another"),
          true,
        ),
      /Translation changed protected links\./u,
      `${name} protects the destination`,
    );
    validateTranslation(source, source, true);
  }
  // A resolved reference use cannot be removed from the translation.
  const used = "10. [read][a]\n\n    [a]: /guide\n";
  assert.throws(
    () => validateTranslation(used, "10. read\n\n    [a]: /guide\n", true),
    /Translation changed protected links\./u,
  );
  validateTranslation(used, "10. [lire][a]\n\n    [a]: /guide\n", true);

  // Indented code is no definition: 5 or more columns after a marker, 4 or
  // more at the top level, and one more column than a list item's content.
  for (const [name, code] of [
    ["marker line", "-     [a]: /guide\n\n[a]\n"],
    ["ordered marker line", "1.     [a]: /guide\n\n[a]\n"],
    ["top level", "Text.\n\n    [a]: /guide\n\n[a]\n"],
    ["bullet item continuation", "- one\n\n      [a]: /guide\n\n[a]\n"],
    [
      "two-digit ordered item continuation",
      "10. one\n\n        [a]: /guide\n\n[a]\n",
    ],
    [
      "nested item continuation",
      "- one\n  - two\n\n        [a]: /guide\n\n[a]\n",
    ],
  ]) {
    assert.equal(localizeLinks(code, "ko", "en"), code, name);
    assert.throws(
      () => validateTranslation(code, code.replace("/guide", "/another"), true),
      /Translation changed protected code/u,
      name,
    );
  }

  // A continuation of a paragraph in a deep item stays prose.
  const prose = "10. Item route.\n    [a]: /guide\n\n[a]\n";
  assert.equal(localizeLinks(prose, "ko", "en"), prose);
  validateTranslation(prose, prose.replace("/guide", "/another"), true);
});

test("a thematic break after a reference definition is not a Setext underline", () => {
  const withBreak = "[a]: /x\n---\n\nprose\n";
  const withBlank = "[a]: /x\n\n---\n\nother prose\n";
  // Both layouts are a definition, a thematic break and a paragraph.
  validateTranslation(withBreak, withBlank, true);
  validateTranslation(withBlank, withBreak, true);
  validateTranslation(withBreak, "[a]: /x\n---\n\nautre prose\n", true);
  // Several definitions and a titled definition are consumed the same way.
  validateTranslation(
    '[a]: /x\n[b]: /y "Title"\n---\n\nprose\n',
    '[a]: /x\n[b]: /y "Titre"\n\n---\n\nprose\n',
    true,
  );
  // A definition in a block quote followed by a break is no heading either.
  validateTranslation("> [a]: /x\n> ---\n", "> [a]: /x\n>\n> ---\n", true);
  // The definition-only paragraph yields no heading, so a heading that a
  // translation adds still changes the signature.
  assert.throws(
    () =>
      validateTranslation(
        withBreak,
        "[a]: /x\n\n---\n\n# Titre\n\nprose\n",
        true,
      ),
    /Translation changed protected heading structure/u,
  );
  // `===` cannot be a break, so a definition plus `===` stays one paragraph.
  validateTranslation("[a]: /x\n===\n", "[a]: /x\n===\n", true);
});

test("a real Setext heading keeps its level and ID validation", () => {
  validateTranslation("Title\n---\n", "Titre\n---\n", true);
  validateTranslation("Title\n===\n", "Titre\n===\n", true);
  assert.throws(
    () => validateTranslation("Title\n---\n", "Titre\n===\n", true),
    /Translation changed protected heading structure/u,
  );
  assert.throws(
    () => validateTranslation("Title\n---\n", "Titre\n\n---\n", true),
    /Translation changed protected heading structure/u,
  );
  assert.throws(
    () =>
      validateTranslation("Title {#id}\n---\n", "Titre {#other}\n---\n", true),
    /Translation changed protected heading IDs/u,
  );
  // A definition before the paragraph does not stop the underline.
  validateTranslation("[a]: /x\nTitle\n---\n", "[a]: /x\nTitre\n---\n", true);
  assert.throws(
    () =>
      validateTranslation(
        "[a]: /x\nTitle\n---\n",
        "[a]: /x\nTitre\n===\n",
        true,
      ),
    /Translation changed protected heading structure/u,
  );
});

test("a definition that continues a paragraph stays prose before an underline", () => {
  // The reference-like line continues the paragraph, so it is the Setext
  // heading text, not a definition.
  const source = "Intro text\n[a]: /x\n---\n";
  assert.equal(localizeLinks(source, "ko", "en"), source);
  validateTranslation(source, "Intro\n[a]: /y\n---\n", true);
  assert.throws(
    () => validateTranslation(source, "Intro text\n[a]: /x\n\n---\n", true),
    /Translation changed protected heading structure/u,
  );
});

test("backtick lines in a raw HTML block never open a Markdown fence", () => {
  const block = "<pre>\n```\n</pre>\n\n";
  // The block closes at `</pre>`, so the heading after it is ordinary text.
  validateTranslation(`${block}# Heading\n`, `${block}# Titre\n`, true);
  validateTranslation(
    `${block}# Heading {#intro}\n`,
    `${block}# Titre {#intro}\n`,
    true,
  );
  // The ordinary scan resumes after the block: the level and ID stay checked.
  assert.throws(
    () =>
      validateTranslation(`${block}# Heading\n`, `${block}## Titre\n`, true),
    /Translation changed protected heading structure/u,
  );
  assert.throws(
    () =>
      validateTranslation(
        `${block}# Heading {#intro}\n`,
        `${block}# Titre {#other}\n`,
        true,
      ),
    /Translation changed protected heading IDs/u,
  );
  // The other type 1 tags, uppercase tags, a one-line block and a block
  // inside a block quote behave the same.
  for (const [name, html] of [
    ["script", "<script>\n```\n</script>\n"],
    ["style", "<style>\n```\n</style>\n"],
    ["textarea", "<textarea>\n```\n</textarea>\n"],
    ["uppercase", "<PRE>\n```\n</Pre>\n"],
    ["one line", "<pre>```</pre>\n"],
    ["with attributes", '<pre class="x">\n```\n</pre>\n'],
    ["in a block quote", "> <pre>\n> ```\n> </pre>\n"],
  ]) {
    validateTranslation(`${html}\n# Heading\n`, `${html}\n# Titre\n`, true);
    assert.throws(
      () =>
        validateTranslation(
          `${html}\n# Heading\n`,
          `${html}\n## Titre\n`,
          true,
        ),
      /Translation changed protected heading structure/u,
      name,
    );
  }
  // The block can follow paragraph text without a blank line.
  validateTranslation(
    "Text\n<pre>\n```\n</pre>\n\n# Heading\n",
    "Texte\n<pre>\n```\n</pre>\n\n# Titre\n",
    true,
  );
});

// Each block holds a literal fence marker line that CommonMark treats as HTML
// text: types 3 to 7 end at a delimiter or a blank line, not at the marker.
const HTML_BLOCKS_WITH_FENCE_MARKER = [
  ["processing instruction", "<?php\n```\n?>\n"],
  ["processing instruction with tildes", "<?php\n~~~\n?>\n"],
  ["declaration", "<!DOCTYPE html\n```\n>\n"],
  ["CDATA section", "<![CDATA[\n```\n]]>\n"],
  ["block-level tag", "<div>\n```\n</div>\n"],
  ["block-level tag with tildes", "<div>\n~~~\n</div>\n"],
  ["closing block-level tag", "</div>\n```\n"],
  ["details", "<details>\n```\n</details>\n"],
  ["uppercase tag name", "<DIV>\n```\n</DIV>\n"],
  ["tag with an attribute", '<div class="a">\n```\n</div>\n'],
  ["standalone inline tag", "<span>\n```\n</span>\n"],
  ["standalone custom element", "<custom-el>\n```\n</custom-el>\n"],
  ["standalone closing tag", "</span>\n```\n"],
  ["standalone tag with attributes", '<a href="/x" class=y>\n```\n</a>\n'],
  ["standalone tag, trailing space", "<span> \n```\n</span>\n"],
  ["block quote", "> <div>\n> ```\n> </div>\n"],
  ["list item", "- <div>\n  ```\n  </div>\n"],
  ["list item with a standalone tag", "1. <span>\n   ```\n   </span>\n"],
  ["after paragraph text", "Text\n<div>\n```\n</div>\n"],
];

test("fence markers in an HTML block of types 3 to 7 are HTML text", () => {
  const code = "```\ncode\n```\n";
  const other = "```\nother\n```\n";
  for (const [name, html] of HTML_BLOCKS_WITH_FENCE_MARKER) {
    for (const newline of ["\n", "\r\n"]) {
      const eol = (text) => text.replaceAll("\n", newline);
      // The block ends at its delimiter or blank line, so the fence after it
      // is a real code block: its text cannot change.
      assert.throws(
        () =>
          validateTranslation(
            eol(`${html}\n${code}`),
            eol(`${html}\n${other}`),
            true,
          ),
        /Translation changed protected code blocks/u,
        name,
      );
      // Prose after the block is ordinary text: its heading text can change
      // while the level and the ID stay checked.
      validateTranslation(
        eol(`${html}\n# Heading {#id}\n`),
        eol(`${html}\n# Titre {#id}\n`),
        true,
      );
      assert.throws(
        () =>
          validateTranslation(
            eol(`${html}\n# Heading\n`),
            eol(`${html}\n## Titre\n`),
            true,
          ),
        /Translation changed protected heading structure/u,
        name,
      );
    }
    // Link localization leaves the real fence alone and still localizes the
    // prose link after it.
    const source = `${html}\n\`\`\`\n[a](/example)\n\`\`\`\n\n[b](/example)\n`;
    assert.equal(
      localizeLinks(source, "ko", "en"),
      source.replace("\n[b](/example)", "\n[b](/ko/example)"),
      name,
    );
  }
});

test("HTML block of types 3 to 7 boundaries follow CommonMark", () => {
  const code = "```\ncode\n```\n";
  const other = "```\nother\n```\n";
  const rejected = (source) => {
    try {
      // Change the last fence, which is the one a case expects to be code.
      const at = source.lastIndexOf(code);
      validateTranslation(
        source,
        source.slice(0, at) + other + source.slice(at + code.length),
        true,
      );
      return false;
    } catch (error) {
      assert.match(error.message, /Translation changed protected code blocks/u);
      return true;
    }
  };
  // With no blank line the fence marker and the code stay inside the block,
  // so the text between the markers is HTML and can change.
  for (const html of ["<div>\n", "<?php\n", "<span>\n", "<!A\n", "<![CDATA[\n"])
    assert.equal(rejected(`${html}${code}`), false, html);
  // A type 7 block cannot interrupt a paragraph, so the fence after it is a
  // real fence, while a type 6 block interrupts the paragraph.
  assert.equal(rejected(`Text\n<span>\n${code}`), true);
  assert.equal(rejected(`Text\n<div>\n\`\`\`\n</div>\n\n${code}`), true);
  // A tag followed by text or split across lines is no type 7 start.
  assert.equal(rejected(`<span>x\n${code}`), true);
  assert.equal(rejected(`<span\nclass="a">\n${code}`), true);
  // A tag name that only starts like a block-level name is no type 6 start
  // (here text follows the tag, so it is no type 7 start either).
  assert.equal(rejected(`<divx> text\n${code}`), true);
  assert.equal(rejected(`<div-x y> text\n${code}`), true);
  // `<?>` already holds `?>`, so the block ends on its own line.
  assert.equal(rejected(`<?>\n${code}`), true);
  // An end delimiter that comes only later does not close the block early.
  assert.equal(rejected(`<?php\n${code}?>\n\n${code}`), true);
  assert.equal(rejected(`<div>\n\n${code}`), true);
  // Comments, inline HTML and prose stay as before.
  assert.equal(rejected(`<!-- c\n${code}-->\n\n${code}`), true);
  assert.equal(rejected(`Text <span>\n${code}`), true);
  assert.equal(rejected(`<pre>\n\`\`\`\n</pre>\n\n${code}`), true);
});

test("Markdown fences outside raw HTML blocks stay protected", () => {
  assert.throws(
    () =>
      validateTranslation(
        "```\ncode\n```\n\n# Heading\n",
        "```\nother\n```\n\n# Titre\n",
        true,
      ),
    /Translation changed protected code blocks/u,
  );
  // A real fence after a closed raw HTML block is still code.
  const html = "<pre>\n```\n</pre>\n\n";
  assert.throws(
    () =>
      validateTranslation(
        `${html}\`\`\`\ncode\n\`\`\`\n`,
        `${html}\`\`\`\nother\n\`\`\`\n`,
        true,
      ),
    /Translation changed protected code blocks/u,
  );
  // Text that only starts with the tag name is not a raw HTML block.
  assert.throws(
    () =>
      validateTranslation(
        "<prefix> text\n```\ncode\n```\n",
        "<prefix> text\n```\nother\n```\n",
        true,
      ),
    /Translation changed protected code blocks/u,
  );
});

// An opening bracket in one block and a closing `](/example)` in another are
// two pieces of plain text, so nothing pairs them.
const SEPARATED_BRACKETS = [
  ["blank line", "para [unmatched\n\nplain ](/example) text\n"],
  ["blank line with whitespace", "para [unmatched\n \t\nplain ](/example)\n"],
  ["heading", "para [unmatched\n# Heading\n](/example) text\n"],
  ["heading text", "# Heading [unmatched\n\nplain ](/example)\n"],
  ["list item", "- item [unmatched\n- plain ](/example)\n"],
  ["block quote", "> quoted [unmatched\n\nplain ](/example)\n"],
  ["fence", "para [unmatched\n```\ncode\n```\n](/example) text\n"],
  ["thematic break", "para [unmatched\n\n***\n\nplain ](/example)\n"],
  ["comment", "para [unmatched\n<!-- note -->\nplain ](/example)\n"],
  ["comment text", "<!-- [ -->\n\nplain ](/example)\n"],
  ["image opener", "para ![unmatched\n\nplain ](/example) text\n"],
];

test("bracket openers do not pair across Markdown blocks", () => {
  for (const [name, text] of SEPARATED_BRACKETS) {
    assert.equal(localizeLinks(text, "ko", "en"), text, name);
    // The closing notation is prose, so a translation can change it.
    validateTranslation(text, text.replace("/example", "/other"), true);
    validateTranslation(text, text.replace("](/example)", ""), true);
  }
});

test("inline links inside one block still localize and stay protected", () => {
  for (const [name, text, localized] of [
    ["one line", "para [a](/example) text\n", "para [a](/ko/example) text\n"],
    [
      "multiline text",
      "para [unmatched\nstill text](/example) text\n",
      "para [unmatched\nstill text](/ko/example) text\n",
    ],
    [
      "multiline destination",
      "para [a](\n/example) text\n",
      "para [a](\n/ko/example) text\n",
    ],
    [
      "block quote lines",
      "> quoted [unmatched\n> still text](/example)\n",
      "> quoted [unmatched\n> still text](/ko/example)\n",
    ],
    [
      "list item lines",
      "- item [unmatched\n  still text](/example)\n",
      "- item [unmatched\n  still text](/ko/example)\n",
    ],
    ["heading", "# Heading [a](/example)\n", "# Heading [a](/ko/example)\n"],
    [
      "second block",
      "para [unmatched\n\nplain [a](/example) text\n",
      "para [unmatched\n\nplain [a](/ko/example) text\n",
    ],
    [
      "image beside literal opener",
      "para [unmatched\n\n![a](/example) text [b](/example)\n",
      "para [unmatched\n\n![a](/example) text [b](/ko/example)\n",
    ],
  ]) {
    assert.equal(localizeLinks(text, "ko", "en"), localized, name);
    validateTranslation(text, text, true);
    assert.throws(
      () => validateTranslation(text, localized, true),
      /Translation changed protected links/u,
      name,
    );
    assert.throws(
      () => validateTranslation(text, text.replace("/example", "/other"), true),
      /Translation changed protected links/u,
      name,
    );
  }
  // A link opener in one block cannot be kept by a translation that moves
  // its closing bracket into another block.
  assert.throws(
    () =>
      validateTranslation(
        "para [a](/example) text\n",
        "para [a\n\n](/example) text\n",
        true,
      ),
    /Translation changed protected links/u,
  );
});

// Each row is a link that CommonMark (micromark 4.0.3) renders as one link to
// `/guide` although its resource continues on a later line behind the markers
// of a block container. The markers belong to the block structure, not to the
// destination, the title or the closing parenthesis.
const CONTAINER_RESOURCES = [
  ["destination on the next quoted line", "> [Guide](\n> /guide)\n"],
  ["quote marker without a following space", "> [Guide](\n>/guide)\n"],
  ["quote marker followed by a tab", ">\t[Guide](\n>\t/guide)\n"],
  ["nested quotes", "> > [Guide](\n> > /guide)\n"],
  ["nested quote with one marker", "> > [Guide](\n> /guide)\n"],
  ["lazy continuation line", "> [Guide](\n/guide)\n"],
  ["CRLF", "> [Guide](\r\n> /guide)\r\n"],
  ["title on the next quoted line", '> [Guide](/guide\n> "t")\n'],
  ["closing parenthesis on the next quoted line", "> [Guide](/guide\n> )\n"],
  ["closing parenthesis without a space", '> [Guide](/guide "t"\n>)\n'],
  [
    "title and closing parenthesis on later lines",
    "> [Guide](\n> /guide\n> 't'\n> )\n",
  ],
  ["angle destination and title", "> [Guide](\n> </guide?a=1#b> 'T'\n> )\n"],
  ["list item indentation", "- [Guide](\n  /guide)\n"],
  ["quote in a list item", "- > [Guide](\n  > /guide)\n"],
  ["list item in a quote", "> - [Guide](\n>   /guide)\n"],
  ["Setext heading in a quote", "> [Guide](\n> /guide)\n> ===\n"],
];

test("inline link resources that continue behind block container markers localize and stay protected", () => {
  for (const [name, text] of CONTAINER_RESOURCES) {
    // The localized text keeps every other byte, including the markers, the
    // title spelling, the angle delimiters, the query and the fragment.
    const localized = text.replace("/guide", "/ko/guide");
    assert.notEqual(localized, text, name);
    assert.equal(localizeLinks(text, "ko", "en"), localized, name);
    validateTranslation(text, text, true);
    for (const changed of [
      localized,
      text.replace("/guide", "/other"),
      text.replace("/guide", ""),
      text.replace("[Guide](", "[Guide] ("),
    ])
      if (changed !== text)
        assert.throws(
          () => validateTranslation(text, changed, true),
          /Translation changed protected links/u,
          name,
        );
  }
  // The same-line control and a link in a plain paragraph behave alike.
  for (const text of ["> [Guide](/guide)\n", "[Guide](\n/guide)\n"]) {
    assert.equal(
      localizeLinks(text, "ko", "en"),
      text.replace("/guide", "/ko/guide"),
    );
  }
});

test("a quote marker that no block consumed is not skipped inside a link resource", () => {
  // The renderer reads no link in these inputs: the second line opens a block
  // quote (or a nested one) and interrupts the paragraph, so its `>` is a
  // marker of that quote, not part of a destination.
  for (const text of ["[Guide](\n> /guide)\n", "> [Guide](\n> > /guide)\n"]) {
    assert.equal(localizeLinks(text, "ko", "en"), text, text);
    validateTranslation(text, text.replace("/guide", "/other"), true);
  }
  // A `>` after a consumed marker stays part of the destination.
  const literal = "> [Guide](\n> />guide)\n";
  assert.equal(
    localizeLinks(literal, "ko", "en"),
    literal.replace("/>guide", "/ko/>guide"),
  );
});

test("code spans and heading IDs treat a link that continues behind container markers as the renderer does", () => {
  // A backtick in the title of a quoted multiline link opens no code span, as
  // in the unquoted control, and the later span stays one span.
  for (const text of [
    '> [a](/x\n> "`") and `code`\n',
    '[a](/x\n"`") and `code`\n',
  ]) {
    const { code } = scanMarkdown(text);
    assert.deepEqual(
      code.map(({ start, end }) => text.slice(start, end)),
      ["`code`"],
      text,
    );
  }
  // An explicit ID marker inside a link label belongs to the generated anchor.
  for (const text of ["> [a {#id}](\n> /x)\n> ===\n", "[a {#id}](\n/x)\n===\n"])
    assert.deepEqual(
      scanMarkdown(text).headings,
      [{ level: 1, ids: [] }],
      text,
    );
  assert.deepEqual(scanMarkdown("> # [a {#id}](\n> /x)\n").headings, [
    { level: 1, ids: ["{#id}"] },
  ]);
});

async function lockProject(t) {
  const root = await temporary(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
      { lang: "ja", label: "Japanese" },
    ],
  });
  await writeJson(join(root, "i18n/messages/en.json"), { greeting: "Hello" });
  return root;
}

// Runs `second` with temporary-directory variables that differ from the
// first generation, so a lock below the temporary directory cannot exclude it.
async function withOtherTemporaryRoot(t, second) {
  const other = await temporary(t);
  const names = ["TMPDIR", "TMP", "TEMP"];
  const saved = names.map((name) => [name, process.env[name]]);
  for (const name of names) process.env[name] = other;
  try {
    return await second();
  } finally {
    for (const [name, value] of saved)
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
  }
}

// A translator that blocks until `release` is called, then returns or throws.
function pausedTranslator(failure) {
  let reached;
  let release;
  const entered = new Promise((resolve) => (reached = resolve));
  const gate = new Promise((resolve) => (release = resolve));
  return {
    entered,
    release,
    translate: async (_locale, input) => {
      reached();
      await gate;
      if (failure) throw new Error("translator failed");
      return Object.fromEntries(
        Object.entries(input).map(([key, value]) => [key, `T ${value}`]),
      );
    },
  };
}

// Converts a promise into one that never rejects, so a late rejection is never
// unhandled and joining it cannot replace another failure.
function settlement(promise) {
  return promise.then(
    (value) => ({ value }),
    (error) => ({ error }),
  );
}

// Runs `body` while the generation sits in a paused translator. Entry is raced
// against the generation settling, so a generation that rejects or completes
// before the translator starts fails the test with its own error instead of
// hanging. The translator is always released and the generator joined in
// `finally`; the join never rejects, so it cannot replace the original failure.
// Returns the settlement of the generation.
async function whilePaused(paused, running, body) {
  const outcome = settlement(running);
  try {
    const early = await Promise.race([
      paused.entered.then(() => undefined),
      outcome,
    ]);
    if (early && "error" in early) throw early.error;
    if (early) {
      throw new Error("generation completed before the translator was entered");
    }
    await body();
  } finally {
    paused.release();
    await outcome;
  }
  return outcome;
}

async function rejectedWhileLocked(t, root, lock) {
  let calls = 0;
  await withOtherTemporaryRoot(t, async () => {
    await assert.rejects(
      generate(
        await loadProject(root),
        async () => {
          calls++;
          return {};
        },
        "ja",
      ),
      (error) =>
        /already running for this app/u.test(error.message) &&
        error.message.includes(lock),
    );
  });
  assert.equal(calls, 0);
}

async function generateJapanese(t, root) {
  return withOtherTemporaryRoot(t, async () =>
    generate(await loadProject(root), async (_locale, input) => input, "ja"),
  );
}

for (const failure of [false, true]) {
  test(`generation locks the app directory across temporary roots (${failure ? "failing" : "successful"} first run)`, async (t) => {
    const root = await lockProject(t);
    const lock = join(root, "i18n/.translation.lock");
    const first = pausedTranslator(failure);
    const result = await whilePaused(
      first,
      generate(await loadProject(root), first.translate, "ko"),
      async () => {
        assert.equal((await stat(lock)).isDirectory(), true);
        await rejectedWhileLocked(t, root, lock);
      },
    );
    // The lock is released on success and on a thrown failure.
    await assert.rejects(stat(lock), { code: "ENOENT" });
    if (failure) {
      assert.match(result.error.message, /translator failed/u);
      assert.equal(await generateJapanese(t, root), 1);
      const state = JSON.parse(
        await readFile(join(root, "i18n/state.json"), "utf8"),
      );
      assert.deepEqual(Object.keys(state), ["ja"]);
      return;
    }
    assert.equal(result.value, 1);
    assert.equal(await generateJapanese(t, root), 1);
    const state = JSON.parse(
      await readFile(join(root, "i18n/state.json"), "utf8"),
    );
    assert.deepEqual(Object.keys(state).sort(), ["ja", "ko"]);
    assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  });
}

test("a generation in one app does not block another app", async (t) => {
  const root = await lockProject(t);
  const other = await lockProject(t);
  const first = pausedTranslator(false);
  const result = await whilePaused(
    first,
    generate(await loadProject(root), first.translate, "ko"),
    async () => {
      assert.equal(
        await withOtherTemporaryRoot(t, async () =>
          generate(await loadProject(other), async (_l, input) => input, "ja"),
        ),
        1,
      );
    },
  );
  assert.equal(result.value, 1);
});

test("a reference definition that only images use keeps its asset path", () => {
  const imageOnly = "![Site logo][logo]\n\n[logo]: /icon.svg\n";
  assert.equal(localizeLinks(imageOnly, "ko", "en"), imageOnly);
  // Full, collapsed and shortcut image references all mark the definition.
  const forms = [
    "![Logo][logo]\n\n[logo]: /icon.svg\n",
    "![logo][]\n\n[logo]: /icon.svg\n",
    "![logo]\n\n[logo]: </icon.svg>\n",
  ];
  for (const form of forms) assert.equal(localizeLinks(form, "ko", "en"), form);
  // The reference that uses the label can still change its text.
  validateTranslation(
    imageOnly,
    "![사이트 로고][logo]\n\n[logo]: /icon.svg\n",
    true,
  );
  assert.throws(() =>
    validateTranslation(
      imageOnly,
      "![사이트 로고][logo]\n\n[logo]: /ko/icon.svg\n",
      true,
    ),
  );
});

test("a reference definition that any link uses still localizes", () => {
  const link = "[Guide][page]\n\n[page]: /guide\n";
  assert.equal(
    localizeLinks(link, "ko", "en"),
    "[Guide][page]\n\n[page]: /ko/guide\n",
  );
  // One label shared by an image and a link is a route, because the link
  // needs the localized destination.
  const shared = "![Logo][shared] and [Logo][shared]\n\n[shared]: /guide\n";
  assert.equal(
    localizeLinks(shared, "ko", "en"),
    "![Logo][shared] and [Logo][shared]\n\n[shared]: /ko/guide\n",
  );
  // An unused definition keeps its previous behavior.
  assert.equal(
    localizeLinks("[unused]: /guide\n", "ko", "en"),
    "[unused]: /ko/guide\n",
  );
  // Definitions are matched by label, so an image-only definition next to a
  // link definition does not change the link definition.
  assert.equal(
    localizeLinks(
      "![Logo][logo] [Guide][page]\n\n[logo]: /icon.svg\n[page]: /guide\n",
      "ko",
      "en",
    ),
    "![Logo][logo] [Guide][page]\n\n[logo]: /icon.svg\n[page]: /ko/guide\n",
  );
});

test("the offline check does not route-check an image-only reference definition", async (t) => {
  const { root } = await project(t);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
    sourceOnly: {},
  });
  await mkdir(join(root, "docs/en"), { recursive: true });
  const source = [
    "# Setup",
    "",
    "![Site logo][logo]",
    "",
    "[Visible][page]",
    "",
    "[logo]: /icon.svg",
    "[page]: /#setup",
    "",
  ].join("\n");
  await writeFile(join(root, "docs/en/index.md"), source);
  const data = await loadProject(root);
  assert.equal(await generate(data, async (_locale, input) => input), 1);
  assert.equal(
    await readFile(join(root, "docs/ko/index.md"), "utf8"),
    source.replace("[page]: /#setup", "[page]: /ko/#setup"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});
