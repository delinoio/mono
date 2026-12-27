// SPDX-License-Identifier: FSL-1.1-ALv2

// The environment rules of the development launchers of the Go servers
// (`servers/<name>/scripts/dev.mjs`). Each launcher owns its own defaults.
import { resolve } from "node:path";

// The servers remove only ASCII white space (space, tab, LF, VT, FF, CR) from
// configuration values, so a launcher must use the same rule to decide that a
// value is unset. JavaScript's trim() and \s also remove Unicode white space
// such as U+00A0 and U+3000, which would hide a value the server rejects.
const AsciiWhiteSpaceOnly = /^[\t\n\v\f\r ]*$/;
export const isUnset = (value) =>
  value === undefined || AsciiWhiteSpaceOnly.test(value);

// Finds the entries of `name` (an uppercase variable name) in a plain copy of
// the environment. A plain object compares keys exactly, but Windows treats
// names that differ only by case as one variable and Node then keeps only one
// spelling for the child, so a default added under the uppercase name could
// replace an explicit lowercase value. POSIX keeps differently cased names
// distinct.
function envAliases(env, name, platform) {
  const matches =
    platform === "win32"
      ? (key) => key.toUpperCase() === name
      : (key) => key === name;
  // Sorted like the entries that Node sorts before it builds the Windows
  // environment block, so the choice below is the same on every run.
  return Object.keys(env).filter(matches).sort();
}

// Applies `value` to `name` unless the environment already has a nonempty
// value, and keeps exactly one entry for the setting. Mutates `env`.
export function applyEnvDefault(env, name, value, platform) {
  const aliases = envAliases(env, name, platform);
  const key =
    aliases.find((alias) => !isUnset(env[alias])) ?? aliases[0] ?? name;
  for (const alias of aliases) if (alias !== key) delete env[alias];
  if (isUnset(env[key])) env[key] = value;
}

// The build and the server run with the package directory as their working
// directory (Go creates its work directory below TMPDIR, TMP or TEMP), so a
// relative temporary directory would name a different place for them than for
// the launcher. Resolve it against the invoking directory. Mutates `env`.
export function applyAbsoluteTemporaryDirs(env, platform) {
  for (const name of ["TMPDIR", "TMP", "TEMP"]) {
    for (const key of envAliases(env, name, platform)) {
      if (env[key]) env[key] = resolve(env[key]);
    }
  }
}
