// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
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
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import {
  cargoWorkspaceMembers,
  checkCargoWorkspace,
  goImports,
  LfsThresholdBytes,
  main,
  markdownAnchors,
  RootInstructionBudgetBytes,
  RuleKind,
  verifyRepositoryRules,
} from "./repository-rules.mjs";

const repositoryRoot = join(dirname(fileURLToPath(import.meta.url)), "../..");
const gitEnv = isolateGitEnvironment({ ...process.env });

// A fixture repository that passes every rule. `files` adds or replaces
// tracked files; a `null` value removes one.
const baseFiles = {
  "AGENTS.md": "# Root\n\nSee [the catalog](docs/README.md#catalog).\n",
  "docs/README.md": "# Docs\n\n## Catalog\n\n- [Demo](project-demo.md)\n",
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

function fixture(t, files = {}, { claudeLink = true } = {}) {
  const root = mkdtempSync(join(tmpdir(), "repository-rules-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const merged = { ...baseFiles, ...files };
  for (const [path, content] of Object.entries(merged)) {
    if (content === null) continue;
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  }
  if (claudeLink) {
    mkdirSync(join(root, ".claude"), { recursive: true });
    symlinkSync("../.agents/skills", join(root, ".claude/skills"));
  }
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

test("CLAUDE.md files and a missing .claude/skills link are rejected", (t) => {
  const root = fixture(
    t,
    { "apps/demo/CLAUDE.md": "x\n", "CLAUDE.local.md": "x\n" },
    { claudeLink: false },
  );
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.ClaudeInstructionFile} CLAUDE.local.md`,
    `${RuleKind.ClaudeInstructionFile} apps/demo/CLAUDE.md`,
    `${RuleKind.ClaudeSkillsLink} .claude/skills`,
  ]);
});

// Writes `.claude/skills` as a checkout without symlink support does: a regular
// file that holds `target`, recorded in the index with `mode`.
function writeSkillsFile(root, target, mode) {
  const git = (...args) =>
    execFileSync("git", args, { cwd: root, env: gitEnv, encoding: "utf8" });
  mkdirSync(join(root, ".claude"), { recursive: true });
  writeFileSync(join(root, ".claude/skills"), target);
  const oid = git("hash-object", "-w", ".claude/skills").trim();
  git("update-index", "--add", "--cacheinfo", `${mode},${oid},.claude/skills`);
}

test("a .claude/skills placeholder needs the symbolic link index mode and target", (t) => {
  const rejected = [`${RuleKind.ClaudeSkillsLink} .claude/skills`];
  for (const [target, mode, expected] of [
    ["../.agents/skills", "120000", []],
    ["../.agents/skills", "100644", rejected],
    ["../.agents/other", "120000", rejected],
  ]) {
    const root = fixture(t, {}, { claudeLink: false });
    writeSkillsFile(root, target, mode);
    assert.deepEqual(rulesOf(root), expected, `${mode} ${target}`);
  }
});

test("a .claude/skills symbolic link to another directory is rejected", (t) => {
  const root = fixture(t, {}, { claudeLink: false });
  mkdirSync(join(root, ".claude"), { recursive: true });
  symlinkSync("../docs", join(root, ".claude/skills"), "dir");
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.ClaudeSkillsLink} .claude/skills`,
  ]);
});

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
    ['Title\n-\n    <a name="in"></a>\n## Out\n', ["out"]],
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

test("a heading link needs a heading outside tilde code fences", (t) => {
  for (const [body, expected] of [
    ["~~~md\n## Missing\n~~~\n", [`${RuleKind.MarkdownLink} AGENTS.md`]],
    ["```md\n## Missing\n```\n", [`${RuleKind.MarkdownLink} AGENTS.md`]],
    ["~~~md\n## Example\n~~~\n\n## Missing\n", []],
  ]) {
    const root = fixture(t, {
      "AGENTS.md": "# Root\n\n[x](docs/README.md#missing)\n",
      "docs/README.md": `${baseFiles["docs/README.md"]}\n${body}`,
    });
    assert.deepEqual(rulesOf(root), expected, body);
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
    "servers/LICENSE": "FSL text\n",
    "cmds/ownsand-agent/LICENSE": "other\n",
    "LICENSE-FSL": "SCOPE: servers\n\nFSL text\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `cmds/ownsand-agent/`.\n",
  });
  assert.deepEqual(rulesOf(root), [
    `${RuleKind.FslLicenseCopy} cmds/ownsand-agent/LICENSE`,
  ]);
});

test("Go imports respect license, internal and release-signing boundaries", (t) => {
  assert.deepEqual(
    goImports(
      'package x\n\n// import "c"\nimport "a"\nimport (\n\tb "b/x"\n\t_ "e.com/y" // z\n)\n\nfunc f() { _ = "nope" }\n',
    ),
    ["b/x", "e.com/y", "a"],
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
      "CREATE TABLE t (\n  amount_usd_micros bigint NOT NULL,\n  fee_usd numeric(10, 2),\n  CHECK (amount_usd_micros is not null)\n);\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `protos/delino/demo/`, `servers/api/`.\n",
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.MoneyField} protos/delino/demo/v1/demo.proto:4`,
    `${RuleKind.MoneyField} protos/delino/demo/v1/demo.proto:5`,
    `${RuleKind.MoneyField} servers/api/schema.sql:3`,
  ]);
});

test("OSS projects carry Apache terms, notices and release instructions", (t) => {
  const root = fixture(t, {
    "docs/project-demo.md":
      "Owns `apps/demo/`, `internal/util/`, `oss/demo/` and `servers/demo/`.",
    "LICENSE-APACHE": "Apache terms",
    "oss/demo/LICENSE": "Other terms",
    "oss/demo/NOTICE": "",
    "oss/demo/console/package.json": '{"license":"FSL-1.1-ALv2"}',
    "oss/demo/demo.go":
      '// SPDX-License-Identifier: Apache-2.0\npackage demo\nimport "github.com/delinoio/mono/servers/demo"\n',
    "servers/demo/demo.go":
      '// SPDX-License-Identifier: FSL-1.1-ALv2\npackage demo\nimport "github.com/delinoio/mono/oss/demo"\n',
  });
  assert.deepEqual(rulesOf(root).sort(), [
    `${RuleKind.GoImportBoundary} oss/demo/demo.go`,
    `${RuleKind.OssProject} oss/demo/LICENSE`,
    `${RuleKind.OssProject} oss/demo/NOTICE`,
    `${RuleKind.OssProject} oss/demo/README.md`,
    `${RuleKind.OssProject} oss/demo/console/package.json`,
    `${RuleKind.OssProject} oss/demo/packaging/README.md`,
  ]);
});

test("only the original Gateway Hybrid usage field keeps its v1 spelling", (t) => {
  const path = "oss/gateway/proto/v1/hybrid.proto";
  const root = fixture(t, {
    "LICENSE-APACHE": "Apache terms",
    "oss/gateway/README.md": "# Gateway",
    "oss/gateway/LICENSE": "Apache terms",
    "oss/gateway/NOTICE": "Copyright",
    "oss/gateway/packaging/README.md": "# Release",
    [path]:
      "// SPDX-License-Identifier: Apache-2.0\nmessage HybridUsage {\n  int64 micro_usd = 5;\n  int64 other_usd = 6;\n}\nmessage Other {\n  int64 micro_usd = 5;\n}\n",
    "docs/project-demo.md":
      "# Demo\n\n`apps/demo/`, `internal/util/`, `oss/gateway/proto/`.\n",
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
