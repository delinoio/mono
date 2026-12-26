// SPDX-License-Identifier: Apache-2.0
//
// Read-only check of the repository rules that a program can decide. Usage:
//
//   node scripts/ci/repository-rules.mjs [--root <dir>] [--untracked]
//
// Why this check exists: these rules were prose in the `AGENTS.md` files,
// and agents and people broke them without noticing. Each rule below is now a
// check with a stable `RuleKind`, and its prose was removed from the
// instruction files. A rule that a program cannot decide stays in `AGENTS.md`.
//
// The check reads only tracked files (`git ls-files`), so untracked build
// output and local configuration do not change the result. A file that was
// deleted from the working tree counts as removed, and a symbolic link with a
// missing target is checked by its path only. `--untracked`
// also reads new files that .gitignore does not exclude; `pnpm check:changed`
// uses it so that files an agent has not committed yet are checked too. It prints one
// `repository_rules_problem rule=<kind> path=<path> <message>` line for each
// problem and exits with 1 when it finds one.
import { execFileSync } from "node:child_process";
import { existsSync, lstatSync, readFileSync, readlinkSync } from "node:fs";
import { join, normalize, posix, resolve, sep } from "node:path";
import { parseArgs } from "node:util";
import {
  check as checkNativeVersionFiles,
  NativeVersionError,
} from "./native-version.mjs";
import { commentLines } from "./source-comments.mjs";
import { isWorkspaceCli } from "./workspace-node.mjs";

// Stable identifiers of the rules. A problem names its rule with one of them.
export const RuleKind = Object.freeze({
  ClaudeInstructionFile: "claude-instruction-file",
  ClaudeSkillsLink: "claude-skills-link",
  TrackedDist: "tracked-dist",
  LargeFileWithoutLfs: "large-file-without-lfs",
  NestedGoModule: "nested-go-module",
  CargoWorkspaceMember: "cargo-workspace-member",
  SecretConfigFile: "secret-config-file",
  DocsCatalog: "docs-catalog",
  DocsFileName: "docs-file-name",
  UnregisteredComponent: "unregistered-component",
  ComponentName: "component-name",
  WorkspacePackageName: "workspace-package-name",
  ServerTestScript: "server-test-script",
  E2eVersion: "e2e-version",
  NativeVersion: "native-version",
  MarkdownLink: "markdown-link",
  IssueReference: "issue-reference",
  SkillInvocationPolicy: "skill-invocation-policy",
  SpdxHeader: "spdx-header",
  OssProject: "oss-project",
  FslLicenseCopy: "fsl-license-copy",
  GoImportBoundary: "go-import-boundary",
  NonEnglishComment: "non-english-comment",
  MoneyField: "money-field",
  AgentInstructionBudget: "agent-instruction-budget",
  GooseDownSection: "goose-down-section",
});

export const GoModulePath = "github.com/delinoio/mono";

// Tracked files at or above this size must be stored with Git LFS.
export const LfsThresholdBytes = 512 * 1024;

// Byte budgets of the agent instruction files. Every agent session loads the
// root file, so each byte costs context in every task. A rule that a program
// can check belongs in this script, not in the file. Scoped files in
// subdirectories get no budget: in a blinded ablation on two real repository
// tasks they did not change agent results, because agents that read code
// through shell commands never load them. Put domain rules in the owning
// docs/ contract. Raise a budget only with evidence that the added text
// changes agent results.
export const RootInstructionBudgetBytes = 6 * 1024;
export const ScopedInstructionBudgetBytes = 0;

// License zones. Source under these directories is FSL-1.1-ALv2; all other
// repository source is Apache-2.0.
export const FslDirectories = Object.freeze([
  "servers/",
  "cmds/ownsand-agent/",
  "cmds/ownsand-guest/",
]);

export const SpdxLicense = Object.freeze({
  Apache: "Apache-2.0",
  Fsl: "FSL-1.1-ALv2",
});

// The release signing step runs these packages next to the release signing
// key, so they and the repository packages that they import may import only
// the standard library.
export const StandardLibraryOnlyPackages = Object.freeze([
  "cmds/ownsand-agent/release-manifest",
  "cmds/ownsand-agent/internal/releasekeys",
]);

// SQL migrations that a server embeds for goose.
const ServerMigrationPattern =
  /^servers\/[^/]+\/internal\/db\/migrations\/[^/]+\.sql$/;

// Migrations that reached `main` with a down section. A migration on `main` is
// never edited, so these files keep it. Do not add a file to this list.
export const LegacyGooseDownMigrations = Object.freeze([
  "servers/sandrun-api/internal/db/migrations/00026_github_runner_registration_group.sql",
  "servers/sandrun-api/internal/db/migrations/00027_github_runner_label_stale.sql",
  "servers/sandrun-api/internal/db/migrations/00029_dev_session_profile_snapshot.sql",
]);

// Source files that carry an SPDX header, by extension.
const SpdxExtensions = new Set([
  ".go",
  ".rs",
  ".ts",
  ".tsx",
  ".mts",
  ".cts",
  ".js",
  ".mjs",
  ".cjs",
  ".sh",
  ".proto",
  ".css",
  ".h",
  ".m",
]);

// The license identifier at the start of a comment, after its comment marker.
const SpdxHeaderPattern =
  /^\s*(?:\/\/[/!]*|\/\*[*!]*|#+|\*)?\s*SPDX-License-Identifier:\s*([A-Za-z0-9.+-]+)/;

// Generated files that carry no header of their own.
const GeneratedSourcePattern = /(\.pb\.go|\.connect\.go|_pb\.ts)$/;

// Comments in source code, on their own line or after code, are checked for
// Hangul, kana and Han characters. String literals are not checked, because
// localization fixtures need non-English text.
const CommentExtensions = new Set([
  ".go",
  ".rs",
  ".ts",
  ".tsx",
  ".mts",
  ".cts",
  ".js",
  ".mjs",
  ".cjs",
  ".sh",
  ".proto",
  ".css",
  ".h",
  ".m",
]);
const NonEnglishScriptPattern =
  /[\p{Script=Hangul}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Han}]/u;

// Top-level directories whose children are components that a project index
// or a repository contract must name.
const ComponentRoots = Object.freeze([
  "apps/",
  "cmds/",
  "crates/",
  "go/",
  "internal/",
  "oss/",
  "packages/",
  "protos/delino/",
  "servers/",
]);

const DocsFileNamePattern =
  /^(README|project-template|domain-template|repository-defaults|project-[a-z0-9-]+|(apps|cmds|servers|crates|protos|packages)-[a-z0-9-]+|repository-[a-z0-9-]+-contract)\.md$/;

const IssueReferencePatterns = Object.freeze([
  /\b(?:ENG|AI)-\d+\b/,
  /github\.com\/delinoio\/mono\/(?:pull|issues)\/\d+/,
  /linear\.app\/delinoio\/issue\//,
]);

export function extensionOf(path) {
  const base = posix.basename(path);
  const dot = base.lastIndexOf(".");
  return dot > 0 ? base.slice(dot) : "";
}

export function licenseZone(path) {
  return FslDirectories.some((directory) => path.startsWith(directory))
    ? SpdxLicense.Fsl
    : SpdxLicense.Apache;
}

// Whether the working tree has a file or a symbolic link at `path`. `lstat`
// does not follow a link, so a link with a missing target counts. A directory
// means that the listed file was replaced.
function hasEntry(path) {
  try {
    return !lstatSync(path).isDirectory();
  } catch (error) {
    if (error.code === "ENOENT" || error.code === "ENOTDIR") return false;
    throw error;
  }
}

// The repository view that the rules read. Tests build one over a fixture
// repository with `loadRepository`.
// With `untracked`, files that Git does not track yet but does not ignore
// count as repository files too, so a check before a commit sees new files.
// Tracked files that were deleted from the working tree are left out in both
// modes. `entries` holds every other listed path, for rules that read no
// content. `files` and `tracked` hold only the entries that have content, so
// they leave out symbolic links with a missing target.
export function loadRepository(root, { untracked = false } = {}) {
  const run = (args, input) =>
    execFileSync("git", args, {
      cwd: root,
      encoding: "utf8",
      input,
      maxBuffer: 256 * 1024 * 1024,
    });
  const listed = untracked
    ? run(["ls-files", "-z", "--cached", "--others", "--exclude-standard"])
    : run(["ls-files", "-z"]);
  const entries = [...new Set(listed.split("\0").filter(Boolean))].filter(
    (path) => hasEntry(join(root, path)),
  );
  const files = entries.filter((path) => existsSync(join(root, path)));
  const tracked = new Set(files);
  const cache = new Map();
  const read = (path) => {
    if (!cache.has(path)) {
      cache.set(path, readFileSync(join(root, path), "utf8"));
    }
    return cache.get(path);
  };
  const lfsFiles = (paths) => {
    if (paths.length === 0) return new Set();
    const output = run(
      ["check-attr", "-z", "--stdin", "filter"],
      `${paths.join("\0")}\0`,
    );
    const fields = output.split("\0");
    const result = new Set();
    for (let index = 0; index + 2 < fields.length; index += 3) {
      if (fields[index + 2] === "lfs") result.add(fields[index]);
    }
    return result;
  };
  // The mode that the Git index records for a path, or null when it has none.
  const indexMode = (path) => {
    const entry = run(["ls-files", "-z", "--stage", "--", path])
      .split("\0")
      .find((line) => line.endsWith(`\t${path}`));
    return entry ? entry.slice(0, entry.indexOf(" ")) : null;
  };
  return { root, entries, files, tracked, read, lfsFiles, indexMode };
}

function problem(rule, path, message) {
  return { rule, path, message };
}

// Directory names of imported skills, from the root `skills-lock.json`.
export function importedSkillNames(repo) {
  if (!repo.tracked.has("skills-lock.json")) return new Set();
  const lock = JSON.parse(repo.read("skills-lock.json"));
  return new Set(Object.keys(lock.skills ?? {}));
}

function isImportedSkillPath(path, imported) {
  const match = /^\.agents\/skills\/([^/]+)\//.exec(path);
  return match !== null && imported.has(match[1]);
}

// Instruction and documentation Markdown that this repository owns: every
// `AGENTS.md`, `docs/*.md` and the files of repository-owned skills.
export function ownedAgentText(repo) {
  const imported = importedSkillNames(repo);
  return repo.files.filter(
    (path) =>
      path.endsWith(".md") &&
      !isImportedSkillPath(path, imported) &&
      (posix.basename(path) === "AGENTS.md" ||
        /^docs\/[^/]+\.md$/.test(path) ||
        path.startsWith(".agents/skills/")),
  );
}

export function checkClaudeInstructionFiles(repo) {
  return repo.entries
    .filter((path) => /(^|\/)(CLAUDE|CLAUDE\.local)\.md$/.test(path))
    .map((path) =>
      problem(
        RuleKind.ClaudeInstructionFile,
        path,
        "Claude Code ignores AGENTS.md next to or below a CLAUDE.md; put instructions in AGENTS.md",
      ),
    );
}

// Git index mode of a symbolic link.
const SymlinkMode = "120000";

// The target of the symbolic link at `path` in the worktree, or null when the
// path is missing or is not a link.
function linkTarget(repo, path) {
  const absolute = join(repo.root, path);
  let stats;
  try {
    stats = lstatSync(absolute);
  } catch {
    return null;
  }
  // Windows stores the separators of a link target as `\`.
  if (stats.isSymbolicLink()) {
    return readlinkSync(absolute).split(sep).join("/");
  }
  // A checkout without symlink support (`core.symlinks=false`, common with Git
  // for Windows) writes a link as a regular file that holds the target. Only
  // the index mode distinguishes it from a regular file.
  if (stats.isFile() && repo.indexMode(path) === SymlinkMode) {
    return readFileSync(absolute, "utf8");
  }
  return null;
}

export function checkClaudeSkillsLink(repo) {
  const path = ".claude/skills";
  if (!existsSync(join(repo.root, ".agents/skills"))) return [];
  return linkTarget(repo, path) === "../.agents/skills"
    ? []
    : [
        problem(
          RuleKind.ClaudeSkillsLink,
          path,
          "must be a symbolic link to ../.agents/skills; edit skills only in .agents/skills/",
        ),
      ];
}

export function checkTrackedDist(repo) {
  return repo.entries
    .filter((path) => /(^|\/)dist\//.test(path))
    .map((path) =>
      problem(
        RuleKind.TrackedDist,
        path,
        "dist directories are generated output; remove the file from Git",
      ),
    );
}

// One character of a `.gitattributes` pattern. Git LFS writes a space as
// `[[:space:]]` and escapes glob characters and `\` with a backslash.
const AttributePatternToken = /(\[\[:space:\]\])|\\([\s\S])|([*?[])|([\s\S])/gu;

// Single-character escapes of a C-style quoted `.gitattributes` pattern.
const CEscapes = Object.freeze({
  a: "\x07",
  b: "\b",
  f: "\f",
  n: "\n",
  r: "\r",
  t: "\t",
  v: "\v",
  '"': '"',
  "\\": "\\",
});

// The text of a quoted pattern. Git writes other bytes as octal escapes of
// their UTF-8 encoding.
function unquotePattern(text) {
  return text.replace(/((?:\\[0-7]{3})+)|\\(.)/g, (match, octal, escaped) =>
    octal
      ? Buffer.from(
          octal
            .split("\\")
            .slice(1)
            .map((byte) => Number.parseInt(byte, 8)),
        ).toString("utf8")
      : (CEscapes[escaped] ?? match),
  );
}

// Whether the pattern names the path `relative` without a wildcard. A leading
// `/` only anchors the pattern to the directory of its file.
function namesPath(pattern, relative) {
  const tokens = [
    ...pattern.replace(/^\//, "").matchAll(AttributePatternToken),
  ];
  const characters = [...relative];
  return (
    tokens.length === characters.length &&
    tokens.every(([, space, escaped, wildcard, literal], index) =>
      space
        ? /[ \t\n\v\f\r]/.test(characters[index])
        : !wildcard && (escaped ?? literal) === characters[index],
    )
  );
}

// Whether a `.gitattributes` line of the repository names `path` itself and
// sets `filter=lfs`. `git check-attr` does not say which pattern matched, so a
// wildcard line and an exact-path line give it the same result.
function hasExactLfsEntry(repo, path) {
  const segments = path.split("/");
  return segments.some((_, depth) => {
    const directory = segments
      .slice(0, depth)
      .map((segment) => `${segment}/`)
      .join("");
    const file = `${directory}.gitattributes`;
    // Git does not follow a `.gitattributes` symbolic link.
    if (!repo.tracked.has(file)) return false;
    if (!lstatSync(join(repo.root, file)).isFile()) return false;
    return repo
      .read(file)
      .replace(/^\uFEFF/, "")
      .split("\n")
      .some((line) => {
        const text = line.replace(/^[ \t\r]+/, "");
        if (text.startsWith("#")) return false;
        const quoted = /^"((?:\\.|[^"\\])*)"(.*)/s.exec(text);
        const [, pattern, attributes] =
          quoted ?? /^([^ \t\r]*)(.*)/s.exec(text);
        return (
          attributes.split(/[ \t\r]+/).includes("filter=lfs") &&
          namesPath(
            quoted ? unquotePattern(pattern) : pattern,
            path.slice(directory.length),
          )
        );
      });
  });
}

export function checkLargeFiles(repo) {
  const large = repo.files.filter((path) => {
    try {
      const stat = lstatSync(join(repo.root, path));
      return stat.isFile() && stat.size >= LfsThresholdBytes;
    } catch {
      return false;
    }
  });
  const lfs = repo.lfsFiles(large);
  return large
    .filter((path) => !lfs.has(path) || !hasExactLfsEntry(repo, path))
    .map((path) =>
      problem(
        RuleKind.LargeFileWithoutLfs,
        path,
        `files of ${LfsThresholdBytes} bytes or more need an exact-path Git LFS attribute in .gitattributes`,
      ),
    );
}

export function checkGoModules(repo) {
  return repo.entries
    .filter((path) => /(^|\/)go\.(mod|work)$/.test(path) && path !== "go.mod")
    .map((path) =>
      problem(
        RuleKind.NestedGoModule,
        path,
        `all Go code belongs to the root module ${GoModulePath}; remove this file`,
      ),
    );
}

// A TOML string (multi-line forms first) or a comment. Matching both in one
// pass keeps a `#` inside a string from starting a comment, and a quote or
// bracket inside a comment from being read as TOML.
const TomlStringOrComment =
  /("""(?:\\[\s\S]|[^\\])*?"""(?!")|'''[\s\S]*?'''(?!')|"(?:\\.|[^"\\\n])*"|'[^'\n]*')|#.*/g;

// The manifest without its TOML comments, so that the Cargo checks below read
// only active TOML.
function stripTomlComments(text) {
  return text.replace(TomlStringOrComment, (_, string) => string ?? "");
}

// Reads the `members` array of the `[workspace]` table of a Cargo manifest.
export function cargoWorkspaceMembers(manifest) {
  const text = stripTomlComments(manifest);
  const table = /^\[workspace\]\s*$([\s\S]*?)(?=^\[|(?![\s\S]))/m.exec(text);
  if (!table) return null;
  const members = /^members\s*=\s*\[([\s\S]*?)\]/m.exec(table[1]);
  if (!members) return [];
  return [...members[1].matchAll(/"([^"]+)"|'([^']+)'/g)].map(
    (match) => match[1] ?? match[2],
  );
}

export function checkCargoWorkspace(repo) {
  if (!repo.tracked.has("Cargo.toml")) return [];
  const members = new Set(cargoWorkspaceMembers(repo.read("Cargo.toml")) ?? []);
  const problems = [];
  for (const path of repo.files) {
    if (!path.endsWith("/Cargo.toml")) continue;
    const text = stripTomlComments(repo.read(path));
    const directory = posix.dirname(path);
    if (/^\[workspace\]\s*$/m.test(text)) {
      problems.push(
        problem(
          RuleKind.CargoWorkspaceMember,
          path,
          "nested Cargo workspaces are not allowed; use the root workspace",
        ),
      );
    }
    if (/^\[package\]\s*$/m.test(text) && !members.has(directory)) {
      problems.push(
        problem(
          RuleKind.CargoWorkspaceMember,
          path,
          `add "${directory}" to the members of the root Cargo.toml workspace`,
        ),
      );
    }
  }
  for (const member of members) {
    if (!repo.tracked.has(`${member}/Cargo.toml`)) {
      problems.push(
        problem(
          RuleKind.CargoWorkspaceMember,
          "Cargo.toml",
          `workspace member ${member} has no tracked Cargo.toml; add planned crates only when the skeleton exists`,
        ),
      );
    }
  }
  return problems;
}

export function checkSecretConfigFiles(repo) {
  const problems = [];
  for (const path of repo.entries) {
    const base = posix.basename(path);
    if (path === ".env.example") {
      problems.push(
        problem(
          RuleKind.SecretConfigFile,
          path,
          "do not add a root environment example; keep .env.example next to the service that reads it",
        ),
      );
    } else if (
      (base.startsWith(".env") && base !== ".env.example") ||
      base === ".infisical.yaml" ||
      base === ".infisical.json" ||
      /(^|\/)\.dev-environment\//.test(path)
    ) {
      problems.push(
        problem(
          RuleKind.SecretConfigFile,
          path,
          "local environment and Infisical project files must stay uncommitted",
        ),
      );
    }
  }
  return problems;
}

// Relative Markdown link targets of a document: the destinations of inline
// links and of link reference definitions, without code spans and code blocks.
export function markdownLinks(text) {
  const paragraphs = [];
  // A setext heading must not add a second copy of its links.
  const body = stripLiteralBlocks(text, { paragraphs, setextAsAtx: false });
  // An escape keeps its backtick from opening a code span.
  const prose = body.replace(headingLiteral, (literal) =>
    literal.startsWith("\\") ? literal : "",
  );
  const targets = [...prose.matchAll(inlineLink)].map((match) => match[1]);
  // Definitions stand at the start of a paragraph, one after another.
  for (const lines of paragraphs) {
    const paragraph = lines.join("\n");
    linkDefinitionBlock.lastIndex = 0;
    let definition;
    while ((definition = linkDefinitionBlock.exec(paragraph))) {
      targets.push(definition[1]);
    }
  }
  return targets
    .map((target) => target.replace(/^<(.*)>$/, "$1"))
    .filter((target) => !/^[a-z][a-z0-9+.-]*:/i.test(target));
}

const blockquoteMarker = /^ {0,3}> ?/;
// A list marker with the spaces up to its content.
const listMarker = /^ {0,3}(?:[-+*]|(\d{1,9})[.)])(?: +|$)/;
const thematicBreak = /^ {0,3}([-*_])(?: *\1){2,} *$/;
// A backtick after three backticks makes the line a code span instead.
const fenceOpener = /^ {0,3}(`{3,}(?=[^`]*$)|~{3,})/;
const atxHeading = /^ {0,3}#{1,6}(?: |$)/;
const setextUnderline = /^ {0,3}(?:-+|=+) *$/;
// The lines that make a paragraph something else than the content of a setext
// heading: the delimiter row of a GFM table, a footnote definition and a link
// reference definition.
const tableDelimiter = /^\|?(?: *:?-+:? *(?:\||$))+$/;
const footnoteDefinition = /^\[\^[^\]\s]+\]:/;
const linkDefinition =
  /^\[(?:\\.|[^\[\]\\])+\]: *(?:<[^<>]*>|\S+)(?: +(?:"[^"]*"|'[^']*'|\([^()]*\)))?$/;
// A link reference definition at a position of a paragraph, with its
// destination as the group. The destination and the title can each start on the
// next line. A label that starts with `^` is a footnote.
const linkDefinitionBlock =
  /\[(?!\^)(?:\\.|[^\[\]\\])+\]:[ \t]*\n?[ \t]*(<[^<>\n]*>|[^\s<]\S*)(?:(?:[ \t]+|[ \t]*\n)(?:"[^"]*"|'[^']*'|\([^()]*\)))?[ \t]*(?:\n|$)/y;
// The raw HTML blocks of CommonMark with the line that ends each. Without an
// end pattern a blank line ends the block.
const htmlBlocks = [
  {
    start: /^ {0,3}<(?:pre|script|style|textarea)(?:[ >]|$)/i,
    end: /<\/(?:pre|script|style|textarea)>/i,
  },
  { start: /^ {0,3}<!--/, end: /-->/ },
  { start: /^ {0,3}<\?/, end: /\?>/ },
  { start: /^ {0,3}<![a-z]/i, end: />/ },
  { start: /^ {0,3}<!\[CDATA\[/, end: /\]\]>/ },
  {
    start:
      /^ {0,3}<\/?(?:address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?: |\/?>|$)/i,
  },
];
// A line with one other complete tag also starts a block, but it cannot
// interrupt a paragraph.
const htmlTagLine = {
  start:
    /^ {0,3}(?:<(?!(?:pre|script|style|textarea)[ />])[a-z][a-z0-9-]*(?: +[a-z_:][\w.:-]*(?: *= *(?:[^ "'=<>`]+|'[^']*'|"[^"]*"))?)* *\/?>|<\/[a-z][a-z0-9-]* *>) *$/i,
};
// The lines that end a paragraph instead of continuing it.
const blockStarts = [
  blockquoteMarker,
  listMarker,
  thematicBreak,
  fenceOpener,
  atxHeading,
  ...htmlBlocks.map((block) => block.start),
];

// The text of a setext heading over these paragraph lines, or "" when an
// underline below them makes no heading.
function setextTitle(lines) {
  if (
    lines.some((line) => footnoteDefinition.test(line)) ||
    lines.some(
      (line, i) => i && line.includes("|") && tableDelimiter.test(line),
    )
  ) {
    return "";
  }
  let start = 0;
  while (start < lines.length && linkDefinition.test(lines[start])) start += 1;
  // GitHub drops the line breaks of a heading from its anchor.
  return lines.slice(start).join("");
}

// Removes fenced and indented code blocks, indents raw HTML lines so that they
// keep their anchors but define no heading, and adds an ATX line before each
// top-level setext heading. A closing fence repeats the
// opening character at least as often. A fenced block without one runs to the
// end of its list item or blockquote, and otherwise of the document. Only as
// much of the CommonMark block structure is tracked as decides those
// boundaries. `paragraphs` receives the lines of each paragraph without their
// container markers.
function stripLiteralBlocks(
  text,
  { paragraphs = [], setextAsAtx = true } = {},
) {
  const kept = [];
  // The open containers, outermost first: 0 for a blockquote, otherwise the
  // content column of a list item.
  const containers = [];
  let fence = null;
  let html = null;
  let paragraph = false;
  // Whether the innermost list item has no content yet.
  let emptyItem = false;
  // The lines of the open paragraph, and where it starts in `kept`.
  let title = [];
  let titleStart = 0;
  const lines = text.split(/\r?\n/);
  // GitHub renders front matter as a table, so no line in it is underlined.
  const frontMatterEnd =
    /^--- *$/.test(lines[0]) && lines[1]?.trim()
      ? lines.findIndex((line, i) => i > 0 && /^--- *$/.test(line))
      : -1;
  for (const [index, line] of lines.entries()) {
    // Tabs advance to the next multiple of four columns.
    let rest = line.replace(/([^\t]*)\t/g, (_, before) =>
      before.padEnd(before.length + 4 - (before.length % 4)),
    );
    // Such an item ends at a blank line.
    if (emptyItem && rest.trim() === "") containers.pop();
    emptyItem = false;
    let matched = 0;
    for (const column of containers) {
      if (column === 0) {
        const marker = blockquoteMarker.exec(rest);
        if (!marker) break;
        rest = rest.slice(marker[0].length);
      } else {
        if (rest.trim() !== "" && rest.search(/\S/) < column) break;
        rest = rest.slice(column);
      }
      matched += 1;
    }
    if (matched < containers.length) {
      // A plain line continues the paragraph of a container without its
      // marker or indentation.
      if (
        paragraph &&
        rest.trim() !== "" &&
        !blockStarts.some((pattern) => pattern.test(rest))
      ) {
        title.push(rest.trim());
        kept.push(line);
        continue;
      }
      containers.length = matched;
      fence = null;
      html = null;
      paragraph = false;
    }
    if (fence) {
      const close = /^ {0,3}(`{3,}|~{3,}) *$/.exec(rest)?.[1];
      if (close?.startsWith(fence)) fence = null;
      continue;
    }
    if (html) {
      // A fence-like line in raw HTML opens nothing.
      if (html.end ? html.end.test(rest) : rest.trim() === "") html = null;
      kept.push(` ${line}`);
      continue;
    }
    // Containers that start on this line, in any order of nesting.
    for (;;) {
      const quote = blockquoteMarker.exec(rest);
      if (quote) {
        containers.push(0);
        rest = rest.slice(quote[0].length);
      } else {
        const item = !thematicBreak.test(rest) && listMarker.exec(rest);
        if (!item) break;
        const [prefix, number] = item;
        const empty = prefix.length === rest.length;
        // Neither an empty item nor a list from another number than 1 can
        // interrupt a paragraph.
        if (paragraph && (empty || (number && Number(number) !== 1))) break;
        // After five or more spaces the content is indented code, which
        // starts one column after the marker.
        const markerEnd = prefix.trimEnd().length;
        const column =
          empty || prefix.length - markerEnd > 4
            ? markerEnd + 1
            : prefix.length;
        containers.push(column);
        rest = rest.slice(column);
        emptyItem = empty;
      }
      paragraph = false;
    }
    const opener = fenceOpener.exec(rest)?.[1];
    if (opener) {
      fence = opener;
      paragraph = false;
      continue;
    }
    if (!paragraph && /^ {4}/.test(rest) && rest.trim() !== "") continue;
    const block =
      htmlBlocks.find(({ start }) => start.test(rest)) ??
      (!paragraph && htmlTagLine.start.test(rest) ? htmlTagLine : null);
    if (block) {
      html = block.end?.test(rest) ? null : block;
      paragraph = false;
      kept.push(line);
      continue;
    }
    if (!paragraph) {
      title = [];
      paragraphs.push(title);
      titleStart = kept.length;
    }
    const underline = paragraph && setextUnderline.test(rest);
    // Like the ATX headings, only headings outside lists and blockquotes count.
    if (
      setextAsAtx &&
      underline &&
      containers.length === 0 &&
      index > frontMatterEnd
    ) {
      const heading = setextTitle(title);
      // The closing `#` keeps a `#` at the end of the text.
      if (heading) kept.splice(titleStart, 0, `# ${heading} #`);
    }
    title.push(rest.trim());
    paragraph =
      rest.trim() !== "" &&
      !underline &&
      !atxHeading.test(rest) &&
      !thematicBreak.test(rest);
    // Up to three spaces can precede an ATX heading. Remove them here, where
    // the containers are known, so that a heading that is indented only as the
    // content of a list item still does not count.
    const indentedHeading =
      containers.length === 0 &&
      index > frontMatterEnd &&
      atxHeading.test(rest);
    kept.push(indentedHeading ? line.replace(/^ +/, "") : line);
  }
  return kept.join("\n");
}

// A backslash escape, a code span or a backtick run that opens none. Their
// content is never link syntax.
const headingLiteral = /\\[!-/:-@[-`{-~]|(`+)(?:.*?[^`]\1(?!`))?/g;
// One character of a bare destination, or a group in balanced parentheses, to
// the three levels of nesting that CommonMark requires at least.
let destinationPart = String.raw`(?:\\\S|[^\s()\\])`;
for (let level = 0; level < 3; level += 1) {
  destinationPart = String.raw`(?:\\\S|[^\s()\\]|\(${destinationPart}*\))`;
}
// An inline destination with an optional title, in its parentheses. The group
// is the destination, which is bare or stands in angle brackets.
const linkDestination = String.raw`\(\s*(<[^<>\n]*>|(?!<)${destinationPart}*)(?:\s+(?:"[^"]*"|'[^']*'|\([^()]*\)))?\s*\)`;
const inlineLink = new RegExp(String.raw`\]${linkDestination}`, "g");
const headingImage = new RegExp(
  String.raw`!\[(?:[^\[\]]|\[[^\[\]]*\])*\]${linkDestination}`,
  "g",
);
// Links do not nest: in `[[a](b)](c)` only the inner one is a link.
const headingLink = new RegExp(
  String.raw`\[((?:[^\[\]]|\[[^\[\]]*\](?!\())*)\]${linkDestination}`,
  "g",
);

// The source of a heading with every inline link reduced to its link text and
// every image removed, as GitHub builds the anchor from the rendered text,
// which holds no alternative text of images.
function withoutLinkSyntax(heading) {
  const literals = [];
  return heading
    .replace(headingLiteral, (literal) => `\0${literals.push(literal) - 1}\0`)
    .replace(headingImage, "")
    .replace(headingLink, "$1")
    .replace(/\0(\d+)\0/g, (_, index) => literals[index]);
}

// GitHub heading anchors plus explicit HTML anchors of a document.
export function markdownAnchors(text) {
  const anchors = new Set();
  // Every taken heading anchor, with the last number tried for it as a base.
  const counts = new Map();
  const body = stripLiteralBlocks(text);
  for (const match of body.matchAll(/^#{1,6}\s+(.*?)\s*#*\s*$/gm)) {
    const slug = withoutLinkSyntax(match[1].trim())
      .toLowerCase()
      .replace(/<[^>]+>/g, "")
      .replace(/[^\p{L}\p{N}\s_-]/gu, "")
      .replace(/\s/g, "-");
    // Number the heading until the anchor is free, as GitHub does: an earlier
    // heading can already own the slug or one of its numbered variants.
    let anchor = slug;
    while (counts.has(anchor)) {
      const count = counts.get(slug) + 1;
      counts.set(slug, count);
      anchor = `${slug}-${count}`;
    }
    counts.set(anchor, 0);
    anchors.add(anchor);
  }
  // HTML tag and attribute names ignore case, and either quote can hold the
  // value.
  for (const match of body.matchAll(
    /<a\s+(?:name|id)=(?:"([^"]+)"|'([^']+)')/gi,
  )) {
    anchors.add(match[1] ?? match[2]);
  }
  return anchors;
}

// The repository path that a link in `document` reaches with the file part
// `file`, which has no percent escapes. As on GitHub, a destination that starts
// with `/` is relative to the repository root, not to the directory of the
// document. The root itself is `.` or `./`.
function resolveLinkPath(document, file) {
  if (file === "") return document;
  return posix.normalize(
    file.startsWith("/")
      ? `.${file}`
      : posix.join(posix.dirname(document), file),
  );
}

export function checkMarkdownLinks(repo) {
  const problems = [];
  const anchorCache = new Map();
  const anchorsOf = (path) => {
    if (!anchorCache.has(path))
      anchorCache.set(path, markdownAnchors(repo.read(path)));
    return anchorCache.get(path);
  };
  for (const path of ownedAgentText(repo)) {
    for (const target of markdownLinks(repo.read(path))) {
      const hash = target.indexOf("#");
      const file = hash === -1 ? target : target.slice(0, hash);
      let decodedFile;
      let anchor;
      try {
        decodedFile = decodeURIComponent(file);
        anchor = hash === -1 ? "" : decodeURIComponent(target.slice(hash + 1));
      } catch (error) {
        if (!(error instanceof URIError)) throw error;
        problems.push(
          problem(
            RuleKind.MarkdownLink,
            path,
            `link target ${target} has a malformed percent escape; write a literal % as %25`,
          ),
        );
        continue;
      }
      const resolved = resolveLinkPath(path, decodedFile);
      // The repository root is not a prefix of any listed path, so `/` needs
      // its own existence case, as does a relative path that ends at the root.
      const exists =
        resolved === "./" ||
        resolved === "." ||
        repo.tracked.has(resolved) ||
        repo.files.some((candidate) =>
          candidate.startsWith(`${resolved.replace(/\/$/, "")}/`),
        );
      if (!exists) {
        problems.push(
          problem(
            RuleKind.MarkdownLink,
            path,
            `link target ${target} does not exist`,
          ),
        );
        continue;
      }
      if (
        anchor !== "" &&
        resolved.endsWith(".md") &&
        !anchorsOf(resolved).has(anchor)
      ) {
        problems.push(
          problem(
            RuleKind.MarkdownLink,
            path,
            `link target ${target} has no such heading`,
          ),
        );
      }
    }
  }
  return problems;
}

export function checkDocsCatalog(repo) {
  const problems = [];
  const docs = repo.entries.filter((path) => /^docs\/[^/]+$/.test(path));
  // The documents that the catalog links reach, however the path is written.
  const catalog = new Set();
  if (repo.tracked.has("docs/README.md")) {
    for (const target of markdownLinks(repo.read("docs/README.md"))) {
      try {
        const file = decodeURIComponent(target.split("#")[0]);
        catalog.add(resolveLinkPath("docs/README.md", file));
      } catch (error) {
        // The relative-link check reports the malformed escape.
        if (!(error instanceof URIError)) throw error;
      }
    }
  }
  for (const path of docs) {
    const name = posix.basename(path);
    if (!DocsFileNamePattern.test(name)) {
      problems.push(
        problem(
          RuleKind.DocsFileName,
          path,
          "name documents project-<id>.md, <domain>-<component>-<contract>.md with an apps, cmds, servers, crates, protos or packages domain, or repository-<topic>-contract.md",
        ),
      );
    }
    if (name !== "README.md" && !catalog.has(path)) {
      problems.push(
        problem(
          RuleKind.DocsCatalog,
          path,
          "add a link to this document in docs/README.md",
        ),
      );
    }
  }
  return problems;
}

// Every component directory must be named by a project index or a repository
// contract, so that agents and people can find its owning contract.
export function checkComponentRegistration(repo) {
  const registry = repo.files
    .filter((path) => /^docs\/(project-|repository-)[^/]+\.md$/.test(path))
    .map((path) => repo.read(path))
    .join("\n");
  const components = new Set();
  for (const path of repo.entries) {
    for (const root of ComponentRoots) {
      if (!path.startsWith(root)) continue;
      const rest = path.slice(root.length).split("/");
      if (rest.length > 1 && !rest[0].startsWith("."))
        components.add(`${root}${rest[0]}`);
    }
  }
  const problems = [];
  for (const component of [...components].sort()) {
    if (!/^[a-z0-9][a-z0-9-]*$/.test(posix.basename(component))) {
      problems.push(
        problem(
          RuleKind.ComponentName,
          component,
          "use a lowercase kebab-case directory name",
        ),
      );
    }
    const escaped = component.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const mention = new RegExp(
      `(^|[^\\w./-])(${GoModulePath.replace(/[./]/g, "\\$&")}/)?${escaped}(?![\\w-])`,
      "m",
    );
    if (!mention.test(registry)) {
      problems.push(
        problem(
          RuleKind.UnregisteredComponent,
          component,
          "name this directory in its docs/project-<id>.md index or owning repository contract",
        ),
      );
    }
  }
  return problems;
}

export function checkWorkspacePackageNames(repo) {
  const problems = [];
  for (const path of repo.files) {
    if (!/^(apps|servers)\/[^/]+\/package\.json$/.test(path)) continue;
    const expected = `@${posix.dirname(path)}`;
    if (JSON.parse(repo.read(path))?.name !== expected) {
      problems.push(
        problem(
          RuleKind.WorkspacePackageName,
          path,
          `set the package name to ${expected}`,
        ),
      );
    }
  }
  return problems;
}

// `.mcp.json` and `.codex/config.toml` run the root `e2e`, and that server
// loads the config of an app, so both must be the same version.
// The Go tests of a server package run in the go-test CI job, so the CI
// workspace job runs only `test:non-go`. Local runs use `test`. The two stay
// equal only if `test` is the Go command and `test:non-go`, or CI would skip a
// test that `pnpm test` runs.
export const ServerGoTestCommand = "go test -count=1 ./...";

export function checkServerTestScripts(repo) {
  const problems = [];
  for (const path of repo.files) {
    if (!/^servers\/[^/]+\/package\.json$/.test(path)) continue;
    const scripts = JSON.parse(repo.read(path)).scripts ?? {};
    const commands = scripts.test?.split(" && ") ?? [];
    const rest = commands.filter((command) => command !== ServerGoTestCommand);
    if (
      commands.length - rest.length > 1 ||
      rest.some((command) => command.includes("go test")) ||
      (scripts["test:non-go"] ?? "") !== rest.join(" && ")
    ) {
      problems.push(
        problem(
          RuleKind.ServerTestScript,
          path,
          `\`test\` must be \`${ServerGoTestCommand}\` and the commands of \`test:non-go\`, joined with \`&&\`; CI runs only \`test:non-go\``,
        ),
      );
    }
  }
  return problems;
}

export function checkE2eVersions(repo) {
  const versionOf = (path) =>
    repo.tracked.has(path)
      ? JSON.parse(repo.read(path))?.devDependencies?.e2e
      : undefined;
  const rootVersion = versionOf("package.json");
  return repo.files.flatMap((path) => {
    if (!/^apps\/[^/]+\/package\.json$/.test(path)) return [];
    const version = versionOf(path);
    return version === undefined || version === rootVersion
      ? []
      : [
          problem(
            RuleKind.E2eVersion,
            path,
            `devDependencies.e2e is ${version}, but the root package.json has ${rootVersion ?? "none"}; pin the same version in both`,
          ),
        ];
  });
}

// The release workflow copies the `package.json` version of a native app to its
// Cargo and Tauri files, and the stores derive their build numbers from it.
export function checkNativeVersions(repo) {
  if (!repo.files.some((path) => path.endsWith("/src-tauri/tauri.conf.json"))) {
    return [];
  }
  try {
    checkNativeVersionFiles(repo.root);
    return [];
  } catch (error) {
    if (!(error instanceof NativeVersionError)) throw error;
    return [problem(RuleKind.NativeVersion, "apps", error.message)];
  }
}

export function checkIssueReferences(repo) {
  const problems = [];
  for (const path of ownedAgentText(repo)) {
    const lines = repo.read(path).split("\n");
    lines.forEach((line, index) => {
      for (const pattern of IssueReferencePatterns) {
        const match = pattern.exec(line);
        if (match) {
          problems.push(
            problem(
              RuleKind.IssueReference,
              `${path}:${index + 1}`,
              `${match[0]}: describe the requirement instead; keep issue and pull request references in pull requests, Linear and CI records (use ENG-<number> for examples)`,
            ),
          );
        }
      }
    });
  }
  return problems;
}

function frontMatter(text) {
  const match = /^---\r?\n([\s\S]*?)\r?\n---/.exec(text);
  return match ? match[1] : "";
}

// A `key:` line of a block or one-line flow mapping.
const yamlEntryPattern =
  /^(?:"([^"]*)"|'([^']*)'|([^\s"'#{}[\],&*!|>-][^:#{}[\],]*?))\s*:(?:\s+(.*))?$/;

function yamlEntry(text) {
  const match = yamlEntryPattern.exec(text.trim());
  if (!match) return null;
  return {
    key: match[1] ?? match[2] ?? match[3],
    value: (match[4] ?? "").replace(/(^|\s)#.*$/, "").trim(),
  };
}

// The value that `text` sets at `key` of its top-level mapping, or at `child`
// below that key, and "" otherwise. This rule runs without installed packages,
// so it reads only block mappings and, below `key`, a one-line flow mapping
// without nesting. Any other form reads as unset.
function yamlValue(text, key, child) {
  const lines = text.split(/\r?\n/).filter((line) => !/^\s*(#|$)/.test(line));
  const start = lines.findIndex(
    (line) => !line.startsWith(" ") && yamlEntry(line)?.key === key,
  );
  if (start < 0) return "";
  const { value } = yamlEntry(lines[start]);
  if (child === undefined) return value;
  let entries = [];
  if (value === "") {
    const block = lines.slice(start + 1);
    const end = block.findIndex((line) => !line.startsWith(" "));
    const nested = end < 0 ? block : block.slice(0, end);
    const indent = nested[0]?.search(/\S/);
    entries = nested.filter((line) => line.search(/\S/) === indent);
  } else {
    const flow = /^\{([^{}[\]]*)\}$/.exec(value);
    if (flow) entries = flow[1].split(",");
  }
  return (
    entries.map(yamlEntry).find((entry) => entry?.key === child)?.value ?? ""
  );
}

export function checkSkillInvocationPolicy(repo) {
  const imported = importedSkillNames(repo);
  const skills = new Set();
  for (const path of repo.entries) {
    const match = /^\.agents\/skills\/([^/]+)\//.exec(path);
    if (match && !imported.has(match[1])) skills.add(match[1]);
  }
  const problems = [];
  for (const skill of [...skills].sort()) {
    const skillFile = `.agents/skills/${skill}/SKILL.md`;
    const openaiFile = `.agents/skills/${skill}/agents/openai.yaml`;
    if (!repo.tracked.has(skillFile)) {
      problems.push(
        problem(
          RuleKind.SkillInvocationPolicy,
          skillFile,
          "a skill directory needs SKILL.md",
        ),
      );
      continue;
    }
    const claudeExplicit =
      yamlValue(
        frontMatter(repo.read(skillFile)),
        "disable-model-invocation",
      ) === "true";
    const openaiExplicit =
      repo.tracked.has(openaiFile) &&
      yamlValue(
        repo.read(openaiFile),
        "policy",
        "allow_implicit_invocation",
      ) === "false";
    if (claudeExplicit !== openaiExplicit) {
      problems.push(
        problem(
          RuleKind.SkillInvocationPolicy,
          `.agents/skills/${skill}`,
          "a skill that only a human may start sets both `disable-model-invocation: true` in SKILL.md and `policy.allow_implicit_invocation: false` in agents/openai.yaml; a skill that agents may start sets neither",
        ),
      );
    }
  }
  return problems;
}

// The license that the header of a source file declares, or undefined. Only a
// comment in the first five lines is a header, so the same text in a string
// literal or in code does not count.
function spdxHeaderLicense(text, extension) {
  for (const [line, comment] of commentLines(text, extension)) {
    if (line > 5) break;
    const match = SpdxHeaderPattern.exec(comment);
    if (match) return match[1];
  }
  return undefined;
}

export function checkSpdxHeaders(repo) {
  const problems = [];
  for (const path of repo.files) {
    if (
      !SpdxExtensions.has(extensionOf(path)) ||
      GeneratedSourcePattern.test(path)
    )
      continue;
    if (path.startsWith(".agents/skills/")) continue;
    const license = spdxHeaderLicense(repo.read(path), extensionOf(path));
    const expected = licenseZone(path);
    if (license === undefined) {
      problems.push(
        problem(
          RuleKind.SpdxHeader,
          path,
          `add an \`SPDX-License-Identifier: ${expected}\` header comment in the first five lines`,
        ),
      );
    } else if (license !== expected) {
      problems.push(
        problem(
          RuleKind.SpdxHeader,
          path,
          `has ${license} but its directory is ${expected}; moving code between license zones needs an explicit relicensing decision`,
        ),
      );
    }
  }
  return problems;
}

export function checkOssProjects(repo) {
  const problems = [];
  const projects = new Set();
  for (const path of repo.files) {
    const project = /^oss\/([^/]+)\//.exec(path);
    if (!project) continue;
    projects.add(`oss/${project[1]}`);
    if (
      path.endsWith("/package.json") &&
      JSON.parse(repo.read(path)).license !== SpdxLicense.Apache
    ) {
      problems.push(
        problem(
          RuleKind.OssProject,
          path,
          "declare Apache-2.0 in OSS package manifests",
        ),
      );
    }
  }
  for (const project of projects) {
    for (const file of [
      "README.md",
      "LICENSE",
      "NOTICE",
      "packaging/README.md",
    ]) {
      const path = `${project}/${file}`;
      if (!repo.tracked.has(path) || !repo.read(path).trim()) {
        problems.push(
          problem(
            RuleKind.OssProject,
            path,
            "include this file in the independently distributed project",
          ),
        );
      } else if (
        file === "LICENSE" &&
        (!repo.tracked.has("LICENSE-APACHE") ||
          repo.read(path) !== repo.read("LICENSE-APACHE"))
      ) {
        problems.push(
          problem(
            RuleKind.OssProject,
            path,
            "copy the repository Apache-2.0 terms from LICENSE-APACHE",
          ),
        );
      }
    }
  }
  return problems;
}

export function checkFslLicenseCopies(repo) {
  const reference = "servers/LICENSE";
  const summary = "LICENSE-FSL";
  const required = [
    ...FslDirectories.map((directory) => `${directory}LICENSE`),
    summary,
  ];
  // An empty file carries no terms, so it counts as missing.
  const present = new Set(
    required.filter(
      (path) => repo.tracked.has(path) && repo.read(path).trim() !== "",
    ),
  );
  const problems = required
    .filter((path) => !present.has(path))
    .map((path) =>
      problem(
        RuleKind.FslLicenseCopy,
        path,
        "add this file with the complete FSL-1.1-ALv2 terms (see the license contract)",
      ),
    );
  // Without the reference there is nothing to compare with.
  if (!present.has(reference)) return problems;
  const source = repo.read(reference);
  for (const path of required) {
    if (path === reference || path === summary || !present.has(path)) continue;
    if (repo.read(path) !== source) {
      problems.push(
        problem(RuleKind.FslLicenseCopy, path, `must equal ${reference}`),
      );
    }
  }
  if (present.has(summary) && !repo.read(summary).endsWith(source)) {
    problems.push(
      problem(
        RuleKind.FslLicenseCopy,
        summary,
        `the text after the scope statement must equal ${reference}`,
      ),
    );
  }
  return problems;
}

// The next run of the text to skip, or the next Go token. Literals and
// identifiers are matched as a whole, so a comment marker in a string literal
// opens no comment.
const GoLexeme =
  /(?<skipped>\/\/[^\n]*|\/\*[\s\S]*?\*\/|[\s;]+)|(?<literal>"(?:\\.|[^"\\\n])*"|`[^`]*`)|[\p{L}_][\p{L}\p{Nd}_]*|[\s\S]/gu;

// The escapes that can write a character of an import path by its code.
const GoCodePointEscape =
  /\\(?:x([\da-fA-F]{2})|u([\da-fA-F]{4})|U(00(?:10|0[\da-fA-F])[\da-fA-F]{4})|([0-7]{3}))/g;

const GoTokenKind = Object.freeze({
  StringLiteral: Symbol("string-literal"),
  Other: Symbol("other"),
});

// The tokens of a Go source file without comments and semicolons, which the
// import declarations do not need. The tokens are read only as they are used.
function* goTokens(text) {
  for (const match of text.matchAll(GoLexeme)) {
    if (match.groups.skipped !== undefined) continue;
    yield {
      kind:
        match.groups.literal === undefined
          ? GoTokenKind.Other
          : GoTokenKind.StringLiteral,
      text: match[0],
    };
  }
}

// The path that the string literal of an import declaration stands for.
function goImportPath(literal) {
  const body = literal.slice(1, -1);
  // A raw string literal has no escapes and drops carriage returns.
  if (literal.startsWith("`")) return body.replaceAll("\r", "");
  return body.replace(GoCodePointEscape, (_, x, u, bigU, octal) =>
    String.fromCodePoint(parseInt(x ?? u ?? bigU ?? octal, octal ? 8 : 16)),
  );
}

// Import paths of a Go source file in source order. Reads only the package
// clause and the import declarations, which precede every other declaration.
export function goImports(text) {
  const tokens = goTokens(text);
  const next = () => tokens.next().value;
  const imports = [];
  let token = next();
  if (token?.text === "package") {
    next();
    token = next();
  }
  while (token?.text === "import") {
    token = next();
    const grouped = token?.text === "(";
    if (grouped) token = next();
    while (token !== undefined && token.text !== ")") {
      // The local name: an identifier, `_` or `.`.
      if (token.kind !== GoTokenKind.StringLiteral) token = next();
      if (token?.kind !== GoTokenKind.StringLiteral) return imports;
      imports.push(goImportPath(token.text));
      token = next();
      if (!grouped) break;
    }
    if (grouped) token = next();
  }
  return imports;
}

export function isStandardLibraryImport(path) {
  return !path.split("/")[0].includes(".");
}

export function checkGoImportBoundaries(repo) {
  const prefix = `${GoModulePath}/`;
  const problems = [];
  // Non-test imports of each repository package directory.
  const packageImports = new Map();
  for (const path of repo.files) {
    if (!path.endsWith(".go")) continue;
    const directory = posix.dirname(path);
    const imports = goImports(repo.read(path));
    if (!path.endsWith("_test.go")) {
      const set = packageImports.get(directory) ?? new Set();
      for (const target of imports) set.add(target);
      packageImports.set(directory, set);
    }
    for (const target of imports) {
      if (!target.startsWith(prefix)) continue;
      const targetDirectory = target.slice(prefix.length);
      if (
        licenseZone(`${directory}/`) === SpdxLicense.Apache &&
        licenseZone(`${targetDirectory}/`) === SpdxLicense.Fsl
      ) {
        problems.push(
          problem(
            RuleKind.GoImportBoundary,
            path,
            `Apache-2.0 code imports FSL-1.1-ALv2 package ${target}; move the shared code to an Apache-2.0 directory`,
          ),
        );
      }
      if (
        directory.startsWith("internal/") &&
        !targetDirectory.startsWith("internal/")
      ) {
        problems.push(
          problem(
            RuleKind.GoImportBoundary,
            path,
            `internal/ packages import only other internal/ packages, the standard library and external modules, not ${target}`,
          ),
        );
      }
    }
  }
  for (const root of StandardLibraryOnlyPackages) {
    const seen = new Set();
    const pending = [...packageImports.keys()].filter(
      (directory) => directory === root || directory.startsWith(`${root}/`),
    );
    while (pending.length > 0) {
      const directory = pending.pop();
      if (seen.has(directory)) continue;
      seen.add(directory);
      for (const target of packageImports.get(directory) ?? []) {
        if (target.startsWith(prefix)) {
          pending.push(target.slice(prefix.length));
        } else if (!isStandardLibraryImport(target)) {
          problems.push(
            problem(
              RuleKind.GoImportBoundary,
              directory,
              `${root} runs next to the release signing key and may reach only the standard library, but this package imports ${target}`,
            ),
          );
        }
      }
    }
  }
  return problems;
}

export function checkNonEnglishComments(repo) {
  const problems = [];
  for (const path of repo.files) {
    if (
      !CommentExtensions.has(extensionOf(path)) ||
      GeneratedSourcePattern.test(path)
    )
      continue;
    const text = repo.read(path);
    // Most files have no such character, so they need no comment scan.
    if (!NonEnglishScriptPattern.test(text)) continue;
    for (const [line, comment] of commentLines(text, extensionOf(path))) {
      if (NonEnglishScriptPattern.test(comment.replace(/`[^`]*`/g, ""))) {
        problems.push(
          problem(
            RuleKind.NonEnglishComment,
            `${path}:${line}`,
            "write comments in English",
          ),
        );
      }
    }
  }
  return problems;
}

// A quoted literal or identifier, or a comment. Matching both in one pass keeps
// a `--` inside quotes from starting a comment.
const SqlQuotedOrCommentPattern =
  /('[^']*'|"[^"]*")|--[^\n]*|\/\*[\s\S]*?\*\//g;

// The SQL text with its comments blanked. Line numbers stay the same.
function withoutSqlComments(text) {
  return text.replace(
    SqlQuotedOrCommentPattern,
    (match, quoted) => quoted ?? match.replace(/[^\n]/g, " "),
  );
}

// A SQL column declaration whose name contains `usd`. It runs over the whole
// file, so line breaks and several declarations on one line do not hide a column.
const SqlMoneyColumnPattern =
  /\b(\w*usd\w*)\s+(bigint|int8|integer|int4|int|smallint|numeric|decimal|real|double\s+precision|float\d*|money|text|varchar|character|char)\b/gi;

// Money is integer micro-USD: protobuf fields and SQL columns whose name
// contains `usd` must be 64-bit integers named `<name>_usd_micros`.
export function checkMoneyFields(repo) {
  const problems = [];
  const report = (path, line, name) =>
    problems.push(
      problem(
        RuleKind.MoneyField,
        `${path}:${line}`,
        `${name}: store money as a signed 64-bit integer named <name>_usd_micros; never use floating point`,
      ),
    );
  for (const path of repo.files) {
    if (path.endsWith(".sql")) {
      // A SQL comment declares no column, but its prose can look like one.
      const text = withoutSqlComments(repo.read(path));
      let line = 1;
      let counted = 0;
      for (const column of text.matchAll(SqlMoneyColumnPattern)) {
        line += text.slice(counted, column.index).split("\n").length - 1;
        counted = column.index;
        const [, name, type] = column;
        if (!/^(bigint|int8)$/i.test(type) || !/_usd_micros$/i.test(name))
          report(path, line, name);
      }
      continue;
    }
    if (!path.endsWith(".proto")) continue;
    const lines = repo.read(path).split("\n");
    lines.forEach((line, index) => {
      const field =
        /^\s*(?:repeated\s+|optional\s+)?([\w.]+)\s+(\w*usd\w*)\s*=\s*\d+/i.exec(
          line,
        );
      if (!field) return;
      const [, type, name] = field;
      // Keep the Gateway v1 name for existing Hybrid clients until v1
      // retires. The type, field number and precision stay fixed.
      const hybridUsage =
        path === "protos/delino/gateway/v1/hybrid.proto" &&
        line.trim() === "int64 micro_usd = 5;" &&
        lines.slice(0, index).findLast((text) => /^(message |})/.test(text)) ===
          "message HybridUsage {";
      if (type !== "int64" || !(/_usd_micros$/.test(name) || hybridUsage))
        report(path, index + 1, name);
    });
  }
  return problems;
}

export function checkAgentInstructionBudget(repo) {
  const imported = importedSkillNames(repo);
  const problems = [];
  for (const path of repo.files) {
    if (
      posix.basename(path) !== "AGENTS.md" ||
      isImportedSkillPath(path, imported)
    )
      continue;
    const size = Buffer.byteLength(repo.read(path));
    const budget =
      path === "AGENTS.md"
        ? RootInstructionBudgetBytes
        : ScopedInstructionBudgetBytes;
    if (size > budget) {
      problems.push(
        problem(
          RuleKind.AgentInstructionBudget,
          path,
          path === "AGENTS.md"
            ? `${size} bytes is over the budget of ${budget}; turn checkable rules into code in scripts/ci/repository-rules.mjs and move reference material to docs/`
            : "scoped AGENTS.md files did not change agent results; put a checkable rule in scripts/ci/repository-rules.mjs and other domain rules in the owning docs/ contract",
        ),
      );
    }
  }
  return problems;
}

// Whether goose reads the line as a down annotation. goose takes a line that
// starts with `--` and holds `+goose`, drops every `--` and that `+goose`, and
// compares the rest without case.
function isGooseDownAnnotation(line) {
  return (
    line.trimStart().startsWith("--") &&
    line.includes("+goose") &&
    line.replaceAll("--", "").replace("+goose", "").trim().toLowerCase() ===
      "down"
  );
}

export function checkGooseDownSections(repo) {
  const problems = [];
  for (const path of repo.files) {
    if (
      !ServerMigrationPattern.test(path) ||
      LegacyGooseDownMigrations.includes(path)
    )
      continue;
    repo
      .read(path)
      .split("\n")
      .forEach((line, index) => {
        if (isGooseDownAnnotation(line)) {
          problems.push(
            problem(
              RuleKind.GooseDownSection,
              `${path}:${index + 1}`,
              "migrations are forward-only; remove the down section and make a later change in a new migration",
            ),
          );
        }
      });
  }
  return problems;
}

export const Rules = Object.freeze([
  checkClaudeInstructionFiles,
  checkClaudeSkillsLink,
  checkTrackedDist,
  checkLargeFiles,
  checkGoModules,
  checkCargoWorkspace,
  checkSecretConfigFiles,
  checkDocsCatalog,
  checkComponentRegistration,
  checkWorkspacePackageNames,
  checkServerTestScripts,
  checkE2eVersions,
  checkNativeVersions,
  checkMarkdownLinks,
  checkIssueReferences,
  checkSkillInvocationPolicy,
  checkSpdxHeaders,
  checkOssProjects,
  checkFslLicenseCopies,
  checkGoImportBoundaries,
  checkNonEnglishComments,
  checkMoneyFields,
  checkAgentInstructionBudget,
  checkGooseDownSections,
]);

export function verifyRepositoryRules(root, options = {}) {
  const repo = loadRepository(root, options);
  return Rules.flatMap((rule) => rule(repo));
}

export function main(
  argv,
  { stdout = process.stdout, stderr = process.stderr } = {},
) {
  const { values } = parseArgs({
    args: argv,
    options: { root: { type: "string" }, untracked: { type: "boolean" } },
  });
  const root = values.root
    ? resolve(values.root)
    : execFileSync("git", ["rev-parse", "--show-toplevel"], {
        encoding: "utf8",
      }).trim();
  const problems = verifyRepositoryRules(normalize(root), {
    untracked: values.untracked ?? false,
  });
  for (const { rule, path, message } of problems) {
    stderr.write(
      `repository_rules_problem rule=${rule} path=${path} ${message}\n`,
    );
  }
  if (problems.length > 0) {
    stderr.write(`repository_rules_failed problems=${problems.length}\n`);
    return 1;
  }
  stdout.write(`repository_rules_ok rules=${Rules.length}\n`);
  return 0;
}

if (isWorkspaceCli(import.meta)) {
  process.exitCode = main(process.argv.slice(2));
}
