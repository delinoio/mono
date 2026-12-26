// SPDX-License-Identifier: Apache-2.0
//
// Workspace package discovery, named alias parsing, and release input paths
// shared by the CI and deploy planners and their tests.
import {
  existsSync,
  lstatSync,
  readdirSync,
  readFileSync,
  readlinkSync,
} from "node:fs";
import { isAbsolute, join, posix, relative, sep } from "node:path";

// Workspace package roots, as directories that hold one level of packages.
// `protos/delino` holds the TypeScript binding packages, one per schema
// directory. Keep these roots in sync with `pnpm-workspace.yaml`;
// plan.test.mjs cross-checks them.
export const workspaceRoots = ["apps", "packages", "protos/delino", "servers"];

// Release-only single workspace packages: Go command packages
// whose manifests declare no package tasks and exist so that Changesets
// versions them and `deploy.yml` releases them (see the deployment workflow
// contract). Gateway also has workspace checks for the full source tree.
// plan.test.mjs checks that they declare no scripts.
export const releaseOnlyPackageDirs = [
  "oss/byoa/cmd/byoa",
  "cmds/delino-gateway",
  "cmds/ownsand",
  "cmds/ownsand-agent",
  "cmds/sandrun",
];

// Task single workspace packages: Go packages whose manifests declare
// package tasks for the SandCrew bridge build script or Gateway license
// checks. The Go jobs compile and test the code. The planner tests reject
// duplicate `build` or `lint` scripts. Every path inside them is a workspace input, like a package under a
// workspace root.
export const taskPackageDirs = ["cmds/sandcrew-bridge", "oss/gateway/dev"];

// Single workspace packages outside the workspace roots. plan.test.mjs checks
// that `pnpm-workspace.yaml` lists exactly these directories.
export const workspacePackageDirs = [
  ...releaseOnlyPackageDirs,
  ...taskPackageDirs,
  "oss/gateway/console",
  "oss/byoa/tauri",
  "oss/byoa/react",
  "oss/delidev/firebase",
];

// Directories with the source of the self-hosted Gateway. The release-only
// `delino-gateway` package ships all of them in one executable.
export const gatewaySourceDirs = [
  "cmds/delino-gateway",
  "oss/gateway",
  "protos/delino/gateway",
];

// Whether a path belongs to the self-hosted Gateway.
export function isGatewaySource(path) {
  return gatewaySourceDirs.some((dir) => path.startsWith(`${dir}/`));
}

// Directory names that pnpm excludes from workspace package discovery by
// default (`**/node_modules/**` and `**/bower_components/**`). A child of a
// workspace root with one of these names is never a workspace package, even
// when it holds a `package.json`.
const pnpmIgnoredDirNames = new Set(["node_modules", "bower_components"]);

// Parses one workspace manifest. The parser reports only a position, so the
// error also names the manifest by its workspace-relative path.
function parseManifest(dir, text) {
  try {
    return JSON.parse(text);
  } catch (error) {
    throw new SyntaxError(`${dir}/package.json: ${error.message}`, {
      cause: error,
    });
  }
}

// Reads the manifest of every workspace package under `repoRoot`.
export function readWorkspacePackages(
  repoRoot,
  { skipUnreadableManifests = false } = {},
) {
  const packages = [];
  const addPackage = (dir) => {
    const manifestPath = join(repoRoot, dir, "package.json");
    if (!existsSync(manifestPath)) return;
    try {
      const manifest = parseManifest(dir, readFileSync(manifestPath, "utf8"));
      packages.push({ dir, manifest });
    } catch (error) {
      if (!skipUnreadableManifests) throw error;
    }
  };
  for (const dir of workspacePackageDirs) {
    addPackage(dir);
  }
  for (const workspaceRoot of workspaceRoots) {
    const rootPath = join(repoRoot, workspaceRoot);
    if (!existsSync(rootPath)) continue;
    for (const entry of readdirSync(rootPath, { withFileTypes: true })) {
      if (entry.isDirectory() && !pnpmIgnoredDirNames.has(entry.name)) {
        addPackage(`${workspaceRoot}/${entry.name}`);
      }
    }
  }
  return packages;
}

// Reads the package name from the target portion of a named workspace alias,
// for example `@scope/package` from `@scope/package@*`.
export function namedWorkspaceAlias(target) {
  if (target.startsWith("./") || target.startsWith("../")) return undefined;
  return /^(@?[^@]+)@/.exec(target)?.[1];
}

// Control characters and backslashes break the tab- and line-separated
// transports of the deploy scripts.
const transportUnsafe = /[\u0000-\u001f\u007f\\]/;

// Normalizes a relative path and returns it, or undefined when it is empty,
// absolute, outside its base or unsafe for the deploy scripts.
export function relativePath(raw) {
  if (typeof raw !== "string" || transportUnsafe.test(raw)) return undefined;
  const path = posix.normalize(raw).replace(/\/+$/, "");
  if (
    path === "" ||
    path === "." ||
    path.startsWith("/") ||
    path === ".." ||
    path.startsWith("../")
  ) {
    return undefined;
  }
  return path;
}

// The repository-relative path of a `deploy.entitlements` value, which is
// relative to its package directory, or undefined when it is not a safe path.
export function entitlementsPath(dir, raw) {
  const path = relativePath(raw);
  return path === undefined ? undefined : `${dir}/${path}`;
}

// Walk each path component so we can record links to directories and retain
// missing destinations. Deployment validation checks the final file. When the
// walk reaches a missing directory and a later `..` component would leave it,
// the destination no longer lists that directory, so the directory is added to
// `directories`: a deletion of its last tracked file lists only the file, which
// the destination cannot match exactly.
function* releaseFileInputs(
  repoRoot,
  declaredPath,
  { followLeafSymlink, directories },
) {
  yield declaredPath;
  let parent = ".";
  let remaining = declaredPath.split("/");
  const seen = new Set();
  while (remaining.length > 0) {
    const [part, ...rest] = remaining;
    remaining = rest;
    if (part === "" || part === ".") continue;
    if (part === "..") {
      if (parent === ".") return;
      parent = posix.dirname(parent);
      continue;
    }

    const path = posix.join(parent, part);
    if (remaining.length === 0 && !followLeafSymlink) {
      yield path;
      return;
    }
    const absolute = join(repoRoot, path);
    try {
      const stat = lstatSync(absolute, { throwIfNoEntry: false });
      if (!stat?.isDirectory() || remaining.length === 0) yield path;
      if (!stat) {
        // Removing a tracked target can also remove its empty parent.
        if (remaining.includes("..")) directories?.add(path);
        const destination = posix.join(path, ...remaining);
        if (destination !== ".." && !destination.startsWith("../")) {
          yield destination;
        }
        return;
      }
      if (stat.isDirectory()) {
        parent = path;
        continue;
      }
      if (!stat.isSymbolicLink()) return;

      const state = [path, ...remaining].join("/");
      // The hop limit also bounds cycles that grow at each expansion.
      if (seen.has(state) || seen.size === 64) return;
      seen.add(state);

      let target = readlinkSync(absolute);
      if (isAbsolute(target)) {
        target = relative(repoRoot, target);
        if (isAbsolute(target)) return;
        parent = ".";
      }
      if (sep === "\\") target = target.replaceAll("\\", "/");
      remaining = [...target.split("/"), ...remaining];
    } catch {
      return;
    }
  }
}

// The repository-relative paths that a `github-release` package declares as
// release files: its entitlements path and its license file paths. The release
// workflow ships these files, so a change to one of them must run the deploy
// checks. An invalid declaration contributes no path here; the deploy planner
// rejects it, and a change to its manifest selects those checks already.
function declaredReleasePaths(repoRoot, { dir, manifest }, directories) {
  const deploy = manifest?.deploy;
  if (deploy?.target !== "github-release") return [];
  const paths = [];
  const entitlements = entitlementsPath(dir, deploy.entitlements);
  if (entitlements !== undefined) {
    paths.push(
      ...releaseFileInputs(repoRoot, entitlements, {
        followLeafSymlink: true,
        directories,
      }),
    );
  }
  if (Array.isArray(deploy.licenseFiles)) {
    for (const file of deploy.licenseFiles) {
      const path = relativePath(file);
      if (path !== undefined) {
        paths.push(
          ...releaseFileInputs(repoRoot, path, {
            followLeafSymlink: false,
            directories,
          }),
        );
      }
    }
  }
  return paths;
}

function declaredReleasePackages(repoRoot) {
  try {
    return readWorkspacePackages(repoRoot, { skipUnreadableManifests: true });
  } catch {
    return [];
  }
}

// The set of release file paths that the `github-release` packages of the
// checkout at `repoRoot` declare. A manifest that cannot be read selects the
// fixtures through its own path, so an unreadable one declares nothing here.
export function declaredReleaseInputs(repoRoot) {
  return new Set(
    declaredReleasePackages(repoRoot).flatMap((pkg) =>
      declaredReleasePaths(repoRoot, pkg),
    ),
  );
}

// The missing directories that a declared release file path needs to resolve a
// later `..` component. A symlink such as `tmp-dir/../real.plist` stops
// resolving when the last tracked file of `tmp-dir` is deleted and the
// checkout omits the directory, but the diff lists only that file. A changed
// path that equals one of these directories or lies under it on a slash
// boundary therefore depends on the release file; the exact paths of
// `declaredReleaseInputs` stay exact.
export function declaredReleaseDirectories(repoRoot) {
  const directories = new Set();
  for (const pkg of declaredReleasePackages(repoRoot)) {
    declaredReleasePaths(repoRoot, pkg, directories);
  }
  return directories;
}
