// SPDX-License-Identifier: Apache-2.0
//
// Builds and publishes the `npm` deployables of a deployment. Usage:
//
//   node scripts/ci/npm-packages.mjs pack <directory>
//   node scripts/ci/npm-packages.mjs publish <directory>
//
// `NPM_PACKAGES` holds the packages of the deployment plan in dependency
// order. `pack` sets their planned versions, builds them and writes one
// tarball for each package. It needs no credentials and runs before the
// version commit, so a broken package stops the deployment before any tag
// exists. `publish` uploads these tarballs and runs no build, because its job
// can request an OIDC token for npm trusted publishing. It is idempotent, so
// a failed job can run again.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { isWorkspaceCli } from "./workspace-node.mjs";

const registry = "https://registry.npmjs.org";

export class NpmPackagesError extends Error {}

// Returns the output, which is empty when `stdio` passes it through.
export const run = (file, args, options) =>
  String(
    execFileSync(file, args, {
      stdio: ["ignore", "pipe", "inherit"],
      ...options,
    }) ?? "",
  ).trim();

export function parsePackages(text) {
  let packages;
  try {
    packages = JSON.parse(text ?? "");
  } catch {
    // Report the same error as for another invalid value.
  }
  const valid =
    Array.isArray(packages) &&
    packages.length > 0 &&
    packages.every(
      (p) =>
        /^@[a-z0-9-]+\/[a-z0-9][a-z0-9._-]*$/.test(p?.name) &&
        /^[a-z0-9][a-z0-9/_-]*$/.test(p.dir) &&
        /^\d+\.\d+\.\d+$/.test(p.version),
    );
  if (!valid)
    throw new NpmPackagesError(
      "NPM_PACKAGES is not a nonempty list of npm packages",
    );
  return packages;
}

// The name that `pnpm pack` gives a tarball.
export function tarballName({ name, version }) {
  return `${name.slice(1).replace("/", "-")}-${version}.tgz`;
}

// Every file that an `exports` value names. A pattern names no single file.
function exportedFiles(value) {
  if (typeof value === "string") return value.includes("*") ? [] : [value];
  return Object.values(value ?? {}).flatMap(exportedFiles);
}

// Checks what a consumer gets: the planned version, resolvable dependencies,
// the exported files and the license files.
export function checkTarball(manifest, files, { name, version }) {
  const fail = (problem) => {
    throw new NpmPackagesError(`${name}@${version}: ${problem}`);
  };
  if (manifest.name !== name || manifest.version !== version)
    fail(`the tarball holds ${manifest.name}@${manifest.version}`);
  for (const field of [
    "dependencies",
    "peerDependencies",
    "optionalDependencies",
  ]) {
    for (const [dependency, range] of Object.entries(manifest[field] ?? {})) {
      if (/^(workspace|file|link):/.test(range))
        fail(`${field}.${dependency} is ${range}`);
    }
  }
  const exported = exportedFiles(manifest.exports);
  if (exported.length === 0) fail("the tarball exports no file");
  for (const file of ["LICENSE", "NOTICE", "README.md", ...exported]) {
    if (!files.includes(join("package", file)))
      fail(`the tarball has no ${file}`);
  }
}

function inspectTarball(file, pkg) {
  const files = run("tar", ["-tzf", file]).split("\n");
  const manifest = JSON.parse(
    run("tar", ["-xzOf", file, "package/package.json"]),
  );
  checkTarball(manifest, files, pkg);
}

export function pack(packages, out, root) {
  mkdirSync(out, { recursive: true });
  // Set every version first: `pnpm pack` replaces a `workspace:` range with
  // the version in the manifest of the dependency.
  for (const { dir, version } of packages) {
    const path = join(root, dir, "package.json");
    const manifest = JSON.parse(readFileSync(path, "utf8"));
    if (manifest.version === version) continue;
    manifest.version = version;
    writeFileSync(path, `${JSON.stringify(manifest, null, 2)}\n`);
  }
  run(
    "pnpm",
    [
      "exec",
      "turbo",
      "run",
      "build",
      ...packages.map((p) => `--filter=${p.name}`),
    ],
    { cwd: root, stdio: "inherit" },
  );
  for (const pkg of packages) {
    run("pnpm", ["pack", "--pack-destination", out], {
      cwd: join(root, pkg.dir),
    });
    inspectTarball(join(out, tarballName(pkg)), pkg);
    console.log(
      JSON.stringify({
        event: "npm_package_packed",
        name: pkg.name,
        version: pkg.version,
      }),
    );
  }
}

// The integrity of a published version, or undefined when it does not exist.
async function publishedIntegrity({ name, version }, fetcher) {
  const response = await fetcher(
    `${registry}/${name.replace("/", "%2f")}/${version}`,
    { signal: AbortSignal.timeout(30_000) },
  );
  if (response.status === 404) return undefined;
  if (!response.ok)
    throw new NpmPackagesError(
      `${name}@${version}: the registry answered ${response.status}`,
    );
  return (await response.json()).dist.integrity;
}

export async function publish(
  packages,
  directory,
  { fetcher = fetch, runner = run, inspect = inspectTarball } = {},
) {
  // Check every package before the first upload, because an upload is final.
  const pending = [];
  for (const pkg of packages) {
    const file = join(directory, tarballName(pkg));
    inspect(file, pkg);
    const integrity = `sha512-${createHash("sha512").update(readFileSync(file)).digest("base64")}`;
    const published = await publishedIntegrity(pkg, fetcher);
    if (published !== undefined && published !== integrity)
      throw new NpmPackagesError(
        `${pkg.name}@${pkg.version}: npm already has this version with other content`,
      );
    pending.push({ ...pkg, file, done: published !== undefined });
  }
  for (const { name, version, file, done } of pending) {
    if (!done) {
      runner(
        "npm",
        [
          "publish",
          file,
          "--access",
          "public",
          "--ignore-scripts",
          `--registry=${registry}/`,
        ],
        // Outside the checkout, so that no project configuration applies.
        { cwd: directory, stdio: "inherit" },
      );
    }
    console.log(
      JSON.stringify({
        event: done ? "npm_package_exists" : "npm_package_published",
        name,
        version,
      }),
    );
  }
}

if (isWorkspaceCli(import.meta)) {
  const [command, directory, ...rest] = process.argv.slice(2);
  try {
    if (
      !["pack", "publish"].includes(command) ||
      !directory ||
      rest.length > 0
    ) {
      throw new NpmPackagesError(
        "usage: npm-packages.mjs pack|publish <directory>",
      );
    }
    const packages = parsePackages(process.env.NPM_PACKAGES);
    if (command === "pack")
      pack(
        packages,
        resolve(directory),
        fileURLToPath(new URL("../..", import.meta.url)),
      );
    else await publish(packages, resolve(directory));
  } catch (error) {
    console.error(`::error::${error.message}`);
    process.exitCode = 1;
  }
}
