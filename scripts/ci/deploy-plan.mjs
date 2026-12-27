// SPDX-License-Identifier: Apache-2.0
//
// Selects the deployables of one `deploy.yml` run from the pending changesets
// and orders them by dependency. Input is the JSON file written by
// `changeset status --output <file>`. Changesets adds some dependents of a
// released package to that list, but not all (see the deployment workflow
// contract), so maintainers select dependents explicitly. Only workspace
// packages with a
// `deploy` manifest field are deployed. Every release whose version advances
// is tagged after the deployment, deployable or not; binary releases
// (`github-release`), npm packages (`npm`) and the native app (`native-app`)
// are published after that. A `none` release (a
// dependent through `devDependencies`, or an explicit `none` changeset) is
// deployed when it is deployable, but keeps its version and gets no tag.
import {
  appendFileSync,
  existsSync,
  lstatSync,
  readdirSync,
  readFileSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { join, posix } from "node:path";
import { fileURLToPath } from "node:url";
import {
  entitlementsPath,
  namedWorkspaceAlias,
  readWorkspacePackages,
  relativePath,
  taskPackageDirs,
} from "./workspace-packages.mjs";
import { entitlementsPlistProblem } from "./entitlements-plist.mjs";
import { isWorkspaceCli } from "./workspace-node.mjs";

export { readWorkspacePackages };

// Stable deployment target identifiers of the `deploy.target` manifest field.
export const DeployTarget = Object.freeze({
  VPS: "vps",
  Fly: "fly",
  CloudflarePages: "cloudflare-pages",
  GithubRelease: "github-release",
  Npm: "npm",
  NativeApp: "native-app",
});

// Deployable kinds. Each kind maps to exactly one GitHub deployment
// environment (see docs/repository-workflow-contract.md).
export const DeployKind = Object.freeze({
  Server: "server",
  StaticSite: "static-site",
  Binary: "binary",
  NpmPackage: "npm-package",
  NativeApp: "native-app",
});

// Kind order of a deployment: servers, then static sites, which call the
// servers, then binaries, npm packages and the native app, which are published
// after the release job. There is no database stage: each server applies its own
// embedded migrations at startup (see the deployment workflow contract).
const kindOrder = [
  DeployKind.Server,
  DeployKind.StaticSite,
  DeployKind.Binary,
  DeployKind.NpmPackage,
  DeployKind.NativeApp,
];

// Kinds that publish an artifact under the released version.
const versionedKinds = new Map([
  [DeployKind.Binary, "a binary"],
  [DeployKind.NpmPackage, "an npm package"],
  [DeployKind.NativeApp, "a native app"],
]);

// A Map, not a plain object: `Map.get` matches by SameValueZero, so inherited
// `Object.prototype` members (`constructor`, `__proto__`, ...) and arrays that
// coerce to a valid key (`["vps"]`) never resolve to a rule.
const targetRules = new Map([
  [DeployTarget.Fly, { kind: DeployKind.Server, root: "servers" }],
  [DeployTarget.VPS, { kind: DeployKind.Server, root: "servers" }],
  [DeployTarget.CloudflarePages, { kind: DeployKind.StaticSite, root: "apps" }],
  [DeployTarget.GithubRelease, { kind: DeployKind.Binary, root: "cmds" }],
  // `npmPackage` has its own rules for the name and the directory.
  [DeployTarget.Npm, { kind: DeployKind.NpmPackage }],
  [DeployTarget.NativeApp, { kind: DeployKind.NativeApp }],
]);

// Release platforms (`<GOOS>-<GOARCH>`) of a `github-release` deployable. The
// release manifest tool (cmds/ownsand-agent/release-manifest) accepts the same
// set.
export const ReleasePlatform = Object.freeze({
  LinuxAmd64: "linux-amd64",
  LinuxArm64: "linux-arm64",
  DarwinAmd64: "darwin-amd64",
  DarwinArm64: "darwin-arm64",
  WindowsAmd64: "windows-amd64",
  WindowsArm64: "windows-arm64",
});

// Platforms that the deploy workflow can build with cgo: only on a native
// runner, and the macOS runner is arm64.
const cgoPlatforms = new Set([ReleasePlatform.DarwinArm64]);

// The executable name, which also names the release assets.
const binaryName = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/;

// GitHub must preserve license asset names so they match SHA256SUMS.
const licenseAssetName = /^[A-Za-z0-9_+@-]+(?:\.[A-Za-z0-9_+@-]+)*$/;

// The release assets that the workflow adds to every binary release. A
// license file must not have one of these names.
const reservedAssetNames = new Set([
  "SHA256SUMS",
  "GO-LICENSE",
  "THIRD-PARTY-LICENSES.txt",
]);

// A Go symbol for `go build -ldflags -X`: `<import path>.<name>`.
const goSymbol = /^[A-Za-z0-9_.\/-]+\.[A-Za-z_][A-Za-z0-9_]*$/;

// A Go import path has no empty, `.` or `..` element. Such an element lets a
// value with the package prefix name a package outside the package directory.
function hasPlainImportPath(symbol) {
  return symbol
    .slice(0, symbol.lastIndexOf("."))
    .split("/")
    .every((element) => !["", ".", ".."].includes(element));
}

// The release manifest object key inside the releases bucket.
const manifestObjectKey = /^(?!.*\.\.)(?!.*\/\/)[a-z0-9][a-z0-9._\/-]*\.json$/;

// The agent accepts only MAJOR.MINOR.PATCH as an update target, and npm would
// give a pre-release the `latest` tag, so a published version must not have a
// prefix or a pre-release suffix.
const publishedReleaseVersion =
  /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/;

// A nonempty list of different strings, or undefined.
function stringList(value) {
  if (
    !Array.isArray(value) ||
    value.length === 0 ||
    !value.every((v) => typeof v === "string" && v !== "") ||
    new Set(value).size !== value.length
  ) {
    return undefined;
  }
  return value;
}

function assetNames(binary, platforms) {
  return platforms.map((p) =>
    p.startsWith("windows-") ? `${binary}-${p}.exe` : `${binary}-${p}`,
  );
}

// Validates the fields of a `github-release` deployable.
function binaryFields(name, deploy, dir) {
  if (typeof deploy.binary !== "string" || !binaryName.test(deploy.binary)) {
    throw new DeployPlanError(
      `${name}: deploy.binary must be an executable name matching ${binaryName}`,
    );
  }
  const known = Object.values(ReleasePlatform);
  const platforms = stringList(deploy.platforms);
  if (!platforms || !platforms.every((p) => known.includes(p))) {
    throw new DeployPlanError(
      `${name}: deploy.platforms must be a nonempty list of different platforms from ${known.join(", ")}`,
    );
  }
  const cgo =
    deploy.cgoPlatforms === undefined ? [] : stringList(deploy.cgoPlatforms);
  if (!cgo || !cgo.every((p) => platforms.includes(p) && cgoPlatforms.has(p))) {
    throw new DeployPlanError(
      `${name}: deploy.cgoPlatforms must be a nonempty list of different entries of deploy.platforms from ${[...cgoPlatforms].join(", ")}`,
    );
  }
  let versionVariable = "";
  if (deploy.versionVariable !== undefined) {
    versionVariable = deploy.versionVariable;
    if (
      typeof versionVariable !== "string" ||
      !goSymbol.test(versionVariable) ||
      !hasPlainImportPath(versionVariable) ||
      !versionVariable.startsWith(`github.com/delinoio/mono/${dir}/`)
    ) {
      throw new DeployPlanError(
        `${name}: deploy.versionVariable must be a Go variable <import path>.<name> inside github.com/delinoio/mono/${dir}/`,
      );
    }
  }
  let entitlements = "";
  if (deploy.entitlements !== undefined) {
    const path = entitlementsPath(dir, deploy.entitlements);
    if (!path || !path.endsWith(".plist")) {
      throw new DeployPlanError(
        `${name}: deploy.entitlements must be a .plist file inside the package`,
      );
    }
    if (!platforms.some((p) => p.startsWith("darwin-"))) {
      throw new DeployPlanError(
        `${name}: deploy.entitlements needs a darwin platform`,
      );
    }
    entitlements = path;
  }
  const rawLicenses = stringList(deploy.licenseFiles);
  const licenseFiles = rawLicenses?.map(relativePath);
  if (!licenseFiles || licenseFiles.some((p) => p === undefined)) {
    throw new DeployPlanError(
      `${name}: deploy.licenseFiles must be a nonempty list of different file paths relative to the repository root`,
    );
  }
  const taken = new Set([
    ...reservedAssetNames,
    ...assetNames(deploy.binary, platforms),
  ]);
  for (const [index, file] of licenseFiles.entries()) {
    const base = posix.basename(file);
    if (!licenseAssetName.test(base)) {
      throw new DeployPlanError(
        `${name}: deploy.licenseFiles path ${JSON.stringify(rawLicenses[index])} has an invalid release asset basename`,
      );
    }
    if (taken.has(base)) {
      throw new DeployPlanError(
        `${name}: deploy.licenseFiles has a second release asset named ${base}`,
      );
    }
    taken.add(base);
  }
  let manifest = { objectKey: "", publicUrl: "" };
  if (deploy.updateManifest !== undefined) {
    const { objectKey, publicUrl } = deploy.updateManifest ?? {};
    if (typeof objectKey !== "string" || !manifestObjectKey.test(objectKey)) {
      throw new DeployPlanError(
        `${name}: deploy.updateManifest.objectKey must be a .json object key matching ${manifestObjectKey}`,
      );
    }
    let url;
    try {
      url = new URL(publicUrl);
    } catch {
      url = undefined;
    }
    if (
      typeof publicUrl !== "string" ||
      url?.protocol !== "https:" ||
      url.href !== publicUrl ||
      url.username !== "" ||
      url.password !== "" ||
      url.pathname !== `/${objectKey}` ||
      url.search !== "" ||
      url.hash !== "" ||
      // A URL parser drops a bare `?` or `#` delimiter, so it leaves `search`
      // and `hash` empty. Compare the exact canonical string to reject them.
      publicUrl !== `https://${url.host}/${objectKey}`
    ) {
      throw new DeployPlanError(
        `${name}: deploy.updateManifest.publicUrl must be https://<host>/${objectKey}`,
      );
    }
    manifest = { objectKey, publicUrl };
  }
  // The Gateway packager owns the archive layout and builds both images
  // from the same console. Never fall back to a CLI-only Go build.
  if (
    dir === "cmds/delino-gateway" &&
    (name !== "delino-gateway" ||
      deploy.binary !== name ||
      platforms.length !== 2 ||
      !platforms.includes(ReleasePlatform.LinuxAmd64) ||
      !platforms.includes(ReleasePlatform.LinuxArm64) ||
      versionVariable ||
      deploy.updateManifest !== undefined ||
      licenseFiles.length !== 2 ||
      !licenseFiles.includes("oss-servers/gateway/LICENSE") ||
      !licenseFiles.includes("oss-servers/gateway/NOTICE"))
  ) {
    throw new DeployPlanError(
      `${name}: the delino-gateway package must match the Gateway Linux archive and image build`,
    );
  }
  return {
    binary: deploy.binary,
    platforms,
    cgoPlatforms: cgo,
    versionVariable,
    entitlements,
    licenseFiles,
    manifestObjectKey: manifest.objectKey,
    manifestPublicUrl: manifest.publicUrl,
  };
}

const dependencyFields = [
  "dependencies",
  "devDependencies",
  "peerDependencies",
  "optionalDependencies",
];

// Changesets release types that the planner treats differently.
export const ReleaseType = Object.freeze({
  None: "none",
});

// The release script tags each release `<name>@<version>`, and Git rejects a
// reference name that contains `..`, so a deployable name must not contain two
// consecutive dots. A trailing dot stays valid, because the version follows it.
const deployableName = /^(?!.*\.\.)[a-z0-9][a-z0-9._-]*$/;

// The release step tags every release whose version advances as
// `<name>@<version>`, deployable or not, so the name of any package that can be
// released must form a valid Git ref. Git rejects a ref that contains `..`,
// `@{`, an ASCII control character, a space, or one of `~ ^ : ? * [ \`, that
// has an empty path component, or that has a component starting with `.` or,
// except the last one, ending with `.lock`. `git tag` also reads a leading `-`
// as an option. The version is a Changesets semver, so only the name can break
// these rules. This mirrors `git check-ref-format refs/tags/<name>@<version>`
// without a Git dependency in the planner.
const forbiddenTagCharacters = /[\u0000- \u007f~^:?*[\\]/;

// Throws when `<name>@<version>` cannot be a Git tag. `version` is only used
// in the diagnostic, so `check()` passes the manifest version or a placeholder.
function checkReleaseTagName(name, version) {
  const components = name.split("/");
  const last = components.length - 1;
  const valid =
    !forbiddenTagCharacters.test(name) &&
    !name.startsWith("-") &&
    !name.includes("..") &&
    !name.includes("@{") &&
    !name.startsWith("/") &&
    !name.includes("//") &&
    components.every(
      (component, index) =>
        !component.startsWith(".") &&
        (index === last || !component.endsWith(".lock")),
    );
  if (!valid) {
    throw new DeployPlanError(
      `${name}: a release name must form a valid Git tag, but ${JSON.stringify(
        `${name}@${version}`,
      )} cannot be one`,
    );
  }
}

// The deploy workflow builds the image of a server with
// `docker build --tag <imageName>:<sha>`, so the unscoped name is a container image
// repository name: lowercase alphanumeric runs joined by one separator, where
// a separator is `.`, `_`, `__` or one or more `-`. This is the repository
// path component grammar of the OCI distribution specification. A static-site
// deployable has no image and keeps the looser `deployableName` rule.
const serverImageName = /^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*$/;

// A VPS service name is a container name, a Docker network alias that
// the reverse proxy resolves, and a file name on the VPS, so it allows no
// dots and no other characters that a shell, DNS or a path would interpret.
const serverServiceName = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;

// A fully qualified host name of lowercase DNS labels. The reverse proxy
// requests a certificate for it, so it must have at least two labels.
const serverHostname =
  /^(?=.{1,253}$)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/;

// A Cloudflare Pages project name is passed to `wrangler pages deploy
// --project-name`. The provider accepts only lowercase letters, digits and
// hyphens, beginning and ending with a letter or digit, so the planner rejects
// other names before any build or upload. The provider also limits a name to
// 58 characters, so a longer name fails here and not after the build.
const pagesProjectName = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/;
const pagesProjectNameMaxLength = 58;

// `deploy.buildEnv` maps build-time variables of a static site to GitHub
// repository variables. The site build runs third-party build plugins without
// secrets, and only `PUBLIC_` variables are inlined into a public bundle, so
// the field may set only `PUBLIC_` names; it cannot change `PATH`,
// `NODE_OPTIONS` or another variable that controls the build tools.
const buildEnvName = /^PUBLIC_[A-Z0-9_]+$/;

// A GitHub configuration variable name: letters, digits and underscores, not
// starting with a digit or the reserved `GITHUB_` prefix. GitHub stores the
// names in upper case, so the manifest uses upper case too.
const repositoryVariableName = /^(?!GITHUB_)[A-Z_][A-Z0-9_]*$/;

// The container listens on this port inside its own network namespace. Ports
// below 1024 need privileges that the non-root server images do not have.
const minimumVpsPort = 1024;
const maximumVpsPort = 65535;

// Stable identifiers of the `deploy.upstreamProtocol` manifest field: the
// protocol that the reverse proxy uses toward the container. `h2c` (HTTP/2
// without TLS) is for servers whose bidirectional streams need HTTP/2 from end
// to end; every other server keeps the default `http1`.
export const UpstreamProtocol = Object.freeze({
  Http1: "http1",
  H2c: "h2c",
});

// `vps-deploy.sh` receives the UDP host ports of a server as one argument:
// a comma-separated list, or this value when the server publishes none.
export const noUdpPorts = "none";

export class DeployPlanError extends Error {}

const npmPackageName = /^@delino\/[a-z0-9][a-z0-9._-]*$/;

// The manifest URL must name this repository, or npm trusted publishing
// rejects the upload.
const npmRepositoryUrl = "git+https://github.com/delinoio/mono.git";

// Validates an `npm` deployable. It has no other `deploy` field: the manifest
// itself describes the published package.
function npmPackage({ dir, manifest }) {
  const { name, deploy, publishConfig, repository } = manifest;
  const fail = (rule) => {
    throw new DeployPlanError(`${name}: ${rule}`);
  };
  if (!npmPackageName.test(name))
    fail(`an npm package name must match ${npmPackageName}`);
  if (Object.keys(deploy).length !== 1)
    fail(`deploy.target ${DeployTarget.Npm} allows no other deploy field`);
  if (manifest.private !== undefined)
    fail("an npm package must not set private");
  if (publishConfig?.access !== "public")
    fail("publishConfig.access must be public");
  if (repository?.url !== npmRepositoryUrl || repository.directory !== dir)
    fail(
      `repository must have the url ${npmRepositoryUrl} and directory ${dir}`,
    );
  return {
    name,
    dir,
    kind: DeployKind.NpmPackage,
    target: deploy.target,
    // The destination, which `rejectSharedDestinations` compares.
    project: name,
  };
}

// Each native app has its own build jobs and Play credentials.
const nativeApps = new Map([
  ["@apps/delidev", "apps/delidev"],
  ["@apps/lino", "apps/lino"],
]);

function nativeApp({ dir, manifest }) {
  const { name, deploy } = manifest;
  if (
    nativeApps.get(name) !== dir ||
    Object.keys(deploy).some((key) => !["target", "googlePlay"].includes(key))
  )
    throw new DeployPlanError(
      `${name}: deploy.target ${DeployTarget.NativeApp} is allowed only for @apps/delidev and @apps/lino in their app directories and allows no other deploy field than googlePlay`,
    );
  if (typeof deploy.googlePlay !== "boolean")
    throw new DeployPlanError(`${name}: deploy.googlePlay must be a boolean`);
  return {
    name,
    dir,
    kind: DeployKind.NativeApp,
    target: deploy.target,
    googlePlay: deploy.googlePlay,
    // The destination, which `rejectSharedDestinations` compares.
    project: name,
  };
}

// Changesets ignores the app until its release setup is complete. An app
// without the public key of the update signatures would never update itself,
// so the change that releases the app must have the key.
function checkNativeAppReleases(repoRoot, packages) {
  // Only DeliDev publishes an automatic update manifest.
  const app = packages.find(
    ({ manifest }) =>
      manifest.name === "@apps/delidev" &&
      manifest.deploy?.target === DeployTarget.NativeApp,
  );
  const changesetConfig = join(repoRoot, ".changeset", "config.json");
  if (!app || !existsSync(changesetConfig)) return;
  const { ignore = [] } = JSON.parse(readFileSync(changesetConfig, "utf8"));
  if (ignore.includes(app.manifest.name)) return;
  const file = `${app.dir}/src-tauri/tauri.conf.json`;
  const { plugins } = JSON.parse(readFileSync(join(repoRoot, file), "utf8"));
  if (!plugins?.updater?.pubkey)
    throw new DeployPlanError(
      `${app.manifest.name}: Changesets releases the app, but plugins.updater.pubkey in ${file} is empty`,
    );
}

// A published package must not depend on a workspace package that npm does
// not have. Development dependencies are not installed for a consumer.
function checkNpmDependencies(packages, packagesByName) {
  const packagesByDir = new Map(packages.map((pkg) => [pkg.dir, pkg]));
  for (const { dir, manifest } of packages) {
    if (manifest.deploy?.target !== DeployTarget.Npm) continue;
    for (const field of dependencyFields) {
      if (field === "devDependencies") continue;
      for (const [key, spec] of Object.entries(manifest[field] ?? {})) {
        const name = workspaceTarget(
          key,
          spec,
          dir,
          packagesByName,
          packagesByDir,
        );
        if (name === undefined) continue;
        const target = packagesByName.get(name)?.manifest.deploy?.target;
        if (target !== DeployTarget.Npm) {
          throw new DeployPlanError(
            `${manifest.name}: ${field} names ${name}, which is not an npm deployable`,
          );
        }
      }
    }
  }
}

function deployable(pkg) {
  const { name, deploy } = pkg.manifest;
  if (deploy === undefined) return undefined;
  // A manifest can omit the name or give a non-string one. Report the package
  // directory, because there is no usable name to report.
  if (typeof name !== "string") {
    throw new DeployPlanError(
      `${pkg.dir}: a deployable package name must be a string, got ${
        JSON.stringify(name) ?? "no name"
      }`,
    );
  }
  const rule = targetRules.get(deploy?.target);
  if (!rule) {
    throw new DeployPlanError(
      `${name}: deploy.target must be one of ${Object.values(DeployTarget).join(", ")}`,
    );
  }
  if (rule.kind === DeployKind.NpmPackage) return npmPackage(pkg);
  if (rule.kind === DeployKind.NativeApp) return nativeApp(pkg);
  // Turbo, Changesets and deploy.needs use the full workspace name. Only
  // app and server packages can carry a scope, and it must match the path.
  const scoped = rule.kind !== DeployKind.Binary && name === `@${pkg.dir}`;
  const localName = scoped ? name.slice(`@${rule.root}/`.length) : name;
  if (!deployableName.test(localName)) {
    throw new DeployPlanError(
      `${name}: a deployable package name must match ${deployableName}` +
        (rule.kind === DeployKind.Binary
          ? ""
          : ` or use the matching @${rule.root}/ scope and directory name`),
    );
  }
  if (!pkg.dir.startsWith(`${rule.root}/`)) {
    throw new DeployPlanError(
      `${name}: deploy.target ${deploy.target} is allowed only under ${rule.root}/`,
    );
  }
  const needs = deploy.needs ?? [];
  if (
    !Array.isArray(needs) ||
    (deploy.needs !== undefined && needs.length === 0) ||
    !needs.every((n) => typeof n === "string" && n !== "") ||
    new Set(needs).size !== needs.length
  ) {
    throw new DeployPlanError(
      `${name}: deploy.needs must be a nonempty list of different deployable package names`,
    );
  }
  const base = { name, dir: pkg.dir, kind: rule.kind, target: deploy.target };
  // Only a static site build reads `deploy.buildEnv`: a server reads its
  // configuration from Infisical when it deploys, and a binary build takes
  // no repository variables.
  if (
    deploy.target !== DeployTarget.CloudflarePages &&
    deploy.buildEnv !== undefined
  ) {
    throw new DeployPlanError(
      `${name}: deploy.buildEnv is allowed only for the ${DeployTarget.CloudflarePages} target`,
    );
  }
  // Only the reverse proxy of the VPS routes host names to a deployable.
  if (
    deploy.target !== DeployTarget.VPS &&
    deploy.additionalHostnames !== undefined
  ) {
    throw new DeployPlanError(
      `${name}: deploy.additionalHostnames is allowed only for the ${DeployTarget.VPS} target`,
    );
  }
  if (deploy.target === DeployTarget.GithubRelease) {
    return { ...base, ...binaryFields(name, deploy, pkg.dir) };
  }
  if (rule.kind === DeployKind.Server) {
    if (!serverImageName.test(localName)) {
      throw new DeployPlanError(
        `${name}: a server package name must be a container image repository name matching ${serverImageName}`,
      );
    }
    if (typeof deploy.service !== "string" || deploy.service === "") {
      throw new DeployPlanError(`${name}: deploy.service is required`);
    }
    if (!serverServiceName.test(deploy.service)) {
      throw new DeployPlanError(
        `${name}: deploy.service must match ${serverServiceName}`,
      );
    }
    if (typeof deploy.hostname !== "string" || deploy.hostname === "") {
      throw new DeployPlanError(`${name}: deploy.hostname is required`);
    }
    if (!serverHostname.test(deploy.hostname)) {
      throw new DeployPlanError(
        `${name}: deploy.hostname must be a lowercase fully qualified host name`,
      );
    }
    // The same container also serves each additional host name, through the
    // same reverse proxy site. The primary host name stays first.
    const additionalHostnames = deploy.additionalHostnames ?? [];
    if (
      !Array.isArray(additionalHostnames) ||
      (deploy.additionalHostnames !== undefined &&
        additionalHostnames.length === 0) ||
      !additionalHostnames.every(
        (h) =>
          typeof h === "string" &&
          serverHostname.test(h) &&
          h !== deploy.hostname,
      ) ||
      new Set(additionalHostnames).size !== additionalHostnames.length
    ) {
      throw new DeployPlanError(
        `${name}: deploy.additionalHostnames must be a nonempty list of different lowercase fully qualified host names other than deploy.hostname`,
      );
    }
    if (
      !Number.isInteger(deploy.port) ||
      deploy.port < minimumVpsPort ||
      deploy.port > maximumVpsPort
    ) {
      throw new DeployPlanError(
        `${name}: deploy.port must be an integer from ${minimumVpsPort} to ${maximumVpsPort}`,
      );
    }
    // Default only an omitted field. An explicit `null` is not a protocol, so
    // it must fail the enum check below like any other unsupported value.
    const upstreamProtocol =
      deploy.upstreamProtocol === undefined
        ? UpstreamProtocol.Http1
        : deploy.upstreamProtocol;
    if (!Object.values(UpstreamProtocol).includes(upstreamProtocol)) {
      throw new DeployPlanError(
        `${name}: deploy.upstreamProtocol must be one of ${Object.values(UpstreamProtocol).join(", ")}`,
      );
    }
    if (deploy.target === DeployTarget.Fly) {
      if (deploy.udpPorts !== undefined) {
        throw new DeployPlanError(
          `${name}: deploy.udpPorts requires the vps target`,
        );
      }
      // Fly apps have a dedicated deploy token for the matching service.
      if (
        !localName.endsWith("-api") ||
        deploy.service !== localName ||
        `delino-${localName}`.length > 63
      ) {
        throw new DeployPlanError(
          `${name}: Fly requires deploy.service to match the -api package and delino-<service> to fit a DNS label`,
        );
      }
    }
    const udpPorts = deploy.udpPorts ?? [];
    // The VPS publishes each UDP port on the same host port, so ports
    // below 1024 are excluded like the container port (UDP 443 belongs to
    // the reverse proxy).
    if (
      !Array.isArray(udpPorts) ||
      (deploy.udpPorts !== undefined && udpPorts.length === 0) ||
      !udpPorts.every(
        (p) =>
          Number.isInteger(p) && p >= minimumVpsPort && p <= maximumVpsPort,
      ) ||
      new Set(udpPorts).size !== udpPorts.length
    ) {
      throw new DeployPlanError(
        `${name}: deploy.udpPorts must be a nonempty list of different integers from ${minimumVpsPort} to ${maximumVpsPort}`,
      );
    }
    return {
      ...base,
      imageName: localName,
      service: deploy.service,
      hostname: deploy.hostname,
      // `vps-deploy.sh` receives every host name of the server as one
      // comma-separated argument, the primary host name first.
      hostnames: [deploy.hostname, ...additionalHostnames].join(","),
      // Strings, so that the deploy loop can require nonempty string fields.
      port: String(deploy.port),
      upstreamProtocol,
      udpPorts: udpPorts.length > 0 ? udpPorts.join(",") : noUdpPorts,
    };
  }
  if (typeof deploy.project !== "string" || deploy.project === "") {
    throw new DeployPlanError(`${name}: deploy.project is required`);
  }
  if (!pagesProjectName.test(deploy.project)) {
    throw new DeployPlanError(
      `${name}: deploy.project must contain only lowercase letters, digits and hyphens, and must begin and end with a letter or digit`,
    );
  }
  if (deploy.project.length > pagesProjectNameMaxLength) {
    throw new DeployPlanError(
      `${name}: deploy.project must be at most ${pagesProjectNameMaxLength} characters long`,
    );
  }
  // Only an omitted field selects the default. An explicit `null` (or any
  // other non-string value) is invalid and must not fall back to `dist`.
  const raw = deploy.output === undefined ? "dist" : deploy.output;
  // The output must be a directory inside the package, never the package
  // root itself (`""` or `"."`) or a path outside it.
  const output =
    typeof raw === "string" ? posix.normalize(raw).replace(/\/+$/, "") : "";
  if (
    output === "" ||
    output === "." ||
    output.startsWith("/") ||
    output === ".." ||
    output.startsWith("../")
  ) {
    throw new DeployPlanError(
      `${name}: deploy.output must be a directory inside the package`,
    );
  }
  // The deploy workflow carries the output through tab-separated and
  // line-separated transports (`jq @tsv` and `mapfile`), which corrupt tabs,
  // line breaks, other control characters and backslashes.
  if (/[\u0000-\u001f\u007f\\]/.test(output)) {
    throw new DeployPlanError(
      `${name}: deploy.output must not contain control characters or a backslash`,
    );
  }
  return {
    ...base,
    project: deploy.project,
    output: `${pkg.dir}/${output}`,
    buildEnv: checkBuildEnv(name, deploy.buildEnv),
  };
}

// Returns the `deploy.buildEnv` map of a static site, or an empty map when
// the field is not set.
function checkBuildEnv(name, buildEnv) {
  if (buildEnv === undefined) return {};
  if (
    buildEnv === null ||
    typeof buildEnv !== "object" ||
    Array.isArray(buildEnv) ||
    Object.keys(buildEnv).length === 0
  ) {
    throw new DeployPlanError(
      `${name}: deploy.buildEnv must be a nonempty map of build-time variable names to GitHub repository variable names`,
    );
  }
  for (const [variable, source] of Object.entries(buildEnv)) {
    if (!buildEnvName.test(variable)) {
      throw new DeployPlanError(
        `${name}: deploy.buildEnv key ${JSON.stringify(variable)} must match ${buildEnvName}`,
      );
    }
    if (typeof source !== "string" || !repositoryVariableName.test(source)) {
      throw new DeployPlanError(
        `${name}: deploy.buildEnv.${variable} must be a GitHub repository variable name matching ${repositoryVariableName}`,
      );
    }
  }
  return { ...buildEnv };
}

// Returns the workspace package that a dependency entry links, or undefined
// when it links none. pnpm links a workspace package only through the
// `workspace:` protocol (`linkWorkspacePackages` is off), so a plain range or
// a registry alias such as `npm:lodash@4` never links one, even when its key
// names a workspace package. A pnpm alias links another package under the
// key: `"provider": "workspace:z@*"` names package `z`, and
// `"client": "workspace:../z"` names the package in that directory, relative
// to the declaring package.
function workspaceTarget(
  key,
  spec,
  declaringDir,
  packagesByName,
  packagesByDir,
) {
  if (typeof spec !== "string" || !spec.startsWith("workspace:"))
    return undefined;
  const target = spec.slice("workspace:".length);
  if (target.startsWith("./") || target.startsWith("../")) {
    const pkg = packagesByDir.get(
      posix.normalize(posix.join(declaringDir, target)).replace(/\/+$/, ""),
    );
    return pkg?.manifest.name;
  }
  const alias = namedWorkspaceAlias(target);
  if (alias && packagesByName.has(alias)) return alias;
  return key;
}

// Orders the selected names so that every workspace dependency and every
// deployable in `deploy.needs`, direct or through unselected packages, comes
// before its dependents. Among the packages whose dependencies are already
// ordered, the alphabetically first one comes next, so the result is stable.
function topologicalOrder(selected, packagesByName) {
  const packagesByDir = new Map(
    [...packagesByName.values()].map((pkg) => [pkg.dir, pkg]),
  );
  // Selected packages that each package depends on, transitively.
  const reach = new Map();
  const state = new Map();
  const visit = (name, path) => {
    if (state.get(name) === "done") return reach.get(name);
    if (state.get(name) === "visiting") {
      throw new DeployPlanError(
        `dependency cycle: ${[...path, name].join(" -> ")}`,
      );
    }
    state.set(name, "visiting");
    const { manifest, dir } = packagesByName.get(name);
    const deps = new Set([
      ...dependencyFields.flatMap((field) =>
        Object.entries(manifest[field] ?? {}).map(([key, spec]) =>
          workspaceTarget(key, spec, dir, packagesByName, packagesByDir),
        ),
      ),
      // `checkNeeds` has validated these names.
      ...(manifest.deploy?.needs ?? []),
    ]);
    const reached = new Set();
    for (const dep of [...deps].sort()) {
      if (dep === undefined || !packagesByName.has(dep)) continue;
      if (selected.has(dep)) reached.add(dep);
      for (const transitive of visit(dep, [...path, name])) {
        reached.add(transitive);
      }
    }
    state.set(name, "done");
    reach.set(name, reached);
    return reached;
  };
  for (const name of [...selected].sort()) visit(name, []);

  const ordered = [];
  const remaining = new Set(selected);
  while (remaining.size > 0) {
    const next = [...remaining]
      .filter((name) =>
        [...reach.get(name)].every((dep) => !remaining.has(dep)),
      )
      .sort()[0];
    ordered.push(next);
    remaining.delete(next);
  }
  return ordered;
}

// The deploy jobs use changeset ids in API paths and output maps.
function checkChangesetId(id) {
  if (typeof id !== "string" || !/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(id)) {
    throw new DeployPlanError(
      `changeset id ${JSON.stringify(id)} is not a plain file name`,
    );
  }
  return id;
}

// Matches the files that @changesets/read (1.0.1, used by @changesets/cli
// 3.0.3) reads as changesets, by base name.
export function isChangesetFile(file) {
  return (
    !file.startsWith(".") &&
    file.endsWith(".md") &&
    !/^README\.md$/i.test(file) &&
    !["AGENTS.md", "CLAUDE.md", "GEMINI.md"].includes(file)
  );
}

// A pending changeset must be a regular file: Changesets follows a symlink and
// reads its target, which can lie outside `.changeset/`, and a directory named
// `x.md` makes the reader fail. A missing file is accepted here, because the
// status of a base revision can name a changeset that is already consumed.
function checkChangesetFile(repoRoot, id) {
  const file = join(repoRoot, ".changeset", `${id}.md`);
  let stat;
  try {
    stat = lstatSync(file);
  } catch (error) {
    if (error?.code === "ENOENT") return;
    throw error;
  }
  if (!stat.isFile() || stat.isSymbolicLink()) {
    throw new DeployPlanError(
      `changeset ${id}: .changeset/${id}.md is not a regular file`,
    );
  }
}

// The deploy workflow records each planned changeset from the selected Git
// revision with `git rev-parse "$SHA:.changeset/<id>.md"`. A committed symlink
// is a Git blob, so Git cannot resolve a child path under it, while the
// filesystem resolves the parent path before `checkChangesetFile` runs
// `lstat`, so a regular file behind a symlinked directory looks regular. Reject
// a symlinked or non-directory `.changeset` (also the `pre` subdirectory, which
// the reader scans) before any file is checked, also when no changeset is
// pending: Git reads `.changeset/config.json` through the same path. A missing
// directory is accepted, because a repository without Changesets state has
// nothing to resolve.
function checkChangesetDirectories(repoRoot) {
  for (const dir of [".changeset", ".changeset/pre"]) {
    let stat;
    try {
      stat = lstatSync(join(repoRoot, dir));
    } catch (error) {
      if (error?.code === "ENOENT") continue;
      throw error;
    }
    if (!stat.isDirectory() || stat.isSymbolicLink()) {
      throw new DeployPlanError(
        `${dir} is not a regular directory (a symlink or another file type is not allowed)`,
      );
    }
  }
}

// Changesets prerelease mode keeps its state in `.changeset/pre.json` (also
// after `changeset pre exit`, until a version run removes it) and moves
// consumed changesets into `.changeset/pre/`. The deployment plan and the
// release job assume stable versioning, so reject the file before any
// versioning runs. Any entry at that path counts, including a directory.
function checkNoPrereleaseMode(repoRoot) {
  try {
    lstatSync(join(repoRoot, ".changeset", "pre.json"));
  } catch (error) {
    if (error?.code === "ENOENT") return;
    throw error;
  }
  throw new DeployPlanError(
    "Changesets prerelease mode is not supported: .changeset/pre.json exists (any mode, including exit). Remove it and run `changeset version` outside prerelease mode before deploying",
  );
}

// Applies the plan rules that do not depend on a release to the repository:
// every pending changeset file name and every deployable manifest. CI runs
// this, so a change that would stop every deployment fails in its own pull
// request.
export function check(repoRoot) {
  checkChangesetDirectories(repoRoot);
  checkNoPrereleaseMode(repoRoot);
  // The reader also reads `.changeset/pre/*.md`, with the id `pre/<name>`.
  const list = (dir, prefix) =>
    existsSync(dir)
      ? readdirSync(dir)
          .filter(isChangesetFile)
          .map((file) => prefix + file.slice(0, -".md".length))
      : [];
  const changesetDir = join(repoRoot, ".changeset");
  const ids = [
    ...list(changesetDir, ""),
    ...list(join(changesetDir, "pre"), "pre/"),
  ];
  for (const id of ids) {
    checkChangesetId(id);
    checkChangesetFile(repoRoot, id);
  }
  const packages = readWorkspacePackages(repoRoot);
  plan({ changesets: [], releases: [] }, packages);
  checkNativeAppReleases(repoRoot, packages);
  // The release workflow ships these files, so a missing one would fail a
  // release only after the version tags exist.
  for (const pkg of packages) {
    const d = deployable(pkg);
    if (d?.target !== DeployTarget.GithubRelease) continue;
    // The release script ships a license file only as a regular file that is
    // not a symlink, so a directory or a symlink there fails the release
    // after the tags exist. `codesign` reads the entitlements file by path, so
    // it may be a symlink to a regular file.
    const inputs = [
      ...d.licenseFiles.map((file) => ({ file, followSymlinks: false })),
      ...(d.entitlements
        ? [{ file: d.entitlements, followSymlinks: true, isEntitlements: true }]
        : []),
    ];
    for (const { file, followSymlinks, isEntitlements } of inputs) {
      const path = join(repoRoot, file);
      let stat;
      try {
        stat = followSymlinks ? statSync(path) : lstatSync(path);
      } catch (error) {
        if (error?.code === "ENOENT" || error?.code === "ENOTDIR") {
          // A dangling entitlements symlink is also a missing file.
          throw new DeployPlanError(`${d.name}: ${file} does not exist`);
        }
        throw error;
      }
      if (!stat.isFile()) {
        throw new DeployPlanError(
          `${d.name}: ${file} is not a regular file${
            followSymlinks ? "" : " (a directory or a symlink is not allowed)"
          }`,
        );
      }
      if (isEntitlements) {
        // The signing job requires the virtualization entitlement as a
        // top-level boolean true after signing, on macOS only.
        const problem = entitlementsPlistProblem(readFileSync(path, "utf8"));
        if (problem) throw new DeployPlanError(`${d.name}: ${file} ${problem}`);
      }
    }
  }
  // The plan above has no releases, so it cannot see a release name. Check the
  // name of every workspace package here, so the pull request that adds or
  // renames a package fails before a later release could. A deployable with a
  // non-string name has already failed in the plan; another package with no
  // usable name is not in scope, so it is skipped.
  for (const { manifest } of packages) {
    if (typeof manifest.name !== "string") continue;
    checkReleaseTagName(
      manifest.name,
      typeof manifest.version === "string" ? manifest.version : "<version>",
    );
  }
  return ids;
}

// Two deployables that name the same server service or Pages project would
// overwrite each other, while both get a release tag. Two servers
// with the same host name (primary or additional) would replace each other's
// reverse proxy route, and
// two that publish the same UDP port could not run at the same time.
// Checks every deployable of the workspace, selected or not.
function rejectSharedDestinations(packages) {
  const owners = new Map();
  for (const pkg of packages) {
    const d = deployable(pkg);
    if (!d) continue;
    const keys = [`${d.target}:${d.service ?? d.project ?? d.binary}`];
    if (d.imageName) keys.push(`image:${d.imageName}`, `registry:${d.service}`);
    if (d.manifestObjectKey)
      keys.push(`${d.target}-manifest:${d.manifestObjectKey}`);
    if (d.hostnames !== undefined) {
      for (const hostname of d.hostnames.split(","))
        keys.push(`server-hostname:${hostname}`);
    }
    if (d.udpPorts !== undefined && d.udpPorts !== noUdpPorts) {
      for (const port of d.udpPorts.split(","))
        keys.push(`${d.target}-udp:${port}`);
    }
    for (const key of keys) {
      const owner = owners.get(key);
      if (owner) {
        throw new DeployPlanError(
          `${owner} and ${d.name} both deploy to ${key}`,
        );
      }
      owners.set(key, d.name);
    }
  }
}

// `deploy.needs` names the deployables that must deploy before this one when
// a run deploys both. A deployable that the run does not select is already
// deployed, so `needs` only orders and never selects. Servers deploy before
// static sites, so a server cannot need a static site. Checks every
// deployable of the workspace, selected or not, including cycles.
function checkNeeds(packages, packagesByName) {
  const kinds = new Map();
  for (const pkg of packages) {
    const d = deployable(pkg);
    if (d) kinds.set(d.name, d.kind);
  }
  for (const [name, kind] of kinds) {
    for (const need of packagesByName.get(name).manifest.deploy.needs ?? []) {
      if (need === name) {
        throw new DeployPlanError(`${name}: deploy.needs must not name itself`);
      }
      if (!kinds.has(need)) {
        throw new DeployPlanError(
          `${name}: deploy.needs names ${need}, which is not a deployable workspace package`,
        );
      }
      if (kindOrder.indexOf(kinds.get(need)) > kindOrder.indexOf(kind)) {
        throw new DeployPlanError(
          `${name}: deploy.needs names ${need}, a ${kinds.get(need)} that deploys after every ${kind}`,
        );
      }
    }
  }
  topologicalOrder(new Set(kinds.keys()), packagesByName);
}

// Builds the deployment plan from the `changeset status` JSON and the
// workspace packages.
export function plan(status, packages) {
  // Only named packages can be released, depended on or ordered. A package
  // without a usable name is still passed whole to the destination checks, so
  // a nameless deployable keeps its own diagnostic.
  const packagesByName = new Map(
    packages
      .filter(
        ({ manifest }) =>
          typeof manifest.name === "string" && manifest.name !== "",
      )
      .map((pkg) => [pkg.manifest.name, pkg]),
  );
  const statusReleases = status.releases ?? [];
  const allReleases = statusReleases.map(({ name, type, newVersion }) => {
    if (!packagesByName.has(name)) {
      throw new DeployPlanError(`release ${name} is not a workspace package`);
    }
    // A task package is private, has no release or deployment, and its
    // binaries are embedded by another component, so a release for it would
    // only bump a version nothing publishes.
    if (taskPackageDirs.includes(packagesByName.get(name).dir)) {
      throw new DeployPlanError(
        `release ${name} is a task package, which is not released standalone; remove it from the changeset`,
      );
    }
    return { name, type, version: newVersion };
  });
  // A `none` release keeps its current version, whose tag may already exist.
  const releases = allReleases
    .filter((r) => r.type !== ReleaseType.None)
    .map(({ name, version }) => ({ name, version }));
  const versions = new Map(allReleases.map((r) => [r.name, r.version]));
  rejectSharedDestinations(packages);
  checkNeeds(packages, packagesByName);
  checkNpmDependencies(packages, packagesByName);
  const types = new Map(allReleases.map((r) => [r.name, r.type]));
  const byName = new Map(
    [...versions.keys()]
      .map((name) => deployable(packagesByName.get(name)))
      .filter(Boolean)
      // These kinds are published under their new version, so a `none`
      // release, which keeps its version, publishes nothing.
      .filter(
        (d) =>
          !versionedKinds.has(d.kind) || types.get(d.name) !== ReleaseType.None,
      )
      .map((d) => [d.name, { ...d, version: versions.get(d.name) }]),
  );
  for (const d of byName.values()) {
    if (
      versionedKinds.has(d.kind) &&
      !publishedReleaseVersion.test(d.version)
    ) {
      throw new DeployPlanError(
        `${d.name}: ${versionedKinds.get(d.kind)} release version must be MAJOR.MINOR.PATCH, not ${d.version}`,
      );
    }
  }
  // After the deployable map, so a deployable that fails its own name rule
  // keeps that diagnostic. A `none` release is checked too, because a later
  // run can advance the same package and tag it.
  for (const [name, version] of versions) checkReleaseTagName(name, version);
  // Order each deployment stage on its own: dependencies in an earlier stage
  // are already deployed, so the alphabetical tie-break applies within the
  // stage.
  const deployables = kindOrder.flatMap((kind) => {
    const names = [...byName.values()]
      .filter((d) => d.kind === kind)
      .map((d) => d.name);
    return topologicalOrder(new Set(names), packagesByName).map((name) =>
      byName.get(name),
    );
  });
  const changesets = status.changesets ?? [];
  // Changesets CLI 3.0.3 records the source IDs of every non-skipped release,
  // including `none` releases, after applying its config and package rules.
  // It also consumes empty changesets, which contribute to no release.
  const contributingChangesetIds = new Set(
    statusReleases.flatMap(({ changesets: ids }) => ids.map(checkChangesetId)),
  );
  return {
    // The deploy jobs check that these changeset files are still pending on
    // `main` before they upload, so a rerun of an old run cannot deploy a
    // superseded revision.
    changesets: changesets.map(({ id }) => checkChangesetId(id)),
    consumedChangesets: changesets
      .filter(
        ({ id, releases }) =>
          releases.length === 0 || contributingChangesetIds.has(id),
      )
      .map(({ id }) => id),
    releases: releases.sort((a, b) => a.name.localeCompare(b.name)),
    servers: deployables.filter((d) => d.kind === DeployKind.Server),
    staticSites: deployables.filter((d) => d.kind === DeployKind.StaticSite),
    binaries: deployables.filter((d) => d.kind === DeployKind.Binary),
    npmPackages: deployables
      .filter((d) => d.kind === DeployKind.NpmPackage)
      .map(({ project, ...d }) => d),
    nativeApps: deployables
      .filter((d) => d.kind === DeployKind.NativeApp)
      .map(({ project, ...d }) => d),
  };
}

export function main({
  argv = process.argv.slice(2),
  env = process.env,
  repoRoot = fileURLToPath(new URL("../..", import.meta.url)),
} = {}) {
  const [statusPath, changesetIdsPath] = argv;
  if (statusPath === "--check") {
    const ids = check(argv[1] ?? repoRoot);
    console.log(
      JSON.stringify({ event: "deploy_plan_check", changesets: ids }),
    );
    return undefined;
  }
  if (!statusPath) {
    throw new DeployPlanError(
      "usage: deploy-plan.mjs <changeset-status.json> [changeset-ids.json] | --check [repo-root]",
    );
  }
  // Before the status file is read or any release is selected.
  checkChangesetDirectories(repoRoot);
  checkNoPrereleaseMode(repoRoot);
  const status = JSON.parse(readFileSync(statusPath, "utf8"));
  const result = plan(status, readWorkspacePackages(repoRoot));
  // Before any plan artifact is written.
  for (const id of result.changesets) checkChangesetFile(repoRoot, id);
  if (changesetIdsPath) {
    writeFileSync(
      changesetIdsPath,
      JSON.stringify({
        changesets: result.changesets,
        consumedChangesets: result.consumedChangesets,
      }) + "\n",
    );
  }
  console.log(
    JSON.stringify({
      event: "deploy_plan",
      changesets: result.changesets,
      consumedChangesets: result.consumedChangesets,
      releases: result.releases,
      servers: result.servers.map((d) => d.name),
      staticSites: result.staticSites.map((d) => d.name),
      binaries: result.binaries.map((d) => d.name),
      npmPackages: result.npmPackages.map((d) => d.name),
      nativeApps: result.nativeApps.map((d) => d.name),
    }),
  );
  if (env.GITHUB_OUTPUT) {
    const delidev = result.nativeApps.find(
      (app) => app.name === "@apps/delidev",
    );
    const lino = result.nativeApps.find((app) => app.name === "@apps/lino");
    appendFileSync(
      env.GITHUB_OUTPUT,
      [
        `releases=${JSON.stringify(result.releases)}`,
        `servers=${JSON.stringify(result.servers)}`,
        `static_sites=${JSON.stringify(result.staticSites)}`,
        `binaries=${JSON.stringify(result.binaries)}`,
        `npm_packages=${JSON.stringify(result.npmPackages)}`,
        // Run the release job for any pending changeset, including one with
        // only `none` releases.
        `has_changesets=${result.changesets.length > 0}`,
        `has_servers=${result.servers.length > 0}`,
        `has_static_sites=${result.staticSites.length > 0}`,
        `has_binaries=${result.binaries.length > 0}`,
        `has_npm_packages=${result.npmPackages.length > 0}`,
        `delidev_version=${delidev?.version ?? ""}`,
        `delidev_google_play=${delidev?.googlePlay ?? false}`,
        `lino_version=${lino?.version ?? ""}`,
        `lino_google_play=${lino?.googlePlay ?? false}`,
        `gateway_version=${result.binaries.find((d) => d.dir === "cmds/delino-gateway")?.version ?? ""}`,
        // The macOS build job runs only for a cgo platform, and the macOS
        // signing job only for a darwin platform.
        `has_cgo_binaries=${result.binaries.some((d) => d.cgoPlatforms.length > 0)}`,
        `has_darwin_binaries=${result.binaries.some((d) => d.platforms.some((p) => p.startsWith("darwin-")))}`,
        "",
      ].join("\n"),
    );
  }
  if (env.GITHUB_STEP_SUMMARY) {
    const lines = ["## Deployment plan", ""];
    if (result.changesets.length === 0) {
      lines.push("No pending changesets. Nothing to deploy.");
    } else {
      lines.push("| Order | Package | Version | Kind | Target |");
      lines.push("| --- | --- | --- | --- | --- |");
      [
        ...result.servers,
        ...result.staticSites,
        ...result.binaries,
        ...result.npmPackages,
        ...result.nativeApps,
      ].forEach((d, i) => {
        lines.push(
          `| ${i + 1} | ${d.name} | ${d.version} | ${d.kind} | ${d.target} |`,
        );
      });
      lines.push("");
      lines.push(
        `Planned version bumps and tags: ${result.releases.map((r) => `${r.name}@${r.version}`).join(", ") || "none"}`,
      );
    }
    appendFileSync(env.GITHUB_STEP_SUMMARY, `${lines.join("\n")}\n`);
  }
  return result;
}

if (isWorkspaceCli(import.meta)) {
  try {
    main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "deploy_plan_error", message: error.message }),
    );
    process.exitCode = 2;
  }
}
