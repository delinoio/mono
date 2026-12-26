// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import {
  changesetPackages,
  CoverageProblem,
  coverageProblems,
  isSourcePath,
  isTestPath,
} from "./change-coverage.mjs";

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
  ]) {
    assert.ok(isTestPath(path), path);
  }
  assert.ok(isSourcePath("cmds/ownsand/internal/cli/sandbox.go"));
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
    dir: "oss/gateway/cmd/delino-gateway",
    name: "delino-gateway",
  };
  for (const path of [
    "oss/gateway/cmd/delino-gateway/main.go",
    "oss/gateway/packaging/Dockerfile",
    "oss/gateway/console/src/main.tsx",
    "oss/gateway/proto/v1/management.pb.go",
  ]) {
    const options = {
      packages: [...packages, gateway],
      paths: [path, "oss/gateway/packaging/release_test.go"],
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
  const byoa = { dir: "oss/byoa/cmd/byoa", name: "byoa" };
  const problems = (path) =>
    kinds(
      coverageProblems({
        packages: [...packages, byoa],
        paths: [path, "oss/byoa/agent/find_test.go"],
        changesets: {},
      }),
    );
  for (const path of [
    "oss/byoa/cmd/byoa/main.go",
    "oss/byoa/cmd/byoa/package.json",
    "oss/byoa/agent/find.go",
    "oss/byoa/serve/server.go",
  ]) {
    assert.deepEqual(problems(path), [
      `${CoverageProblem.MissingChangeset} byoa`,
    ]);
  }
  for (const path of [
    "oss/byoa/react/src/index.ts",
    "oss/byoa/tauri/package.json",
    "oss/byoa/tauri-plugin/src/lib.rs",
  ]) {
    assert.deepEqual(problems(path), []);
  }
});
