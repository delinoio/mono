// SPDX-License-Identifier: Apache-2.0
//
// Read-only check of the imported agent skills that the root `skills-lock.json`
// records. Usage:
//
//   node scripts/ci/imported-skills.mjs [--root <dir>]
//   node scripts/ci/imported-skills.mjs [--root <dir>] --write-manifest
//
// Why this check exists: the `skills` CLI pins each skill with a
// `computedHash` of the upstream directory content, but the repository keeps
// local corrections and a `NOTICE` file in these directories, so the recorded
// hash can no longer match the checked-in copy and cannot detect an unintended
// change. The checked-in copy is the restore source (Git, not a stock upstream
// install). This check therefore verifies, for every lock entry:
//
// - the lock key names a single skill directory directly under
//   `.agents/skills/` (checked before any file system access for the entry);
// - the lock entry is complete (source, commit, skill path, hash, copy mode);
// - the skill directory exists and holds `SKILL.md` and a `LICENSE` or
//   `NOTICE` file;
// - a `NOTICE` file names the source repository, skill path and commit exactly
//   as the lock entry records them and cites the upstream license declaration
//   when it replaces a `LICENSE` file;
// - the lock entry equals the snapshot in the manifest, so a change of the
//   lock entry (which only the CLI should write) and the manifest change
//   together;
// - every file of the directory has the SHA-256 recorded in the manifest, and
//   the directory holds no file that the manifest does not list;
// - the skill root and its entries must be free of symbolic links. The check
//   rejects these links because the manifest and Git review only cover the
//   checked-in files;
// - every file and directory name below the skill root is valid UTF-8. The
//   manifest keys are JSON strings, so a name with invalid bytes would be
//   decoded lossily and could collide with a valid sibling or no longer
//   match the file on disk.
//
// The manifest `scripts/ci/imported-skills.manifest.json` is the baseline of
// the reviewed local corrections. A deliberate correction of an imported skill
// file updates the manifest in the same commit with `--write-manifest`; the
// check never writes it otherwise and never writes `skills-lock.json`.
// `--write-manifest` also refuses to write through a symbolic link or into a
// non-regular entry at the manifest path (or through a linked parent
// directory), so that the write cannot change a file outside that path.
import { createHash } from "node:crypto";
import {
  closeSync,
  constants as fsConstants,
  existsSync,
  lstatSync,
  openSync,
  readdirSync,
  readFileSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
// Workaround: import the namespace instead of `parseArgs`. Node.js before
// 18.3 lacks that export, and a missing named export fails at link time,
// before workspace-node.mjs can print the unsupported-runtime diagnostic.
// Keep this namespace import while the guard promises diagnostics on older
// runtimes; a named import would fail before that diagnostic can run.
import * as nodeUtil from "node:util";
import { isWorkspaceCli } from "./workspace-node.mjs";

export const SkillsDirectory = ".agents/skills";
export const LockFile = "skills-lock.json";
export const ManifestFile = "scripts/ci/imported-skills.manifest.json";
// The only manifest format version that `--write-manifest` writes and the
// verifier accepts. Change it together with the manifest format.
export const ManifestVersion = 1;

// Stable identifiers of the problems that the check reports.
export const ProblemKind = Object.freeze({
  LockMissing: "lock-missing",
  LockInvalid: "lock-invalid",
  LockEntryInvalid: "lock-entry-invalid",
  ManifestMissing: "manifest-missing",
  ManifestInvalid: "manifest-invalid",
  ManifestUnknownSkill: "manifest-unknown-skill",
  ManifestMissingSkill: "manifest-missing-skill",
  LockEntryChanged: "lock-entry-changed",
  SkillDirectoryMissing: "skill-directory-missing",
  SkillFileMissing: "skill-file-missing",
  LicenseMissing: "license-missing",
  NoticeInvalid: "notice-invalid",
  NoticeMismatch: "notice-mismatch",
  FileMissing: "file-missing",
  FileChanged: "file-changed",
  FileUnexpected: "file-unexpected",
  SymlinkUnsupported: "symlink-unsupported",
  InvalidFilename: "invalid-filename",
});

// The lock entry fields that the check compares with the manifest snapshot and
// the `NOTICE` file.
const lockFields = [
  "source",
  "sourceType",
  "commit",
  "skillPath",
  "computedHash",
  "installMode",
];

// The SHA-256 of the file content with CRLF line endings read as LF, so that a
// checkout with `core.autocrlf` hashes like one without it.
function hashFile(path) {
  const content = readFileSync(path);
  const normalized = Buffer.from(
    content.toString("latin1").replaceAll("\r\n", "\n"),
    "latin1",
  );
  return createHash("sha256").update(normalized).digest("hex");
}

// Renders a file name or path that holds bytes which are not valid UTF-8:
// valid UTF-8 sequences stay as they are, every other byte (and every ASCII
// control character, which would break a one-line diagnostic) becomes `\xNN`.
export function escapeInvalidUtf8(name) {
  // Without `ignoreBOM`, the decoder drops every U+FEFF that it decodes.
  const decoder = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });
  let escaped = "";
  let index = 0;
  while (index < name.length) {
    const lead = name[index];
    let length = 1;
    if (lead >= 0xf0 && lead <= 0xf4) {
      length = 4;
    } else if (lead >= 0xe0) {
      length = 3;
    } else if (lead >= 0xc2) {
      length = 2;
    }
    let decoded;
    if (lead >= 0x80 && lead < 0xc0) {
      decoded = undefined;
    } else if (lead < 0x80) {
      decoded =
        lead >= 0x20 && lead !== 0x7f ? String.fromCharCode(lead) : undefined;
    } else {
      try {
        decoded = decoder.decode(name.subarray(index, index + length));
      } catch {
        decoded = undefined;
      }
    }
    if (decoded === undefined) {
      escaped += `\\x${lead.toString(16).padStart(2, "0")}`;
      index += 1;
    } else {
      escaped += decoded;
      index += length;
    }
  }
  return escaped;
}

// Renders a file path, a skill name or a manifest key for a one-line
// diagnostic. Every ASCII control character, DEL and C1 control character
// (which includes U+0085, NEL) becomes `\xNN`, like the escaped bytes of
// `escapeInvalidUtf8`, and U+2028 and U+2029 become `\u2028` and `\u2029`,
// so a name with a line break cannot split the diagnostic. Display only: a
// problem object keeps the real path, and hashing and the file system calls
// use the name as it is. A name with a literal backslash and `x0a` renders like
// one with a line feed, the same ambiguity that the `\xNN` form of an invalid
// byte has.
export function displayPath(path) {
  return path.replace(
    /[\u0000-\u001f\u007f-\u009f\u2028\u2029]/gu,
    (character) => {
      const code = character.charCodeAt(0);
      return code < 0x100
        ? `\\x${code.toString(16).padStart(2, "0")}`
        : `\\u${code.toString(16)}`;
    },
  );
}

function isValidUtf8(name) {
  return Buffer.from(name.toString("utf8"), "utf8").equals(name);
}

// Relative POSIX paths of the regular files and symbolic links below
// `directory`, each sorted, and the escaped relative paths of every entry
// whose name is not valid UTF-8 (`invalidNames`). A `Dirent` of a symbolic link is
// neither a file nor a directory, so the walk records it separately and
// neither recurses into nor stats its target (a dangling or looping link must
// not fail the walk). The walk reads names as bytes, because decoding a name
// with invalid bytes to a string is lossy: the decoded string can equal the
// name of a valid sibling or not name the file at all. It reports such an
// entry in `invalidNames` and still descends into invalid-named directories.
// Symbolic links are listed with invalid bytes escaped, including in their
// ancestor paths. Regular files are listed only if the entire path is valid
// UTF-8. A name that is valid UTF-8 and contains U+FFFD is a valid name.
// `skipNotice` is for a top-level `NOTICE` that is not a regular file, which the
// caller reports itself: the walk does not list that entry, and it descends into
// a `NOTICE` directory only for the links and invalid names below it.
function listEntries(directory, { skipNotice = false } = {}) {
  const files = [];
  const symlinks = [];
  const invalidNames = [];
  const walk = (current, relativeParts, invalidParent, listFiles) => {
    for (const entry of readdirSync(current, {
      encoding: "buffer",
      withFileTypes: true,
    })) {
      const name = entry.name;
      const valid = isValidUtf8(name);
      const parts = [...relativeParts, name];
      const path = Buffer.concat([current, Buffer.from(sep), name]);
      const relativeBytes = Buffer.concat(
        parts.flatMap((part, index) =>
          index === 0 ? [part] : [Buffer.from("/"), part],
        ),
      );
      const relativePath =
        valid && !invalidParent
          ? relativeBytes.toString("utf8")
          : escapeInvalidUtf8(relativeBytes);
      if (!invalidParent && valid && skipNotice && relativePath === "NOTICE") {
        if (entry.isDirectory()) {
          walk(path, parts, false, false);
        }
        continue;
      }
      if (!valid) {
        invalidNames.push(relativePath);
      }
      if (entry.isSymbolicLink()) {
        symlinks.push(relativePath);
      } else if (entry.isDirectory()) {
        walk(path, parts, invalidParent || !valid, listFiles);
      } else if (entry.isFile() && valid && !invalidParent && listFiles) {
        files.push(relativePath);
      }
    }
  };
  walk(Buffer.from(directory), [], false, true);
  return {
    files: files.sort(),
    symlinks: symlinks.sort(),
    invalidNames: invalidNames.sort(),
  };
}

function invalidNameMessage(path) {
  return `${displayPath(path)} has a name that is not valid UTF-8, which the manifest cannot record exactly; rename or remove it`;
}

function entryStats(path) {
  try {
    return lstatSync(path);
  } catch (error) {
    if (error.code === "ENOENT" || error.code === "ENOTDIR") {
      return undefined;
    }
    throw error;
  }
}

// Returns the diagnostic when `--write-manifest` must not write the manifest
// path, or undefined when the path is absent or a regular file below real
// directories. An existing symbolic link at the path or at one of its parent
// directories below `root` would redirect the write, and a directory or other
// special entry cannot hold the manifest.
function manifestDestinationProblem(root) {
  const parts = ManifestFile.split("/");
  for (let count = 1; count <= parts.length; count += 1) {
    const path = parts.slice(0, count).join("/");
    const last = count === parts.length;
    const stats = entryStats(join(root, path));
    if (stats === undefined) {
      return undefined;
    }
    if (stats.isSymbolicLink()) {
      return `${path} is a symbolic link, so --write-manifest would write outside ${ManifestFile}; replace it with ${last ? "a regular file" : "a directory"} or remove it`;
    }
    if (last ? !stats.isFile() : !stats.isDirectory()) {
      return `${path} is not ${last ? "a regular file" : "a directory"}, so --write-manifest cannot write ${ManifestFile}; remove it`;
    }
  }
  return undefined;
}

// Writes `content` to `path` without following a symbolic link at `path`
// where the platform supports it (`O_NOFOLLOW`), as defence in depth behind
// `manifestDestinationProblem`, which also covers platforms without the flag.
// Remove the fallback when the Node.js baseline defines `O_NOFOLLOW` on every
// supported platform.
function writeFileWithoutFollowing(path, content) {
  const flags =
    fsConstants.O_WRONLY |
    fsConstants.O_CREAT |
    fsConstants.O_TRUNC |
    (fsConstants.O_NOFOLLOW ?? 0);
  const descriptor = openSync(path, flags, 0o666);
  try {
    // `writeSync` may write fewer bytes than it was given without an error, so
    // `writeFileSync` repeats the write until all of the UTF-8 bytes are out.
    writeFileSync(descriptor, content);
  } finally {
    closeSync(descriptor);
  }
}

function symlinkMessage(path, replacement = "regular file") {
  return `${displayPath(path)} is a symbolic link, which an imported skill directory does not support; replace it with a ${replacement} or remove it`;
}

function readJson(path) {
  return JSON.parse(readFileSync(path, "utf8"));
}

function isPlainObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

// Returns the validation message of a lock key, or undefined when the key names
// a single skill directory directly under `.agents/skills/`. The check runs
// before any file system access for the key, because `join` would resolve a key
// such as `../../outside` to a path outside the skills directory, and a NUL
// byte makes the file system calls throw. ASCII control characters, DEL and C1
// control characters (U+007F through U+009F, including U+0085) are rejected. A
// name such as `__proto__` is a valid single segment.
function lockKeyProblem(name) {
  if (name === "" || name === "." || name === "..") {
    return "the key is not a skill directory name";
  }
  if (/[/\\]/u.test(name)) {
    return "the key contains a path separator";
  }
  if (/[\u0000-\u001f\u007f-\u009f]/u.test(name)) {
    return "the key contains a control character";
  }
  return undefined;
}

// Renders the lock key in a one-line diagnostic.
function lockKeyMessage(name, problem) {
  return `${LockFile} key ${displayPath(JSON.stringify(name))} is invalid: ${problem}; it must name a single skill directory directly under ${SkillsDirectory}/`;
}

// Returns the validation message of a lock entry, or undefined when it is
// complete.
function lockEntryProblem(entry) {
  if (!isPlainObject(entry)) {
    return "the entry is not an object";
  }
  for (const field of lockFields) {
    if (typeof entry[field] !== "string" || entry[field] === "") {
      return `the field ${field} is missing or not a string`;
    }
  }
  if (!/^[0-9a-f]{40}$/u.test(entry.commit)) {
    return "the commit is not a 40-character lower-case hexadecimal SHA";
  }
  if (!/^[0-9a-f]{64}$/u.test(entry.computedHash)) {
    return "the computedHash is not a 64-character lower-case SHA-256";
  }
  if (entry.sourceType !== "github") {
    return `the sourceType ${entry.sourceType} is not github`;
  }
  if (entry.installMode !== "copy") {
    return `the installMode ${entry.installMode} is not copy`;
  }
  return undefined;
}

// Lock entry fields that a `NOTICE` file must repeat, as they appear in it.
function noticeLines(entry) {
  return [
    `Source repository: https://github.com/${entry.source}`,
    `Skill path: ${entry.skillPath}`,
    `Commit: ${entry.commit}`,
  ];
}

function snapshotOf(entry) {
  return Object.fromEntries(lockFields.map((field) => [field, entry[field]]));
}

// Builds the manifest for the checked-in skill directories. Throws on an
// invalid or missing lock file.
export function buildManifest(root) {
  const lockPath = join(root, LockFile);
  if (!existsSync(lockPath)) {
    throw new Error(`${LockFile} does not exist`);
  }
  const lock = readJson(lockPath);
  if (!isPlainObject(lock) || !isPlainObject(lock.skills)) {
    throw new Error(`${LockFile} has no skills object`);
  }
  // `Object.fromEntries` defines own properties, so a skill named `__proto__`
  // is kept; assigning `skills[name]` would change the prototype instead.
  const skills = Object.fromEntries(
    Object.keys(lock.skills)
      .sort()
      .map((name) => [name, buildSkillEntry(root, lock, name)]),
  );
  return { version: ManifestVersion, skills };
}

function buildSkillEntry(root, lock, name) {
  const keyProblem = lockKeyProblem(name);
  if (keyProblem !== undefined) {
    throw new Error(lockKeyMessage(name, keyProblem));
  }
  const entry = lock.skills[name];
  const problem = lockEntryProblem(entry);
  if (problem !== undefined) {
    throw new Error(
      `${LockFile} entry ${displayPath(name)} is invalid: ${problem}`,
    );
  }
  const directory = join(root, SkillsDirectory, name);
  const directoryPath = `${SkillsDirectory}/${name}`;
  const stats = entryStats(directory);
  if (stats?.isSymbolicLink()) {
    throw new Error(symlinkMessage(directoryPath, "directory"));
  }
  if (!stats?.isDirectory()) {
    throw new Error(`${displayPath(directoryPath)} does not exist`);
  }
  const entries = listEntries(directory);
  // Report every unsupported entry at once and write nothing: the manifest
  // must not silently omit or misname a file.
  const unsupported = [
    ...entries.invalidNames.map((file) =>
      invalidNameMessage(`${directoryPath}/${file}`),
    ),
    ...entries.symlinks.map((file) =>
      symlinkMessage(`${directoryPath}/${file}`),
    ),
  ];
  if (unsupported.length > 0) {
    throw new Error(unsupported.join("; "));
  }
  const files = Object.fromEntries(
    entries.files.map((file) => [file, hashFile(join(directory, file))]),
  );
  return { lock: snapshotOf(entry), files };
}

// Returns the list of `{ kind, skill?, path?, message }` problems.
export function verifyImportedSkills(root) {
  const problems = [];
  const report = (kind, message, extra = {}) =>
    problems.push({ kind, message, ...extra });

  const lockPath = join(root, LockFile);
  if (!existsSync(lockPath)) {
    report(ProblemKind.LockMissing, `${LockFile} does not exist`);
    return problems;
  }
  let lock;
  try {
    lock = readJson(lockPath);
  } catch (error) {
    report(
      ProblemKind.LockInvalid,
      `${LockFile} is not valid JSON: ${error.message}`,
    );
    return problems;
  }
  if (!isPlainObject(lock) || !isPlainObject(lock.skills)) {
    report(ProblemKind.LockInvalid, `${LockFile} has no skills object`);
    return problems;
  }

  let manifest;
  const manifestPath = join(root, ManifestFile);
  if (!existsSync(manifestPath)) {
    report(
      ProblemKind.ManifestMissing,
      `${ManifestFile} does not exist; create it with --write-manifest`,
    );
  } else {
    try {
      manifest = readJson(manifestPath);
      if (!isPlainObject(manifest) || !isPlainObject(manifest.skills)) {
        throw new Error("no skills object");
      }
      if (manifest.version !== ManifestVersion) {
        throw new Error(
          `version must be ${ManifestVersion}, found ${
            manifest.version === undefined
              ? "no version"
              : JSON.stringify(manifest.version)
          }; regenerate it with --write-manifest`,
        );
      }
    } catch (error) {
      manifest = undefined;
      report(
        ProblemKind.ManifestInvalid,
        `${ManifestFile} is invalid: ${error.message}`,
      );
    }
  }

  for (const name of Object.keys(lock.skills).sort()) {
    const keyProblem = lockKeyProblem(name);
    if (keyProblem !== undefined) {
      report(ProblemKind.LockEntryInvalid, lockKeyMessage(name, keyProblem), {
        skill: name,
      });
      continue;
    }
    const entry = lock.skills[name];
    const entryProblem = lockEntryProblem(entry);
    if (entryProblem !== undefined) {
      report(
        ProblemKind.LockEntryInvalid,
        `${LockFile} entry ${displayPath(name)} is invalid: ${entryProblem}`,
        { skill: name },
      );
      continue;
    }

    const directory = join(root, SkillsDirectory, name);
    const directoryPath = `${SkillsDirectory}/${name}`;
    // The one-line form of `directoryPath` for messages; `directoryPath`
    // itself stays the real relative path of the problem objects.
    const shownDirectory = displayPath(directoryPath);
    const stats = entryStats(directory);
    if (stats?.isSymbolicLink()) {
      report(
        ProblemKind.SymlinkUnsupported,
        symlinkMessage(directoryPath, "directory"),
        { skill: name, path: directoryPath },
      );
      continue;
    }
    if (!stats?.isDirectory()) {
      report(
        ProblemKind.SkillDirectoryMissing,
        `${shownDirectory} does not exist; restore it from Git`,
        { skill: name },
      );
      continue;
    }

    const descriptorStats = entryStats(join(directory, "SKILL.md"));
    if (!descriptorStats?.isFile()) {
      report(
        ProblemKind.SkillFileMissing,
        descriptorStats === undefined
          ? `${shownDirectory}/SKILL.md does not exist; restore it from Git`
          : `${shownDirectory}/SKILL.md must be a regular file; restore it from Git`,
        { skill: name, path: "SKILL.md" },
      );
    }

    const licenseStats = entryStats(join(directory, "LICENSE"));
    const hasLicense = licenseStats?.isFile();
    const noticePath = join(directory, "NOTICE");
    const noticeStats = entryStats(noticePath);
    const invalidNotice = noticeStats !== undefined && !noticeStats.isFile();
    let hasValidNotice = noticeStats !== undefined && !invalidNotice;
    if (invalidNotice) {
      const path = `${directoryPath}/NOTICE`;
      if (noticeStats.isSymbolicLink()) {
        report(ProblemKind.SymlinkUnsupported, symlinkMessage(path), {
          skill: name,
          path: "NOTICE",
        });
      } else {
        report(
          ProblemKind.NoticeInvalid,
          `${displayPath(path)} must be a regular file`,
          {
            skill: name,
            path: "NOTICE",
          },
        );
      }
    } else if (hasValidNotice) {
      // Line endings do not matter for the comparison.
      const notice = readFileSync(noticePath, "utf8")
        .replaceAll("\r\n", "\n")
        .split("\n");
      for (const line of noticeLines(entry)) {
        if (!notice.includes(line)) {
          hasValidNotice = false;
          report(
            ProblemKind.NoticeMismatch,
            `${shownDirectory}/NOTICE does not contain the line "${displayPath(line)}" that ${LockFile} requires`,
            { skill: name, path: "NOTICE" },
          );
        }
      }
      const licensePrefix = "License:";
      if (
        !hasLicense &&
        !notice.some(
          (line) =>
            line.startsWith(licensePrefix) &&
            line.slice(licensePrefix.length).trim() !== "",
        )
      ) {
        hasValidNotice = false;
        report(
          ProblemKind.NoticeInvalid,
          `${shownDirectory}/NOTICE must cite the upstream license declaration on a "License:" line`,
          { skill: name, path: "NOTICE" },
        );
      }
    }
    if (!hasLicense && !hasValidNotice) {
      report(
        ProblemKind.LicenseMissing,
        licenseStats === undefined && noticeStats === undefined
          ? `${shownDirectory} has neither a LICENSE nor a NOTICE file; restore it from Git`
          : `${shownDirectory}/LICENSE must be a regular file when there is no valid NOTICE; restore it from Git`,
        { skill: name, path: "LICENSE" },
      );
    }

    // Walk the tree before any baseline check can skip the skill, so a nested
    // link or an invalid file name is reported even when the manifest cannot be compared against. The
    // NOTICE type check already reported an invalid entry.
    const {
      files: actual,
      symlinks,
      invalidNames,
    } = listEntries(directory, {
      skipNotice: invalidNotice,
    });
    const reportWalkProblems = () => {
      for (const file of invalidNames) {
        report(
          ProblemKind.InvalidFilename,
          invalidNameMessage(`${directoryPath}/${file}`),
          { skill: name, path: file },
        );
      }
      for (const file of symlinks) {
        report(
          ProblemKind.SymlinkUnsupported,
          symlinkMessage(`${directoryPath}/${file}`),
          { skill: name, path: file },
        );
      }
    };
    if (manifest === undefined) {
      reportWalkProblems();
      continue;
    }
    const baseline = manifest.skills[name];
    if (!isPlainObject(baseline) || !isPlainObject(baseline.files)) {
      reportWalkProblems();
      report(
        ProblemKind.ManifestMissingSkill,
        `${ManifestFile} has no entry for ${displayPath(name)}`,
        { skill: name },
      );
      continue;
    }
    for (const field of lockFields) {
      if (baseline.lock?.[field] !== entry[field]) {
        report(
          ProblemKind.LockEntryChanged,
          `${LockFile} entry ${displayPath(name)} field ${field} differs from ${ManifestFile}; only the skills CLI changes the lock entry, so reinstall the skill with the CLI, reapply the local corrections and regenerate the manifest with --write-manifest`,
          { skill: name },
        );
      }
    }
    reportWalkProblems();
    for (const file of Object.keys(baseline.files).sort()) {
      if (invalidNotice && file === "NOTICE") {
        continue;
      }
      if (!actual.includes(file)) {
        report(
          ProblemKind.FileMissing,
          `${shownDirectory}/${displayPath(file)} is missing; restore it from Git`,
          { skill: name, path: file },
        );
      } else if (hashFile(join(directory, file)) !== baseline.files[file]) {
        report(
          ProblemKind.FileChanged,
          `${shownDirectory}/${displayPath(file)} differs from ${ManifestFile}; restore it from Git, or run --write-manifest when the change is a deliberate local correction`,
          { skill: name, path: file },
        );
      }
    }
    for (const file of actual) {
      if (!Object.hasOwn(baseline.files, file)) {
        report(
          ProblemKind.FileUnexpected,
          `${shownDirectory}/${displayPath(file)} is not listed in ${ManifestFile}; remove it, or run --write-manifest when it is a deliberate addition`,
          { skill: name, path: file },
        );
      }
    }
  }

  if (manifest !== undefined) {
    for (const name of Object.keys(manifest.skills).sort()) {
      if (!Object.hasOwn(lock.skills, name)) {
        report(
          ProblemKind.ManifestUnknownSkill,
          `${ManifestFile} lists ${displayPath(name)}, which ${LockFile} does not record`,
          { skill: name },
        );
      }
    }
  }
  return problems;
}

function parseArguments(argv) {
  const { values, tokens } = nodeUtil.parseArgs({
    args: argv,
    options: {
      "write-manifest": { type: "boolean" },
      root: { type: "string" },
    },
    tokens: true,
  });
  if (tokens.some(({ kind }) => kind === "option-terminator")) {
    throw new Error("unknown argument --");
  }
  return {
    root: values.root === undefined ? undefined : resolve(values.root),
    writeManifest: values["write-manifest"] === true,
  };
}

export function main(
  argv,
  { stdout = process.stdout, stderr = process.stderr } = {},
) {
  let options;
  try {
    options = parseArguments(argv);
  } catch (error) {
    const message = error.message.replace(/\r\n|[\r\n\u2028\u2029]/gu, " ");
    stderr.write(`imported_skills_error ${message}\n`);
    return 2;
  }
  const root =
    options.root ?? resolve(dirname(fileURLToPath(import.meta.url)), "../..");

  if (options.writeManifest) {
    const destinationProblem = manifestDestinationProblem(root);
    if (destinationProblem !== undefined) {
      stderr.write(`imported_skills_error ${destinationProblem}\n`);
      return 2;
    }
    let manifest;
    try {
      manifest = buildManifest(root);
    } catch (error) {
      stderr.write(`imported_skills_error ${error.message}\n`);
      return 2;
    }
    try {
      writeFileWithoutFollowing(
        join(root, ManifestFile),
        `${JSON.stringify(manifest, null, 2)}\n`,
      );
    } catch (error) {
      stderr.write(
        `imported_skills_error cannot write ${ManifestFile}: ${error.message.replace(/\r\n|[\r\n\u2028\u2029]/gu, " ")}\n`,
      );
      return 2;
    }
    stdout.write(
      `imported_skills_manifest_written skills=${Object.keys(manifest.skills).length} path=${ManifestFile}\n`,
    );
    return 0;
  }

  const problems = verifyImportedSkills(root);
  for (const problem of problems) {
    stderr.write(
      `imported_skills_problem kind=${problem.kind} ${problem.message}\n`,
    );
  }
  if (problems.length > 0) {
    stderr.write(`imported_skills_failed problems=${problems.length}\n`);
    return 1;
  }
  stdout.write("imported_skills_ok\n");
  return 0;
}

if (isWorkspaceCli(import.meta)) {
  process.exitCode = main(process.argv.slice(2));
}
