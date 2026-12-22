// SPDX-License-Identifier: Apache-2.0
import { readdirSync, realpathSync, statSync } from "node:fs";
import { basename, join, parse, resolve } from "node:path";

// The installed paths of the CEF notices in MSI and NSIS installers.
export const WINDOWS_NOTICE_TARGETS = {
  "LICENSE.txt": "licenses/cef/LICENSE.txt",
  "CREDITS.html": "licenses/cef/CREDITS.html",
};

// The components of a resource path as the Windows bundler installs it. This
// follows `resource_relpath` of tauri-utils (a drive prefix is dropped, a root
// becomes `_root_` and `..` becomes `_up_`) and then the Windows file system,
// which ignores case and the trailing dots and spaces of a name.
function installedComponents(path) {
  const relative = path.replace(/^[a-z]:/i, "");
  const parts = relative
    .split(/[\\/]+/)
    .filter((part) => part !== "" && part !== ".")
    .map((part) => (part === ".." ? "_up_" : part));
  if (/^[\\/]/.test(relative)) parts.unshift("_root_");
  return parts.map((part) => part.replace(/[. ]+$/, "").toLowerCase());
}

function startsWith(path, prefix) {
  return (
    prefix.length <= path.length &&
    prefix.every((part, index) => path[index] === part)
  );
}

function stat(path) {
  return statSync(path, { throwIfNoEntry: false });
}

// The files below a directory source. Like the bundler's walk, this does not
// descend into symbolic links to directories.
function* walkFiles(directory, prefix = "") {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const path = join(directory, entry.name);
    const relative = `${prefix}${entry.name}`;
    if (entry.isDirectory()) yield* walkFiles(path, `${relative}/`);
    else if (!stat(path)?.isDirectory()) yield relative;
  }
}

// The expression for one component of a glob pattern. As in the `glob` crate,
// wildcards also match a leading dot, matching is case-sensitive and braces are
// literal.
function componentExpression(component) {
  const source = component.replace(
    /\*+|\?|\[!(.[^\]]*)\]|\[([^!][^\]]*)\]|[\\^$.*+?()[\]{}|/]/g,
    (token, excluded, included) => {
      if (token[0] === "*") return ".*";
      if (token === "?") return ".";
      const set = excluded ?? included;
      if (set === undefined) return `\\${token}`;
      // A reversed range matches nothing in the crate and is an error here.
      const items = [...set.matchAll(/(.)-(.)|(.)/gsu)].map(
        ([, from, to, single]) => {
          const escape = (character) => character.replace(/[\\\]^-]/, "\\$&");
          if (single !== undefined) return escape(single);
          return from <= to ? `${escape(from)}-${escape(to)}` : "";
        },
      );
      return `[${excluded === undefined ? "" : "^"}${items.join("")}]`;
    },
  );
  return new RegExp(`^${source}$`, "su");
}

// The files that a glob source matches in the pinned bundler, which uses the
// Rust `glob` crate. Node's `globSync` differs: it skips dot names, does not
// follow all symbolic links to directories under `**` and expands braces.
// Remove this when Node can match like the crate. `ancestors` stops a `**` at a
// link cycle.
function* globFiles(directory, [part, ...rest], ancestors = new Set()) {
  if (part === "**") {
    if (rest[0] === "**") return yield* globFiles(directory, rest, ancestors);
    // A trailing `**` matches only directories, which the bundler skips.
    if (rest.length === 0) return;
    yield* globFiles(directory, rest);
    const real = realpathSync(directory);
    if (ancestors.has(real)) return;
    const visited = new Set([...ancestors, real]);
    for (const name of readdirSync(directory)) {
      const path = `${directory}/${name}`;
      if (stat(path)?.isDirectory()) {
        yield* globFiles(path, [part, ...rest], visited);
      }
    }
    return;
  }
  let names = [part];
  if (/[*?[]/.test(part)) {
    const expression = componentExpression(part);
    names = readdirSync(directory);
    // The crate also lets a pattern with a leading dot match these two.
    if (part.startsWith(".")) names.push(".", "..");
    names = names.filter((name) => expression.test(name));
  }
  for (const name of names) {
    // Do not normalize: the system resolves `..` after a symbolic link.
    const path = `${directory}/${name}`;
    const stats = stat(path);
    if (rest.length > 0) {
      if (stats?.isDirectory()) yield* globFiles(path, rest);
    } else if (stats && !stats.isDirectory()) {
      yield path;
    }
  }
}

// The installed files of one `source: target` mapping, following the pinned
// bundler: a glob puts its files directly in the target, a directory keeps its
// structure below the target, and the target of a file names that file unless
// it is empty. A source that does not exist yet has no files.
function* installedFiles(source, target, baseDir) {
  if (source.includes("*")) {
    const { root } = parse(source);
    const parts = source.slice(root.length).split(/[\\/]+/);
    for (const file of globFiles(resolve(baseDir, root), parts)) {
      yield [...target, ...installedComponents(basename(file))];
    }
    return;
  }
  const path = resolve(baseDir, source);
  const stats = stat(path);
  if (stats?.isDirectory()) {
    for (const file of walkFiles(path)) {
      yield [...target, ...installedComponents(file)];
    }
  } else if (stats) {
    yield target.length > 0 ? target : installedComponents(basename(path));
  }
}

// Throws when a mapping of the map form of `bundle.resources` installs content
// on a CEF notice path: the notice itself, a file in place of one of its parent
// directories, or content below the notice. The NSIS bundler writes entries in
// source order, so such a mapping can replace the original notice. `baseDir` is
// the directory that the bundler resolves relative sources against.
export function assertNoNoticeConflict(resources, baseDir) {
  const notices = Object.values(WINDOWS_NOTICE_TARGETS).map((destination) => ({
    destination,
    components: installedComponents(destination),
  }));
  for (const [source, value] of Object.entries(resources)) {
    // The CLI rejects a target that is not a string.
    if (typeof value !== "string") continue;
    const target = installedComponents(value);
    for (const { destination, components } of notices) {
      let conflict = startsWith(target, components);
      // Only a target above a notice needs the files of the source.
      if (!conflict && startsWith(components, target)) {
        for (const file of installedFiles(source, target, baseDir)) {
          if (startsWith(file, components) || startsWith(components, file)) {
            conflict = true;
            break;
          }
        }
      }
      if (conflict) {
        throw new Error(
          `The bundle.resources entry ${JSON.stringify(source)}: ${JSON.stringify(value)} conflicts with the CEF notice destination ${destination}; remove or retarget that entry`,
        );
      }
    }
  }
}
