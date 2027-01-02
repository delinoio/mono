// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { writeNamedEntry } from "./fixture-named-entry.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import {
  cargoWorkspaceMembers,
  checkCargoWorkspace,
  checkGoImportBoundaries,
  checkNonEnglishComments,
  goImports,
  LegacyGooseDownMigrations,
  LfsThresholdBytes,
  main,
  markdownAnchors,
  markdownLinks,
  RootInstructionBudgetBytes,
  RuleKind,
  verifyRepositoryRules,
} from "./repository-rules.mjs";

const repositoryRoot = join(dirname(fileURLToPath(import.meta.url)), "../..");
const gitEnv = isolateGitEnvironment({ ...process.env });

const fslText = "FSL text\n";

// A fixture repository that passes every rule. `files` adds or replaces
// tracked files; a `null` value removes one.
const baseFiles = {
  "AGENTS.md": "# Root\n\nSee [the catalog](docs/README.md#catalog).\n",
  "docs/README.md":
    "# Docs\n\n## Catalog\n\n- [Demo](project-demo.md)\n- [License](repository-license-contract.md)\n",
  "docs/repository-license-contract.md":
    "# License\n\n`cmds/ownsand-agent/` and `cmds/ownsand-guest/`.\n",
  "servers/LICENSE": fslText,
  "cmds/ownsand-agent/LICENSE": fslText,
  "cmds/ownsand-guest/LICENSE": fslText,
  "LICENSE-FSL": `SCOPE\n\n${fslText}`,
  "docs/project-demo.md": "# Demo\n\nOwns `apps/demo/` and `internal/util/`.\n",
  "apps/demo/main.ts":
    "// SPDX-License-Identifier: Apache-2.0\nexport const value = 1;\n",
  "internal/util/util.go":
    "// SPDX-License-Identifier: Apache-2.0\n\npackage util\n",
  "go.mod": "module github.com/delinoio/mono\n",
  ".agents/skills/demo/SKILL.md":
    "---\nname: demo\ndisable-model-invocation: true\n---\nBody.\n",
  ".agents/skills/demo/agents/openai.yaml":
    "policy:\n  allow_implicit_invocation: false\n",
  "skills-lock.json": '{"version":1,"skills":{}}\n',
};

function fixture(t, files = {}, { claudeLink = true, ompLink = true } = {}) {
  const root = mkdtempSync(join(tmpdir(), "repository-rules-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const merged = { ...baseFiles, ...files };
  for (const [path, content] of Object.entries(merged)) {
    if (content === null) continue;
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  }
  if (claudeLink) symlinkSkills(root, ".claude/skills");
  if (ompLink) symlinkSkills(root, ".omp/skills");
  execFileSync("git", ["init", "-q"], { cwd: root, env: gitEnv });
  execFileSync("git", ["add", "-A"], { cwd: root, env: gitEnv });
  return root;
}

function rulesOf(root) {
  return verifyRepositoryRules(root).map(
    (problem) => `${problem.rule} ${problem.path}`,
  );
}

test("the fixture baseline passes every rule", (t) => {
  assert.deepEqual(rulesOf(fixture(t)), []);
});

test("the repository passes every rule", () => {
  assert.deepEqual(
    verifyRepositoryRules(repositoryRoot).map(
      (problem) => `${problem.rule} ${problem.path} ${problem.message}`,
    ),
    [],
  );
});

function symlinkSkills(root, path) {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  symlinkSync("../.agents/skills", join(root, path));
}

test("CLAUDE.md files and missing skills links are rejected", (t) => {
  const root = fixture(
    t,
    { "apps/demo/CLAUDE.md": "x\n", "CLAUDE.local.md": "x\n" },
    { claudeLink: false, ompLink: false },
  );
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.ClaudeInstructionFile} CLAUDE.local.md`,
    `${RuleKind.ClaudeInstructionFile} apps/demo/CLAUDE.md`,
    `${RuleKind.ClaudeSkillsLink} .claude/skills`,
    `${RuleKind.OmpSkillsLink} .omp/skills`,
  ]);
});

// Writes a skills link as a checkout without symlink support does: a regular
// file that holds `target`, recorded in the index with `mode`.
function writeSkillsFile(root, path, target, mode) {
  const git = (...args) =>
    execFileSync("git", args, { cwd: root, env: gitEnv, encoding: "utf8" });
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), target);
  const oid = git("hash-object", "-w", path).trim();
  git("update-index", "--add", "--cacheinfo", `${mode},${oid},${path}`);
}

for (const { path, rule, option } of [
  {
    path: ".claude/skills",
    rule: RuleKind.ClaudeSkillsLink,
    option: "claudeLink",
  },
  { path: ".omp/skills", rule: RuleKind.OmpSkillsLink, option: "ompLink" },
]) {
  test(`a ${path} placeholder needs the symbolic link index mode and target`, (t) => {
    const rejected = [`${rule} ${path}`];
    for (const [target, mode, expected] of [
      ["../.agents/skills", "120000", []],
      ["../.agents/skills", "100644", rejected],
      ["../.agents/other", "120000", rejected],
    ]) {
      const root = fixture(t, {}, { [option]: false });
      writeSkillsFile(root, path, target, mode);
      assert.deepEqual(rulesOf(root), expected, `${mode} ${target}`);
    }
  });

  test(`a ${path} symbolic link to another directory is rejected`, (t) => {
    const root = fixture(t, {}, { [option]: false });
    mkdirSync(dirname(join(root, path)), { recursive: true });
    symlinkSync("../docs", join(root, path), "dir");
    assert.deepEqual(rulesOf(root), [`${rule} ${path}`]);
  });
}

test("tracked dist output, nested Go modules and secret files are rejected", (t) => {
  const root = fixture(t, {
    "apps/demo/dist/index.js": "// SPDX-License-Identifier: Apache-2.0\n",
    "cmds/tool/go.mod": "module x\n",
    "go.work": "go 1.25\n",
    ".env.example": "A=\n",
    "servers/api/.env": "A=1\n",
    "servers/api/.env.example": "A=\n",
    ".infisical.json": "{}\n",
    ".dev-environment/state": "x\n",
  });
  const rules = rulesOf(root);
  for (const expected of [
    `${RuleKind.TrackedDist} apps/demo/dist/index.js`,
    `${RuleKind.NestedGoModule} cmds/tool/go.mod`,
    `${RuleKind.NestedGoModule} go.work`,
    `${RuleKind.SecretConfigFile} .env.example`,
    `${RuleKind.SecretConfigFile} servers/api/.env`,
    `${RuleKind.SecretConfigFile} .infisical.json`,
    `${RuleKind.SecretConfigFile} .dev-environment/state`,
  ]) {
    assert.ok(rules.includes(expected), `${expected} in ${rules.join(", ")}`);
  }
  assert.ok(
    !rules.includes(`${RuleKind.SecretConfigFile} servers/api/.env.example`),
  );
});

test("large files need a Git LFS attribute", (t) => {
  const big = "x".repeat(LfsThresholdBytes);
  assert.ok(
    rulesOf(fixture(t, { "apps/demo/big.bin": big })).includes(
      `${RuleKind.LargeFileWithoutLfs} apps/demo/big.bin`,
    ),
  );
  const tracked = fixture(t, {
    "apps/demo/big.bin": big,
    ".gitattributes":
      "/apps/demo/big.bin filter=lfs diff=lfs merge=lfs -text\n",
  });
  assert.ok(
    !rulesOf(tracked).some((rule) =>
      rule.startsWith(RuleKind.LargeFileWithoutLfs),
    ),
  );
});

test("large files need an exact-path Git LFS attribute", (t) => {
  const big = "x".repeat(LfsThresholdBytes);
  const lfs = "filter=lfs diff=lfs merge=lfs -text";
  const reported = (files) =>
    rulesOf(fixture(t, files))
      .filter((rule) => rule.startsWith(RuleKind.LargeFileWithoutLfs))
      .map((rule) => rule.slice(rule.indexOf(" ") + 1))
      .sort();

  const assets = { "apps/demo/a.dat": big, "apps/demo/b.dat": big };
  assert.deepEqual(
    reported({ ...assets, ".gitattributes": `*.dat ${lfs}\n` }),
    ["apps/demo/a.dat", "apps/demo/b.dat"],
  );
  assert.deepEqual(
    reported({
      ...assets,
      ".gitattributes": `*.dat ${lfs}\napps/demo/a.dat ${lfs}\n`,
    }),
    ["apps/demo/b.dat"],
  );
  // A comment, a line without the filter and a pattern that names another
  // directory are no exact-path entry.
  assert.deepEqual(
    reported({
      "apps/demo/#a.dat": big,
      "apps/demo/b.dat": big,
      "apps/demo/sub/c.dat": big,
      ".gitattributes": `*.dat ${lfs}\n#a.dat ${lfs}\napps/demo/b.dat -text\n`,
      "apps/.gitattributes": `c.dat ${lfs}\n`,
      "apps/demo/.gitattributes": `#a.dat ${lfs}\n`,
    }),
    ["apps/demo/#a.dat", "apps/demo/b.dat", "apps/demo/sub/c.dat"],
  );
  // The exact-path entry must also be the effective attribute.
  assert.deepEqual(
    reported({
      "apps/demo/a.dat": big,
      ".gitattributes": `apps/demo/a.dat ${lfs}\n*.dat -filter\n`,
    }),
    ["apps/demo/a.dat"],
  );
  // The forms that `git lfs track --filename` writes, a quoted pattern, a
  // nested file and CRLF line endings are exact-path entries.
  assert.deepEqual(
    reported({
      "root.dat": big,
      "apps/demo/a b[1].dat": big,
      "apps/demo/#h.dat": big,
      "apps/demo/c d.dat": big,
      "apps/demo/é.dat": big,
      "apps/demo/nested.dat": big,
      ".gitattributes": [
        `root.dat ${lfs}`,
        `apps/demo/a[[:space:]]b\\[1\\].dat ${lfs}`,
        `"apps/demo/c d.dat" ${lfs}`,
        `"apps/demo/\\303\\251.dat" ${lfs}`,
        "",
      ].join("\r\n"),
      "apps/demo/.gitattributes": `  \\#h.dat ${lfs}\n/nested.dat ${lfs}\n`,
    }),
    [],
  );
});

test("files below the Git LFS threshold need no attribute", (t) => {
  const root = fixture(t, {
    "apps/demo/small.dat": "x".repeat(LfsThresholdBytes - 1),
  });
  assert.deepEqual(rulesOf(root), []);
});

test("an exact-path Git LFS entry follows the tracked and untracked modes", (t) => {
  const root = fixture(t, {
    ".gitattributes": "*.dat filter=lfs diff=lfs merge=lfs -text\n",
  });
  writeFileSync(join(root, "apps/demo/a.dat"), "x".repeat(LfsThresholdBytes));
  execFileSync("git", ["add", "-A"], { cwd: root, env: gitEnv });
  writeFileSync(
    join(root, "apps/demo/.gitattributes"),
    "a.dat filter=lfs diff=lfs merge=lfs -text\n",
  );
  const largeFiles = (options) =>
    verifyRepositoryRules(root, options)
      .filter((problem) => problem.rule === RuleKind.LargeFileWithoutLfs)
      .map((problem) => problem.path);
  assert.deepEqual(largeFiles(), ["apps/demo/a.dat"]);
  assert.deepEqual(largeFiles({ untracked: true }), []);
});

test("Cargo crates must be explicit root workspace members", (t) => {
  assert.deepEqual(
    cargoWorkspaceMembers(
      '[workspace]\nresolver = "3"\nmembers = ["a", "b/c"]\n\n[workspace.package]\n',
    ),
    ["a", "b/c"],
  );
  const root = fixture(t, {
    "Cargo.toml": '[workspace]\nmembers = ["crates/a", "crates/planned"]\n',
    "crates/a/Cargo.toml": "[package]\nname = 'a'\n",
    "crates/b/Cargo.toml": "[package]\nname = 'b'\n\n[workspace]\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `crates/a/`, `crates/b/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.CargoWorkspaceMember} Cargo.toml`,
    `${RuleKind.CargoWorkspaceMember} crates/b/Cargo.toml`,
    `${RuleKind.CargoWorkspaceMember} crates/b/Cargo.toml`,
  ]);
});

// TOML comments and literal strings in the Cargo workspace check.

// The paths that the Cargo check reports for a repository of these manifests.
function reported(manifests) {
  const files = Object.keys(manifests);
  return checkCargoWorkspace({
    files,
    tracked: new Set(files),
    read: (path) => manifests[path],
  }).map(({ path }) => path);
}

const crate = '[package]\nname = "a"\n';

test("comments in the members array are not TOML", () => {
  for (const [members, expected] of [
    ['"a",\n  # "b",', ["a"]],
    ['"a", # a ]\n  "b",', ["a", "b"]],
    ['"a", # "legacy"\n  "b",', ["a", "b"]],
    ['"a", # it\'s \'c\'\n  "b",', ["a", "b"]],
  ]) {
    assert.deepEqual(
      cargoWorkspaceMembers(`[workspace]\nmembers = [\n  ${members}\n]\n`),
      expected,
      members,
    );
  }
});

test("a commented member entry does not make its crate a member", () => {
  assert.deepEqual(
    reported({
      "Cargo.toml":
        '[workspace]\nmembers = [\n  "a",\n  # "b",\n  # "ghost",\n]\n',
      "a/Cargo.toml": crate,
      "b/Cargo.toml": crate,
    }),
    ["b/Cargo.toml"],
  );
});

test("a commented header and literal strings keep explicit membership", () => {
  assert.deepEqual(
    reported({
      "Cargo.toml": "[workspace] # root\nmembers = ['a', \"b\"] # all\n",
      "a/Cargo.toml": crate,
      "b/Cargo.toml": crate,
    }),
    [],
  );
});

test("a commented header in a crate manifest is still a header", () => {
  assert.deepEqual(
    reported({
      "Cargo.toml": '[workspace]\nmembers = ["a"]\n',
      "a/Cargo.toml": `${crate}\n[workspace] # nested\n`,
      "b/Cargo.toml": "[package] # unlisted\n",
    }),
    ["a/Cargo.toml", "b/Cargo.toml"],
  );
});

test("a # inside a string does not start a comment", () => {
  for (const value of [
    '"C#"',
    "'C#'",
    '"a \\" # b"',
    '"""\n# """ ',
    "'''\n# ''' ",
    '"""a """"',
    "'''a ''''",
  ]) {
    assert.deepEqual(
      cargoWorkspaceMembers(
        `[workspace]\nx = [${value}, """y""", '''z''']\nmembers = ["a"]\n`,
      ),
      ["a"],
      value,
    );
  }
  assert.deepEqual(
    cargoWorkspaceMembers("[workspace]\nmembers = [\"a#b\", 'c#d']\n"),
    ["a#b", "c#d"],
  );
});

test("docs must be catalogued, well named and register every component", (t) => {
  const root = fixture(t, {
    "docs/notes.md": "# Notes\n",
    "apps/other/index.ts": "// SPDX-License-Identifier: Apache-2.0\n",
    "apps/Bad_Name/index.ts": "// SPDX-License-Identifier: Apache-2.0\n",
    "docs/project-demo.md":
      "# Demo\n\nOwns `apps/demo/`, `apps/Bad_Name/` and `internal/util/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.ComponentName} apps/Bad_Name`,
    `${RuleKind.DocsCatalog} docs/notes.md`,
    `${RuleKind.DocsFileName} docs/notes.md`,
    `${RuleKind.UnregisteredComponent} apps/other`,
  ]);
});

test("a nested docs file follows the same rules as a top-level one", (t) => {
  const content =
    "# Notes\n\nTracked in `ENG-42`.\n\nSee [gone](missing.md).\n";
  // The problems of one file with its path replaced, so that two paths with
  // the same content compare by rule, line and message.
  const problemsOf = (path, { tracked }) => {
    const root = fixture(t, tracked ? { [path]: content } : {});
    if (!tracked) {
      mkdirSync(dirname(join(root, path)), { recursive: true });
      writeFileSync(join(root, path), content);
    }
    return verifyRepositoryRules(root, { untracked: !tracked })
      .map(
        ({ rule, path: where, message }) =>
          `${rule} ${where.replace(path, "<path>")} ${message}`,
      )
      .sort();
  };
  const control = problemsOf("docs/control-notes.md", { tracked: true });
  assert.deepEqual(
    control.map((line) => line.split(" ")[0]),
    [
      RuleKind.DocsCatalog,
      RuleKind.DocsFileName,
      RuleKind.IssueReference,
      RuleKind.MarkdownLink,
    ],
  );
  assert.ok(control.some((line) => line.includes("<path>:3")));
  for (const tracked of [true, false]) {
    assert.deepEqual(
      problemsOf("docs/archive/notes.md", { tracked }),
      control,
      `tracked: ${tracked}`,
    );
  }
  // A nested document that the catalog links passes. A nested README is not
  // the root catalog, so the catalog must link it too.
  const root = fixture(t, {
    "docs/README.md":
      "# Docs\n\n## Catalog\n\n- [Demo](project-demo.md)\n- [License](repository-license-contract.md)\n- [Old](archive/project-old.md)\n",
    "docs/archive/project-old.md": "# Old\n",
    "docs/archive/README.md": "# Archive\n",
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.DocsCatalog} docs/archive/README.md`,
  ]);
});

test("catalog membership follows the document that a link reaches", (t) => {
  const problemsOf = (target) =>
    rulesOf(
      fixture(t, {
        "docs/README.md": `# Docs\n\n## Catalog\n\n- [Demo](${target})\n- [License](repository-license-contract.md)\n`,
      }),
    ).sort();
  for (const target of [
    "project-demo.md",
    "./project-demo.md",
    "../docs/project-demo.md",
    "/docs/project-demo.md",
    "project%2Ddemo.md#demo",
  ]) {
    assert.deepEqual(problemsOf(target), [], target);
  }
  const unlisted = `${RuleKind.DocsCatalog} docs/project-demo.md`;
  assert.deepEqual(problemsOf("#catalog"), [unlisted]);
  // A file of the same name in another directory is not the document.
  assert.deepEqual(problemsOf("../project-demo.md"), [
    unlisted,
    `${RuleKind.MarkdownLink} docs/README.md`,
  ]);
  assert.deepEqual(problemsOf("bad%ZZ.md"), [
    unlisted,
    `${RuleKind.MarkdownLink} docs/README.md`,
  ]);
});

test("app and server package names match their workspace paths", (t) => {
  const root = fixture(t, {
    "docs/project-demo.md":
      "Owns `apps/demo/`, `servers/api/`, `packages/ui/` and `internal/util/`.",
    "apps/demo/package.json": '{"name":"demo"}',
    "servers/api/package.json": '{"name":"@servers/other"}',
    "packages/ui/package.json": '{"name":"ui"}',
    "apps/demo/testdata/package.json": '{"name":"fixture"}',
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.WorkspacePackageName} apps/demo/package.json`,
    `${RuleKind.WorkspacePackageName} servers/api/package.json`,
  ]);
});

test("the root and every app pin the same e2e version", (t) => {
  const manifest = (name, e2e) =>
    JSON.stringify({ name, devDependencies: e2e ? { e2e } : {} });
  const apps = {
    "apps/demo/package.json": manifest("@apps/demo", "1.0.0"),
    "apps/other/package.json": manifest("@apps/other", "2.0.0"),
    "apps/plain/package.json": manifest("@apps/plain"),
    "docs/project-demo.md":
      "# Demo\n\nOwns `apps/demo/`, `apps/other/`, `apps/plain/` and `internal/util/`.\n",
  };
  const pinned = fixture(t, {
    ...apps,
    "package.json": manifest("root", "1.0.0"),
  });
  assert.deepEqual(rulesOf(pinned), [
    `${RuleKind.E2eVersion} apps/other/package.json`,
  ]);
  assert.deepEqual(rulesOf(fixture(t, apps)).sort(), [
    `${RuleKind.E2eVersion} apps/demo/package.json`,
    `${RuleKind.E2eVersion} apps/other/package.json`,
  ]);
});

test("a native app has one version in its npm, Cargo and Tauri files", (t) => {
  const files = {
    "Cargo.toml": '[workspace]\nmembers = ["apps/native/src-tauri"]\n',
    "Cargo.lock": '[[package]]\nname = "native"\nversion = "1.2.3"\n',
    "apps/native/package.json":
      '{\n  "name": "@apps/native",\n  "version": "1.2.3"\n}\n',
    "apps/native/src-tauri/Cargo.toml":
      '[package]\nname = "native"\nversion = "1.2.3"\n',
    "apps/native/src-tauri/tauri.conf.json": '{\n  "version": "1.2.3"\n}\n',
  };
  const nativeProblems = (root) =>
    rulesOf(root).filter((problem) => problem.startsWith("native-version"));
  assert.deepEqual(nativeProblems(fixture(t, files)), []);
  assert.deepEqual(
    nativeProblems(
      fixture(t, {
        ...files,
        "apps/native/src-tauri/tauri.conf.json": '{\n  "version": "1.2.4"\n}\n',
      }),
    ),
    ["native-version apps"],
  );
});

test("Markdown links must resolve to a file and heading", (t) => {
  assert.deepEqual(
    [
      ...markdownAnchors(
        '# A `b` title\n## Same\n## Same\n<a name="custom"></a>\n```\n# not\n```\n',
      ),
    ],
    ["a-b-title", "same", "same-1", "custom"],
  );
  const root = fixture(t, {
    "AGENTS.md":
      "[gone](docs/gone.md) [bad](docs/README.md#nope) [ok](docs/README.md#catalog) `[code](x.md)` [web](https://example.com)\n",
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.MarkdownLink} AGENTS.md`,
    `${RuleKind.MarkdownLink} AGENTS.md`,
  ]);
});

test("Markdown link targets come from every link syntax outside code", () => {
  for (const [markdown, expected] of [
    ["[a](<b.md#c>) [d](<my file.md> 'T')", ["b.md#c", "my file.md"]],
    ["[web](<https://example.com>) [r]: x", []],
    ["[g](guide(v2).md) (see [h](a(b(c))d))", ["guide(v2).md", "a(b(c))d"]],
    ['[t](x.md "T") [u](y.md (T)) [v]( z.md )', ["x.md", "y.md", "z.md"]],
    // Code holds no link.
    ["~~~md\n[e](no.md)\n~~~\n[p](p.md)\n", ["p.md"]],
    ["```md\n[e](no.md)\n```\n[p](p.md)\n", ["p.md"]],
    ["> ~~~\n> [e](no.md)\n> [r]: no.md\n> ~~~\n", []],
    ["text\n\n    [e](no.md)\n    [r]: no.md\n", []],
    ["`[a](no.md)` ``[b](no.md) ` `` ``` [c](no.md) ```", []],
    ["\\`[a](a.md)`", ["a.md"]],
    // A setext heading holds its links once.
    ["[a](a.md)\n---\n", ["a.md"]],
    // Reference definitions, also with several lines and in containers.
    ["[c][r].\n\n[r]: a.md\n", ["a.md"]],
    [
      "[r]: <my a.md> 'T'\n[s]:\n  b.md\n  \"T\"\n[t]: c.md\n",
      ["my a.md", "b.md", "c.md"],
    ],
    ["## H\n[r]: a.md\n", ["a.md"]],
    ["> [r]: a.md\n[s]: b.md\n\n- [t]: c.md\n", ["a.md", "b.md", "c.md"]],
    ["[r]: https://example.com\n[//]: # (comment)\n", ["#"]],
    // Not definitions: inside a paragraph, a footnote and trailing text.
    ["text\n[r]: a.md\n", []],
    ["[^1]: note\n", []],
    ["[r]: a b\n", []],
  ]) {
    assert.deepEqual(markdownLinks(markdown), expected, markdown);
  }
});

test("relative reference links must resolve", (t) => {
  const source =
    "Read [the missing contract][contract].\n\n[contract]: missing-contract.md\n";
  const messages = (files) =>
    verifyRepositoryRules(fixture(t, files)).map((problem) => problem.message);
  const missing = ["link target missing-contract.md does not exist"];
  assert.deepEqual(messages({ "AGENTS.md": source }), missing);
  assert.deepEqual(
    messages({ "AGENTS.md": source, "missing-contract.md": "# Contract\n" }),
    [],
  );
  assert.deepEqual(
    messages({ "AGENTS.md": "[inline](missing-contract.md)\n" }),
    missing,
  );
  // The full destination is checked, not the part before a parenthesis.
  assert.deepEqual(
    messages({
      "AGENTS.md": "[g](guide(v2).md)\n",
      "guide(v2": "truncated\n",
    }),
    ["link target guide(v2).md does not exist"],
  );
});

test("headings inside backtick and tilde code fences are not anchors", () => {
  for (const [markdown, expected] of [
    ["~~~md\n## In\n~~~\n## Out\n", ["out"]],
    ["```md\n## In\n```\n## Out\n", ["out"]],
    ["~~~~\n~~~\n## In\n~~~~~\n## Out\n", ["out"]],
    ["````\n```\n## In\n````\n## Out\n", ["out"]],
    ["~~~\n```\n~~~ x\n## In\n~~~\n## Out\n", ["out"]],
    ["~~~ `a`\n## In\n~~~\n## Out\n", ["out"]],
    ["  ~~~\n## In\n   ~~~  \n## Out\n", ["out"]],
    ["~~~\n## In\n", []],
    ["~~~\r\n## In\r\n~~~\r\n## Out\r\n", ["out"]],
    ["```a``` b\n## Out\n", ["out"]],
    ["- ~~~\n  x\n  ~~~\n## Out\n", ["out"]],
    ['1. a\n\n    ~~~\n    <a name="in"></a>\n    ~~~\n## Out\n', ["out"]],
    ["    ```\n## Out\n", ["out"]],
    ['> ~~~\n> <a name="in"></a>\n> ~~~\n## Out\n', ["out"]],
    ["> ~~~\n## Out\n", ["out"]],
    ['~~~\n> ~~~\n<a name="in"></a>\n~~~\n## Out\n', ["out"]],
    // An unclosed fence ends with its list item.
    ["- ```\n  example\n\n## Out\n", ["out"]],
    ["10. ~~~\n    x\n## Out\n", ["out"]],
    ["- item\n\n  ```\n  code\n## Out\n", ["out"]],
    ['- ~~~\n\n  <a name="in"></a>\n## Out\n', ["out"]],
    ["- item\nlazy\n  ~~~\n## Out\n", ["out"]],
    ["- - -\n  ~~~\n## In\n", []],
    // An item without content ends at a blank line.
    ["- \n\n  ~~~\n## In\n", []],
    // A setext underline ends the paragraph before indented code.
    ['Title\n-\n    <a name="in"></a>\n## Out\n', ["title", "out"]],
    // List items and blockquotes nest in either order.
    ['- > ```html\n  > <a name="in"></a>\n  > ```\n## Out\n', ["out"]],
    ['> - > ~~~\n>   > <a name="in"></a>\n## Out\n', ["out"]],
    ['- a\n\n      <a name="in"></a>\n## Out\n', ["out"]],
    // A fence-like line in raw HTML opens nothing.
    ["<pre>\n~~~\n</pre>\n\n## Out\n", ["out"]],
    ["<!--\n```\n## In\n```\n-->\n## Out\n", ["out"]],
    ["- <!--\n  ~~~\n## Out\n", ["out"]],
    ["<!-- a -->\n~~~\n## In\n~~~\n## Out\n", ["out"]],
    ['<div>\n~~~\n<a name="kept"></a>\n\n## Out\n', ["out", "kept"]],
    ["<x-y>\n~~~\n\n## Out\n", ["out"]],
    ["text\n<x-y>\n~~~\n## In\n", []],
  ]) {
    assert.deepEqual([...markdownAnchors(markdown)], expected, markdown);
  }
});

test("root-relative Markdown links resolve from the repository root", (t) => {
  const links = [
    "/LICENSE-APACHE",
    "/",
    "/docs/",
    "/README.md#review",
    "nested.txt",
    "#demo",
    "/nested.txt",
    "/README.md#catalog",
  ]
    .map((target) => `[link](${target})`)
    .join(" ");
  const root = fixture(t, {
    "README.md": "# Demo\n\n## Review\n",
    "LICENSE-APACHE": "terms\n",
    "docs/nested.txt": "nested\n",
    "docs/project-demo.md": `${baseFiles["docs/project-demo.md"]}\n${links}\n`,
  });
  // `docs/nested.txt` and the `Catalog` heading of `docs/README.md` sit beside
  // the document, so they must not satisfy the root-relative destinations.
  assert.deepEqual(
    verifyRepositoryRules(root)
      .filter((problem) => problem.rule === RuleKind.MarkdownLink)
      .map((problem) => problem.message),
    [
      "link target /nested.txt does not exist",
      "link target /README.md#catalog has no such heading",
    ],
  );
});

test("relative Markdown links can end at the repository root", (t) => {
  const links = [
    "../",
    "..",
    "../docs/..",
    "../docs/",
    "../missing-directory/",
    "../../",
  ]
    .map((target) => `[link](${target})`)
    .join(" ");
  const root = fixture(t, {
    "README.md": "# Demo\n",
    "docs/project-demo.md": `${baseFiles["docs/project-demo.md"]}\n${links}\n`,
    // From a document at the root, `.` and `./` end there.
    "AGENTS.md": "[a](.) [b](./)\n",
  });
  assert.deepEqual(
    verifyRepositoryRules(root).map((problem) => problem.message),
    [
      "link target ../missing-directory/ does not exist",
      "link target ../../ does not exist",
    ],
  );
});

test("colliding Markdown headings keep unique anchors", (t) => {
  const orders = [
    [
      ["Name", "Name", "Name-1"],
      ["name", "name-1", "name-1-1"],
    ],
    [
      ["Name", "Name-1", "Name"],
      ["name", "name-1", "name-2"],
    ],
  ];
  for (const [headings, expected] of orders) {
    const document = headings.map((heading) => `## ${heading}\n`).join("");
    assert.deepEqual([...markdownAnchors(document)], expected);
    const links = [...expected, "missing"]
      .map((anchor) => `[${anchor}](#${anchor})`)
      .join(" ");
    const root = fixture(t, { "AGENTS.md": `${document}\n${links}\n` });
    assert.deepEqual(
      verifyRepositoryRules(root).map(
        (problem) => `${problem.rule} ${problem.message}`,
      ),
      [`${RuleKind.MarkdownLink} link target #missing has no such heading`],
    );
  }
});

test("explicit HTML anchors accept both quotes and any letter case", (t) => {
  const messages = (target) =>
    verifyRepositoryRules(
      fixture(t, {
        "AGENTS.md": "[o](docs/project-demo.md#overview)\n",
        "docs/project-demo.md": `${baseFiles["docs/project-demo.md"]}\n${target}\n`,
      }),
    ).map((problem) => problem.message);
  for (const target of [
    "<a name='overview'></a>",
    '<A NAME="overview"></A>',
    '<a name="overview"></a>',
    "<a Id='overview'></a>",
    "## Overview",
  ]) {
    assert.deepEqual(messages(target), [], target);
  }
  assert.deepEqual(messages("<a name='other'></a>"), [
    "link target docs/project-demo.md#overview has no such heading",
  ]);
});

test("Markdown headings with links are slugged from their text", () => {
  for (const [heading, expected] of [
    ["[Foo](x.md)", "foo"],
    ["[Foo Bar](docs/a.md#baz)", "foo-bar"],
    ['See [the `b` guide](<my file.md> "Title") now', "see-the-b-guide-now"],
    ["[A](a.md) and [B](https://example.com/B_(c))", "a-and-b"],
    ["[a [b] c](x.md)", "a-b-c"],
    ["[[a](b)](c)", "ac"],
    ["Title ![logo](logo.png)", "title-"],
    ["[![Build](badge.svg)](ci.md) Tool", "-tool"],
    // Link syntax in code spans and behind escapes is text.
    ["Use `[a](b)` here", "use-ab-here"],
    ["``[a](`b)``", "ab"],
    ["\\[a](b)", "ab"],
    ["[a] (b)", "a-b"],
  ]) {
    assert.deepEqual(
      [...markdownAnchors(`## ${heading}\n`)],
      [expected],
      heading,
    );
  }
});

test("setext headings define anchors", () => {
  for (const [markdown, expected] of [
    ["Setup\n-----\n", ["setup"]],
    ["Setup\n=====\n", ["setup"]],
    ["  Setup  \n   -  \n", ["setup"]],
    ["Setup\r\n---\r\n", ["setup"]],
    // GitHub drops the line breaks of a heading from its anchor.
    ["Foo\nbar\n---\n", ["foobar"]],
    ["C#\n--\nFoo ###\n---\n", ["c", "foo-"]],
    ["[Foo](x.md) `b`\n===\n", ["foo-b"]],
    // Duplicates are numbered in document order with ATX headings.
    ["## A\n\nA\n---\n\n## A\n", ["a", "a-1", "a-2"]],
    ['<a name="custom"></a>\nSetup\n---\n', ["setup", "custom"]],
    ["[r]: x.md\nSetup\n---\n", ["setup"]],
    ["a | b\n---\n", ["a--b"]],
    ["---\ntitle: a\n---\n\nSetup\n---\n", ["setup"]],
    ["---\n\nSetup\n---\n", ["setup"]],
    ["---\ntitle: a\n---\n", []],
    ["text\n\n---\n", []],
    ["text\n***\n", []],
    ["text\n- - -\n", []],
    ["- item\n---\n", []],
    ["- item\ntext\n===\n", []],
    ["> quote\n---\n", []],
    ["> quote\ntext\n===\n", []],
    ["| a |\n| - |\n| b |\n---\n", []],
    ["a | b\n--|--\n1 | 2\n---\n", []],
    ["[^1]: note\ntext\n---\n", []],
    ["[r]: x.md\n---\n", []],
    ["```md\ntext\n---\n```\n~~~\ntext\n===\n~~~\n", []],
    ["text\n```\n```\n---\n", []],
    ["    text\n---\n", []],
    ["<div>\ntext\n---\n</div>\n", []],
    ["## text\n---\n", ["text"]],
  ]) {
    assert.deepEqual([...markdownAnchors(markdown)], expected, markdown);
  }
});

test("ATX headings indented by up to three spaces define anchors", () => {
  for (const [markdown, expected] of [
    [" ## Operating Limits\n", ["operating-limits"]],
    ["  ## Operating Limits\n", ["operating-limits"]],
    ["   ## Operating Limits ##\r\n", ["operating-limits"]],
    ["text\n   # A\n", ["a"]],
    ["## A\n   ## A\n", ["a", "a-1"]],
    // Four spaces make indented code or continue a paragraph.
    ["    ## A\n", []],
    ["text\n    ## A\n", []],
    // The content of a list item or blockquote is not a heading here.
    ["- item\n\n  ## A\n", []],
    ["1. item\n   ## A\n", []],
    ["> q\n  > ## A\n", []],
    // Neither is a comment in front matter.
    ["---\ntitle: a\n  # A\n---\n", []],
    ["<div>\n  ## A\n</div>\n", []],
    ["~~~\n  ## A\n~~~\n", []],
  ]) {
    assert.deepEqual([...markdownAnchors(markdown)], expected, markdown);
  }
});

test("malformed percent escapes in Markdown links are reported", (t) => {
  const root = fixture(t, {
    "CLAUDE.md": "x\n",
    "AGENTS.md": [
      "[file](bad%ZZ.md)",
      "[heading](docs/README.md#%E0%A4%A)",
      "[self](#%)",
      "[missing](missing.md)",
      "[encoded](docs/project%2Ddemo.md#caf%C3%A9)",
      "",
    ].join("\n"),
    "docs/project-demo.md":
      "# Demo\n\n## Caf\u00e9\n\nOwns `apps/demo/` and `internal/util/`.\n",
  });
  let err = "";
  const code = main(["--root", root], {
    stdout: { write: () => {} },
    stderr: { write: (s) => (err += s) },
  });
  const link = (target, reason) =>
    `repository_rules_problem rule=markdown-link path=AGENTS.md link target ${target} ${reason}`;
  const malformed = "has a malformed percent escape; write a literal % as %25";
  const lines = err.trimEnd().split("\n");
  assert.equal(code, 1);
  assert.match(
    lines[0],
    /^repository_rules_problem rule=claude-instruction-file path=CLAUDE\.md /,
  );
  assert.deepEqual(lines.slice(1), [
    link("bad%ZZ.md", malformed),
    link("docs/README.md#%E0%A4%A", malformed),
    link("#%", malformed),
    link("missing.md", "does not exist"),
    "repository_rules_failed problems=5",
  ]);
});

test("issue and pull request references are rejected in owned agent text only", (t) => {
  const root = fixture(t, {
    "docs/project-demo.md":
      "# Demo\n\nOwns `apps/demo/` and `internal/util/`. Fixed in ENG-42.\n",
    "AGENTS.md":
      "See https://github.com/delinoio/mono/pull/12.\nUse `ENG-<number>`.\n",
    ".agents/skills/imported/SKILL.md": "---\nname: imported\n---\nAI-7\n",
    "skills-lock.json": '{"version":1,"skills":{"imported":{}}}\n',
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.IssueReference} AGENTS.md:1`,
    `${RuleKind.IssueReference} docs/project-demo.md:3`,
  ]);
});

test("documentation keeps planned work in Linear", (t) => {
  const root = fixture(t, {
    "docs/project-demo.md": [
      "# Demo",
      "Owns `apps/demo/` and `internal/util/`.",
      "See PLAN-42.",
      "## TODO",
      "- [ ] Verify on a device",
      "  1. [ ] Verify after a reboot",
      "- [x] Finished",
      "",
      "```md",
      "- [ ] Literal example",
      "TODO: example",
      "```",
      "",
      "TODO: Verify installation",
      "Use `PLAN-<number>` in examples.",
    ].join("\n"),
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.DocumentationTask} docs/project-demo.md:14`,
    `${RuleKind.DocumentationTask} docs/project-demo.md:4`,
    `${RuleKind.DocumentationTask} docs/project-demo.md:5`,
    `${RuleKind.DocumentationTask} docs/project-demo.md:6`,
    `${RuleKind.IssueReference} docs/project-demo.md:3`,
  ]);
});

test("explicit-only skills set both invocation policies", (t) => {
  const root = fixture(t, {
    ".agents/skills/demo/agents/openai.yaml":
      "policy:\n  allow_implicit_invocation: true\n",
    ".agents/skills/open/SKILL.md": "---\nname: open\n---\n",
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.SkillInvocationPolicy} .agents/skills/demo`,
  ]);
});

test("invocation policies are read with LF and CRLF line endings", (t) => {
  const skillText = (name, explicit) =>
    `---\nname: ${name}\n${explicit ? "disable-model-invocation: true\n" : ""}---\nBody.\n`;
  const policyText = (explicit) =>
    `policy:\n  allow_implicit_invocation: ${!explicit}\n`;
  // Each skill sets explicit-only in SKILL.md, in openai.yaml, in both or in
  // neither.
  const settings = {
    both: [true, true],
    neither: [false, false],
    "claude-only": [true, false],
    "codex-only": [false, true],
  };
  for (const ending of ["\n", "\r\n"]) {
    const files = {};
    for (const [name, [claude, codex]] of Object.entries(settings)) {
      const directory = `.agents/skills/${name}`;
      files[`${directory}/SKILL.md`] = skillText(name, claude).replaceAll(
        "\n",
        ending,
      );
      files[`${directory}/agents/openai.yaml`] = policyText(codex).replaceAll(
        "\n",
        ending,
      );
    }
    // Without the symbolic link, this test also runs on Windows checkouts that
    // cannot create one.
    const root = fixture(t, files, { claudeLink: false });
    assert.deepEqual(
      rulesOf(root).filter((problem) =>
        problem.startsWith(`${RuleKind.SkillInvocationPolicy} `),
      ),
      [
        `${RuleKind.SkillInvocationPolicy} .agents/skills/claude-only`,
        `${RuleKind.SkillInvocationPolicy} .agents/skills/codex-only`,
      ],
      `line ending ${JSON.stringify(ending)}`,
    );
  }
});

test("an invocation policy counts only at its required location", (t) => {
  const claude = "---\nname: demo\ndisable-model-invocation: true\n---\n";
  const codex = "policy:\n  allow_implicit_invocation: false\n";
  const implicit = "---\nname: demo\n---\n";
  const skills = {
    // Valid explicit-only declarations.
    comment: [
      claude,
      `# c\npolicy: # c\n  # c\n  allow_implicit_invocation: false # c\n`,
    ],
    flow: [claude, "policy: {allow_implicit_invocation: false}\n"],
    "after-sibling": [
      claude,
      "interface:\n  display_name: Demo\npolicy:\n  other: |\n    text\n  allow_implicit_invocation: false\n",
    ],
    // A skill that agents may start, with the same names elsewhere.
    "implicit-misplaced": [
      "---\nname: demo\nmetadata:\n  disable-model-invocation: true\n---\n",
      "other:\n  allow_implicit_invocation: false\n",
    ],
    // The Codex setting is not under `policy`.
    "codex-other": [claude, "other:\n  allow_implicit_invocation: false\n"],
    "codex-top-level": [claude, "allow_implicit_invocation: false\n"],
    "codex-deeper": [
      claude,
      "policy:\n  other:\n    allow_implicit_invocation: false\n",
    ],
    "codex-nested-flow": [
      claude,
      "policy: {other: {allow_implicit_invocation: false}}\n",
    ],
    "codex-after-policy": [
      claude,
      "policy:\n  other: 1\nmore:\n  allow_implicit_invocation: false\n",
    ],
    // The Claude setting is not top-level.
    "claude-nested": [
      "---\nname: demo\nmetadata:\n  disable-model-invocation: true\n---\n",
      codex,
    ],
    "claude-missing": [implicit, codex],
  };
  const files = {};
  for (const [name, [skill, openai]] of Object.entries(skills)) {
    files[`.agents/skills/${name}/SKILL.md`] = skill;
    files[`.agents/skills/${name}/agents/openai.yaml`] = openai;
  }
  assert.deepEqual(
    rulesOf(fixture(t, files)),
    [
      "claude-missing",
      "claude-nested",
      "codex-after-policy",
      "codex-deeper",
      "codex-nested-flow",
      "codex-other",
      "codex-top-level",
    ].map((name) => `${RuleKind.SkillInvocationPolicy} .agents/skills/${name}`),
  );
});

test("SPDX headers match the license zone", (t) => {
  const root = fixture(t, {
    "apps/demo/main.ts": "export const value = 1;\n",
    "servers/api/main.go":
      "// SPDX-License-Identifier: Apache-2.0\n\npackage main\n",
    "servers/api/api.pb.go": "package api\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `servers/api/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.SpdxHeader} apps/demo/main.ts`,
    `${RuleKind.SpdxHeader} servers/api/main.go`,
  ]);
});

test("only a comment in the first five lines is an SPDX header", (t) => {
  const marker = "SPDX-License-Identifier: Apache-2.0";
  const missing = fixture(t, {
    "apps/demo/string.ts": `const value = "${marker}";\n`,
    "apps/demo/comment-like-string.ts": `const value = "// ${marker}";\n`,
    "apps/demo/template.ts": `const value = \`\n// ${marker}\n\`;\n`,
    "apps/demo/prose.ts": `// The check reads "${marker}".\n`,
    "apps/demo/raw.go": `package demo\n\nvar value = \`\n// ${marker}\n\`\n`,
    "apps/demo/heredoc.sh": `#!/usr/bin/env bash\ncat <<'EOF'\n# ${marker}\nEOF\n`,
    "apps/demo/late.ts": `\n\n\n\n\n// ${marker}\n`,
  });
  assert.deepEqual(
    rulesOf(missing).sort(),
    [
      "comment-like-string.ts",
      "heredoc.sh",
      "late.ts",
      "prose.ts",
      "raw.go",
      "string.ts",
      "template.ts",
    ].map((name) => `${RuleKind.SpdxHeader} apps/demo/${name}`),
  );

  const recognized = fixture(t, {
    "apps/demo/line.ts": `// ${marker}\r\nexport const value = 1;\r\n`,
    "apps/demo/block.css": `/* ${marker} */\n`,
    "apps/demo/continued.ts": `/**\n * ${marker}\n */\n`,
    "apps/demo/script.sh": `#!/usr/bin/env bash\n# ${marker}\n`,
    "apps/demo/inner.rs": `//! ${marker}\n`,
  });
  assert.deepEqual(rulesOf(recognized), []);

  const wrong = fixture(t, {
    "apps/demo/wrong.ts": "// SPDX-License-Identifier: FSL-1.1-ALv2\n",
  });
  assert.deepEqual(
    verifyRepositoryRules(wrong).map(({ rule, message }) => [
      rule,
      message.startsWith("has FSL-1.1-ALv2 but"),
    ]),
    [[RuleKind.SpdxHeader, true]],
  );
});

test("SQL and Python source files carry the license zone header", (t) => {
  const project = "# Demo\n\n`apps/demo/`, `internal/util/`, `servers/api/`.\n";
  const missing = fixture(t, {
    "apps/demo/query.sql": "SELECT 1;\n",
    "apps/demo/tool.py": "print('ok')\n",
    "apps/demo/wrong.sql":
      "-- SPDX-License-Identifier: FSL-1.1-ALv2\nSELECT 1;\n",
    "apps/demo/wrong.py": "# SPDX-License-Identifier: FSL-1.1-ALv2\n",
    "servers/api/migration.sql": "-- +goose Up\nSELECT 1;\n",
    "docs/project-demo.md": project,
  });
  assert.deepEqual(rulesOf(missing).sort(), [
    `${RuleKind.SpdxHeader} apps/demo/query.sql`,
    `${RuleKind.SpdxHeader} apps/demo/tool.py`,
    `${RuleKind.SpdxHeader} apps/demo/wrong.py`,
    `${RuleKind.SpdxHeader} apps/demo/wrong.sql`,
    `${RuleKind.SpdxHeader} servers/api/migration.sql`,
  ]);

  const correct = fixture(t, {
    "apps/demo/line.sql": "-- SPDX-License-Identifier: Apache-2.0\nSELECT 1;\n",
    "apps/demo/block.sql":
      "/* SPDX-License-Identifier: Apache-2.0 */\nSELECT 1;\n",
    "apps/demo/script.py":
      "#!/usr/bin/env python3\n# SPDX-License-Identifier: Apache-2.0\n",
    "servers/api/migration.sql":
      "-- SPDX-License-Identifier: FSL-1.1-ALv2\n-- +goose Up\nSELECT 1;\n",
    "docs/project-demo.md": project,
  });
  assert.deepEqual(rulesOf(correct), []);
});

test("SQL and Python literals do not provide an SPDX header", (t) => {
  const marker = "SPDX-License-Identifier: Apache-2.0";
  const root = fixture(t, {
    "apps/demo/string.sql": `SELECT '-- ${marker}';\n`,
    "apps/demo/identifier.sql": `SELECT "-- ${marker}";\n`,
    "apps/demo/dollar.sql": `SELECT $tag$-- ${marker}$tag$;\n`,
    "apps/demo/late.sql": `\n\n\n\n\n-- ${marker}\n`,
    "apps/demo/string.py": `value = "# ${marker}"\n`,
    "apps/demo/triple.py": `"""# ${marker}"""\n`,
    "apps/demo/raw.py": `value = r"# ${marker}"\n`,
    "apps/demo/format.py": `value = f"# ${marker}"\n`,
    "apps/demo/late.py": `\n\n\n\n\n# ${marker}\n`,
  });
  assert.deepEqual(
    rulesOf(root).sort(),
    [
      "dollar.sql",
      "format.py",
      "identifier.sql",
      "late.py",
      "late.sql",
      "raw.py",
      "string.py",
      "string.sql",
      "triple.py",
    ].map((name) => `${RuleKind.SpdxHeader} apps/demo/${name}`),
  );
});

test("Objective-C and C header files carry the license zone header", (t) => {
  const directory = "cmds/ownsand-agent/internal/imagebuild";
  const project =
    "# Demo\n\n`apps/demo/`, `internal/util/`, `cmds/ownsand-agent/`.\n";
  const apache = "// SPDX-License-Identifier: Apache-2.0\n";
  const wrong = fixture(t, {
    [`${directory}/missing.m`]: "#import <Foundation/Foundation.h>\n",
    [`${directory}/wrong.h`]: `${apache}#pragma once\n`,
    "docs/project-demo.md": project,
  });
  assert.deepEqual(
    verifyRepositoryRules(wrong).map(
      ({ rule, path, message }) =>
        `${rule} ${path} ${message.includes("FSL-1.1-ALv2")}`,
    ),
    [
      `${RuleKind.SpdxHeader} ${directory}/missing.m true`,
      `${RuleKind.SpdxHeader} ${directory}/wrong.h true`,
    ],
  );

  const fsl = "// SPDX-License-Identifier: FSL-1.1-ALv2\n";
  const correct = fixture(t, {
    [`${directory}/install.m`]: `${fsl}#import "install.h"\n`,
    [`${directory}/install.h`]: `${fsl}#pragma once\n`,
    "docs/project-demo.md": project,
  });
  assert.deepEqual(rulesOf(correct), []);
});

test("FSL license copies equal servers/LICENSE", (t) => {
  const root = fixture(t, {
    "cmds/ownsand-agent/LICENSE": "other\n",
    "LICENSE-FSL": "SCOPE: servers\n\nother\n",
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.FslLicenseCopy} cmds/ownsand-agent/LICENSE`,
    `${RuleKind.FslLicenseCopy} LICENSE-FSL`,
  ]);
});

test("every required FSL license file is present", (t) => {
  for (const path of [
    "servers/LICENSE",
    "cmds/ownsand-agent/LICENSE",
    "cmds/ownsand-guest/LICENSE",
    "LICENSE-FSL",
  ]) {
    for (const content of [null, ""]) {
      const root = fixture(t, { [path]: content });
      assert.deepEqual(rulesOf(root), [`${RuleKind.FslLicenseCopy} ${path}`]);
    }
  }
});

test("Go imports respect license, internal and release-signing boundaries", (t) => {
  assert.deepEqual(
    goImports(
      'package x\n\n// import "c"\nimport "a"\nimport (\n\tb "b/x"\n\t_ "e.com/y" // z\n)\n\nfunc f() { _ = "nope" }\n',
    ),
    ["a", "b/x", "e.com/y"],
  );
  const header = (license) => `// SPDX-License-Identifier: ${license}\n\n`;
  const root = fixture(t, {
    "cmds/tool/main.go": `${header("Apache-2.0")}package main\n\nimport "github.com/delinoio/mono/servers/api"\n`,
    "servers/api/api.go": `${header("FSL-1.1-ALv2")}package api\n\nimport "github.com/delinoio/mono/internal/util"\n`,
    "internal/util/util.go": `${header("Apache-2.0")}package util\n\nimport "github.com/delinoio/mono/go/sdk"\n`,
    "go/sdk/sdk.go": `${header("Apache-2.0")}package sdk\n`,
    "cmds/ownsand-agent/release-manifest/main.go": `${header("FSL-1.1-ALv2")}package main\n\nimport (\n\t"fmt"\n\t"github.com/delinoio/mono/cmds/ownsand-agent/internal/helper"\n)\n`,
    "cmds/ownsand-agent/internal/helper/helper.go": `${header("FSL-1.1-ALv2")}package helper\n\nimport "golang.org/x/sys/unix"\n`,
    "cmds/ownsand-agent/release-manifest/main_test.go": `${header("FSL-1.1-ALv2")}package main\n\nimport "github.com/stretchr/testify/require"\n`,
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `cmds/tool/`, `servers/api/`, `go/sdk/`, `cmds/ownsand-agent/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.GoImportBoundary} cmds/ownsand-agent/internal/helper`,
    `${RuleKind.GoImportBoundary} cmds/tool/main.go`,
    `${RuleKind.GoImportBoundary} internal/util/util.go`,
  ]);
});

test("Go comments do not change the import inventory", () => {
  const grouped = (comment) =>
    `package x\n\nimport (\n\t"fmt"\n\t${comment}\n\t"golang.org/x/sys"\n\t_ "github.com/a/b"\n)\n\n/* end */\nfunc main() {}\n`;
  const single = (comment) =>
    `package x\n\nimport "fmt" ${comment}\nimport "golang.org/x/sys"\nimport _ "github.com/a/b"\n\n/* end */\nfunc main() {}\n`;
  const expected = ["fmt", "golang.org/x/sys", "github.com/a/b"];
  // A `/*` inside a line comment opens no block comment.
  for (const source of [grouped, single]) {
    assert.deepEqual(goImports(source("// see /* note")), expected);
    assert.deepEqual(goImports(source("// see note")), expected);
  }
  // A real block comment is still removed with the text that it holds.
  assert.deepEqual(
    goImports(grouped('/*\n\t// still inside\n\t"example.com/hidden"\n\t*/')),
    expected,
  );

  const path = "cmds/ownsand-agent/release-manifest/x.go";
  const problems = (comment) =>
    checkGoImportBoundaries({
      files: [path],
      read: () =>
        `package x\n\nimport (\n\t"fmt"\n\t${comment}\n\t"golang.org/x/sys/unix"\n)\n\n/* end */\nfunc main() {}\n`,
    });
  const found = problems("// see /* note");
  assert.equal(found.length, 1);
  assert.equal(found[0].rule, RuleKind.GoImportBoundary);
  assert.match(found[0].message, /golang\.org\/x\/sys\/unix$/);
  assert.deepEqual(found, problems("// see note"));
});

test("Go import paths do not depend on how a declaration is written", () => {
  const imports = (declarations) =>
    goImports(`package x\n\n${declarations}\nfunc main() {}\n`);
  // Each form is valid Go for one import of `fmt`.
  for (const spec of [
    '"fmt"',
    "`fmt`",
    '"f\\x6dt"',
    '"\\u0066m\\U00000074"',
    '"\\146mt"',
    'format "fmt"',
    'τύπος "fmt"',
    '형식_2 "fmt"',
    'ǅ٣ "fmt"',
    '. "fmt"',
    '_ "fmt"',
    "τύπος`fmt`",
    'format/* c */"fmt"',
  ]) {
    assert.deepEqual(imports(`import ${spec}`), ["fmt"], spec);
    assert.deepEqual(imports(`import (\n\t${spec}\n)`), ["fmt"], spec);
  }
  for (const declarations of [
    'import (\n\t"fmt"\n\ttypes "go/types"\n\t`os`\n)',
    'import ("fmt"; types "go/types"; `os`)',
    'import "fmt"; import types "go/types"; import `os`',
    'import/* ) */("fmt" /* " */; types/**/"go/types" // )\n\t`os`)',
    '  import "fmt"\nimport()\nimport (\n\t"go/types"\n)\nimport(`os`)',
  ]) {
    assert.deepEqual(
      imports(declarations),
      ["fmt", "go/types", "os"],
      declarations,
    );
  }
  // Text after the import declarations adds nothing.
  assert.deepEqual(imports('import "fmt"\n\nconst s = `\nimport "hidden"\n`'), [
    "fmt",
  ]);
});

test("comments are written in English, string literals may be localized", (t) => {
  const root = fixture(t, {
    "apps/demo/main.ts":
      '// SPDX-License-Identifier: Apache-2.0\n// 설명\nconst s = "가이드"; // keeps `。` here\n/*\n * ガイド\n */\n',
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.NonEnglishComment} apps/demo/main.ts:2`,
    `${RuleKind.NonEnglishComment} apps/demo/main.ts:5`,
  ]);
});

test("Objective-C and C header comments are written in English", (t) => {
  const header = "// SPDX-License-Identifier: Apache-2.0\n";
  const source = `${header}// 설명\n  /* ガイド */\n/*\n * 说明\n */\n// keeps \`설명\` here\n#define GREETING "설명"\n`;
  const root = fixture(t, {
    "apps/demo/demo.h": source,
    "apps/demo/demo.m": source,
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.NonEnglishComment} apps/demo/demo.h:2`,
    `${RuleKind.NonEnglishComment} apps/demo/demo.h:3`,
    `${RuleKind.NonEnglishComment} apps/demo/demo.h:5`,
    `${RuleKind.NonEnglishComment} apps/demo/demo.m:2`,
    `${RuleKind.NonEnglishComment} apps/demo/demo.m:3`,
    `${RuleKind.NonEnglishComment} apps/demo/demo.m:5`,
  ]);
});

test("money fields are int64 micro-USD", (t) => {
  const root = fixture(t, {
    "protos/delino/demo/v1/demo.proto":
      "// SPDX-License-Identifier: Apache-2.0\nmessage M {\n  int64 amount_usd_micros = 1;\n  double price_usd = 2;\n  int32 cap_usd_micros = 3;\n}\n",
    "servers/api/schema.sql":
      "-- SPDX-License-Identifier: FSL-1.1-ALv2\nCREATE TABLE t (\n  amount_usd_micros bigint NOT NULL,\n  fee_usd numeric(10, 2),\n  CHECK (amount_usd_micros is not null)\n);\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `protos/delino/demo/`, `servers/api/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.MoneyField} protos/delino/demo/v1/demo.proto:4`,
    `${RuleKind.MoneyField} protos/delino/demo/v1/demo.proto:5`,
    `${RuleKind.MoneyField} servers/api/schema.sql:4`,
  ]);
});

test("SQL money columns with a string type are reported", (t) => {
  const root = fixture(t, {
    "servers/api/schema.sql":
      "-- SPDX-License-Identifier: FSL-1.1-ALv2\nCREATE TABLE t (\n  a_usd_micros TEXT,\n  b_usd_micros varchar(20),\n  c_usd_micros character varying,\n  d_usd_micros CHAR(8),\n  e_usd_micros /* micro-USD */ text,\n  note TEXT, f_usd_micros BIGINT,\n  currency text DEFAULT 'usd'\n);\n",
    "servers/api/queries.sql":
      "-- SPDX-License-Identifier: FSL-1.1-ALv2\n-- total_usd text is prose, not a column.\n/* total_usd text\n   total_usd numeric */\nSELECT sum(amount_usd_micros)::text, CAST(fee_usd_micros AS text) FROM t;\nSELECT '--', g_usd_micros text;\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `servers/api/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.MoneyField} servers/api/queries.sql:6`,
    `${RuleKind.MoneyField} servers/api/schema.sql:3`,
    `${RuleKind.MoneyField} servers/api/schema.sql:4`,
    `${RuleKind.MoneyField} servers/api/schema.sql:5`,
    `${RuleKind.MoneyField} servers/api/schema.sql:6`,
    `${RuleKind.MoneyField} servers/api/schema.sql:7`,
  ]);
});

test("every SQL money column is checked, whatever the line layout", (t) => {
  const root = fixture(t, {
    "servers/api/schema.sql":
      "-- SPDX-License-Identifier: FSL-1.1-ALv2\nCREATE TABLE wallet (balance_usd_micros BIGINT, fee_usd NUMERIC, tax_usd_micros INT);\nCREATE TABLE ok (a_usd_micros BIGINT, b_usd_micros int8);\nCREATE TABLE split (\n  c_usd\n    NUMERIC,\n  d_usd_micros DOUBLE\n    PRECISION\n);\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `servers/api/`.\n",
  });
  assert.deepEqual(
    verifyRepositoryRules(root).map(
      ({ path, message }) => `${path} ${message.split(":")[0]}`,
    ),
    [
      "servers/api/schema.sql:2 fee_usd",
      "servers/api/schema.sql:2 tax_usd_micros",
      "servers/api/schema.sql:5 c_usd",
      "servers/api/schema.sql:7 d_usd_micros",
    ],
  );
});

test("only the legacy server migrations may have a goose down section", (t) => {
  const migrations = "servers/sandrun-api/internal/db/migrations";
  const header = "-- SPDX-License-Identifier: FSL-1.1-ALv2\n";
  const withDown = `${header}-- +goose Up\nSELECT 1;\n\n-- +goose Down\nSELECT 2;\n`;
  const root = fixture(t, {
    "docs/project-demo.md":
      "# Demo\n\nOwns `apps/demo/`, `internal/util/` and `servers/sandrun-api/`.\n",
    ...Object.fromEntries(
      LegacyGooseDownMigrations.map((path) => [path, withDown]),
    ),
    // Only a whole annotation line starts a down section.
    [`${migrations}/00090_up_only.sql`]: `${header}-- +goose Up\n-- This file has no +goose Down section.\nSELECT 1;\n`,
    [`${migrations}/00091_down.sql`]: withDown,
    // goose also reads these spellings as a down annotation.
    [`${migrations}/00092_spelling.sql`]: `${header}--+goose Up\r\nSELECT 1;\r\n--+goose  down \r\nSELECT 2;\r\n`,
    // Outside a migrations directory goose does not read the file.
    "servers/sandrun-api/internal/db/query.sql": withDown,
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.GooseDownSection} ${migrations}/00091_down.sql:5`,
    `${RuleKind.GooseDownSection} ${migrations}/00092_spelling.sql:4`,
  ]);
});

test("Apache-2.0 code under oss-servers/ cannot import a server", (t) => {
  const root = fixture(t, {
    "docs/project-demo.md":
      "Owns `apps/demo/`, `internal/util/`, `oss-servers/demo/` and `servers/demo/`.",
    "oss-servers/demo/demo.go":
      '// SPDX-License-Identifier: Apache-2.0\npackage demo\nimport "github.com/delinoio/mono/servers/demo"\n',
    "servers/demo/demo.go":
      '// SPDX-License-Identifier: FSL-1.1-ALv2\npackage demo\nimport "github.com/delinoio/mono/oss-servers/demo"\n',
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.GoImportBoundary} oss-servers/demo/demo.go`,
  ]);
});

test("only the original Gateway Hybrid usage field keeps its v1 spelling", (t) => {
  const path = "protos/delino/gateway/v1/hybrid.proto";
  const root = fixture(t, {
    [path]:
      "// SPDX-License-Identifier: Apache-2.0\nmessage HybridUsage {\n  int64 micro_usd = 5;\n  int64 other_usd = 6;\n}\nmessage Other {\n  int64 micro_usd = 5;\n}\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `protos/delino/gateway/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.MoneyField} ${path}:4`,
    `${RuleKind.MoneyField} ${path}:7`,
  ]);
});

test("instruction files stay within their byte budgets", (t) => {
  const root = fixture(t, {
    "AGENTS.md": `${"x".repeat(RootInstructionBudgetBytes)}\n`,
    "apps/demo/AGENTS.md": "short\n",
    // The AGENTS.md of an imported skill is upstream skill content.
    ".agents/skills/imported/AGENTS.md": "upstream skill text\n",
    ".agents/skills/imported/SKILL.md": "---\nname: imported\n---\n",
    "skills-lock.json": '{"version":1,"skills":{"imported":{}}}\n',
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.AgentInstructionBudget} AGENTS.md`,
    `${RuleKind.AgentInstructionBudget} apps/demo/AGENTS.md`,
  ]);
});

test("untracked files are checked only with --untracked", (t) => {
  const root = fixture(t);
  mkdirSync(join(root, "apps/demo"), { recursive: true });
  writeFileSync(join(root, "apps/demo/new.ts"), "export const x = 1;\n");
  writeFileSync(join(root, ".gitignore"), "ignored.ts\n");
  writeFileSync(join(root, "apps/demo/ignored.ts"), "export const y = 1;\n");
  assert.deepEqual(rulesOf(root), []);
  assert.deepEqual(
    verifyRepositoryRules(root, { untracked: true }).map(
      (problem) => `${problem.rule} ${problem.path}`,
    ),
    [`${RuleKind.SpdxHeader} apps/demo/new.ts`],
  );
});

test("tracked non-UTF-8 paths are reported in both modes", (t) => {
  const root = fixture(t, { "apps/demo/�λ.txt": "valid name\n" });
  const oid = execFileSync("git", ["hash-object", "go.mod"], {
    cwd: root,
    env: gitEnv,
    encoding: "utf8",
  }).trim();
  const raw = Buffer.concat([
    Buffer.from("apps/demo/"),
    Buffer.from([0xff]),
    Buffer.from("λ.txt"),
  ]);
  // Git's index preserves the raw name even on file systems that reject it.
  execFileSync("git", ["update-index", "-z", "--index-info"], {
    cwd: root,
    env: gitEnv,
    input: Buffer.concat([
      Buffer.from(`100644 ${oid}\t`),
      raw,
      Buffer.from([0]),
    ]),
  });

  for (const args of [[], ["--untracked"]]) {
    const result = spawnSync(
      process.execPath,
      [join(repositoryRoot, "scripts/ci/repository-rules.mjs"), ...args],
      { cwd: root, env: gitEnv, encoding: "utf8" },
    );
    assert.equal(result.status, 1, result.stderr);
    assert.deepEqual(result.stderr.trimEnd().split("\n"), [
      "repository_rules_problem rule=non-utf8-path path=apps/demo/\\xffλ.txt " +
        "path is not valid UTF-8; rename it to a valid UTF-8 name",
      "repository_rules_failed problems=1",
    ]);
  }
});

test("untracked non-UTF-8 paths respect --untracked and Git exclusions", (t) => {
  const root = fixture(t, {
    ".gitignore": "ignored-*\n",
    "λ.txt": "valid name\n",
  });
  const listed = Buffer.from("\xff\xe9.txt", "latin1");
  if (!writeNamedEntry(root, listed, "untracked\n")) {
    return t.skip("file system rejects non-UTF-8 paths");
  }
  const gitListing = execFileSync("git", ["ls-files", "-z", "--others"], {
    cwd: root,
    env: gitEnv,
  });
  if (
    !gitListing
      .toString("latin1")
      .split("\0")
      .includes(listed.toString("latin1"))
  ) {
    return t.skip("file system does not preserve non-UTF-8 paths");
  }
  assert.ok(
    writeNamedEntry(
      root,
      Buffer.from("ignored-\xff\xe9.txt", "latin1"),
      "ignored\n",
    ),
  );
  assert.deepEqual(rulesOf(root), []);
  assert.deepEqual(verifyRepositoryRules(root, { untracked: true }), [
    {
      rule: "non-utf8-path",
      path: "\\xff\\xe9.txt",
      message: "path is not valid UTF-8; rename it to a valid UTF-8 name",
    },
  ]);
});

test("a file deleted from the working tree counts as removed", (t) => {
  const root = fixture(t);
  rmSync(join(root, "docs/project-demo.md"));
  const expected = [
    `${RuleKind.UnregisteredComponent} apps/demo`,
    `${RuleKind.UnregisteredComponent} internal/util`,
    `${RuleKind.MarkdownLink} docs/README.md`,
  ];
  const assertRemoved = () => {
    for (const untracked of [false, true]) {
      assert.deepEqual(
        verifyRepositoryRules(root, { untracked }).map(
          (problem) => `${problem.rule} ${problem.path}`,
        ),
        expected,
        `untracked: ${untracked}`,
      );
    }
  };
  assertRemoved();
  // A directory in place of the file removes the file too.
  mkdirSync(join(root, "docs/project-demo.md"));
  assertRemoved();
  execFileSync("git", ["add", "-A"], { cwd: root, env: gitEnv });
  assertRemoved();
});

test("a symbolic link with a missing target is checked by its path only", (t) => {
  const root = fixture(t, { "docs/target.md": "# Target\n" });
  symlinkSync("target.ts", join(root, "apps/demo/alias.ts"));
  symlinkSync("missing", join(root, ".env.local"));
  symlinkSync("target.md", join(root, "docs/project-alias.md"));
  execFileSync("git", ["add", "-A"], { cwd: root, env: gitEnv });
  rmSync(join(root, "docs/target.md"));
  // Editors such as Emacs create untracked lock files of this kind.
  symlinkSync("user@host.1", join(root, "apps/demo/.#main.ts"));
  for (const untracked of [false, true]) {
    assert.deepEqual(
      verifyRepositoryRules(root, { untracked }).map(
        (problem) => `${problem.rule} ${problem.path}`,
      ),
      [
        `${RuleKind.SecretConfigFile} .env.local`,
        `${RuleKind.DocsCatalog} docs/project-alias.md`,
      ],
      `untracked: ${untracked}`,
    );
  }
});

test("the command reports problems and exits with 1", (t) => {
  const root = fixture(t, { "CLAUDE.md": "x\n" });
  let out = "";
  let err = "";
  const code = main(["--root", root], {
    stdout: { write: (s) => (out += s) },
    stderr: { write: (s) => (err += s) },
  });
  assert.equal(code, 1);
  assert.match(
    err,
    /repository_rules_problem rule=claude-instruction-file path=CLAUDE\.md /,
  );
  assert.match(err, /repository_rules_failed problems=1/);
  assert.equal(out, "");
  const clean = fixture(t);
  out = "";
  assert.equal(
    main(["--root", clean], {
      stdout: { write: (s) => (out += s) },
      stderr: { write: () => {} },
    }),
    0,
  );
  assert.match(out, /^repository_rules_ok rules=\d+\n$/);
});

// Which lines `non-english-comment` reports: comments on their own line or
// after code, and never the content of a literal.
// The reported line numbers of one file with the given lines.
function reportedCommentLines(path, ...lines) {
  return reportedCommentLinesWith(path, "\n", lines);
}

function reportedCommentLinesWith(path, lineEnding, lines) {
  const text = lines.join(lineEnding);
  return checkNonEnglishComments({ files: [path], read: () => text }).map(
    (problem) => Number(problem.path.slice(path.length + 1)),
  );
}

test("a comment after code is reported like a comment on its own line", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.mjs",
      "const value = 1; // 설명",
      "// ガイド",
      "const other = 2; /* 說明 */ const next = 3;",
      "call(value); // English",
      "/* opens",
      "   continues without a star: 설명",
      "*/ const last = 4;",
    ),
    [1, 2, 3, 6],
  );
  for (const [path, line] of [
    ["a.go", "value := 1 // 설명"],
    ["a.rs", "let value = 1; // 설명"],
    ["a.proto", "int32 value = 1; // 설명"],
    ["a.css", "a { color: red; } /* 설명 */"],
    ["a.sh", "echo ok # 설명"],
    ["a.h", "#define SIZE 1 // 설명"],
    ["a.m", 'NSString *value = @"ok"; // 설명'],
    ["a.tsx", "const view = <p>text</p>; // 설명"],
  ]) {
    assert.deepEqual(reportedCommentLines(path, line), [1], path);
  }
});

test("a code span in a comment may hold localized text", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.ts",
      "const value = 1; // keeps `설명` here",
      "// keeps `설명` here",
      "// keeps 설명 here",
    ),
    [3],
  );
});

test("code spans with any backtick delimiter length may hold localized text", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.ts",
      "// keeps ``说明`` here",
      "// keeps ````说明```` here",
      "// keeps ```说明``` here",
      "// keeps `` `说明` `` here",
      "// keeps ``说明`` and `설명` here",
      "// keeps ``a``说明``b`` here",
      "// keeps 说明 here",
      "// keeps `说明 here",
      "// keeps ``说明` here",
    ),
    [6, 7, 8, 9],
  );
});

test("literals may be localized, with comment markers inside them", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.ts",
      'const a = "https://예시 # 설명"; // English',
      "const b = '/* 설명 */';",
      "const c = `",
      "# 日本語",
      "// 설명 ${value /* English */} // 설명",
      "`;",
      "const d = /[\"'`]\\/\\/ 설명/.test(a);",
      'const e = a.length / 2; const f = "// 설명";',
      "const g = a! / 2; // 설명",
      "const h = `${`// 설명`}`; // 설명",
    ),
    [9, 10],
  );
  assert.deepEqual(
    reportedCommentLines(
      "a.go",
      "var a = `",
      "// 설명",
      "`",
      'var b, c = \'"\', "// 설명"',
      "func set(p *string) {",
      '\t*p = "한국어"',
      "}",
    ),
    [],
  );
  assert.deepEqual(
    reportedCommentLines(
      "a.rs",
      '#[error("한국어")]',
      "fn f<'a>(x: &'a str) -> char { let q = '\"'; g(\"// 설명\"); q }",
      'const R: &str = r#"',
      '" // 설명',
      '"#;',
      "/* outer /* inner */ 설명 */",
    ),
    [6],
  );
  assert.deepEqual(
    reportedCommentLines(
      "a.css",
      "#한국어 { color: red; }",
      'a::after { content: "/* 설명 */"; }',
      "b { background: url(https://예시); }",
    ),
    [],
  );
  assert.deepEqual(
    reportedCommentLines(
      "a.m",
      '#define GREETING "// 설명"',
      "#pragma mark 설명",
      'NSString *url = @"https://예시"; char quote = \'"\';',
    ),
    [],
  );
  assert.deepEqual(
    reportedCommentLines("a.proto", 'option a = "// 설명";', "// 설명"),
    [2],
  );
});

test("a regular expression can follow the head of a statement", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.ts",
      'if (ready) /[//설명]/.test("x");',
      "while (next(a)) /[//설명]/.test(b);",
      "for (const a of b) /[//설명]/.test(a);",
      "for await (const a of b) /[//설명]/.test(a);",
      "if (a) b(); else /[//설명]/.test(c);",
      "const half = total(a) / 2; // 설명",
      "const rate = api.if(a) / 2; // 설명",
      "if ((a) / 2 > (b)) c = (d) / 2; // 설명",
    ),
    [6, 7, 8],
  );
});

test("shell quotes, expansions and here-documents are not comments", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "#!/usr/bin/env bash",
      "echo '# 설명' \"# 설명\" ${#list} $# a#설명",
      'title="$(printf %s "# 설명") # 설명"',
      "cat <<-'EOF' >notes.md",
      "\t# 설명",
      "\tEOF",
      "bits=$((1<<shift)) # 설명",
      "bash -c '",
      "  # 설명",
      "'",
      'value="$(',
      "  true # 설명",
      ')"',
    ),
    [7, 12],
  );
});

test("a shell hash inside a word is not a comment", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "printf '%s\\n' foo\\ #설명",
      "echo $(echo a)#설명 `echo a`#설명 $((1))#설명 <(true)#설명",
      "echo foo\\",
      "#설명",
      "echo foo \\",
      "#설명",
      "(true)#설명",
      "echo a\\  #설명",
    ),
    [6, 7, 8],
  );
});

test("a shell hash inside a parameter expansion is not a comment", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "echo ${foo:- #설명}",
      'echo "${foo:-" #설명"}" ${#list[@]} ${path##*/} $${',
      "echo ${foo:-",
      "#설명}",
      'echo "${value#\'}\'}" "${value//\'"\'/ #설명}" "${foo:-\'}"',
      "echo ${foo:-$(true # 설명",
      ")}",
      'echo "${foo:-`true # 설명`}"',
      "echo ${foo:-<(true # 설명",
      ")}",
      "echo ${ true; # 설명",
      "}",
      "echo ${foo} # 설명",
    ),
    [6, 8, 9, 11, 13],
  );
});

test("a here-document ends at its whole delimiter word", () => {
  for (const [opener, terminator] of [
    ["EOF.json", "EOF.json"],
    ['"EOF".json', "EOF.json"],
    ["'END OF'.x", "END OF.x"],
    ["E\\OF", "EOF"],
    ["!", "!"],
  ]) {
    assert.deepEqual(
      reportedCommentLines(
        "a.sh",
        `cat <<${opener} >out`,
        "# 설명",
        terminator,
        "echo ok # 설명",
      ),
      [4],
      opener,
    );
  }
  assert.deepEqual(
    reportedCommentLines("a.sh", "values[1<<2]=x", "# 설명"),
    [2],
  );
});

test("a shift in a shell array subscript does not open a here-document", () => {
  for (const operand of ["shift", "2", "$shift", "${shift}", "SHIFT_2"]) {
    assert.deepEqual(
      reportedCommentLines(
        "a.sh",
        "shift=1",
        `values[1<<${operand}]=x`,
        "# 설명",
      ),
      [3],
      operand,
    );
  }
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "echo ${values[1<<shift]}",
      "values[a[1]<<shift]=x",
      "# 설명",
    ),
    [3],
  );
  // The same text after a command word is a real here-document.
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "cat <<shift",
      "values[1<<shift]=x # 설명",
      "shift",
      "echo ok # 설명",
    ),
    [4],
  );
  // A subscript that never closes ends with its line.
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "echo a[b",
      "cat <<EOF",
      "# 설명",
      "EOF",
      "# 설명",
    ),
    [5],
  );
});

test("a here-document terminator matches on CRLF and LF line endings", () => {
  for (const [opener, terminator] of [
    ["EOF", "EOF"],
    ["-EOF", "\tEOF"],
    ["'EOF'", "EOF"],
  ]) {
    for (const lineEnding of ["\n", "\r\n"]) {
      assert.deepEqual(
        reportedCommentLinesWith("a.sh", lineEnding, [
          `cat <<${opener}`,
          "# 설명",
          terminator,
          "# 설명",
        ]),
        [4],
        JSON.stringify([opener, lineEnding]),
      );
    }
  }
  // A carriage return that is not a line ending stays in the line.
  assert.deepEqual(
    reportedCommentLinesWith("a.sh", "\n", [
      "cat <<EOF",
      "# 설명",
      "EOF\rx",
      "# 설명",
      "EOF",
      "# 설명",
    ]),
    [6],
  );
});

test("a shell case pattern does not close a command substitution", () => {
  for (const open of ["a)", "(a)", "a|b)", "(a|b)"]) {
    assert.deepEqual(
      reportedCommentLines(
        "a.sh",
        `x="$(case a in ${open}`,
        "# 설명",
        'echo ok ;; esac)"',
        "echo \"# not a comment\" '# nor this'",
      ),
      [2],
      open,
    );
  }
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "x=$(case a in",
      "  a) true # 설명",
      "     ;;",
      "  b) case c in c) true # 설명",
      "     ;; esac ;;",
      "  *) echo '# x' # 설명",
      "esac) # 설명",
      "echo $(echo case a in a) # 설명",
    ),
    [2, 4, 6, 7, 8],
  );
  // The last branch may omit its `;;`.
  assert.deepEqual(
    reportedCommentLines(
      "a.sh",
      "x=$(case a in a) true # 설명",
      "esac)",
      'echo "# x"',
    ),
    [1],
  );
});

test("JSX text is not code, and comments inside JSX are comments", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.tsx",
      "const view = (",
      "  <>",
      "    <p title='//설명'>don't open https://예시 // 설명</p>",
      "    {/* 설명 */}",
      "    <List<string> items={items} // 설명",
      "    />",
      '    {ok ? <b>"설명</b> : `// 설명`}',
      "  </>",
      "); // 설명",
    ),
    [4, 5, 9],
  );
  // A generic is not an element, so the code after it stays code.
  assert.deepEqual(
    reportedCommentLines(
      "a.tsx",
      "const same = <T,>(value: T) => value; // 설명",
      "const keep = <T extends object>(value: T) => value; // 설명",
      "type Fn = <T>(value: T) => T; // 설명",
      "const s = '// 설명';",
    ),
    [1, 2, 3],
  );
});

test("comments inside JSX type arguments are comments", () => {
  assert.deepEqual(
    reportedCommentLines(
      "a.tsx",
      "const view = <List</* 설명 */ string> />;",
      "const list = (",
      "  <List<",
      "    // 설명",
      '    { id: ">//설명"; key: `>//설명` }',
      "  > />",
      "); // 설명",
    ),
    [1, 4, 7],
  );
});
