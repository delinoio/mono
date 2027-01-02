// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { hash } from "node:crypto";
import fs, {
  cpSync,
  mkdirSync,
  mkdtempSync,
  lstatSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";
import {
  buildManifest,
  displayPath,
  escapeInvalidUtf8,
  LockFile,
  ManifestFile,
  ManifestVersion,
  ProblemKind,
  SkillsDirectory,
  verifyImportedSkills,
} from "./imported-skills.mjs";

const repositoryRoot = join(dirname(fileURLToPath(import.meta.url)), "../..");
const script = join(repositoryRoot, "scripts/ci/imported-skills.mjs");
const demoNoticePath = `${SkillsDirectory}/demo/NOTICE`;
const licenseCitation = "License: upstream declares MIT in SKILL.md.";

const commit = "a".repeat(40);

function lockEntry(overrides = {}) {
  return {
    source: "example/skills",
    commit,
    sourceType: "github",
    skillPath: "skills/demo/SKILL.md",
    computedHash: "b".repeat(64),
    installMode: "copy",
    ...overrides,
  };
}

function notice(entry) {
  return [
    "This directory contains an agent skill imported from an upstream project.",
    "",
    `Source repository: https://github.com/${entry.source}`,
    `Skill path: ${entry.skillPath}`,
    `Commit: ${entry.commit}`,
    licenseCitation,
    "",
  ].join("\n");
}

// A scratch repository tree with one skill that has a NOTICE, one skill that
// has a LICENSE, and a manifest generated from them.
function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "imported-skills-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const withNotice = lockEntry();
  const withLicense = lockEntry({
    skillPath: "skills/licensed/SKILL.md",
    computedHash: "c".repeat(64),
  });
  const write = (path, content) => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  };
  write(
    LockFile,
    `${JSON.stringify({ version: 2, skills: { demo: withNotice, licensed: withLicense } }, null, 2)}\n`,
  );
  write(`${SkillsDirectory}/demo/SKILL.md`, "---\nlicense: MIT\n---\n# Demo\n");
  write(`${SkillsDirectory}/demo/rules/one.md`, "one\n");
  write(`${SkillsDirectory}/demo/NOTICE`, notice(withNotice));
  write(`${SkillsDirectory}/licensed/SKILL.md`, "# Licensed\n");
  write(`${SkillsDirectory}/licensed/LICENSE`, "MIT License\n");
  write(ManifestFile, `${JSON.stringify(buildManifest(root), null, 2)}\n`);
  return {
    root,
    write,
    remove: (path) => rmSync(join(root, path), { force: true }),
    read: (path) => readFileSync(join(root, path), "utf8"),
  };
}

function kinds(root) {
  return verifyImportedSkills(root).map((problem) => problem.kind);
}

function assertNoticeProblem(f, kind, message) {
  f.remove(`${SkillsDirectory}/licensed/SKILL.md`);
  const result = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(result.status, 1, result.stderr);
  const noticeProblems = result.stderr
    .split("\n")
    .filter((line) => line.includes(`${demoNoticePath} `));
  assert.equal(noticeProblems.length, 1, result.stderr);
  assert.ok(
    noticeProblems[0].startsWith(
      `imported_skills_problem kind=${kind} ${demoNoticePath} ${message}`,
    ),
    result.stderr,
  );
  assert.match(
    result.stderr,
    /^imported_skills_problem kind=skill-file-missing \.agents\/skills\/licensed\/SKILL\.md /mu,
  );
  assert.match(result.stderr, /^imported_skills_failed problems=\d+$/mu);
}

test("a consistent fixture has no problem", (t) => {
  const f = fixture(t);
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

for (const [label, citation] of [
  ["missing", ""],
  ["blank", "License: \t"],
]) {
  test(`a ${label} license citation invalidates a NOTICE after manifest refresh`, (t) => {
    const f = fixture(t);
    f.write(
      demoNoticePath,
      f.read(demoNoticePath).replace(licenseCitation, citation),
    );
    f.write(ManifestFile, JSON.stringify(buildManifest(f.root)));

    const problems = verifyImportedSkills(f.root);
    assert.deepEqual(
      problems.map(({ kind, skill, path }) => [kind, skill, path]),
      [
        [ProblemKind.NoticeInvalid, "demo", "NOTICE"],
        [ProblemKind.LicenseMissing, "demo", "LICENSE"],
      ],
    );
    assert.match(
      problems[0].message,
      /upstream license declaration.*"License:"/u,
    );
  });
}

test("a regular LICENSE allows a NOTICE without a license citation", (t) => {
  const f = fixture(t);
  f.write(demoNoticePath, f.read(demoNoticePath).replace(licenseCitation, ""));
  f.write(
    `${SkillsDirectory}/demo/LICENSE`,
    f.read(`${SkillsDirectory}/licensed/LICENSE`),
  );
  f.write(ManifestFile, JSON.stringify(buildManifest(f.root)));

  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("the checked-in skills match their lock entries and manifest", () => {
  assert.deepEqual(verifyImportedSkills(repositoryRoot), []);
});

function assertCanonicalManifest(root) {
  const manifest = buildManifest(root);
  assert.equal(
    readFileSync(join(root, ManifestFile), "utf8").replaceAll("\r\n", "\n"),
    `${JSON.stringify(manifest, null, 2)}\n`,
  );
}

test("the manifest of the checked-in skills is the one that --write-manifest builds", () => {
  assertCanonicalManifest(repositoryRoot);
});

test("the manifest comparison accepts LF and CRLF", (t) => {
  const f = fixture(t);
  assertCanonicalManifest(f.root);

  f.write(ManifestFile, f.read(ManifestFile).replaceAll("\n", "\r\n"));
  assertCanonicalManifest(f.root);
});

test("the manifest comparison rejects a changed hash or reordered entries", (t) => {
  const f = fixture(t);
  const text = f.read(ManifestFile);
  const manifest = JSON.parse(text);
  manifest.skills.demo.files["SKILL.md"] = "0".repeat(64);
  f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
  assert.throws(() => assertCanonicalManifest(f.root), {
    code: "ERR_ASSERTION",
  });

  const { demo, licensed } = JSON.parse(text).skills;
  manifest.skills = { licensed, demo };
  f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
  assert.throws(() => assertCanonicalManifest(f.root), {
    code: "ERR_ASSERTION",
  });
});

test("a missing NOTICE is reported", (t) => {
  const f = fixture(t);
  f.remove(`${SkillsDirectory}/demo/NOTICE`);
  const found = kinds(f.root);
  assert.ok(found.includes(ProblemKind.LicenseMissing));
  assert.ok(found.includes(ProblemKind.FileMissing));
});

test("the command line reports a NOTICE directory and checks later skills", (t) => {
  const f = fixture(t);
  f.remove(demoNoticePath);
  mkdirSync(join(f.root, demoNoticePath));
  assertNoticeProblem(f, "notice-invalid", "must be a regular file");
});

test("a missing LICENSE is reported", (t) => {
  const f = fixture(t);
  f.remove(`${SkillsDirectory}/licensed/LICENSE`);
  const found = kinds(f.root);
  assert.ok(found.includes(ProblemKind.LicenseMissing));
});

test("a NOTICE that differs from the lock entry is reported", (t) => {
  const f = fixture(t);
  f.write(
    `${SkillsDirectory}/demo/NOTICE`,
    notice(lockEntry({ commit: "d".repeat(40) })),
  );
  const problems = verifyImportedSkills(f.root);
  assert.ok(
    problems.some(
      (problem) =>
        problem.kind === ProblemKind.NoticeMismatch &&
        problem.message.includes(`Commit: ${commit}`),
    ),
  );
});

for (const [label, separator, shown] of [
  ["U+2028", "\u2028", "\\u2028"],
  ["U+2029", "\u2029", "\\u2029"],
]) {
  test(`a NOTICE mismatch for a skill path with ${label} gets one diagnostic line`, (t) => {
    const f = fixture(t);
    const forged = "imported_skills_problem kind=forged";
    const entry = lockEntry({
      skillPath: `skills/demo/SKILL.md${separator}${forged}`,
    });
    const lock = JSON.parse(f.read(LockFile));
    lock.skills.demo = entry;
    f.write(LockFile, `${JSON.stringify(lock, null, 2)}\n`);
    f.write(demoNoticePath, notice(entry));
    f.write(
      ManifestFile,
      `${JSON.stringify(buildManifest(f.root), null, 2)}\n`,
    );
    // A NOTICE that repeats the raw lock value matches.
    assert.deepEqual(verifyImportedSkills(f.root), []);

    f.write(
      demoNoticePath,
      notice(entry).replace(`Skill path: ${entry.skillPath}\n`, ""),
    );
    f.write(
      ManifestFile,
      `${JSON.stringify(buildManifest(f.root), null, 2)}\n`,
    );
    const result = runCli(f.root);
    assert.equal(result.status, 1, result.stderr);
    assert.deepEqual(result.stderr.split(/\n|\u2028|\u2029/u), [
      `imported_skills_problem kind=notice-mismatch ${demoNoticePath} does not contain the line "Skill path: skills/demo/SKILL.md${shown}${forged}" that ${LockFile} requires`,
      `imported_skills_problem kind=license-missing ${SkillsDirectory}/demo/LICENSE must be a regular file when there is no valid NOTICE; restore it from Git`,
      "imported_skills_failed problems=2",
      "",
    ]);
  });
}

test("a NOTICE with CRLF line endings still matches", (t) => {
  const f = fixture(t);
  const crlf = notice(lockEntry()).replaceAll("\n", "\r\n");
  f.write(`${SkillsDirectory}/demo/NOTICE`, crlf);
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("an edited skill file is reported with its path", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/rules/one.md`, "changed\n");
  const problems = verifyImportedSkills(f.root);
  assert.equal(problems.length, 1);
  assert.equal(problems[0].kind, ProblemKind.FileChanged);
  assert.equal(problems[0].path, "rules/one.md");
});

test("a line-ending-only difference is not a change", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/rules/one.md`, "one\r\n");
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("an added and a removed skill file are reported", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/rules/extra.md`, "extra\n");
  f.remove(`${SkillsDirectory}/demo/rules/one.md`);
  const found = kinds(f.root);
  assert.ok(found.includes(ProblemKind.FileUnexpected));
  assert.ok(found.includes(ProblemKind.FileMissing));
});

test("a file named like an inherited property needs an explicit manifest entry", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/constructor`, "extra\n");
  const [problem, ...otherProblems] = verifyImportedSkills(f.root);
  assert.equal(problem?.kind, ProblemKind.FileUnexpected);
  assert.equal(problem.path, "constructor");
  assert.deepEqual(otherProblems, []);

  f.write(ManifestFile, JSON.stringify(buildManifest(f.root)));
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("a file named __proto__ round-trips through the manifest", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/__proto__`, "extra\r\n");
  const [problem, ...otherProblems] = verifyImportedSkills(f.root);
  assert.equal(problem?.kind, ProblemKind.FileUnexpected);
  assert.equal(problem.path, "__proto__");
  assert.deepEqual(otherProblems, []);

  f.write(ManifestFile, JSON.stringify(buildManifest(f.root)));
  const { files } = JSON.parse(f.read(ManifestFile)).skills.demo;
  assert.ok(Object.hasOwn(files, "__proto__"));
  assert.equal(files.__proto__, hash("sha256", "extra\n"));
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("a missing skill directory is reported", (t) => {
  const f = fixture(t);
  rmSync(join(f.root, SkillsDirectory, "licensed"), { recursive: true });
  assert.deepEqual(kinds(f.root), [ProblemKind.SkillDirectoryMissing]);
});

test("a regular file at the skill root is reported as a missing directory", (t) => {
  const f = fixture(t);
  const path = `${SkillsDirectory}/licensed`;
  rmSync(join(f.root, path), { recursive: true });
  f.write(path, "regular file\n");
  assert.deepEqual(kinds(f.root), [ProblemKind.SkillDirectoryMissing]);
  assert.throws(() => buildManifest(f.root), /licensed does not exist/u);
});

test("a missing SKILL.md is reported", (t) => {
  const f = fixture(t);
  f.remove(`${SkillsDirectory}/licensed/SKILL.md`);
  const found = kinds(f.root);
  assert.ok(found.includes(ProblemKind.SkillFileMissing));
});

for (const [path, kind] of [
  ["SKILL.md", ProblemKind.SkillFileMissing],
  ["LICENSE", ProblemKind.LicenseMissing],
]) {
  test(`a directory at ${path} does not satisfy the required file check`, (t) => {
    const f = fixture(t);
    const requiredPath = `${SkillsDirectory}/licensed/${path}`;
    f.remove(requiredPath);
    f.write(`${requiredPath}/nested.txt`, "tracked file in a directory\n");
    f.write(ManifestFile, JSON.stringify(buildManifest(f.root)));

    const [problem, ...otherProblems] = verifyImportedSkills(f.root);
    assert.equal(problem?.kind, kind);
    assert.equal(problem.skill, "licensed");
    assert.equal(problem.path, path);
    assert.deepEqual(otherProblems, []);

    const result = spawnSync(process.execPath, [script, "--root", f.root], {
      encoding: "utf8",
    });
    assert.equal(result.status, 1, result.stderr);
    assert.ok(
      result.stderr.startsWith(
        `imported_skills_problem kind=${kind} ${requiredPath} `,
      ),
      result.stderr,
    );
    assert.match(result.stderr, /^imported_skills_failed problems=1$/mu);
  });
}

test("a LICENSE directory leaves the NOTICE requirement in effect", (t) => {
  const f = fixture(t);
  mkdirSync(join(f.root, SkillsDirectory, "demo/LICENSE"));
  assert.deepEqual(verifyImportedSkills(f.root), []);

  f.write(demoNoticePath, notice(lockEntry({ commit: "d".repeat(40) })));
  f.write(ManifestFile, JSON.stringify(buildManifest(f.root)));
  const problems = verifyImportedSkills(f.root);
  assert.deepEqual(problems.map(({ kind, path }) => [kind, path]).sort(), [
    [ProblemKind.LicenseMissing, "LICENSE"],
    [ProblemKind.NoticeMismatch, "NOTICE"],
  ]);
});

test("a hand-edited lock entry is reported", (t) => {
  const f = fixture(t);
  const lock = JSON.parse(f.read(LockFile));
  lock.skills.demo.computedHash = "e".repeat(64);
  f.write(LockFile, `${JSON.stringify(lock, null, 2)}\n`);
  const problems = verifyImportedSkills(f.root);
  assert.equal(problems.length, 1);
  assert.equal(problems[0].kind, ProblemKind.LockEntryChanged);
  assert.match(problems[0].message, /computedHash/u);
});

test("a malformed lock entry is reported", (t) => {
  const f = fixture(t);
  const lock = JSON.parse(f.read(LockFile));
  lock.skills.demo.commit = "main";
  f.write(LockFile, `${JSON.stringify(lock, null, 2)}\n`);
  assert.ok(kinds(f.root).includes(ProblemKind.LockEntryInvalid));
});

// Lock keys that do not name a single skill directory directly under
// `.agents/skills/`. A skill directory with valid content exists for the key
// that escapes the directory, so accepting the key would pass the check.
const invalidLockKeys = [
  ["a parent traversal", "../../outside/sk"],
  ["a sibling directory", "../sibling"],
  ["a nested path", "group/sk"],
  ["an absolute path", "/tmp/outside"],
  ["a Windows separator", "group\\sk"],
  ["a trailing separator", "sk/"],
  ["the current directory", "."],
  ["the parent directory", ".."],
  ["an empty key", ""],
  ["a NUL byte", "sk\u0000"],
  ["a control character", "sk\nlock"],
  ["a C1 control character", "sk\u0085lock"],
];

function lockWithKey(f, key) {
  const lock = JSON.parse(f.read(LockFile));
  f.write(
    LockFile,
    JSON.stringify({
      ...lock,
      skills: Object.fromEntries([
        ...Object.entries(lock.skills),
        [key, lockEntry({ skillPath: "skills/licensed/SKILL.md" })],
      ]),
    }),
  );
}

for (const [label, key] of invalidLockKeys) {
  test(`a lock key with ${label} is rejected before any file inspection`, (t) => {
    const f = fixture(t);
    // A valid skill that the key would reach if it were joined unchecked.
    for (const base of [`${SkillsDirectory}/${key}`, `outside/sk`]) {
      if (key !== "" && !key.includes("\u0000")) {
        f.write(`${base}/SKILL.md`, "# Outside\n");
        f.write(`${base}/LICENSE`, "MIT License\n");
      }
    }
    lockWithKey(f, key);

    const inspected = [];
    const track = (name) => {
      const original = fs[name];
      return t.mock.method(fs, name, (path, ...rest) => {
        inspected.push([name, String(path)]);
        return original(path, ...rest);
      });
    };
    const mocks = ["lstatSync", "readdirSync", "readFileSync"].map(track);
    syncBuiltinESMExports();
    let problems;
    let buildError;
    try {
      problems = verifyImportedSkills(f.root);
      try {
        buildManifest(f.root);
      } catch (error) {
        buildError = error;
      }
    } finally {
      for (const mock of mocks) {
        mock.mock.restore();
      }
      syncBuiltinESMExports();
    }

    const keyProblems = problems.filter((problem) => problem.skill === key);
    assert.equal(keyProblems.length, 1, JSON.stringify(problems));
    assert.equal(keyProblems[0].kind, ProblemKind.LockEntryInvalid);
    assert.match(keyProblems[0].message, /key .* is invalid/u);
    assert.equal(keyProblems[0].message.includes("\n"), false);
    assert.ok(buildError instanceof Error);
    assert.match(buildError.message, /key .* is invalid/u);
    // Neither function touched the file system for the invalid key: the only
    // accesses are the lock, the manifest and the two valid skills.
    const allowed = new RegExp(
      `^${f.root.replace(/[.*+?^${}()|[\]\\]/gu, "\\$&")}/(${LockFile.replace(".", "\\.")}|${ManifestFile.replace(/[./]/gu, "\\$&")}|${SkillsDirectory.replace(/[./]/gu, "\\$&")}/(demo|licensed)(/.*)?)$`,
      "u",
    );
    assert.ok(inspected.length > 0);
    assert.deepEqual(
      inspected.filter(([, path]) => !allowed.test(path)),
      [],
    );
  });
}

test("a lock key with an invalid name leaves the valid skills verified", (t) => {
  const f = fixture(t);
  lockWithKey(f, "../../outside/sk");
  const problems = verifyImportedSkills(f.root);
  assert.deepEqual(
    problems.map((problem) => [problem.kind, problem.skill]),
    [[ProblemKind.LockEntryInvalid, "../../outside/sk"]],
  );
});

test("the command line reports an invalid lock key and --write-manifest exits with status 2", (t) => {
  const f = fixture(t);
  lockWithKey(f, "../../outside/sk");
  const before = f.read(ManifestFile);
  const verify = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(verify.status, 1, verify.stderr);
  assert.match(
    verify.stderr,
    /^imported_skills_problem kind=lock-entry-invalid skills-lock\.json key "\.\.\/\.\.\/outside\/sk" is invalid/mu,
  );
  const write = spawnSync(
    process.execPath,
    [script, "--root", f.root, "--write-manifest"],
    { encoding: "utf8" },
  );
  assert.equal(write.status, 2, write.stderr);
  assert.match(write.stderr, /^imported_skills_error .*key .* is invalid/u);
  assert.equal(f.read(ManifestFile), before);
});

test("the command line reports a C1 control character in a lock key", (t) => {
  const f = fixture(t);
  const key = "sk\u0085lock";
  for (const file of ["SKILL.md", "LICENSE"]) {
    f.write(
      `${SkillsDirectory}/${key}/${file}`,
      f.read(`${SkillsDirectory}/licensed/${file}`),
    );
  }
  const lock = JSON.parse(f.read(LockFile));
  f.write(
    LockFile,
    JSON.stringify({
      ...lock,
      skills: Object.fromEntries([
        ...Object.entries(lock.skills),
        [
          key,
          lockEntry({
            skillPath: "skills/licensed/SKILL.md",
            computedHash: "c".repeat(64),
          }),
        ],
      ]),
    }),
  );
  const manifest = JSON.parse(f.read(ManifestFile));
  manifest.skills[key] = manifest.skills.licensed;
  const manifestText = `${JSON.stringify(manifest, null, 2)}\n`;
  f.write(ManifestFile, manifestText);

  const verify = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(verify.status, 1, verify.stderr);
  assert.match(
    verify.stderr,
    /^imported_skills_problem kind=lock-entry-invalid skills-lock\.json key "sk\\x85lock" is invalid/mu,
  );
  assert.equal(verify.stderr.includes("\u0085"), false);

  const write = spawnSync(
    process.execPath,
    [script, "--root", f.root, "--write-manifest"],
    { encoding: "utf8" },
  );
  assert.equal(write.status, 2, write.stderr);
  assert.match(
    write.stderr,
    /^imported_skills_error .*key "sk\\x85lock" is invalid/u,
  );
  assert.equal(f.read(ManifestFile), manifestText);
});

test("a skill that the manifest lacks, and one that the lock lacks, are reported", (t) => {
  const f = fixture(t);
  const manifest = JSON.parse(f.read(ManifestFile));
  manifest.skills.ghost = manifest.skills.demo;
  delete manifest.skills.licensed;
  f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
  const found = kinds(f.root);
  assert.ok(found.includes(ProblemKind.ManifestUnknownSkill));
  assert.ok(found.includes(ProblemKind.ManifestMissingSkill));
});

test("a skill named __proto__ keeps its own manifest entry", (t) => {
  const f = fixture(t);
  const lock = JSON.parse(f.read(LockFile));
  // Assigning `__proto__` changes the prototype; serialize an own key instead.
  const lockText = JSON.stringify({
    ...lock,
    skills: Object.fromEntries([
      ...Object.entries(lock.skills),
      ["__proto__", lockEntry({ skillPath: "skills/licensed/SKILL.md" })],
    ]),
  });
  f.write(LockFile, lockText);
  f.write(`${SkillsDirectory}/__proto__/SKILL.md`, "# Proto\n");
  f.write(`${SkillsDirectory}/__proto__/LICENSE`, "MIT License\n");

  const manifest = buildManifest(f.root);
  assert.deepEqual(Object.keys(manifest.skills), [
    "__proto__",
    "demo",
    "licensed",
  ]);
  f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
  const { skills } = JSON.parse(f.read(ManifestFile));
  assert.ok(Object.hasOwn(skills, "__proto__"));
  assert.deepEqual(
    skills.__proto__.lock,
    lockEntry({ skillPath: "skills/licensed/SKILL.md" }),
  );
  assert.equal(skills.__proto__.files["SKILL.md"], hash("sha256", "# Proto\n"));
  assert.equal(skills.__proto__.files.LICENSE, hash("sha256", "MIT License\n"));
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("a skill named like an inherited property needs an explicit lock entry", (t) => {
  const f = fixture(t);
  const manifest = JSON.parse(f.read(ManifestFile));
  manifest.skills.constructor = manifest.skills.licensed;
  f.write(ManifestFile, JSON.stringify(manifest));

  const [problem, ...otherProblems] = verifyImportedSkills(f.root);
  assert.equal(problem?.kind, ProblemKind.ManifestUnknownSkill);
  assert.equal(problem.skill, "constructor");
  assert.deepEqual(otherProblems, []);

  const lock = JSON.parse(f.read(LockFile));
  lock.skills.constructor = lock.skills.licensed;
  f.write(LockFile, JSON.stringify(lock));
  cpSync(
    join(f.root, SkillsDirectory, "licensed"),
    join(f.root, SkillsDirectory, "constructor"),
    { recursive: true },
  );
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

test("a missing lock file and a missing manifest are reported", (t) => {
  const f = fixture(t);
  f.remove(ManifestFile);
  assert.deepEqual(kinds(f.root), [ProblemKind.ManifestMissing]);
  f.remove(LockFile);
  assert.deepEqual(kinds(f.root), [ProblemKind.LockMissing]);
});

for (const [label, mutate] of [
  ["no version", (manifest) => delete manifest.version],
  ["version 2", (manifest) => (manifest.version = 2)],
  [
    "a string version",
    (manifest) => (manifest.version = String(ManifestVersion)),
  ],
  ["a null version", (manifest) => (manifest.version = null)],
]) {
  test(`a manifest with ${label} is reported as invalid`, (t) => {
    const f = fixture(t);
    const manifest = JSON.parse(f.read(ManifestFile));
    assert.equal(manifest.version, ManifestVersion);
    mutate(manifest);
    f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);

    const [problem, ...otherProblems] = verifyImportedSkills(f.root);
    assert.equal(problem.kind, ProblemKind.ManifestInvalid);
    assert.match(problem.message, /version must be 1/u);
    assert.deepEqual(otherProblems, []);
  });
}

test("the CLI reports the same missing lock through a symlinked script path", (t) => {
  const root = mkdtempSync(join(tmpdir(), "imported-skills-cli-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const link = join(root, "ci");
  symlinkSync(
    dirname(script),
    link,
    process.platform === "win32" ? "junction" : "dir",
  );
  const options = { encoding: "utf8" };
  const direct = spawnSync(process.execPath, [script, "--root", root], options);
  const linked = spawnSync(
    process.execPath,
    [join(link, "imported-skills.mjs"), "--root", root],
    options,
  );

  assert.equal(direct.status, 1, direct.stderr);
  assert.equal(direct.stdout, "");
  assert.match(direct.stderr, /^imported_skills_problem kind=lock-missing /u);
  assert.equal(linked.status, direct.status, linked.stderr);
  assert.equal(linked.stdout, direct.stdout);
  assert.equal(linked.stderr, direct.stderr);
});

test("importing the verifier does not run the CLI", () => {
  const result = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "--eval",
      "await import(process.argv[1]);",
      pathToFileURL(script).href,
    ],
    { encoding: "utf8" },
  );

  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, "");
  assert.equal(result.stderr, "");
});

test("the check never writes the lock file or the manifest", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/rules/one.md`, "changed\n");
  const lock = f.read(LockFile);
  const manifest = f.read(ManifestFile);
  const result = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(result.status, 1);
  assert.equal(f.read(LockFile), lock);
  assert.equal(f.read(ManifestFile), manifest);
});

test("the command line reports problems and exits with status 1", (t) => {
  const f = fixture(t);
  f.remove(`${SkillsDirectory}/demo/NOTICE`);
  const result = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /imported_skills_problem kind=license-missing/u);
  assert.match(result.stderr, /imported_skills_failed problems=2/u);
});

test("the command line passes on a consistent tree and on the repository", (t) => {
  const f = fixture(t);
  for (const root of [f.root, repositoryRoot]) {
    const result = spawnSync(process.execPath, [script, "--root", root], {
      encoding: "utf8",
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout, "imported_skills_ok\n");
  }
});

test("--write-manifest records a deliberate correction and the check then passes", (t) => {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/rules/one.md`, "corrected\n");
  assert.deepEqual(kinds(f.root), [ProblemKind.FileChanged]);
  const lock = f.read(LockFile);
  const result = spawnSync(
    process.execPath,
    [script, "--root", f.root, "--write-manifest"],
    { encoding: "utf8" },
  );
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(verifyImportedSkills(f.root), []);
  assert.equal(f.read(LockFile), lock);
});

test("the command line accepts an inline root and writes the manifest", (t) => {
  const f = fixture(t);
  f.remove(ManifestFile);
  const write = spawnSync(
    process.execPath,
    [script, "--write-manifest", `--root=${f.root}`],
    { encoding: "utf8" },
  );
  assert.equal(write.status, 0, write.stderr);
  assert.match(write.stdout, /^imported_skills_manifest_written /u);

  const verify = spawnSync(process.execPath, [script, `--root=${f.root}`], {
    encoding: "utf8",
  });
  assert.equal(verify.status, 0, verify.stderr);
  assert.equal(verify.stdout, "imported_skills_ok\n");
});

test("invalid command-line arguments exit with one usage error", async (t) => {
  for (const args of [
    ["--bogus"],
    ["--"],
    ["extra"],
    ["--root"],
    ["--root", "--write-manifest"],
    ["--write-manifest=1"],
  ]) {
    await t.test(JSON.stringify(args), () => {
      const result = spawnSync(process.execPath, [script, ...args], {
        encoding: "utf8",
      });
      assert.equal(result.status, 2, result.stderr);
      assert.equal(result.stdout, "");
      assert.match(result.stderr, /^imported_skills_error [^\r\n]+\n$/u);
    });
  }
});

test("the repository copy test reads the checked-in tree unchanged", (t) => {
  // A copy of the real skill directories and lock file passes, so the result
  // does not depend on the repository path.
  const root = mkdtempSync(join(tmpdir(), "imported-skills-copy-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  cpSync(join(repositoryRoot, SkillsDirectory), join(root, SkillsDirectory), {
    recursive: true,
  });
  cpSync(join(repositoryRoot, LockFile), join(root, LockFile));
  mkdirSync(join(root, "scripts/ci"), { recursive: true });
  cpSync(join(repositoryRoot, ManifestFile), join(root, ManifestFile));
  assert.deepEqual(verifyImportedSkills(root), []);
});

// Creating a symbolic link needs a privilege or developer mode on Windows, so
// the link fixtures run on other platforms only.
const symlinkTest = process.platform === "win32" ? test.skip : test;

function runWriteManifest(root) {
  return spawnSync(
    process.execPath,
    [script, "--root", root, "--write-manifest"],
    {
      encoding: "utf8",
    },
  );
}

symlinkTest(
  "--write-manifest rejects a symlinked manifest and keeps the link target",
  (t) => {
    const f = fixture(t);
    const sentinel = `${JSON.stringify({ keep: 1 })}\n`;
    f.write("target.json", sentinel);
    f.remove(ManifestFile);
    symlinkSync("../../target.json", join(f.root, ManifestFile));
    const lock = f.read(LockFile);
    const result = runWriteManifest(f.root);
    assert.equal(result.status, 2, result.stderr);
    assert.match(
      result.stderr,
      /^imported_skills_error scripts\/ci\/imported-skills\.manifest\.json is a symbolic link/mu,
    );
    assert.equal(result.stdout, "");
    assert.equal(f.read("target.json"), sentinel);
    assert.ok(lstatSync(join(f.root, ManifestFile)).isSymbolicLink());
    assert.equal(f.read(LockFile), lock);
  },
);

symlinkTest(
  "--write-manifest rejects a dangling symlinked manifest without creating the target",
  (t) => {
    const f = fixture(t);
    f.remove(ManifestFile);
    symlinkSync("../../created.json", join(f.root, ManifestFile));
    const result = runWriteManifest(f.root);
    assert.equal(result.status, 2, result.stderr);
    assert.match(
      result.stderr,
      /^imported_skills_error .* is a symbolic link/mu,
    );
    assert.throws(() => lstatSync(join(f.root, "created.json")), /ENOENT/u);
  },
);

symlinkTest(
  "--write-manifest rejects a symlinked parent directory and writes nothing",
  (t) => {
    const f = fixture(t);
    const outside = mkdtempSync(join(tmpdir(), "imported-skills-outside-"));
    t.after(() => rmSync(outside, { recursive: true, force: true }));
    const manifest = f.read(ManifestFile);
    writeFileSync(join(outside, "imported-skills.manifest.json"), "outside\n");
    rmSync(join(f.root, "scripts/ci"), { recursive: true, force: true });
    symlinkSync(outside, join(f.root, "scripts/ci"));
    const result = runWriteManifest(f.root);
    assert.equal(result.status, 2, result.stderr);
    assert.match(
      result.stderr,
      /^imported_skills_error scripts\/ci is a symbolic link/mu,
    );
    assert.equal(
      readFileSync(join(outside, "imported-skills.manifest.json"), "utf8"),
      "outside\n",
    );
    assert.notEqual(manifest, "outside\n");
  },
);

test("--write-manifest rejects a directory at the manifest path", (t) => {
  const f = fixture(t);
  f.remove(ManifestFile);
  mkdirSync(join(f.root, ManifestFile));
  f.write(`${ManifestFile}/keep.txt`, "keep\n");
  const result = runWriteManifest(f.root);
  assert.equal(result.status, 2, result.stderr);
  assert.match(
    result.stderr,
    /^imported_skills_error scripts\/ci\/imported-skills\.manifest\.json is not a regular file/mu,
  );
  assert.equal(result.stdout, "");
  assert.equal(f.read(`${ManifestFile}/keep.txt`), "keep\n");
  assert.ok(lstatSync(join(f.root, ManifestFile)).isDirectory());
});

test("--write-manifest reports a missing manifest directory instead of throwing", (t) => {
  const f = fixture(t);
  rmSync(join(f.root, "scripts"), { recursive: true, force: true });
  const result = runWriteManifest(f.root);
  assert.equal(result.status, 2, result.stderr);
  assert.match(result.stderr, /^imported_skills_error cannot write /mu);
  assert.doesNotMatch(result.stderr, /\n\s+at /u);
});

test("--write-manifest creates an absent manifest and leaves the lock file alone", (t) => {
  const f = fixture(t);
  const lock = f.read(LockFile);
  const manifest = f.read(ManifestFile);
  f.remove(ManifestFile);
  const result = runWriteManifest(f.root);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /^imported_skills_manifest_written /u);
  assert.equal(f.read(ManifestFile), manifest);
  assert.equal(f.read(LockFile), lock);
  assert.deepEqual(verifyImportedSkills(f.root), []);
});

// A file size limit makes the kernel accept only a part of a write and then
// refuse the rest, so a caller that ignores the written byte count leaves a
// truncated file. `ulimit -f` counts 512-byte blocks.
symlinkTest(
  "--write-manifest exits with status 2 and no success line when the write stops short",
  (t) => {
    const f = fixture(t);
    const original = f.read(ManifestFile);
    // Larger than the limit below, with multibyte text at the cut.
    f.write(`${SkillsDirectory}/${"가".repeat(60)}/SKILL.md`, "# Long\n");
    const lock = JSON.parse(f.read(LockFile));
    lock.skills["가".repeat(60)] = lockEntry({
      skillPath: `skills/${"가".repeat(60)}/SKILL.md`,
      computedHash: "d".repeat(64),
    });
    f.write(LockFile, `${JSON.stringify(lock, null, 2)}\n`);
    f.write(`${SkillsDirectory}/${"가".repeat(60)}/LICENSE`, "MIT License\n");
    const expected = `${JSON.stringify(buildManifest(f.root), null, 2)}\n`;
    assert.ok(Buffer.byteLength(expected) > 512);

    // macOS /bin/sh can use 1024-byte blocks. Use dash for this fixture
    // until the system shell consistently applies a 512-byte limit.
    const result = spawnSync(
      process.platform === "darwin" ? "/bin/dash" : "/bin/sh",
      [
        "-c",
        'ulimit -f 1 && exec "$0" "$@"',
        process.execPath,
        script,
        "--root",
        f.root,
        "--write-manifest",
      ],
      { encoding: "utf8" },
    );
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, /^imported_skills_error cannot write /mu);
    assert.doesNotMatch(result.stdout, /imported_skills_manifest_written/u);
    assert.notEqual(f.read(ManifestFile), original);
    assert.ok(Buffer.byteLength(f.read(ManifestFile)) <= 512);
  },
);

symlinkTest(
  "--write-manifest writes every byte of a manifest with multibyte text",
  (t) => {
    const f = fixture(t);
    f.write(`${SkillsDirectory}/한글/SKILL.md`, "# 설명\n");
    f.write(`${SkillsDirectory}/한글/LICENSE`, "MIT License\n");
    const lock = JSON.parse(f.read(LockFile));
    lock.skills["한글"] = lockEntry({
      skillPath: "skills/한글/SKILL.md",
      computedHash: "d".repeat(64),
    });
    f.write(LockFile, `${JSON.stringify(lock, null, 2)}\n`);
    const expected = `${JSON.stringify(buildManifest(f.root), null, 2)}\n`;
    f.remove(ManifestFile);
    const result = runWriteManifest(f.root);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      readFileSync(join(f.root, ManifestFile)),
      Buffer.from(expected, "utf8"),
    );
    assert.match(result.stdout, /^imported_skills_manifest_written /u);
  },
);

for (const [targetKind, target] of [
  ["directory", "rules"],
  ["dangling", "missing-target"],
  ["file", "SKILL.md"],
]) {
  symlinkTest(
    `the command line reports a ${targetKind} link at NOTICE once and checks later skills`,
    (t) => {
      const f = fixture(t);
      f.remove(demoNoticePath);
      symlinkSync(target, join(f.root, demoNoticePath));
      assertNoticeProblem(f, "symlink-unsupported", "is a symbolic link");
    },
  );
}

// A skill whose NOTICE is a directory that holds a regular file, next to a
// LICENSE, so the NOTICE problem is the only license-related one.
function noticeDirectoryFixture(t) {
  const f = fixture(t);
  f.write(`${SkillsDirectory}/demo/LICENSE`, "MIT License\n");
  f.write(ManifestFile, `${JSON.stringify(buildManifest(f.root), null, 2)}\n`);
  f.remove(demoNoticePath);
  f.write(`${demoNoticePath}/readme.txt`, "readme\n");
  return f;
}

test("regular files in a NOTICE directory add no manifest problems", (t) => {
  const f = noticeDirectoryFixture(t);
  f.write(`${demoNoticePath}/nested/more.txt`, "more\n");

  assert.deepEqual(kinds(f.root), [ProblemKind.NoticeInvalid]);
});

symlinkTest("every link below a NOTICE directory is reported", (t) => {
  const f = noticeDirectoryFixture(t);
  mkdirSync(join(f.root, demoNoticePath, "nested"));
  const links = [
    ["absolute-link", join(f.root, LockFile)],
    ["dangling-link", "missing-target"],
    ["nested/leak", join(f.root, LockFile)],
    ["relative-link", "../SKILL.md"],
  ];
  for (const [name, target] of links) {
    symlinkSync(target, join(f.root, demoNoticePath, name));
  }

  const problems = verifyImportedSkills(f.root);
  assert.deepEqual(
    problems.map(({ kind, skill, path }) => [kind, skill, path]),
    [
      [ProblemKind.NoticeInvalid, "demo", "NOTICE"],
      ...links.map(([name]) => [
        ProblemKind.SymlinkUnsupported,
        "demo",
        `NOTICE/${name}`,
      ]),
    ],
  );

  const result = runCli(f.root);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(result.stderr.split("\n"), [
    ...problems.map(
      ({ kind, message }) => `imported_skills_problem kind=${kind} ${message}`,
    ),
    `imported_skills_failed problems=${links.length + 1}`,
    "",
  ]);

  const manifest = readFileSync(join(f.root, ManifestFile));
  const written = spawnSync(
    process.execPath,
    [script, "--root", f.root, "--write-manifest"],
    { encoding: "utf8" },
  );
  assert.equal(written.status, 2, written.stderr);
  for (const [name] of links) {
    assert.ok(
      written.stderr.includes(`${demoNoticePath}/${name} is a symbolic link`),
      written.stderr,
    );
  }
  assert.deepEqual(readFileSync(join(f.root, ManifestFile)), manifest);
});

for (const targetExists of [true, false]) {
  symlinkTest(
    `a ${targetExists ? "directory" : "dangling"} link at a skill root is rejected`,
    (t) => {
      const f = fixture(t);
      const path = `${SkillsDirectory}/demo`;
      const target = join(f.root, "target");
      rmSync(join(f.root, path), { recursive: true });
      if (targetExists) {
        mkdirSync(target);
      }
      symlinkSync(target, join(f.root, path), "dir");
      f.write(`${SkillsDirectory}/licensed/SKILL.md`, "# Changed\n");

      const [rootProblem, laterProblem, ...extra] = verifyImportedSkills(
        f.root,
      );
      assert.equal(rootProblem.kind, ProblemKind.SymlinkUnsupported);
      assert.equal(rootProblem.skill, "demo");
      assert.equal(rootProblem.path, path);
      assert.ok(rootProblem.message.startsWith(`${path} is a symbolic link`));
      assert.equal(laterProblem.kind, ProblemKind.FileChanged);
      assert.equal(laterProblem.skill, "licensed");
      assert.deepEqual(extra, []);

      const manifest = readFileSync(join(f.root, ManifestFile));
      const result = spawnSync(
        process.execPath,
        [script, "--root", f.root, "--write-manifest"],
        { encoding: "utf8" },
      );
      assert.equal(result.status, 2);
      assert.ok(
        result.stderr.startsWith(
          `imported_skills_error ${path} is a symbolic link`,
        ),
      );
      assert.deepEqual(readFileSync(join(f.root, ManifestFile)), manifest);
    },
  );
}

symlinkTest(
  "a relative in-tree symbolic link is reported with its path",
  (t) => {
    const f = fixture(t);
    symlinkSync("one.md", join(f.root, SkillsDirectory, "demo/rules/link.md"));
    const problems = verifyImportedSkills(f.root);
    assert.equal(problems.length, 1);
    assert.equal(problems[0].kind, ProblemKind.SymlinkUnsupported);
    assert.equal(problems[0].skill, "demo");
    assert.equal(problems[0].path, "rules/link.md");
    assert.ok(
      problems[0].message.includes(`${SkillsDirectory}/demo/rules/link.md`),
    );
  },
);

symlinkTest(
  "a dangling and a directory symbolic link are reported without being followed",
  (t) => {
    const f = fixture(t);
    symlinkSync(
      "missing-target",
      join(f.root, SkillsDirectory, "demo/dangling"),
    );
    symlinkSync("..", join(f.root, SkillsDirectory, "licensed/loop"));
    const problems = verifyImportedSkills(f.root);
    assert.deepEqual(
      problems.map((problem) => [problem.kind, problem.skill, problem.path]),
      [
        [ProblemKind.SymlinkUnsupported, "demo", "dangling"],
        [ProblemKind.SymlinkUnsupported, "licensed", "loop"],
      ],
    );
  },
);

// A nested link must be reported together with the baseline diagnostic, not
// hidden by it, so each missing-baseline shape below expects both.
const missingBaselineCases = [
  {
    name: "a missing manifest",
    prepare: (f) => f.remove(ManifestFile),
    baseline: ProblemKind.ManifestMissing,
    skill: undefined,
  },
  {
    name: "an invalid manifest",
    prepare: (f) => f.write(ManifestFile, "{ not json"),
    baseline: ProblemKind.ManifestInvalid,
    skill: undefined,
  },
  {
    name: "a manifest without the skill entry",
    prepare: (f) => {
      const manifest = JSON.parse(f.read(ManifestFile));
      delete manifest.skills.demo;
      f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
    },
    baseline: ProblemKind.ManifestMissingSkill,
    skill: "demo",
  },
  {
    name: "a manifest entry with an invalid file map",
    prepare: (f) => {
      const manifest = JSON.parse(f.read(ManifestFile));
      manifest.skills.demo.files = "broken";
      f.write(ManifestFile, `${JSON.stringify(manifest, null, 2)}\n`);
    },
    baseline: ProblemKind.ManifestMissingSkill,
    skill: "demo",
  },
];

for (const { name, prepare, baseline, skill } of missingBaselineCases) {
  symlinkTest(`a nested symbolic link is reported next to ${name}`, (t) => {
    const f = fixture(t);
    prepare(f);
    symlinkSync("one.md", join(f.root, SkillsDirectory, "demo/rules/link.md"));
    const problems = verifyImportedSkills(f.root);
    const link = problems.filter(
      (problem) => problem.kind === ProblemKind.SymlinkUnsupported,
    );
    assert.equal(link.length, 1);
    assert.equal(link[0].skill, "demo");
    assert.equal(link[0].path, "rules/link.md");
    assert.ok(problems.some((problem) => problem.kind === baseline));
    assert.equal(problems.length, 2);
    if (skill !== undefined) {
      assert.equal(
        problems.find((problem) => problem.kind === baseline).skill,
        skill,
      );
    }
  });
}

symlinkTest(
  "a nested symbolic link is reported once when the baseline is valid",
  (t) => {
    const f = fixture(t);
    symlinkSync("one.md", join(f.root, SkillsDirectory, "demo/rules/link.md"));
    assert.deepEqual(kinds(f.root), [ProblemKind.SymlinkUnsupported]);
  },
);

symlinkTest(
  "an unlisted regular file is still file-unexpected next to a symbolic link",
  (t) => {
    const f = fixture(t);
    f.write(`${SkillsDirectory}/demo/rules/extra.md`, "extra\n");
    symlinkSync("one.md", join(f.root, SkillsDirectory, "demo/rules/link.md"));
    assert.deepEqual(kinds(f.root).sort(), [
      ProblemKind.FileUnexpected,
      ProblemKind.SymlinkUnsupported,
    ]);
  },
);

symlinkTest(
  "--write-manifest rejects a symbolic link and writes nothing",
  (t) => {
    const f = fixture(t);
    symlinkSync(
      "missing-target",
      join(f.root, SkillsDirectory, "demo/dangling"),
    );
    assert.throws(
      () => buildManifest(f.root),
      /demo\/dangling is a symbolic link/u,
    );
    const manifest = f.read(ManifestFile);
    const result = spawnSync(
      process.execPath,
      [script, "--root", f.root, "--write-manifest"],
      { encoding: "utf8" },
    );
    assert.equal(result.status, 2);
    assert.match(result.stderr, /imported_skills_error .*demo\/dangling/u);
    assert.equal(f.read(ManifestFile), manifest);
  },
);

symlinkTest(
  "the command line reports a symbolic link and exits with status 1",
  (t) => {
    const f = fixture(t);
    symlinkSync("one.md", join(f.root, SkillsDirectory, "demo/rules/link.md"));
    const manifest = f.read(ManifestFile);
    const result = spawnSync(process.execPath, [script, "--root", f.root], {
      encoding: "utf8",
    });
    assert.equal(result.status, 1);
    assert.match(
      result.stderr,
      /imported_skills_problem kind=symlink-unsupported/u,
    );
    assert.equal(f.read(ManifestFile), manifest);
  },
);

// A name with bytes that are not valid UTF-8. Linux file systems accept
// such a name; macOS and Windows reject it, so the tests skip there when the
// entry cannot be created.
function createRawEntry(t, directory, nameBytes, create) {
  const path = Buffer.concat([Buffer.from(`${directory}/`), nameBytes]);
  try {
    create(path);
  } catch (error) {
    t.skip(
      `the file system rejects a name that is not valid UTF-8: ${error.code}`,
    );
    return undefined;
  }
  return path;
}

function writeRawName(t, f, relativeDirectory, nameBytes, content = "raw\n") {
  const directory = join(f.root, relativeDirectory);
  mkdirSync(directory, { recursive: true });
  return (
    createRawEntry(t, directory, nameBytes, (path) =>
      writeFileSync(path, content),
    ) !== undefined
  );
}

const invalidName = Buffer.concat([Buffer.from("bad-"), Buffer.from([0xff])]);

test("a file name that is not valid UTF-8 is reported with escaped bytes", (t) => {
  const f = fixture(t);
  if (!writeRawName(t, f, `${SkillsDirectory}/demo/rules`, invalidName)) {
    return;
  }
  const problems = verifyImportedSkills(f.root);
  assert.deepEqual(
    problems.map(({ kind, skill, path }) => [kind, skill, path]),
    [[ProblemKind.InvalidFilename, "demo", "rules/bad-\\xff"]],
  );
  assert.match(
    problems[0].message,
    /rules\/bad-\\xff has a name that is not valid UTF-8/u,
  );
});

test("an invalid name is reported even when a valid sibling decodes to the same string", (t) => {
  const f = fixture(t);
  // The lossy decoding of 0xff is U+FFFD, the name of the valid sibling.
  f.write(`${SkillsDirectory}/demo/rules/bad-\uFFFD`, "valid\n");
  f.write(ManifestFile, `${JSON.stringify(buildManifest(f.root), null, 2)}\n`);
  assert.deepEqual(verifyImportedSkills(f.root), []);
  if (!writeRawName(t, f, `${SkillsDirectory}/demo/rules`, invalidName)) {
    return;
  }
  assert.deepEqual(kinds(f.root), [ProblemKind.InvalidFilename]);
});

test("verification continues past an invalid name and checks the other entries", (t) => {
  const f = fixture(t);
  if (!writeRawName(t, f, `${SkillsDirectory}/demo/rules`, invalidName)) {
    return;
  }
  f.write(`${SkillsDirectory}/demo/rules/one.md`, "edited\n");
  f.remove(`${SkillsDirectory}/licensed/LICENSE`);
  assert.deepEqual(kinds(f.root), [
    ProblemKind.InvalidFilename,
    ProblemKind.FileChanged,
    ProblemKind.LicenseMissing,
    ProblemKind.FileMissing,
  ]);
});

test("an invalid directory name is reported once and its files are not listed", (t) => {
  const f = fixture(t);
  const raw = createRawEntry(
    t,
    join(f.root, SkillsDirectory, "demo"),
    invalidName,
    mkdirSync,
  );
  if (raw === undefined) {
    return;
  }
  writeFileSync(Buffer.concat([raw, Buffer.from("/inner.md")]), "inner\n");
  assert.deepEqual(
    verifyImportedSkills(f.root).map(({ kind, path }) => [kind, path]),
    [[ProblemKind.InvalidFilename, "bad-\\xff"]],
  );
});

symlinkTest(
  "symbolic links below invalid directory names are reported",
  (t) => {
    const f = fixture(t);
    const skill = join(f.root, SkillsDirectory, "demo");
    const raw = createRawEntry(t, skill, invalidName, mkdirSync);
    if (raw === undefined) {
      return;
    }
    const belowRaw = (name) => Buffer.concat([raw, Buffer.from(`/${name}`)]);
    const nestedRaw = Buffer.concat([belowRaw("nested/deeper/"), invalidName]);
    mkdirSync(nestedRaw, { recursive: true });
    symlinkSync("../rules/one.md", belowRaw("relative"));
    symlinkSync(join(skill, "rules/one.md"), belowRaw("absolute"));
    symlinkSync("../../../rules", belowRaw("nested/deeper/directory"));
    symlinkSync(
      "../missing",
      Buffer.concat([nestedRaw, Buffer.from("/dangling")]),
    );
    symlinkSync("one.md", join(skill, "rules/control"));

    assert.deepEqual(
      verifyImportedSkills(f.root).map(({ kind, path }) => [kind, path]),
      [
        [ProblemKind.InvalidFilename, "bad-\\xff"],
        [ProblemKind.InvalidFilename, "bad-\\xff/nested/deeper/bad-\\xff"],
        [ProblemKind.SymlinkUnsupported, "bad-\\xff/absolute"],
        [
          ProblemKind.SymlinkUnsupported,
          "bad-\\xff/nested/deeper/bad-\\xff/dangling",
        ],
        [ProblemKind.SymlinkUnsupported, "bad-\\xff/nested/deeper/directory"],
        [ProblemKind.SymlinkUnsupported, "bad-\\xff/relative"],
        [ProblemKind.SymlinkUnsupported, "rules/control"],
      ],
    );
  },
);

test("an invalid name below a NOTICE directory is reported", (t) => {
  const f = fixture(t);
  f.remove(demoNoticePath);
  if (!writeRawName(t, f, demoNoticePath, invalidName)) {
    return;
  }
  assert.deepEqual(
    verifyImportedSkills(f.root)
      .filter(({ kind }) => kind === ProblemKind.InvalidFilename)
      .map(({ path }) => path),
    ["NOTICE/bad-\\xff"],
  );
});

test("--write-manifest rejects an invalid name before writing", (t) => {
  const f = fixture(t);
  if (!writeRawName(t, f, `${SkillsDirectory}/demo/rules`, invalidName)) {
    return;
  }
  const manifest = f.read(ManifestFile);
  const result = spawnSync(
    process.execPath,
    [script, "--root", f.root, "--write-manifest"],
    { encoding: "utf8" },
  );
  assert.equal(result.status, 2, result.stderr);
  assert.match(
    result.stderr,
    /^imported_skills_error .*rules\/bad-\\xff has a name that is not valid UTF-8/mu,
  );
  assert.equal(result.stdout, "");
  assert.equal(f.read(ManifestFile), manifest);
});

test("the command line reports an invalid name and exits with status 1", (t) => {
  const f = fixture(t);
  if (!writeRawName(t, f, `${SkillsDirectory}/licensed`, invalidName)) {
    return;
  }
  const result = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(result.status, 1, result.stderr);
  assert.match(
    result.stderr,
    /^imported_skills_problem kind=invalid-filename \.agents\/skills\/licensed\/bad-\\xff has a name/mu,
  );
  assert.match(result.stderr, /^imported_skills_failed problems=1$/mu);
});

test("the escaped form of an invalid name keeps every valid U+FEFF", () => {
  const invalid = Buffer.from([0xff]);
  const escape = (...parts) =>
    escapeInvalidUtf8(Buffer.concat(parts.map((part) => Buffer.from(part))));
  assert.equal(escape("dir\uFEFFname", invalid), "dir\uFEFFname\\xff");
  assert.equal(escape("\uFEFFname", invalid), "\uFEFFname\\xff");
  assert.equal(escape("name", invalid, "\uFEFF"), "name\\xff\uFEFF");
  assert.equal(escape("a\uFEFF\uFEFFb", invalid), "a\uFEFF\uFEFFb\\xff");
  assert.equal(escape("bad-", invalid), "bad-\\xff");
  assert.equal(escape("a\n\x7F", invalid), "a\\x0a\\x7f\\xff");
});

test("the command line keeps U+FEFF in the name that it reports", (t) => {
  const f = fixture(t);
  const name = Buffer.concat([
    Buffer.from("dir\uFEFFname"),
    Buffer.from([0xff]),
  ]);
  if (!writeRawName(t, f, `${SkillsDirectory}/demo/rules`, name)) {
    return;
  }
  const result = spawnSync(process.execPath, [script, "--root", f.root], {
    encoding: "utf8",
  });
  assert.equal(result.status, 1, result.stderr);
  assert.match(
    result.stderr,
    /^imported_skills_problem kind=invalid-filename \.agents\/skills\/demo\/rules\/dir\uFEFFname\\xff has a name/mu,
  );
  assert.match(result.stderr, /^imported_skills_failed problems=1$/mu);
});

// A valid UTF-8 file name with a line break must not split a diagnostic. Windows
// rejects such a name, so the tests skip there when the file cannot be created.
function writeLineBreakFile(t, f, relativePath, content) {
  try {
    f.write(relativePath, content);
  } catch (error) {
    t.skip(`the file system rejects a name with a line break: ${error.code}`);
    return false;
  }
  return true;
}

function runCli(root) {
  return spawnSync(process.execPath, [script, "--root", root], {
    encoding: "utf8",
  });
}

test("displayPath escapes control and line separator characters only", () => {
  assert.equal(displayPath("rules/one.md"), "rules/one.md");
  assert.equal(
    displayPath("caf\u00e9/\uFEFF\uFFFD.md"),
    "caf\u00e9/\uFEFF\uFFFD.md",
  );
  assert.equal(
    displayPath("a\nb\rc\td\u0000e\u007ff"),
    "a\\x0ab\\x0dc\\x09d\\x00e\\x7ff",
  );
  assert.equal(displayPath("a\u0085b\u009fc"), "a\\x85b\\x9fc");
  assert.equal(displayPath("a\u2028b\u2029c"), "a\\u2028b\\u2029c");
});

for (const [label, name] of [
  ["a line feed", "new\nline.md"],
  ["a carriage return", "new\rline.md"],
  ["U+0085", "new\u0085line.md"],
  ["U+2028", "new\u2028line.md"],
]) {
  const shown = displayPath(name);
  const path = `rules/${name}`;

  test(`an unlisted file whose name has ${label} gets one diagnostic line`, (t) => {
    const f = fixture(t);
    if (!writeLineBreakFile(t, f, `${SkillsDirectory}/demo/${path}`, "new\n")) {
      return;
    }
    const problems = verifyImportedSkills(f.root);
    assert.equal(problems.length, 1);
    assert.equal(problems[0].kind, ProblemKind.FileUnexpected);
    // The problem object keeps the real path; only the message escapes it.
    assert.equal(problems[0].path, path);
    assert.ok(
      problems[0].message.startsWith(
        `${SkillsDirectory}/demo/rules/${shown} is not listed`,
      ),
      problems[0].message,
    );

    const result = runCli(f.root);
    assert.equal(result.status, 1, result.stderr);
    assert.deepEqual(result.stderr.split("\n"), [
      `imported_skills_problem kind=file-unexpected ${problems[0].message}`,
      "imported_skills_failed problems=1",
      "",
    ]);
  });

  test(`a missing or changed file whose name has ${label} gets one diagnostic line each`, (t) => {
    const f = fixture(t);
    const changedPath = `rules/changed-${name}`;
    if (
      !writeLineBreakFile(t, f, `${SkillsDirectory}/demo/${path}`, "gone\n") ||
      !writeLineBreakFile(
        t,
        f,
        `${SkillsDirectory}/demo/${changedPath}`,
        "old\n",
      )
    ) {
      return;
    }
    f.write(
      ManifestFile,
      `${JSON.stringify(buildManifest(f.root), null, 2)}\n`,
    );
    f.remove(`${SkillsDirectory}/demo/${path}`);
    f.write(`${SkillsDirectory}/demo/${changedPath}`, "new\n");

    const problems = verifyImportedSkills(f.root);
    assert.deepEqual(
      problems.map(({ kind, path: problemPath }) => [kind, problemPath]),
      [
        [ProblemKind.FileChanged, changedPath],
        [ProblemKind.FileMissing, path],
      ],
    );
    assert.ok(
      problems[0].message.startsWith(
        `${SkillsDirectory}/demo/rules/changed-${shown} differs from`,
      ),
      problems[0].message,
    );
    assert.ok(
      problems[1].message.startsWith(
        `${SkillsDirectory}/demo/rules/${shown} is missing`,
      ),
      problems[1].message,
    );

    const result = runCli(f.root);
    assert.equal(result.status, 1, result.stderr);
    const lines = result.stderr.split("\n");
    assert.deepEqual(lines, [
      `imported_skills_problem kind=file-changed ${problems[0].message}`,
      `imported_skills_problem kind=file-missing ${problems[1].message}`,
      "imported_skills_failed problems=2",
      "",
    ]);
  });
}

test("a symbolic link whose name has a line break gets one diagnostic line", (t) => {
  const f = fixture(t);
  try {
    symlinkSync(
      "one.md",
      join(f.root, SkillsDirectory, "demo/rules/link\n.md"),
    );
  } catch (error) {
    t.skip(`the file system rejects the link: ${error.code}`);
    return;
  }
  const result = runCli(f.root);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(result.stderr.split("\n"), [
    `imported_skills_problem kind=symlink-unsupported ${SkillsDirectory}/demo/rules/link\\x0a.md is a symbolic link, which an imported skill directory does not support; replace it with a regular file or remove it`,
    "imported_skills_failed problems=1",
    "",
  ]);
});

test("a manifest key with a line break is reported on one line", (t) => {
  const f = fixture(t);
  const manifest = JSON.parse(f.read(ManifestFile));
  manifest.skills["ghost\nskill"] = manifest.skills.demo;
  manifest.skills.demo.files["gone\nfile.md"] = hash("sha256", "x");
  f.write(ManifestFile, JSON.stringify(manifest));
  const result = runCli(f.root);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(result.stderr.split("\n"), [
    `imported_skills_problem kind=file-missing ${SkillsDirectory}/demo/gone\\x0afile.md is missing; restore it from Git`,
    `imported_skills_problem kind=manifest-unknown-skill ${ManifestFile} lists ghost\\x0askill, which ${LockFile} does not record`,
    "imported_skills_failed problems=2",
    "",
  ]);
});
