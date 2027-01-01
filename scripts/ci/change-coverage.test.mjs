// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  changesetPackages,
  CoverageProblem,
  coverageProblems,
  isSourcePath,
  isTestPath,
} from "./change-coverage.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";

const packages = [
  { dir: "cmds/ownsand", name: "ownsand-cli" },
  { dir: "apps/sandcrew", name: "sandcrew-console" },
];

const kinds = (problems) => problems.map((p) => `${p.kind} ${p.name}`).sort();

test("test and source paths are told apart", () => {
  for (const path of [
    "cmds/ownsand/internal/cli/sandbox_test.go",
    "apps/sandcrew/src/console.test.tsx",
    "apps/sandcrew/e2e/chat.e2e.ts",
    "apps/sandcrew/e2e-api/session.ts",
    "cmds/ownsand/internal/cli/testdata/x.json",
    "crates/native-session/src/login/tests.rs",
    "servers/sandflow-api/worker/src/tests.rs",
    "crates/native-session/src/login/test.rs",
  ]) {
    assert.ok(isTestPath(path), path);
    assert.ok(!isSourcePath(path), path);
  }
  assert.ok(isSourcePath("cmds/ownsand/internal/cli/sandbox.go"));
  assert.ok(isSourcePath("crates/native-session/src/login.rs"));
  assert.ok(!isSourcePath("apps/sandcrew/CHANGELOG.md"));
  assert.ok(!isSourcePath("apps/sandcrew/README.md"));
});

test("changeset front matter lists package names", () => {
  assert.deepEqual(
    changesetPackages(
      "---\n\"ownsand-cli\": patch\n'sandcrew-console': minor\n---\n\nText.\n",
    ),
    ["ownsand-cli", "sandcrew-console"],
  );
  assert.deepEqual(changesetPackages("---\n---\n"), []);
  assert.equal(changesetPackages("no front matter"), null);
});

// Forms of `"sandcrew-console": patch` that the release parser accepts.
const releaseForms = [
  '"sandcrew-console": patch # website copy',
  "sandcrew-console: patch # website copy",
  '{"sandcrew-console": patch}',
  '"sandcrew-console": "patch"',
  "sandcrew-console: 'patch'",
];

test("a commented, flow or quoted changeset is not empty", () => {
  const paths = [
    "cmds/ownsand/internal/cli/sandbox.go",
    "cmds/ownsand/internal/cli/sandbox_test.go",
    "apps/sandcrew/src/pages/session-chat.tsx",
    "apps/sandcrew/src/console.test.tsx",
  ];
  for (const line of releaseForms) {
    const text = `---\n${line}\n---\n\nText.\n`;
    assert.deepEqual(changesetPackages(text), ["sandcrew-console"], line);
    assert.deepEqual(
      kinds(
        coverageProblems({
          paths,
          packages,
          changesets: { ".changeset/x.md": text },
        }),
      ),
      [`${CoverageProblem.MissingChangeset} ownsand-cli`],
      line,
    );
  }
});

test("genuinely empty changesets exempt, unreadable ones do not", () => {
  for (const text of ["---\n---\n", "---\n{}\n---\n", "---\n# none\n---\n"]) {
    assert.deepEqual(changesetPackages(text), [], text);
  }
  assert.equal(changesetPackages('---\n"ownsand-cli": pathc\n---\n'), null);
  assert.deepEqual(
    kinds(
      coverageProblems({
        paths: [
          "cmds/ownsand/internal/cli/sandbox.go",
          "cmds/ownsand/internal/cli/sandbox_test.go",
        ],
        packages,
        changesets: { ".changeset/x.md": '---\n"ownsand-cli": [\n---\n' },
      }),
    ),
    [`${CoverageProblem.MissingChangeset} ownsand-cli`],
  );
});

test("a source change needs a changeset and a test change", () => {
  assert.deepEqual(
    kinds(
      coverageProblems({
        paths: ["cmds/ownsand/internal/cli/sandbox.go"],
        packages,
        changesets: {},
      }),
    ),
    [
      `${CoverageProblem.MissingChangeset} ownsand-cli`,
      `${CoverageProblem.MissingTest} ownsand-cli`,
    ],
  );
});

test("a changeset that names the package and a test change satisfy the check", () => {
  const problems = coverageProblems({
    paths: [
      "cmds/ownsand/internal/cli/sandbox.go",
      "cmds/ownsand/internal/cli/sandbox_test.go",
      ".changeset/fix.md",
    ],
    packages,
    changesets: {
      ".changeset/fix.md": '---\n"ownsand-cli": patch\n---\n\nFix.\n',
    },
  });
  assert.deepEqual(problems, []);
});

test("a changeset for another package does not count, an empty one does", () => {
  const paths = [
    "apps/sandcrew/src/pages/session-chat.tsx",
    "apps/sandcrew/src/console.test.tsx",
  ];
  assert.deepEqual(
    kinds(
      coverageProblems({
        paths,
        packages,
        changesets: { ".changeset/x.md": '---\n"ownsand-cli": patch\n---\n' },
      }),
    ),
    [`${CoverageProblem.MissingChangeset} sandcrew-console`],
  );
  assert.deepEqual(
    coverageProblems({
      paths,
      packages,
      changesets: { ".changeset/x.md": "---\n---\n\nNo release.\n" },
    }),
    [],
  );
});

test("--allow-untested skips only the test rule", () => {
  assert.deepEqual(
    kinds(
      coverageProblems({
        paths: ["apps/sandcrew/src/pages/session-chat.tsx"],
        packages,
        changesets: {},
        allowUntested: true,
      }),
    ),
    [`${CoverageProblem.MissingChangeset} sandcrew-console`],
  );
});

test("documentation, test-only and non-deployed changes need nothing", () => {
  assert.deepEqual(
    coverageProblems({
      paths: [
        "apps/sandcrew/README.md",
        "apps/sandcrew/src/console.test.tsx",
        "internal/util/util.go",
        "docs/x.md",
      ],
      packages,
      changesets: {},
    }),
    [],
  );
});

test("the self-hosted release covers the whole Gateway", () => {
  const gateway = {
    dir: "cmds/delino-gateway",
    name: "delino-gateway",
  };
  for (const path of [
    "cmds/delino-gateway/main.go",
    "oss-servers/gateway/packaging/Dockerfile",
    "apps/gateway/src/main.tsx",
    "protos/delino/gateway/v1/management.pb.go",
  ]) {
    const options = {
      packages: [...packages, gateway],
      paths: [path, "oss-servers/gateway/packaging/release_test.go"],
    };
    assert.deepEqual(kinds(coverageProblems({ ...options, changesets: {} })), [
      `${CoverageProblem.MissingChangeset} delino-gateway`,
    ]);
    assert.deepEqual(
      coverageProblems({
        ...options,
        changesets: {
          ".changeset/release.md": '---\n"delino-gateway": patch\n---\n',
        },
      }),
      [],
    );
  }
});

test("the byoa release covers the Go code of BYOA only", () => {
  const byoa = { dir: "cmds/byoa", name: "byoa" };
  const problems = (path) =>
    kinds(
      coverageProblems({
        packages: [...packages, byoa],
        paths: [path, "go/byoa/agent/find_test.go"],
        changesets: {},
      }),
    );
  for (const path of [
    "cmds/byoa/main.go",
    "cmds/byoa/package.json",
    "go/byoa/agent/find.go",
    "go/byoa/serve/server.go",
  ]) {
    assert.deepEqual(problems(path), [
      `${CoverageProblem.MissingChangeset} byoa`,
    ]);
  }
  for (const path of [
    "packages/byoa-react/src/index.ts",
    "packages/byoa-tauri/package.json",
    "crates/tauri-plugin-byoa/src/lib.rs",
  ]) {
    assert.deepEqual(problems(path), []);
  }
});

// Commits `base`, then `head` on top (a null value deletes the file), and runs
// the command line over the two commits.
function runCoverage(t, base, head, args = []) {
  const root = mkdtempSync(join(tmpdir(), "change-coverage-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const env = isolateGitEnvironment({ ...process.env });
  const git = (...gitArgs) =>
    execFileSync("git", gitArgs, { cwd: root, env, encoding: "utf8" });
  git("init", "-q");
  git("config", "user.name", "test");
  git("config", "user.email", "test@example.invalid");
  for (const files of [base, head]) {
    for (const [path, content] of Object.entries(files)) {
      if (content === null) {
        rmSync(join(root, path));
        continue;
      }
      mkdirSync(dirname(join(root, path)), { recursive: true });
      writeFileSync(join(root, path), content);
    }
    git("add", "-A");
    git("commit", "-qm", "fixture");
  }
  const script = fileURLToPath(
    new URL("./change-coverage.mjs", import.meta.url),
  );
  try {
    execFileSync(
      process.execPath,
      [script, "--base", "HEAD~1", "--head", "HEAD", ...args],
      { cwd: root, env, encoding: "utf8", stdio: "pipe" },
    );
    return [];
  } catch (error) {
    return [...error.stderr.matchAll(/kind=(\S+) package=(\S+)/g)].map(
      ([, kind, name]) => `${kind} ${name}`,
    );
  }
}

test("only a test file that the head has counts as test coverage", (t) => {
  const base = {
    "apps/demo/package.json": '{"name":"@apps/demo","deploy":{}}\n',
    "apps/demo/x.ts": "1\n",
    "apps/demo/x.test.ts": "1\n",
  };
  const source = {
    "apps/demo/x.ts": "2\n",
    ".changeset/x.md": '---\n"@apps/demo": patch\n---\n\nFix.\n',
  };
  const deletion = { ...source, "apps/demo/x.test.ts": null };
  assert.deepEqual(runCoverage(t, base, deletion), [
    `${CoverageProblem.MissingTest} @apps/demo`,
  ]);
  for (const path of ["apps/demo/x.test.ts", "apps/demo/y.test.ts"]) {
    assert.deepEqual(runCoverage(t, base, { ...source, [path]: "2\n" }), []);
  }
  assert.deepEqual(runCoverage(t, base, deletion, ["--allow-untested"]), []);
  // `--allow-untested` keeps the changeset rule.
  assert.deepEqual(
    runCoverage(
      t,
      base,
      { "apps/demo/x.ts": "2\n", "apps/demo/x.test.ts": null },
      ["--allow-untested"],
    ),
    [`${CoverageProblem.MissingChangeset} @apps/demo`],
  );
});

test("only a file that the release reads as a changeset counts", (t) => {
  const root = mkdtempSync(join(tmpdir(), "change-coverage-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const env = isolateGitEnvironment({ ...process.env });
  const git = (...args) =>
    execFileSync(
      "git",
      ["-c", "user.name=t", "-c", "user.email=t@example.com", ...args],
      { cwd: root, env, encoding: "utf8" },
    ).trim();
  const write = (path, content) => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  };
  const commit = () => {
    git("add", "-A");
    git("commit", "-qm", "change");
    return git("rev-parse", "HEAD");
  };
  git("init", "-q");
  write(
    "apps/demo/package.json",
    JSON.stringify({ name: "demo", deploy: { target: "cloudflare-pages" } }),
  );
  const base = commit();
  write("apps/demo/main.ts", "export const value = 1;\n");
  write("apps/demo/main.test.ts", "export const value = 1;\n");
  const source = commit();
  const coverage = (name) => {
    git("checkout", "-q", source);
    write(`.changeset/${name}`, '---\n"demo": patch\n---\n\nChange.\n');
    return spawnSync(
      process.execPath,
      [
        fileURLToPath(new URL("./change-coverage.mjs", import.meta.url)),
        "--base",
        base,
        "--head",
        commit(),
      ],
      { cwd: root, env, encoding: "utf8" },
    );
  };
  for (const name of [
    ".ignored.md",
    "README.md",
    "Readme.md",
    "AGENTS.md",
    "CLAUDE.md",
    "GEMINI.md",
  ]) {
    const result = coverage(name);
    assert.equal(result.status, 1, name);
    assert.match(result.stderr, /kind=missing-changeset package=demo/, name);
  }
  const result = coverage("actual-change.md");
  assert.equal(result.status, 0, result.stderr);
});
