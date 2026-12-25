// SPDX-License-Identifier: Apache-2.0
// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  mkdir,
  mkdtemp,
  readFile,
  rm,
  symlink,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import yaml from "js-yaml";
import {
  fingerprint,
  generate,
  inspect,
  loadProject,
  localizeLinks,
  writeJson,
} from "./catalog.mjs";

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), "source-only-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const registry = {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
    sourceOnly: {
      pages: ["services/perfine/index.md"],
      messages: ["perfine"],
      sections: { "index.md": ["perfine"] },
    },
  };
  await writeJson(join(root, "i18n/locales.json"), registry);
  await writeJson(join(root, "i18n/messages/en.json"), {
    shared: "Shared",
    perfine: "Perfine guide",
  });
  await writeJson(join(root, "i18n/messages/ko.json"), {
    shared: "Translated",
  });
  await mkdir(join(root, "docs/en/services/perfine"), { recursive: true });
  await mkdir(join(root, "docs/ko"), { recursive: true });
  const source = "# Home\n\nShared text.\n";
  const english = `${source}<!-- i18n:source-only perfine -->\n[Perfine](/services/perfine/)\n<!-- i18n:end -->\n`;
  await writeFile(join(root, "docs/en/index.md"), english);
  await writeFile(
    join(root, "docs/en/services/perfine/index.md"),
    "# Perfine\n\n[Home](/)\n",
  );
  await writeFile(join(root, "docs/ko/index.md"), source);
  await writeJson(join(root, "i18n/state.json"), {
    ko: {
      "messages/shared": fingerprint("Shared"),
      "docs/index.md": fingerprint(source),
    },
  });
  return { root, registry, english };
}

test("English-only discovery preserves existing hashes and excludes only declared units from generation", async (t) => {
  const { root } = await fixture(t);
  let project = await loadProject(root);
  assert.equal(project.units.length, 4);
  assert.deepEqual((await inspect(project)).issues, []);
  const state = await readFile(join(root, "i18n/state.json"), "utf8");
  assert.equal(
    await generate(project, () => assert.fail("no translation needed")),
    0,
  );
  assert.equal(await readFile(join(root, "i18n/state.json"), "utf8"), state);
  await writeFile(join(root, "docs/en/services/perfine/new.md"), "# New\n");
  project = await loadProject(root);
  assert.deepEqual(
    (await inspect(project)).pending.map(({ unit }) => unit.id),
    ["docs/services/perfine/new.md"],
  );
  await generate(project, async (_locale, input) => input);
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("source-only sections do not hide shared source changes or invalid translations", async (t) => {
  const { root, english } = await fixture(t);
  await writeFile(
    join(root, "docs/en/index.md"),
    english.replace("[Perfine]", "[English guide]"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  await writeFile(
    join(root, "docs/en/index.md"),
    english.replace("Shared text.", "Updated shared text."),
  );
  assert.match(
    (await inspect(await loadProject(root))).issues.join(),
    /source changed/u,
  );
  await writeFile(
    join(root, "docs/ko/index.md"),
    "# Home\n\n[Broken](/ko/services/perfine/)\n",
  );
  assert.match(
    (await inspect(await loadProject(root))).issues.join(),
    /Unknown document route/u,
  );
});

test("obsolete source-only translations and state are rejected without deleting artifacts", async (t) => {
  const { root } = await fixture(t);
  await mkdir(join(root, "docs/ko/services/perfine"), { recursive: true });
  await writeFile(
    join(root, "docs/ko/services/perfine/index.md"),
    "# Unexpected\n",
  );
  await writeJson(join(root, "i18n/messages/ko.json"), {
    shared: "Translated",
    perfine: "Unexpected",
  });
  const state = JSON.parse(
    await readFile(join(root, "i18n/state.json"), "utf8"),
  );
  state.ko["docs/services/perfine/index.md"] = fingerprint("# Unexpected");
  await writeJson(join(root, "i18n/state.json"), state);
  const data = await loadProject(root);
  assert.equal((await inspect(data)).issues.length, 2);
  await assert.rejects(
    generate(data, () => assert.fail("no inference")),
    /obsolete translation/u,
  );
  assert.equal(
    await readFile(join(root, "docs/ko/services/perfine/index.md"), "utf8"),
    "# Unexpected\n",
  );
});

// The fingerprint ID has no catalog key and no translated file, so only the
// state entry makes it obsolete. The overlapping case above cannot detect a
// generator that stops collecting obsolete state entries, because its
// translated file reports the same ID.
test("an obsolete state entry without a translation is rejected before generation and preserved", async (t) => {
  const { root } = await fixture(t);
  const statePath = join(root, "i18n/state.json");
  const catalogPath = join(root, "i18n/messages/ko.json");
  const state = JSON.parse(await readFile(statePath, "utf8"));
  state.ko["messages/orphan"] = fingerprint("Orphan");
  await writeJson(statePath, state);
  const stateBytes = await readFile(statePath);
  const catalogBytes = await readFile(catalogPath);
  const data = await loadProject(root);
  const diagnostic =
    "ko: obsolete translation messages/orphan; remove it and its state entry explicitly.";
  assert.deepEqual((await inspect(data)).issues, [diagnostic]);
  await assert.rejects(
    generate(data, () => assert.fail("no inference")),
    (error) => {
      assert.equal(error.message, diagnostic);
      return true;
    },
  );
  assert.deepEqual(await readFile(statePath), stateBytes);
  assert.deepEqual(await readFile(catalogPath), catalogBytes);
});

test("declarations reject stale paths, keys, duplicates, glob patterns, and malformed sections", async (t) => {
  const { root, registry, english } = await fixture(t);
  for (const policy of [
    { pages: ["missing.md"] },
    { pages: ["services/perfine/*.md"] },
    { messages: ["missing"] },
    { messages: ["perfine", "perfine"] },
    { pages: ["../secret.md"] },
    { typo: [] },
    { sections: { "missing.md": ["perfine"] } },
    { sections: { "index.md": ["perfine", "perfine"] } },
  ]) {
    await writeJson(join(root, "i18n/locales.json"), {
      ...registry,
      sourceOnly: policy,
    });
    await assert.rejects(loadProject(root), /source-only/iu);
  }
  await writeJson(join(root, "i18n/locales.json"), registry);
  for (const text of [
    english.replace("<!-- i18n:end -->", ""),
    english.replace("perfine -->", "unknown -->"),
    english + "<!-- i18n:source-only perfine -->\nAgain\n<!-- i18n:end -->\n",
  ]) {
    await writeFile(join(root, "docs/en/index.md"), text);
    await assert.rejects(loadProject(root), /source-only/iu);
  }
});

test("MDX, empty pages, duplicate routes and broken English links cannot bypass discovery", async (t) => {
  const { root } = await fixture(t);
  const path = join(root, "docs/en/services/perfine/extra.md");
  await writeFile(path, "");
  await assert.rejects(loadProject(root), /Empty source page/u);
  await rm(path);
  await writeFile(`${path}x`, "# MDX\n");
  await assert.rejects(loadProject(root), /MDX/u);
  await rm(`${path}x`);
  await writeFile(join(root, "docs/en/services/perfine.md"), "# Duplicate\n");
  await assert.rejects(loadProject(root), /Duplicate document route/u);
  await rm(join(root, "docs/en/services/perfine.md"));
  await writeFile(path, "# Broken\n\n[Missing](/services/perfine/missing)\n");
  await assert.rejects(loadProject(root), /Unknown document route/u);
});

test("an English page under a locale prefix cannot share a route with a generated locale page", async (t) => {
  const { root, registry } = await fixture(t);
  const declare = (page) =>
    writeJson(join(root, "i18n/locales.json"), {
      ...registry,
      sourceOnly: {
        ...registry.sourceOnly,
        pages: [...registry.sourceOnly.pages, page],
      },
    });
  // Control: a distinct English-only route passes loading and inspection.
  await mkdir(join(root, "docs/en/help"), { recursive: true });
  await writeFile(join(root, "docs/en/help/index.md"), "# Help\n");
  await declare("help/index.md");
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  await rm(join(root, "docs/en/help"), { recursive: true });
  // `ko/index.md` and the generated Korean home both map to `/ko`.
  await mkdir(join(root, "docs/en/ko"), { recursive: true });
  await writeFile(join(root, "docs/en/ko/index.md"), "# Korean\n");
  await declare("ko/index.md");
  await assert.rejects(
    loadProject(root),
    (error) =>
      error.message ===
      "Duplicate document route: /ko (source page docs/en/ko/index.md, generated page docs/ko/index.md)",
  );
  // The collision does not depend on the page being declared English-only.
  await writeJson(join(root, "i18n/locales.json"), registry);
  await assert.rejects(loadProject(root), /Duplicate document route: \/ko /u);
  // The diagnostic for two source pages keeps its original wording.
  await rm(join(root, "docs/en/ko"), { recursive: true });
  await writeFile(join(root, "docs/en/services/perfine.md"), "# Duplicate\n");
  await assert.rejects(
    loadProject(root),
    (error) => error.message === "Duplicate document route: /services/perfine",
  );
});

test("route checks ignore bracket notation that spans Markdown blocks", async (t) => {
  const { root } = await fixture(t);
  const path = join(root, "docs/en/services/perfine/extra.md");
  const prose = "# Notation\n\npara [unmatched\n\nplain ](/missing) text\n";
  await writeFile(path, prose);
  // No route rewrite and no route-check failure for the literal notation.
  await loadProject(root);
  assert.equal(localizeLinks(prose, "ko", "en"), prose);
  // A generated shared page keeps the same body unchanged.
  await rm(path);
  const shared = join(root, "docs/en/notation.md");
  await writeFile(shared, prose);
  const generated = await loadProject(root);
  assert.equal(
    await generate(generated, async (_lang, input) => input, "ko"),
    1,
  );
  assert.equal(
    await readFile(join(root, "docs/ko/notation.md"), "utf8"),
    prose,
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  // Controls: true inline links still fail the route check, on one line and
  // across lines of the same paragraph.
  for (const link of [
    "[Missing](/missing)",
    "[Missing\ntext](/missing)",
    "para [unmatched\n\n[Missing](/missing)",
  ]) {
    await writeFile(path, `# Broken\n\n${link}\n`);
    await assert.rejects(
      loadProject(root),
      /Unknown document route in services\/perfine\/extra\.md: \/missing/u,
      link,
    );
  }
});

test("symbolic links cannot bypass discovery", async (t) => {
  const { root } = await fixture(t);
  const path = join(root, "docs/en/services/perfine/extra.md");
  try {
    await symlink("index.md", path, "file");
  } catch (error) {
    // Windows can require Developer Mode or symlink privilege for this fixture.
    if (
      (process.platform === "win32" && error.code === "EPERM") ||
      error.code === "ENOSYS" ||
      error.code === "ENOTSUP"
    ) {
      t.skip(`Cannot create a file symlink: ${error.code}`);
      return;
    }
    throw error;
  }
  await assert.rejects(loadProject(root), /symbolic links/u);
});

test("link localization keeps English-only destinations, suffixes and literal code", () => {
  const input =
    '[Perfine](/services/perfine/index.html?q=1#intro) [Shared](/guide/)\n[x]: /services/perfine/\nlink: "/services/perfine/"\n`[Code](/guide/)`';
  assert.equal(
    localizeLinks(input, "ko", "en", new Set(["/services/perfine"])),
    input.replace("](/guide/)", "](/ko/guide/)"),
  );
});

test("source-only routing checks both inline document forms and preserves shared images", async (t) => {
  const { root } = await fixture(t);
  const path = join(root, "docs/en/services/perfine/extra.md");
  const source = [
    "# Route and asset examples",
    "",
    '![Logo](/logo.svg "Shared image")',
    '[![Logo](</logo.svg?theme=light>)](</guide_(notes)?q=1#intro> "Guide")',
    "[Plain](/guide_(notes)?q=1#intro)",
    "[English](/services/perfine/) [Angle English](</services/perfine/>)",
    "[Relative](guide.md) [External](<https://example.test/guide>)",
    "[CDN](<//example.test/guide>)",
  ].join("\n");
  await writeFile(join(root, "docs/en/guide_(notes).md"), "# Guide\n");
  const sharedPath = join(root, "docs/en/examples.md");
  await writeFile(sharedPath, source);

  await generate(await loadProject(root), async (_locale, input) => input);
  const targetPath = join(root, "docs/ko/examples.md");
  const localized = await readFile(targetPath, "utf8");
  assert.equal(
    localized.trim(),
    source.replaceAll("/guide_(notes)?q=", "/ko/guide_(notes)?q="),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  for (const destination of ["/missing?q=1#intro", "</missing?q=1#intro>"]) {
    await writeFile(targetPath, `# Missing\n\n[Missing](${destination})\n`);
    assert.match(
      (await inspect(await loadProject(root))).issues.join("\n"),
      /Unknown document route in ko\/examples\.md: \/missing\?q=1#intro/u,
    );
    await writeFile(path, `# Missing\n\n[Missing](${destination})\n`);
    await assert.rejects(
      loadProject(root),
      /Unknown document route in services\/perfine\/extra\.md: \/missing\?q=1#intro/u,
    );
    await rm(path);
  }
});

test("frontmatter strings are not scanned for Markdown routes", async (t) => {
  const { root } = await fixture(t);
  const source = [
    "---",
    'description: "See [label](/not-a-page)"',
    "hero:",
    "  actions:",
    "    - text: Guide",
    "      link: /guide",
    "---",
    "# Mixed coverage",
    "",
    "[Guide](/guide)",
    "",
  ].join("\n");
  // The description path is not a document route, so it must neither be
  // prefixed nor reach the route validation.
  assert.equal(
    localizeLinks(source, "ko", "en"),
    source
      .replace("link: /guide", "link: /ko/guide")
      .replace("[Guide](/guide)", "[Guide](/ko/guide)"),
  );
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  await writeFile(join(root, "docs/en/mixed.md"), source);
  await generate(await loadProject(root), async (_locale, input) => input);
  const localized = await readFile(join(root, "docs/ko/mixed.md"), "utf8");
  assert.ok(localized.includes('description: "See [label](/not-a-page)"'));
  assert.ok(localized.includes("link: /ko/guide"));
  assert.ok(localized.includes("[Guide](/ko/guide)"));
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("formatted source-only sections preserve hashes and literal marker examples", async (t) => {
  const { root, english } = await fixture(t);
  await writeFile(
    join(root, "docs/en/index.md"),
    english
      .replace("-->\n[Perfine]", "-->\n\n[Perfine]")
      .replace("\n<!-- i18n:end -->\n", "\n\n<!-- i18n:end -->\n\n"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  await writeFile(
    join(root, "docs/en/services/perfine/index.md"),
    [
      "# Perfine",
      "",
      "```md",
      "<!-- i18n:source-only example -->",
      "Example",
      "<!-- i18n:end -->",
      "```",
      "",
      "   ~~~md",
      "<!-- i18n:source-only indented -->",
      "[Example](/literal-missing-route/)",
      "<!-- i18n:end -->",
      "  ~~~~",
      "",
    ].join("\n"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("generation retains source-only links but still tracks shared keys and pages", async (t) => {
  const { root } = await fixture(t);
  await writeFile(
    join(root, "docs/en/shared.md"),
    "# Shared\n\n[English guide](/services/perfine/?q=1#intro) [Home](/)\n",
  );
  await writeJson(join(root, "i18n/messages/en.json"), {
    shared: "Changed",
    perfine: "Changed English guide",
    newKey: "New shared text",
  });
  const calls = [];
  await generate(await loadProject(root), async (_locale, input) => {
    calls.push(...Object.keys(input));
    return input;
  });
  assert.deepEqual(calls.sort(), [
    "docs/shared.md",
    "messages/newKey",
    "messages/shared",
  ]);
  assert.match(
    await readFile(join(root, "docs/ko/shared.md"), "utf8"),
    /\[English guide\]\(\/services\/perfine\/\?q=1#intro\) \[Home\]\(\/ko\/\)/u,
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("generation and offline inspection preserve explicit locale routes", async (t) => {
  const { root, registry } = await fixture(t);
  registry.locales.push({ lang: "fr", label: "French" });
  await writeJson(join(root, "i18n/locales.json"), registry);
  const source = [
    "# Guide",
    "",
    "[Korean guide](</ko/guide.html?q=1#step>)",
    "[Local guide](/guide/?q=2#step)",
    "[English guide](/services/perfine/?q=3#step)",
    "![Guide preview](/images/guide.png)",
    "",
  ].join("\n");
  const path = join(root, "docs/en/guide.md");
  await writeFile(path, source);

  await generate(await loadProject(root), async (_locale, input) => input);

  assert.equal(
    await readFile(join(root, "docs/fr/guide.md"), "utf8"),
    source.replace("](/guide/", "](/fr/guide/"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  await writeFile(path, source.replace("/ko/guide.html", "/ko/missing.html"));
  await assert.rejects(
    loadProject(root),
    /Unknown document route.*\/ko\/missing\.html/u,
  );
});

test("angle-enclosed reference destinations are validated as document routes", async (t) => {
  const { root } = await fixture(t);
  await writeFile(
    join(root, "docs/en/examples.md"),
    "# Examples\n\n[ok]: </guide>\n",
  );
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.match(
    await readFile(join(root, "docs/ko/examples.md"), "utf8"),
    /\[ok\]: <\/ko\/guide>/u,
  );
  await writeFile(
    join(root, "docs/en/examples.md"),
    "# Examples\n\n[bad]: </missing?q=1#intro>\n",
  );
  await assert.rejects(
    loadProject(root),
    /Unknown document route in examples\.md: \/missing\?q=1#intro/u,
  );
});

test("body lines that start with link: are prose, while frontmatter link fields are routes", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const source = [
    "---",
    "hero:",
    "  actions:",
    "    - theme: brand",
    '      link: "/guide"',
    "---",
    "# Examples",
    "",
    "link: /not-a-route",
    "  - link: /also-not-a-route",
    "[Guide](/guide)",
    "",
  ].join("\n");
  const sourcePath = join(root, "docs/en/examples.md");
  await writeFile(sourcePath, source);

  await generate(await loadProject(root), async (_locale, input) => input);
  const targetPath = join(root, "docs/ko/examples.md");
  assert.equal(
    await readFile(targetPath, "utf8"),
    source
      .replace('link: "/guide"', 'link: "/ko/guide"')
      .replace("](/guide)", "](/ko/guide)"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  // A frontmatter field still needs a known route.
  await writeFile(sourcePath, source.replace('"/guide"', '"/missing"'));
  await assert.rejects(
    loadProject(root),
    /Unknown document route in examples\.md: \/missing/u,
  );
});

test("flow and block YAML frontmatter links are localized and validated", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const frontmatter = (hero) =>
    ["---", "pageType: home", "hero:", ...hero, "---", "# Home", ""].join("\n");
  const flow = [
    "  actions:",
    "    - { theme: brand, text: Start, link: '/guide' }",
    '    - {"theme": "alt", "link": "/guide?tab=one#start"}',
    "    - { text: Source, link: /services/perfine/ }",
    "    - { text: Docs, link: /guide}",
    "    - { text: Docs, link: https://example.test/guide }",
    "    - { text: CDN, link: //example.test/guide }",
    '    - text: "Prose with link: /missing inside a quoted string"',
    "    - theme: brand",
    "      link: /guide # trailing comment",
  ];
  const source = frontmatter(flow);
  const sourcePath = join(root, "docs/en/home.md");
  await writeFile(sourcePath, source);

  await generate(await loadProject(root), async (_locale, input) => input);
  const localized = await readFile(join(root, "docs/ko/home.md"), "utf8");
  assert.equal(
    localized,
    source
      .replace("link: '/guide'", "link: '/ko/guide'")
      .replace('"/guide?tab=one#start"', '"/ko/guide?tab=one#start"')
      .replace("link: /guide}", "link: /ko/guide}")
      .replace("link: /guide #", "link: /ko/guide #"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  for (const unknown of [
    "    - { text: Bad, link: '/missing' }",
    "    - { text: Bad, link: /missing }",
    '    - {"text": "Bad", "link": "/missing"}',
    "    - { text: Bad, link: /missing}",
  ]) {
    await writeFile(sourcePath, frontmatter([...flow, unknown]));
    await assert.rejects(
      loadProject(root),
      /Unknown document route in home\.md: \/missing/u,
      unknown,
    );
  }

  // The offline check also reports a translation that kept a flow route.
  await writeFile(sourcePath, source);
  await writeFile(
    join(root, "docs/ko/home.md"),
    frontmatter([...flow, "    - { text: Bad, link: /missing }"]),
  );
  assert.match(
    (await inspect(await loadProject(root))).issues.join("\n"),
    /Unknown document route in ko\/home\.md: \/missing/u,
  );
});

test("a doubled quote in a single-quoted YAML link is part of the validated route", async (t) => {
  const { root } = await fixture(t);
  const frontmatter = (link) =>
    [
      "---",
      "pageType: home",
      "hero:",
      "  actions:",
      `    - { text: Start, link: ${link} }`,
      "---",
      "# Home",
      "",
    ].join("\n");
  const sourcePath = join(root, "docs/en/home.md");
  const single = frontmatter("'/guide''s/'");
  await writeFile(sourcePath, single);

  // Only the route that the YAML scalar decodes to satisfies the link.
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  await assert.rejects(
    loadProject(root),
    /Unknown document route in home\.md: \/guide''s\//u,
  );
  await rm(join(root, "docs/en/guide.md"));
  await writeFile(join(root, "docs/en/guide's.md"), "# Guide\n");
  await loadProject(root);
  // The double-quoted equivalent names the same route.
  await writeFile(sourcePath, frontmatter('"/guide\'s/"'));
  await loadProject(root);

  // The rewrite keeps the escape, so the scalar still decodes to the route.
  await writeFile(sourcePath, single);
  await generate(await loadProject(root), async (_locale, input) => input);
  const localized = await readFile(join(root, "docs/ko/home.md"), "utf8");
  assert.equal(localized, single.replace("'/guide''s/'", "'/ko/guide''s/'"));
  const [, front] = localized.split("---\n");
  assert.equal(yaml.load(front).hero.actions[0].link, "/ko/guide's/");

  // A preserved route is compared as a whole, in decoded form.
  const route = new Set(["/guide's"]);
  assert.equal(localizeLinks(single, "ko", "en", route), single);
  assert.equal(
    localizeLinks(single, "ko", "en", new Set(["/guide"])),
    single.replace("'/guide''s/'", "'/ko/guide''s/'"),
  );
});

test("a YAML escape in a double-quoted link is read like its literal spelling", async (t) => {
  const { root } = await fixture(t);
  const frontmatter = (link) =>
    [
      "---",
      "pageType: home",
      "hero:",
      "  actions:",
      `    - { text: Start, link: ${link} }`,
      "---",
      "# Home",
      "",
    ].join("\n");
  const sourcePath = join(root, "docs/en/home.md");
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  await writeFile(join(root, "docs/en/guide's.md"), "# Guide\n");
  const linkOf = async () => {
    const [, front] = (await readFile(join(root, "docs/ko/home.md"), "utf8"))
      .replace(/\r/gu, "")
      .split("---\n");
    return yaml.load(front).hero.actions[0].link;
  };

  // Every spelling of the leading slash localizes and validates like the
  // literal control, and the query string and the fragment stay intact.
  for (const slash of [
    "/",
    "\\/",
    "\\x2f",
    "\\x2F",
    "\\u002f",
    "\\U0000002f",
  ]) {
    const written = `"${slash}guide?q=1#part"`;
    await writeFile(sourcePath, frontmatter(written));
    await loadProject(root);
    await generate(await loadProject(root), async (_locale, input) => input);
    assert.equal(
      await readFile(join(root, "docs/ko/home.md"), "utf8"),
      frontmatter(`"/ko${slash}guide?q=1#part"`),
      slash,
    );
    assert.equal(await linkOf(), "/ko/guide?q=1#part", slash);
    assert.deepEqual(
      (await inspect(await loadProject(root))).issues,
      [],
      slash,
    );
  }

  // An escape in the middle of the route and an escaped quote decode too.
  await writeFile(sourcePath, frontmatter('"/guide\\x27s"'));
  await loadProject(root);
  await writeFile(sourcePath, frontmatter('"\\/guide\\u0027s"'));
  await loadProject(root);
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(await linkOf(), "/ko/guide's");

  // An unknown route is rejected the same way in every spelling.
  for (const slash of ["/", "\\/", "\\x2f", "\\u002f"]) {
    await writeFile(sourcePath, frontmatter(`"${slash}missing"`));
    await assert.rejects(
      loadProject(root),
      new RegExp(
        `Unknown document route in home\\.md: ${slash.replace(/\\/gu, "\\\\")}missing`,
        "u",
      ),
      slash,
    );
  }
});

test("an escaped protocol-relative YAML link is not a document route", async (t) => {
  const { root } = await fixture(t);
  const sourcePath = join(root, "docs/en/home.md");
  for (const link of [
    '"//example.test/a"',
    '"\\/\\/example.test/a"',
    '"\\x2f\\x2fexample.test/a"',
  ]) {
    const source = `---\nhero:\n  actions:\n    - { link: ${link} }\n---\n# Home\n`;
    await writeFile(sourcePath, source);
    await loadProject(root);
    assert.equal(localizeLinks(source, "ko", "en"), source, link);
  }
});

test("source-only validation reads Markdown escapes, character references and percent escapes", async (t) => {
  const { root, registry } = await fixture(t);
  registry.sourceOnly.pages.push("a(b)c.md", "a&b.md", "pricing/100%.md");
  await writeJson(join(root, "i18n/locales.json"), registry);
  await mkdir(join(root, "docs/en/pricing"), { recursive: true });
  await writeFile(join(root, "docs/en/a(b)c.md"), "# Parens\n");
  await writeFile(join(root, "docs/en/a&b.md"), "# Ampersand\n");
  await writeFile(join(root, "docs/en/pricing/100%.md"), "# Percent\n");
  const body = (...links) => `# Home\n\n${links.join("\n")}\n`;
  const sourcePath = join(root, "docs/en/home.md");
  const known = body(
    "[A](/a\\(b\\)c)",
    "[B](/a&amp;b)",
    "[C](</a&#38;b#top>)",
    "[D](/pricing/100%)",
    "[E](/pricing/100%25?q=1)",
    "[F]: /a&#x26;b",
  );
  await writeFile(sourcePath, known);
  await loadProject(root);

  // The English-only routes keep their written spelling when the page is
  // localized.
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(await readFile(join(root, "docs/ko/home.md"), "utf8"), known);

  // Unknown routes are still rejected, in every spelling.
  for (const unknown of [
    "[X](/missing\\(b\\))",
    "[X](/missing&amp;b)",
    "[X](/pricing/200%)",
    "[X](/a\\&amp;b)",
  ]) {
    await writeFile(sourcePath, body("[A](/a&amp;b)", unknown));
    await assert.rejects(
      loadProject(root),
      new RegExp(
        `Unknown document route in home\\.md: ${unknown
          .slice(4, -1)
          .replace(/[\\^$*+?.()|[\]{}]/gu, "\\$&")}`,
        "u",
      ),
      unknown,
    );
  }
});

// A block `link:` key can take its scalar from the next indented line, after
// an optional comment. The same-line, block scalar and nested mapping forms
// around it are the controls.
const CONTINUED_LINK_FRONTMATTER = [
  "---",
  "pageType: home",
  "hero:",
  "  actions:",
  "    - text: Plain",
  "      link:",
  "        /guide",
  "    - text: Quoted",
  "      link:",
  '        "/guide?tab=one#start"',
  "    - text: Comment",
  "      link: # trailing comment",
  "        # comment line",
  "",
  "        '/guide' # tail",
  "    - text: Source only",
  "      link:",
  "        /services/perfine/?q=1",
  "    - text: Same line",
  "      link: /guide",
  "    - text: Block scalar",
  "      link: |",
  "        /not-a-route",
  "    - text: Nested mapping",
  "      link:",
  "        key: /not-a-route",
  '        "/quoted": /not-a-route',
  "        /plain: /not-a-route",
  "    - text: Not indented",
  "      link:",
  "      /not-a-route: value",
  "---",
  "# Home",
  "",
].join("\n");

test("a block link value on the next line is localized and validated", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const localizedSource = CONTINUED_LINK_FRONTMATTER.replace(
    "        /guide\n",
    "        /ko/guide\n",
  )
    .replace('"/guide?tab=one#start"', '"/ko/guide?tab=one#start"')
    .replace("'/guide' # tail", "'/ko/guide' # tail")
    .replace("      link: /guide\n", "      link: /ko/guide\n");
  assert.equal(
    localizeLinks(
      CONTINUED_LINK_FRONTMATTER,
      "ko",
      "en",
      new Set(["/services/perfine"]),
    ),
    localizedSource,
  );
  // Explicit locale routes keep their path, as on one line.
  assert.equal(
    localizeLinks(
      "---\nlink:\n  /ko/guide\n---\n",
      "ko",
      "en",
      new Set(["/ko/guide"]),
    ),
    "---\nlink:\n  /ko/guide\n---\n",
  );
  // A CRLF source keeps its line endings.
  assert.equal(
    localizeLinks("---\r\nlink:\r\n  /guide\r\n---\r\n", "ko", "en"),
    "---\r\nlink:\r\n  /ko/guide\r\n---\r\n",
  );

  const sourcePath = join(root, "docs/en/home.md");
  await writeFile(sourcePath, CONTINUED_LINK_FRONTMATTER);
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/home.md"), "utf8"),
    localizedSource,
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  // An unknown route on the next line fails like the same-line form.
  for (const unknown of [
    "      link:\n        /missing",
    '      link:\n        "/missing?q=1#top"',
    "      link: # comment\n        '/missing'",
  ]) {
    await writeFile(
      sourcePath,
      CONTINUED_LINK_FRONTMATTER.replace(
        "---\n# Home",
        `    - text: Bad\n${unknown}\n---\n# Home`,
      ),
    );
    await assert.rejects(
      loadProject(root),
      /Unknown document route in home\.md: \/missing/u,
      unknown,
    );
  }
});

// The next-line value keeps its place when CRLF line endings, following
// fields, comments and flow mappings surround it.
test("a next-line link value is localized and validated in every layout", async (t) => {
  const cases = [
    {
      name: "CRLF with a following field",
      source: "---\r\nlink:\r\n  /guide\r\ntitle: Home\r\n---\r\n",
      expected: "---\r\nlink:\r\n  /ko/guide\r\ntitle: Home\r\n---\r\n",
    },
    {
      name: "LF with a following field",
      source: "---\nlink:\n  /guide\ntitle: Home\n---\n",
      expected: "---\nlink:\n  /ko/guide\ntitle: Home\n---\n",
    },
    {
      name: "nested CRLF with a following field",
      source:
        "---\r\nhero:\r\n  link:\r\n    /guide?a=1#top\r\n  title: x\r\n---\r\n",
      expected:
        "---\r\nhero:\r\n  link:\r\n    /ko/guide?a=1#top\r\n  title: x\r\n---\r\n",
    },
    {
      name: "quoted CRLF with a following field",
      source: "---\r\nlink:\r\n  '/guide'\r\ntitle: Home\r\n---\r\n",
      expected: "---\r\nlink:\r\n  '/ko/guide'\r\ntitle: Home\r\n---\r\n",
    },
    {
      name: "comment after the colon, CRLF",
      source:
        "---\r\nlink: # c\r\n  # note\r\n\r\n  /guide # tail\r\ntitle: Home\r\n---\r\n",
      expected:
        "---\r\nlink: # c\r\n  # note\r\n\r\n  /ko/guide # tail\r\ntitle: Home\r\n---\r\n",
    },
    {
      name: "flow mapping, LF",
      source: '---\nhero: { link:\n  "/guide", text: x }\n---\n',
      expected: '---\nhero: { link:\n  "/ko/guide", text: x }\n---\n',
    },
    {
      name: "flow mapping, CRLF, plain value and comment",
      source:
        "---\r\nhero: { text: x, link: # c\r\n  /guide?q=1, other: 1 }\r\n---\r\n",
      expected:
        "---\r\nhero: { text: x, link: # c\r\n  /ko/guide?q=1, other: 1 }\r\n---\r\n",
    },
    {
      name: "flow sequence of mappings",
      source:
        "---\nactions: [{ link:\n  '/guide' }, { link:\n  /guide }]\n---\n",
      expected:
        "---\nactions: [{ link:\n  '/ko/guide' }, { link:\n  /ko/guide }]\n---\n",
    },
  ];
  for (const { name, source, expected } of cases)
    assert.equal(localizeLinks(source, "ko", "en"), expected, name);

  // A flow value that is not a route on the next line stays untouched.
  for (const source of [
    "---\nhero: { link:\n  other, text: /guide }\n---\n",
    '---\nhero: { link:\n  "/a": 1 }\n---\n',
  ])
    assert.equal(localizeLinks(source, "ko", "en"), source, source);

  // The route check reads the same layouts: an unknown route fails.
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/home.md");
  for (const { name, source } of cases) {
    await writeFile(sourcePath, source.replace("/guide", "/missing"));
    await assert.rejects(
      loadProject(root),
      /Unknown document route in home\.md: \/missing/u,
      name,
    );
    await writeFile(sourcePath, source);
    await loadProject(root);
  }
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

test("YAML block scalar prose is not a route, while real link fields still are", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/home.md");
  await writeFile(sourcePath, BLOCK_SCALAR_FRONTMATTER);

  // None of the link-shaped scalar lines is an unknown route.
  await generate(await loadProject(root), async (_locale, input) => input);
  const localized = await readFile(join(root, "docs/ko/home.md"), "utf8");
  assert.equal(
    localized,
    BLOCK_SCALAR_FRONTMATTER.replaceAll("/guide", "/ko/guide"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  // A real link field after every scalar style is still validated.
  await writeFile(
    sourcePath,
    BLOCK_SCALAR_FRONTMATTER.replace(
      "  link: /guide # control",
      "  link: /missing # control",
    ),
  );
  await assert.rejects(
    loadProject(root),
    /Unknown document route in home\.md: \/missing/u,
  );
});

test("a literal quote in a plain YAML scalar does not hide a later link from the route check", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/home.md");
  const page = (link) =>
    `---\ndescription: The symbol shows a single quote '\nlink: ${link}\n---\n# Home\n`;

  // A known route is localized.
  await writeFile(sourcePath, page("/guide"));
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/home.md"), "utf8"),
    page("/ko/guide"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  // An unknown route after the literal quote fails the offline check.
  await writeFile(sourcePath, page("/missing"));
  await assert.rejects(
    loadProject(root),
    /Unknown document route in home\.md: \/missing/u,
  );

  // Controls: an actual quoted description hides its own link-like text, and a
  // plain description without a quote still validates the field after it.
  await writeFile(
    sourcePath,
    "---\ndescription: 'It''s quoted\nlink: /not-a-field'\nlink: /guide\n---\n",
  );
  await loadProject(root);
  await writeFile(
    sourcePath,
    "---\ndescription: A plain description\nlink: /missing\n---\n",
  );
  await assert.rejects(
    loadProject(root),
    /Unknown document route in home\.md: \/missing/u,
  );
});

test("angle-enclosed reference definitions localize with their query, fragment and title", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const source = [
    "# Examples",
    "",
    '[guide]: </guide?tab=one#start> "Guide title"',
    "   [indented]: </guide>",
    "[plain]: /guide?tab=two",
    "[english]: </services/perfine/?q=1#intro>",
    "[korean]: </ko/guide>",
    "[external]: <https://example.test/guide>",
    "[cdn]: <//example.test/guide>",
    "",
    "[guide] [indented] [plain] [english] [korean] [external] [cdn]",
    "",
  ].join("\n");
  const sourcePath = join(root, "docs/en/examples.md");
  await writeFile(sourcePath, source);

  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/examples.md"), "utf8"),
    source
      .replace("</guide?tab=one#start>", "</ko/guide?tab=one#start>")
      .replace("</guide>", "</ko/guide>")
      .replace("/guide?tab=two", "/ko/guide?tab=two"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  await writeFile(
    sourcePath,
    '# Examples\n\n[bad]: </missing?tab=one#start> "Title"\n\n[bad]\n',
  );
  await assert.rejects(
    loadProject(root),
    /Unknown document route in examples\.md: \/missing\?tab=one#start/u,
  );
});

test("a reference-like paragraph continuation is not checked as a document route", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/examples.md");
  await writeFile(
    sourcePath,
    "# Examples\n\nKeep this example.\n[missing]: /missing\n\n[guide]: /guide\n",
  );
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/examples.md"), "utf8"),
    "# Examples\n\nKeep this example.\n[missing]: /missing\n\n[guide]: /ko/guide\n",
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  await writeFile(
    sourcePath,
    "# Examples\n\nKeep this example.\n\n[missing]: /missing\n",
  );
  await assert.rejects(
    loadProject(root),
    /Unknown document route in examples\.md: \/missing/u,
  );
});

test("quoted, listed and multi-line definitions are checked as document routes", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/examples.md");
  await writeFile(
    sourcePath,
    [
      "# Examples",
      "",
      "> [quoted]: /guide?x=1#y",
      "",
      "- [listed]: /guide",
      "",
      "[multi\nline]: /guide",
      "",
      "> ```",
      "> [code]: /missing",
      "> ```",
      "",
      "[quoted] [listed] [multi line]",
      "",
    ].join("\n"),
  );
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/examples.md"), "utf8"),
    [
      "# Examples",
      "",
      "> [quoted]: /ko/guide?x=1#y",
      "",
      "- [listed]: /ko/guide",
      "",
      "[multi\nline]: /ko/guide",
      "",
      "> ```",
      "> [code]: /missing",
      "> ```",
      "",
      "[quoted] [listed] [multi line]",
      "",
    ].join("\n"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  for (const definition of [
    "10. [use][missing]\n\n    [missing]: /missing\n",
    "1.  [use][missing]\n\n    [missing]: /missing\n",
    "- one\n  - two\n\n    [missing]: /missing\n",
    "1. one\n   1. two\n\n      [missing]: /missing\n",
    "> [missing]: /missing\n",
    "- [missing]: /missing\n",
    "[miss\ning]: /missing\n",
  ]) {
    await writeFile(sourcePath, `# Examples\n\n${definition}`);
    await assert.rejects(
      loadProject(root),
      /Unknown document route in examples\.md: \/missing/u,
      definition,
    );
  }
});

test("inline links that continue behind quote markers are checked as document routes", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/examples.md");
  const forms = [
    "> [Guide](\n> /guide)\n",
    "> [Guide](\n>/guide)\n",
    "> > [Guide](\n> > /guide)\n",
    "> [Guide](\r\n> /guide)\r\n",
    '> [Guide](/guide\n> "t")\n',
    "> [Guide](/guide\n> )\n",
  ];
  for (const form of forms) {
    await writeFile(sourcePath, `# Examples\n\n${form}`);
    await generate(await loadProject(root), async (_locale, input) => input);
    assert.equal(
      await readFile(join(root, "docs/ko/examples.md"), "utf8"),
      `# Examples\n\n${form.replace("/guide", "/ko/guide")}`,
      form,
    );
    assert.deepEqual((await inspect(await loadProject(root))).issues, []);
    // The same form with an unknown route fails like the same-line control.
    await writeFile(
      sourcePath,
      `# Examples\n\n${form.replace("/guide", "/missing")}`,
    );
    await assert.rejects(
      loadProject(root),
      /Unknown document route in examples\.md: \/missing/u,
      form,
    );
  }
  await writeFile(sourcePath, "# Examples\n\n> [Missing](/missing)\n");
  await assert.rejects(
    loadProject(root),
    /Unknown document route in examples\.md: \/missing/u,
  );
});

// A line-based classifier for the block kinds that a removed source-only
// section can change: paragraph, setext heading, ATX heading, thematic break
// and HTML comment. It is a CommonMark subset that is enough for the
// fixtures below, and it adds no Markdown parser dependency.
function blockKinds(markdown) {
  const kinds = [];
  let paragraph = false;
  for (const line of markdown.split(/\r?\n/u)) {
    if (!line.trim()) {
      paragraph = false;
    } else if (/^ {0,3}<!--/u.test(line)) {
      // An HTML comment line interrupts a paragraph and ends on its own line.
      kinds.push("html");
      paragraph = false;
    } else if (paragraph && /^ {0,3}(?:=+|-+)\s*$/u.test(line)) {
      kinds[kinds.length - 1] = "setext-heading";
      paragraph = false;
    } else if (
      /^ {0,3}(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$/u.test(line)
    ) {
      kinds.push("thematic-break");
      paragraph = false;
    } else if (/^ {0,3}#{1,6}(?:\s|$)/u.test(line)) {
      kinds.push("heading");
      paragraph = false;
    } else if (!paragraph) {
      kinds.push("paragraph");
      paragraph = true;
    }
  }
  return kinds;
}

// The roles of the shared blocks in the source: each source-only section
// counts as one HTML block, which is left out of the result.
function sharedBlockKinds(source) {
  return blockKinds(
    source.replace(
      /^<!-- i18n:source-only [a-z][a-z0-9-]* -->\r?\n[\s\S]*?^<!-- i18n:end -->(?:\r?\n|$)/gmu,
      "<!-- section -->\n",
    ),
  ).filter((kind) => kind !== "html");
}

async function projectionOf(t, source, sections = ["perfine"]) {
  const { root, registry } = await fixture(t);
  registry.sourceOnly.sections = { "index.md": sections };
  await writeJson(join(root, "i18n/locales.json"), registry);
  await writeFile(join(root, "docs/en/index.md"), source);
  const project = await loadProject(root);
  return project.units.find((unit) => unit.originalText === source).text;
}

const SECTION =
  "<!-- i18n:source-only perfine -->\nSecret text\n<!-- i18n:end -->";

test("deeply indented list definitions are routes and indented code is not", async (t) => {
  const { root } = await fixture(t);
  await writeFile(join(root, "docs/en/guide.md"), "# Guide\n");
  const sourcePath = join(root, "docs/en/examples.md");
  await writeFile(
    sourcePath,
    [
      "# Examples",
      "",
      "10. [use][deep]",
      "",
      "    [deep]: /guide",
      "",
      "- one",
      "  - two",
      "",
      "    [nested]: /guide",
      "",
      "- code",
      "",
      "      [code]: /missing",
      "",
      "[use][deep] [nested]",
      "",
    ].join("\n"),
  );
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/examples.md"), "utf8"),
    [
      "# Examples",
      "",
      "10. [use][deep]",
      "",
      "    [deep]: /ko/guide",
      "",
      "- one",
      "  - two",
      "",
      "    [nested]: /ko/guide",
      "",
      "- code",
      "",
      "      [code]: /missing",
      "",
      "[use][deep] [nested]",
      "",
    ].join("\n"),
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("removing a source-only section keeps the block boundary between shared blocks", async (t) => {
  const cases = [
    {
      name: "paragraph, section, thematic break",
      source: `Shared paragraph\n${SECTION}\n---\n\nTail\n`,
      projection: "Shared paragraph\n\n---\n\nTail\n",
      kinds: ["paragraph", "thematic-break", "paragraph"],
    },
    {
      name: "paragraph, section, blank line, thematic break",
      source: `Shared paragraph\n${SECTION}\n\n---\n\nTail\n`,
      projection: "Shared paragraph\n\n---\n\nTail\n",
      kinds: ["paragraph", "thematic-break", "paragraph"],
    },
    {
      name: "two paragraphs around a section",
      source: `First paragraph\n${SECTION}\nSecond paragraph\n`,
      projection: "First paragraph\n\nSecond paragraph\n",
      kinds: ["paragraph", "paragraph"],
    },
    {
      name: "CRLF line endings",
      source: `First paragraph\r\n${SECTION.replaceAll("\n", "\r\n")}\r\n---\r\n`,
      projection: "First paragraph\r\n\r\n---\r\n",
      kinds: ["paragraph", "thematic-break"],
    },
    {
      name: "consecutive sections between shared blocks",
      source: `First paragraph\n<!-- i18n:source-only a -->\nOne\n<!-- i18n:end -->\n${SECTION}\n---\n`,
      projection: "First paragraph\n\n---\n",
      kinds: ["paragraph", "thematic-break"],
      sections: ["a", "perfine"],
    },
  ];
  for (const { name, source, projection, kinds, sections } of cases) {
    const text = await projectionOf(t, source, sections);
    assert.equal(text, projection, name);
    assert.equal(text.includes("Secret"), false, name);
    assert.deepEqual(sharedBlockKinds(source), kinds, `${name}: source`);
    assert.deepEqual(blockKinds(text), kinds, `${name}: projection`);
  }
});

test("plain removal of the section would have turned the shared blocks into a setext heading", () => {
  assert.deepEqual(blockKinds("Shared paragraph\n---\n\nTail\n"), [
    "setext-heading",
    "paragraph",
  ]);
  assert.deepEqual(blockKinds("Shared paragraph\n\n---\n\nTail\n"), [
    "paragraph",
    "thematic-break",
    "paragraph",
  ]);
});

test("a source-only section next to a blank line or a document edge projects unchanged", async (t) => {
  const cases = [
    [
      "blank line before",
      `Shared paragraph\n\n${SECTION}\n---\n`,
      "Shared paragraph\n\n---\n",
    ],
    [
      "blank lines on both sides",
      `Shared paragraph\n\n${SECTION}\n\n---\n`,
      "Shared paragraph\n\n---\n",
    ],
    [
      "start of the document",
      `${SECTION}\nShared paragraph\n`,
      "Shared paragraph\n",
    ],
    [
      "start, then blank line",
      `${SECTION}\n\nShared paragraph\n`,
      "Shared paragraph\n",
    ],
    [
      "end of the document",
      `Shared paragraph\n${SECTION}\n`,
      "Shared paragraph\n",
    ],
    [
      "end without a trailing newline",
      `Shared paragraph\n\n${SECTION}`,
      "Shared paragraph\n\n",
    ],
    [
      "blank line after only",
      `Shared paragraph\n\n${SECTION}\n\nTail\n`,
      "Shared paragraph\n\nTail\n",
    ],
  ];
  for (const [name, source, projection] of cases) {
    const text = await projectionOf(t, source);
    assert.equal(text, projection, name);
    assert.deepEqual(blockKinds(text), sharedBlockKinds(source), name);
  }
});

test("the boundary does not change the fingerprint of a page without adjacent shared blocks", async (t) => {
  // The fixture page has its section at the end of the document.
  const { root, english } = await fixture(t);
  const project = await loadProject(root);
  const unit = project.units.find(
    (candidate) => candidate.originalText === english,
  );
  assert.equal(unit.text, "# Home\n\nShared text.\n");
  assert.equal(fingerprint(unit.text), fingerprint("# Home\n\nShared text.\n"));
  assert.deepEqual((await inspect(project)).issues, []);
});

// The top-level lists of a Markdown text, as a CommonMark renderer separates
// them: an item marker at the left margin joins the open list of the same kind,
// and a block at the left margin that is not an item (a paragraph, a heading
// or an HTML comment) ends it. It handles only the fixtures below.
function topLevelLists(markdown) {
  const lists = [];
  let open = null;
  for (const line of markdown.split(/\r?\n/u)) {
    const marker = /^( {0,3})([-+*]|(\d{1,9})([.)]))\s/u.exec(line);
    if (marker) {
      const kind = marker[4] ?? marker[2];
      if (!open || open.kind !== kind) {
        open = { kind, start: marker[3] ? Number(marker[3]) : null, items: 0 };
        lists.push(open);
      }
      open.items++;
    } else if (line.trim() && !/^\s/u.test(line)) {
      open = null;
    }
  }
  return lists.map(({ start, items }) => ({ start, items }));
}

async function generatedPage(t, source, sections = ["perfine"]) {
  const { root, registry } = await fixture(t);
  registry.sourceOnly.sections = { "index.md": sections };
  await writeJson(join(root, "i18n/locales.json"), registry);
  await writeFile(join(root, "docs/en/index.md"), source);
  await generate(await loadProject(root), async (_locale, input) => input);
  const project = await loadProject(root);
  assert.deepEqual((await inspect(project)).issues, []);
  return readFile(join(root, "docs/ko/index.md"), "utf8");
}

test("removing a source-only section between two lists keeps them separate", async (t) => {
  const cases = [
    {
      name: "ordered lists with blank lines on both sides",
      source: `# Home\n\n1. One\n\n${SECTION}\n\n1. Two\n`,
      page: "# Home\n\n1. One\n\n<!-- -->\n\n1. Two\n",
      lists: [
        { start: 1, items: 1 },
        { start: 1, items: 1 },
      ],
    },
    {
      name: "ordered lists that keep their start numbers",
      source: `3. One\n4. Two\n\n${SECTION}\n\n3. Three\n`,
      page: "3. One\n4. Two\n\n<!-- -->\n\n3. Three\n",
      lists: [
        { start: 3, items: 2 },
        { start: 3, items: 1 },
      ],
    },
    {
      name: "bullet lists without blank lines around the section",
      source: `- One\n${SECTION}\n- Two\n`,
      page: "- One\n\n<!-- -->\n\n- Two\n",
      lists: [
        { start: null, items: 1 },
        { start: null, items: 1 },
      ],
    },
    {
      name: "a lazy continuation line does not close the first list",
      source: `- One\ncontinued\n${SECTION}\n- Two\n`,
      page: "- One\ncontinued\n\n<!-- -->\n\n- Two\n",
      lists: [
        { start: null, items: 1 },
        { start: null, items: 1 },
      ],
    },
    {
      name: "CRLF line endings",
      source: `1. One\r\n\r\n${SECTION.replaceAll("\n", "\r\n")}\r\n\r\n1. Two\r\n`,
      page: "1. One\r\n\r\n<!-- -->\r\n\r\n1. Two\r\n",
      lists: [
        { start: 1, items: 1 },
        { start: 1, items: 1 },
      ],
    },
    {
      name: "consecutive sections between the lists",
      source: `- One\n\n<!-- i18n:source-only a -->\nOne\n<!-- i18n:end -->\n${SECTION}\n- Two\n`,
      page: "- One\n\n<!-- -->\n\n- Two\n",
      lists: [
        { start: null, items: 1 },
        { start: null, items: 1 },
      ],
      sections: ["a", "perfine"],
    },
  ];
  for (const { name, source, page, lists, sections } of cases) {
    const generated = await generatedPage(t, source, sections);
    assert.equal(generated, page, name);
    assert.deepEqual(topLevelLists(generated), lists, name);
    assert.equal(generated.includes("Secret"), false, name);
  }
});

test("a removed section keeps indented text out of the list item before it", async (t) => {
  const text = await projectionOf(t, `- One\n\n${SECTION}\n\n  Aside\n`);
  assert.equal(text, "- One\n\n<!-- -->\n\n  Aside\n");
});

test("the list separator is added only where the next block would join the list", async (t) => {
  const cases = [
    [
      "a list, a section, then a paragraph",
      `- One\n\n${SECTION}\n\nTail\n`,
      "- One\n\nTail\n",
    ],
    [
      "a list, a section, then a heading",
      `- One\n${SECTION}\n# Title\n`,
      "- One\n\n# Title\n",
    ],
    [
      "a list, a section, then a thematic break",
      `- One\n${SECTION}\n---\n`,
      "- One\n\n---\n",
    ],
    [
      "a bullet list, a section, then an ordered list",
      `- One\n\n${SECTION}\n\n1. Two\n`,
      "- One\n\n1. Two\n",
    ],
    [
      "bullet lists with different markers",
      `- One\n\n${SECTION}\n\n* Two\n`,
      "- One\n\n* Two\n",
    ],
    [
      "a paragraph that closed the list before the section",
      `- One\n\nTail\n\n${SECTION}\n\n- Two\n`,
      "- One\n\nTail\n\n- Two\n",
    ],
    [
      "a thematic break that closed the list before the section",
      `- One\n\n---\n\n${SECTION}\n\n- Two\n`,
      "- One\n\n---\n\n- Two\n",
    ],
    [
      "a list after a section at the start of the page",
      `${SECTION}\n\n- One\n`,
      "- One\n",
    ],
    ["a section at the end of the page", `- One\n\n${SECTION}\n`, "- One\n\n"],
  ];
  for (const [name, source, projection] of cases) {
    assert.equal(await projectionOf(t, source), projection, name);
  }
});

test("the list separator does not change the fingerprint of a page without adjacent lists", async (t) => {
  const source = `- One\n\n${SECTION}\n\nTail\n`;
  assert.equal(
    fingerprint(await projectionOf(t, source)),
    fingerprint("- One\n\nTail\n"),
  );
});
