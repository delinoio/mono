// SPDX-License-Identifier: Apache-2.0
//
// Fails when a third-party dependency of the npm workspace, the root Go module
// or the Cargo workspace has a license that `dependency-licenses.json` does not
// permit, or has no license that this check can determine. Usage:
//
//   node scripts/ci/dependency-licenses.mjs
//
// The result does not depend on the operating system that runs the check:
//
// - npm: the license comes from the `package.json` of each installed package.
//   pnpm installs only the platform packages of this host, so the check reads
//   every other manifest of `pnpm-lock.yaml` from the npm registry.
// - Go: `go mod vendor` copies the packages that the module needs for every
//   platform and build tag, with their license files. Go modules have no
//   license metadata, so the check compares the license text.
// - Cargo: `cargo metadata` lists the packages of every target and feature.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
} from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join, posix } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnArguments } from "../dev/check-changed.mjs";
import { isWorkspaceCli } from "./workspace-node.mjs";

export const Ecosystem = Object.freeze({
  Npm: "npm",
  Go: "go",
  Cargo: "cargo",
});

export const Problem = Object.freeze({
  Denied: "denied-license",
  Undetermined: "undetermined-license",
  StaleException: "stale-exception",
});

// The SPDX term for "no license information". An exception names it to accept
// a package without a readable license expression.
export const NoAssertion = "NOASSERTION";

// The prefix of an SPDX ID for a license text that the check does not recognize.
const TextReference = "LicenseRef-";

const policyPath = "scripts/ci/dependency-licenses.json";
const defaultRoot = fileURLToPath(new URL("../..", import.meta.url));

// ---- SPDX license expressions ----

// Parses an SPDX expression into nested `{ any: [...] }` and `{ all: [...] }`
// nodes whose leaves are license IDs. `WITH` binds an exception to its license,
// so `Apache-2.0 WITH LLVM-exception` is one leaf. AND binds tighter than OR.
// Throws on every other text.
export function parseExpression(text) {
  const tokens = text.match(/[()]|[^\s()]+/g) ?? [];
  let index = 0;
  const isOperator = (token) => ["AND", "OR", "WITH"].includes(token);
  const identifier = () => {
    const token = tokens[index++];
    if (!token || isOperator(token) || !/^[A-Za-z0-9][\w.:+-]*$/.test(token)) {
      throw new Error(`not an SPDX license expression: ${text}`);
    }
    return token;
  };
  const operand = () => {
    if (tokens[index] === "(") {
      index++;
      const inner = either();
      if (tokens[index++] !== ")") {
        throw new Error(`not an SPDX license expression: ${text}`);
      }
      return inner;
    }
    const license = identifier();
    if (tokens[index] !== "WITH") return license;
    index++;
    return `${license} WITH ${identifier()}`;
  };
  const sequence = (operator, key, next) => () => {
    const parts = [next()];
    while (tokens[index] === operator) {
      index++;
      parts.push(next());
    }
    return parts.length === 1 ? parts[0] : { [key]: parts };
  };
  const both = sequence("AND", "all", operand);
  const either = sequence("OR", "any", both);
  const expression = either();
  if (index !== tokens.length) {
    throw new Error(`not an SPDX license expression: ${text}`);
  }
  return expression;
}

// Whether the set of permitted licenses satisfies a parsed expression.
export function isPermitted(expression, permitted) {
  if (typeof expression === "string") return permitted.has(expression);
  if (expression.any) {
    return expression.any.some((part) => isPermitted(part, permitted));
  }
  return expression.all.every((part) => isPermitted(part, permitted));
}

// ---- Policy ----

const copyleft =
  /^(?:A?GPL|LGPL|MPL|EPL|CDDL|EUPL|OSL|SSPL|CC-BY-SA|CC-BY-NC)-/;

// Rejects a policy that would silently permit more than its reviewers read.
export function validatePolicy(policy) {
  const fail = (message) => {
    throw new Error(`${policyPath}: ${message}`);
  };
  const checkKeys = (value, keys, name) => {
    const unknown = Object.keys(value).find((key) => !keys.includes(key));
    if (unknown) fail(`${name} has the unknown field "${unknown}"`);
  };
  checkKeys(policy, ["allowed", "exceptions"], "the policy");
  for (const license of policy.allowed) {
    if (typeof parseExpression(license) !== "string") {
      fail(`"${license}" in "allowed" must be a single license`);
    }
    if (license === NoAssertion || copyleft.test(license)) {
      fail(`"${license}" needs an exception for each package, not "allowed"`);
    }
  }
  const seen = new Set();
  for (const exception of policy.exceptions) {
    const name = `the exception for "${exception.package}"`;
    checkKeys(
      exception,
      ["ecosystem", "package", "licenses", "developmentOnly", "reason"],
      name,
    );
    if (!Object.values(Ecosystem).includes(exception.ecosystem)) {
      fail(`${name} has the unknown ecosystem "${exception.ecosystem}"`);
    }
    // `*` is accepted only at the end, for a family of platform packages.
    if (!/^[^*\s]+\*?$/.test(exception.package ?? "")) {
      fail(`${name} needs a package name, or a prefix that ends with "*"`);
    }
    if (!exception.licenses?.length) fail(`${name} names no license`);
    if (!exception.reason?.trim()) fail(`${name} needs a reason`);
    if (
      exception.developmentOnly !== undefined &&
      (exception.developmentOnly !== true ||
        exception.ecosystem !== Ecosystem.Npm)
    ) {
      fail(`${name}: "developmentOnly" can only be true, for npm packages`);
    }
    const key = `${exception.ecosystem} ${exception.package}`;
    if (seen.has(key)) fail(`${name} is listed twice`);
    seen.add(key);
  }
  return policy;
}

function matchesPackage(exception, dependency) {
  if (exception.ecosystem !== dependency.ecosystem) return false;
  return exception.package.endsWith("*")
    ? dependency.name.startsWith(exception.package.slice(0, -1))
    : dependency.name === exception.package;
}

// Checks `dependencies`, a list of `{ ecosystem, name, version, license,
// development, detail }`. `license` is an SPDX expression, or null when the
// package declares none. An exception that the dependencies do not need is a
// problem: without it, the other exceptions still permit the same dependencies.
export function checkDependencies(dependencies, policy) {
  const allowed = new Set(policy.allowed);
  const permits = (exceptions, { dependency, expression }) =>
    isPermitted(
      expression,
      new Set([
        ...allowed,
        ...exceptions
          .filter(
            (exception) =>
              matchesPackage(exception, dependency) &&
              (!exception.developmentOnly || dependency.development),
          )
          .flatMap((exception) => exception.licenses),
      ]),
    );
  const excepted = [];
  const problems = [];
  for (const dependency of dependencies) {
    let expression = NoAssertion;
    let determined = false;
    try {
      if (dependency.license) {
        expression = parseExpression(dependency.license);
        determined = !dependency.license.includes(TextReference);
      }
    } catch {
      // The text is not an SPDX expression, for example "SEE LICENSE IN x".
    }
    if (isPermitted(expression, allowed)) continue;
    if (permits(policy.exceptions, { dependency, expression })) {
      excepted.push({ dependency, expression });
      continue;
    }
    problems.push({
      problem: determined ? Problem.Denied : Problem.Undetermined,
      ecosystem: dependency.ecosystem,
      package: `${dependency.name}@${dependency.version}`,
      license: dependency.license ?? NoAssertion,
      use: dependency.development ? "development" : "production",
      ...(dependency.detail ? { detail: dependency.detail } : {}),
    });
  }
  let needed = policy.exceptions;
  for (const exception of policy.exceptions) {
    const others = needed.filter((other) => other !== exception);
    if (!excepted.every((entry) => permits(others, entry))) continue;
    needed = others;
    problems.push({
      problem: Problem.StaleException,
      ecosystem: exception.ecosystem,
      package: exception.package,
      license: exception.licenses.join(", "),
      detail: "no dependency needs this exception; remove it",
    });
  }
  return problems;
}

// ---- npm ----

// The snapshot keys that the importers reach through `dependencies` and
// `optionalDependencies`. Everything else is used only for development.
function productionSnapshots(lockfile) {
  const reached = new Set();
  const visit = (owner, dependencies) => {
    for (const [name, value] of Object.entries(dependencies ?? {})) {
      const version = value.version ?? value;
      // Another workspace package, which is an importer of its own.
      if (version.startsWith("link:")) continue;
      // An alias has the complete key of the real package as its version.
      const key = [`${name}@${version}`, version].find(
        (candidate) => lockfile.snapshots[candidate],
      );
      if (!key) {
        throw new Error(`pnpm-lock.yaml: ${owner} needs unknown ${name}`);
      }
      if (reached.has(key)) continue;
      reached.add(key);
      visitAll(key, lockfile.snapshots[key]);
    }
  };
  const visitAll = (owner, { dependencies, optionalDependencies }) => {
    visit(owner, dependencies);
    visit(owner, optionalDependencies);
  };
  for (const [path, importer] of Object.entries(lockfile.importers)) {
    visitAll(path, importer);
  }
  return reached;
}

// The license that a package manifest declares, or null.
export function manifestLicense({ license, licenses }) {
  // Old packages use `{ type, url }`, or a `licenses` list. The list does not
  // say whether a user can choose, so every license in it must be permitted.
  const declared = [licenses ?? license ?? []]
    .flat()
    .map((entry) => entry.type ?? entry);
  if (declared.length === 1) return declared[0] || null;
  // An entry can be an expression, and AND binds tighter than an OR in it.
  const operands = declared.map((text) =>
    /\s/.test(text) ? `(${text})` : text,
  );
  return operands.join(" AND ") || null;
}

// The dependencies of a parsed `pnpm-lock.yaml`. `installed` maps the
// `<name>@<version>` of each installed package to its license, and
// `lookup(name, version)` returns the license of another package.
export async function npmDependencies(lockfile, installed, lookup) {
  // A snapshot key is a package key and an optional "(peer@version)" suffix.
  const production = new Set(
    [...productionSnapshots(lockfile)].map((key) => key.replace(/\(.*$/, "")),
  );
  const pending = Object.keys(lockfile.packages);
  const dependencies = [];
  const worker = async () => {
    for (let key = pending.pop(); key; key = pending.pop()) {
      const separator = key.lastIndexOf("@");
      const name = key.slice(0, separator);
      const version = key.slice(separator + 1);
      dependencies.push({
        ecosystem: Ecosystem.Npm,
        name,
        version,
        license: installed.has(key)
          ? installed.get(key)
          : await lookup(name, version),
        development: !production.has(key),
      });
    }
  };
  await Promise.all(Array.from({ length: 16 }, worker));
  return dependencies;
}

// The license in the npm registry manifest of one package version.
export async function registryLicense(name, version, fetcher = fetch) {
  const url = `https://registry.npmjs.org/${name.replace("/", "%2f")}/${version}`;
  for (let attempt = 1; ; attempt++) {
    try {
      const response = await fetcher(url, {
        signal: AbortSignal.timeout(20_000),
      });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      return manifestLicense(await response.json());
    } catch (error) {
      if (attempt === 4) {
        throw new Error(`cannot read ${url}: ${error.message}`, {
          cause: error,
        });
      }
      await new Promise((resolve) => setTimeout(resolve, 500 * 2 ** attempt));
    }
  }
}

// Workaround: the root `package.json` declares no YAML parser and pnpm does not
// hoist transitive dependencies, so the lockfile is read with the `yaml` package
// that `@changesets/cli` brings (see also `change-coverage.mjs`). Remove this
// when the root `package.json` declares `yaml`.
function loadYamlParser() {
  let require = createRequire(import.meta.url);
  for (const name of [
    "@changesets/cli",
    "@changesets/read",
    "@changesets/parse",
  ]) {
    require = createRequire(require.resolve(`${name}/package.json`));
  }
  return require("yaml").parse;
}

function run(root, command) {
  const [file, args, options] = spawnArguments(command);
  return execFileSync(file, args, {
    ...options,
    cwd: root,
    encoding: "utf8",
    maxBuffer: 256 * 1024 * 1024,
    stdio: ["ignore", "pipe", "inherit"],
  });
}

// `pnpm licenses list` finds the installed packages, but its license names are
// not used: for a package without a declared license, pnpm joins every license
// name that occurs in the license file with OR.
function installedLicenses(root) {
  const groups = JSON.parse(run(root, ["pnpm", "licenses", "list", "--json"]));
  const licenses = new Map();
  for (const { name, paths } of Object.values(groups).flat()) {
    for (const path of paths) {
      const manifest = JSON.parse(
        readFileSync(join(path, "package.json"), "utf8"),
      );
      licenses.set(`${name}@${manifest.version}`, manifestLicense(manifest));
    }
  }
  return licenses;
}

function collectNpm(root) {
  const parse = loadYamlParser();
  return npmDependencies(
    parse(readFileSync(join(root, "pnpm-lock.yaml"), "utf8")),
    installedLicenses(root),
    registryLicense,
  );
}

// ---- Go ----

const copyrightNotice =
  /^\W*(?:(?:original|modified) work |extensions (?:of the original work are )?|portions )?copyright[\s:,]*(?=\(c\)|©|\d{4})(?:\(c\)|©)?(?:[\s,]*\d{4}(?:\s*[-–]\s*(?:\d{4}|present))?)*(.*)$/i;
const licenseTerms =
  /licen[cs]|gpl|public|commercial|permi[st]|prohibit|restrict|evaluation|\b(?:use|only|no|not|non|must|shall|terms|conditions|subject|except)\b/i;
const holderPlaceholder = /<year> <copyright holders>|\[year\] \[fullname\]/;
const holderAddress =
  /<\S+ at [^\s<>]+(?: dot [^\s<>]+)?>|<[^\s<>]+>|\S+@\S+|https?:\S+/g;
const holderName = /^[\p{Lu}\p{Lo}\d][\p{L}\p{M}\d.'’&/+-]*$/u;
const holderAccount = /^\p{L}[\p{L}\p{M}\d.'’&/+-]*$/u;
const holderParticle =
  /^(?:&|\/|a|and|authors|by|community|contributors|dba|de|maintainers|of|team|the|van|von)\.?$/;
const abbreviation = /^(?:\p{L}|Co|Corp|Dr|Inc|Jr|LLC|Ltd|Sr|St)\.$/u;

// Whether a line contains only copyright notices: years and the names of the
// holders. Any other text on the line can be a restriction, so the grammar is
// strict. It accepts one sentence of capitalized words, a few particles,
// addresses and one lowercase account or project name at the start.
function isCopyrightLine(line) {
  const notices = line.split(/\s+(?=(?:extensions|portions) copyright\b)/i);
  return notices.every((notice) => {
    const holder = copyrightNotice.exec(notice)?.[1];
    if (holder === undefined || licenseTerms.test(holder)) return false;
    const words = holder
      .replace(/\ball rights reserved\.?\s*$/i, "")
      .replace(holderPlaceholder, " ")
      .replace(holderAddress, " ")
      .replace(/^[\s,-]*(?:the )?/i, "")
      .split(/[\s,()]+/)
      .filter((word) => /[^.]/.test(word));
    return words.every(
      (word, index) =>
        (holderName.test(word) ||
          holderParticle.test(word) ||
          (index === 0 && holderAccount.test(word))) &&
        (!word.endsWith(".") ||
          index === words.length - 1 ||
          abbreviation.test(word)),
    );
  });
}

// Lowercase words without punctuation, line breaks and copyright lines.
function normalizeLicenseText(text) {
  return text
    .split(/\r?\n/)
    .filter((line) => !isCopyrightLine(line))
    .join("\n")
    .toLowerCase()
    .replace(/all rights reserved\b/g, " ")
    .replace(/[^a-z0-9]+/g, " ")
    .trim();
}

// The root license file is the unmodified Apache-2.0 text. Some projects leave
// out the last heading, the appendix or its placeholder copyright line.
function apachePattern() {
  const text = normalizeLicenseText(
    readFileSync(join(defaultRoot, "LICENSE-APACHE"), "utf8"),
  );
  const end = " end of terms and conditions";
  const placeholder = " copyright yyyy name of copyright owner";
  const [terms, appendix] = text.split(end);
  if (!appendix?.includes(placeholder)) {
    throw new Error("LICENSE-APACHE is not the complete Apache-2.0 text");
  }
  return `${terms}(?:${end})?(?:${appendix.replace(placeholder, `(?:${placeholder})?`)})?`;
}

const mitGrant =
  "permission is hereby granted free of charge to any person obtaining a copy of this software and associated documentation files the software to deal in the software without restriction including without limitation the rights to use copy modify merge publish distribute sublicense and or sell copies of the software and to permit persons to whom the software is furnished to do so";
const mitNotice =
  "subject to the following conditions the above copyright notice and this permission notice shall be included in all copies or substantial portions of the software";
const mitDisclaimer =
  "the software is provided as is without warranty of any kind express or implied including but not limited to the warranties of merchantability fitness for a particular purpose and noninfringement in no event shall the authors or copyright holders be liable for any claim damages or other liability whether in an action of contract tort or otherwise arising from out of or in connection with the software or the use or other dealings in the software";
const bsdConditions =
  "redistribution and use in source and binary forms with or without modification are permitted provided that the following conditions are met(?: 1)? redistributions of source code must retain the above copyright notice this list of conditions and the following disclaimer(?: 2)? redistributions in binary form must reproduce the above copyright notice this list of conditions and the following disclaimer in the documentation and or other materials provided with the distribution";
const bsdEndorsement =
  "(?: 3)? neither the names? of (?:[a-z0-9]+ ){1,10}nor the names of (?:its|their) contributors may be used to endorse or promote products derived from this software without specific prior written permission";
const bsdDisclaimer =
  " this software is provided by the copyright holders and contributors as is and any express or implied warranties including but not limited to the implied warranties of merchantability and fitness for a particular purpose are disclaimed in no event shall the copyright (?:holders?|owners?) or contributors be liable for any direct indirect incidental special exemplary or consequential damages including but not limited to procurement of substitute goods or services loss of use data or profits or business interruption however caused and on any theory of liability whether in contract strict liability or tort including negligence or otherwise arising in any way out of the use of this software even if advised of the possibility of such damage";
const iscText =
  "permission to use copy modify(?: and)?(?: or)? distribute this software for any purpose with or without fee is hereby granted provided that the above copyright notice and this permission notice appear in all copies the software is provided as is and the author disclaims all warranties with regard to this software including all implied warranties of merchantability and fitness in no event shall the author be liable for any special direct indirect or consequential damages or any damages whatsoever resulting from loss of use data or profits whether in an action of contract negligence or other tortious action arising out of or in connection with the use or performance of this software";

// The complete normalized texts that the check recognizes. A longer text comes
// before a text that it contains.
const knownTexts = [
  ["Apache-2.0", apachePattern()],
  ["MIT", `${mitGrant} ${mitNotice} ${mitDisclaimer}`],
  ["MIT-0", `${mitGrant} ${mitDisclaimer}`],
  ["BSD-3-Clause", `${bsdConditions}${bsdEndorsement}${bsdDisclaimer}`],
  ["BSD-2-Clause", `${bsdConditions}${bsdDisclaimer}`],
  ["ISC", iscText],
].map(([license, pattern]) => [license, new RegExp(`\\b${pattern}\\b`, "g")]);

const headings =
  /\b(?:the )?(?:mit license(?: mit)?|mit no attribution|(?:new )?bsd [23] clause license|isc license)\b/g;

// The licenses in a license file. A file that contains anything besides
// complete known texts, their headings and copyright lines gets a `LicenseRef`
// with the hash of its content. An exception that names this ID permits exactly
// the reviewed text, so a changed text needs a new review.
export function classifyLicenseText(text) {
  let rest = normalizeLicenseText(text);
  const licenses = [];
  for (const [license, pattern] of knownTexts) {
    const remaining = rest.replace(pattern, " | ");
    if (remaining !== rest) licenses.push(license);
    rest = remaining;
  }
  if (licenses.length > 0 && !/[^\s|]/.test(rest.replace(headings, " "))) {
    return licenses;
  }
  // Line endings can differ between checkouts and module archives.
  const content = text.replaceAll("\r\n", "\n");
  const hash = createHash("sha256").update(content).digest("hex");
  return [`${TextReference}${hash.slice(0, 16)}`];
}

// The modules of a `vendor/modules.txt` that provide at least one package.
export function vendoredModules(text) {
  const modules = [];
  for (const line of text.split(/\r?\n/)) {
    const [, name, version] = /^# (\S+)(?: (v\S+))?/.exec(line) ?? [];
    if (name) modules.push({ name, version: version ?? "local", packages: [] });
    else if (line && !line.startsWith("#")) modules.at(-1).packages.push(line);
  }
  return modules.filter(({ packages }) => packages.length > 0);
}

// `go mod vendor` copies the license files of each package directory and of its
// parent directories up to the module root.
export function goDependencies(vendor) {
  return vendoredModules(readFileSync(join(vendor, "modules.txt"), "utf8")).map(
    ({ name, version, packages }) => {
      const directories = new Set();
      for (let directory of packages) {
        while (directory.length >= name.length && !directories.has(directory)) {
          directories.add(directory);
          directory = posix.dirname(directory);
        }
      }
      const licenses = new Set();
      const unknown = [];
      for (const directory of [...directories].sort()) {
        for (const entry of readdirSync(join(vendor, directory), {
          withFileTypes: true,
        })) {
          if (!entry.isFile() || entry.name.endsWith(".go")) continue;
          if (!/^(?:licen[cs]e|copying|copyleft)/i.test(entry.name)) continue;
          const path = `${directory}/${entry.name}`;
          for (const license of classifyLicenseText(
            readFileSync(join(vendor, path), "utf8"),
          )) {
            licenses.add(license);
            if (license.startsWith(TextReference)) unknown.push(path);
          }
        }
      }
      return {
        ecosystem: Ecosystem.Go,
        name,
        version,
        license: [...licenses].sort().join(" AND ") || null,
        development: false,
        ...(unknown.length > 0
          ? { detail: `unrecognized text in ${unknown.join(", ")}` }
          : {}),
      };
    },
  );
}

function collectGo(root) {
  // `go mod vendor` replaces its output directory, so give it a new one.
  const directory = mkdtempSync(
    join(realpathSync(tmpdir()), "dependency-licenses-"),
  );
  try {
    const vendor = join(directory, "vendor");
    run(root, ["go", "mod", "vendor", "-o", vendor]);
    return goDependencies(vendor);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

// ---- Cargo ----

export function cargoDependencies(metadata) {
  const members = new Set(metadata.workspace_members);
  return metadata.packages
    .filter(({ id }) => !members.has(id))
    .map(({ name, version, license }) => ({
      ecosystem: Ecosystem.Cargo,
      name,
      version,
      // Cargo accepted "/" as OR before it used SPDX expressions.
      license: license?.replaceAll("/", " OR ") ?? null,
      development: false,
    }));
}

export function collectCargo(root) {
  // Without `--all-features`, the output leaves out each optional dependency
  // that only a non-default feature enables.
  const command = "cargo metadata --locked --all-features --format-version 1";
  return cargoDependencies(JSON.parse(run(root, command.split(" "))));
}

// ---- Command ----

export async function main(
  root = defaultRoot,
  { stdout = process.stdout, stderr = process.stderr } = {},
) {
  const policy = validatePolicy(
    JSON.parse(readFileSync(join(root, policyPath), "utf8")),
  );
  const dependencies = [
    ...(await collectNpm(root)),
    ...collectGo(root),
    ...collectCargo(root),
  ];
  const problems = checkDependencies(dependencies, policy);
  const counts = Object.values(Ecosystem)
    .map(
      (ecosystem) =>
        `${ecosystem}=${dependencies.filter((d) => d.ecosystem === ecosystem).length}`,
    )
    .join(" ");
  if (problems.length === 0) {
    stdout.write(`dependency_licenses_ok ${counts}\n`);
    return 0;
  }
  for (const problem of problems) {
    stderr.write(
      `dependency_licenses_problem ${Object.entries(problem)
        .map(([key, value]) => `${key}=${JSON.stringify(value)}`)
        .join(" ")}\n`,
    );
  }
  stderr.write(
    `dependency_licenses_failed problems=${problems.length} ${counts}; ` +
      `replace the dependency, or get a review of a change to ${policyPath} ` +
      "(docs/repository-workflow-contract.md#dependency-licenses)\n",
  );
  return 1;
}

if (isWorkspaceCli(import.meta)) {
  process.exitCode = await main();
}
