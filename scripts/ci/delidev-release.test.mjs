// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash, generateKeyPairSync } from "node:crypto";
import {
  cpSync,
  existsSync,
  linkSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  ANDROID_KEY_ALIAS,
  androidVersionCode,
  checkPlay,
  hasUploadedBuild,
  main,
  Platform,
  publish,
  readProfile,
  readPublicKey,
  releaseAssets,
  releaseTag,
  requireVersion,
  signAndroid,
  signApp,
  signUpdates,
  stage,
  updateManifest,
  uploadPlay,
  verifyUpdate,
} from "./delidev-release.mjs";
import { lino } from "./lino-release.mjs";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const repository = "delinoio/mono";
const unixOnly = {
  skip: process.platform === "win32" && "release jobs run on Linux and macOS",
};

function scratch(t) {
  const directory = mkdtempSync(join(tmpdir(), "delidev-release-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  return directory;
}

function write(file, content = "") {
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, content);
  return file;
}

test("a release needs a version that the stores accept", () => {
  assert.equal(requireVersion({ VERSION: "1.20.300" }), "1.20.300");
  for (const VERSION of [undefined, "", "1.0", "v1.0.0", "1.0.0-rc.1"])
    assert.throws(() => requireVersion({ VERSION }), /MAJOR\.MINOR\.PATCH/);
  assert.equal(androidVersionCode("0.0.1"), 1);
  assert.equal(androidVersionCode("1.20.300"), 1_020_300);
});

test("an unknown command or a wrong number of directories fails", async () => {
  for (const args of [
    [],
    ["toString"],
    ["stage", "macos"],
    ["sign-updates", "desktop", "release"],
    ["check-play", "x"],
  ])
    await assert.rejects(main(args, { env: {} }), /usage:/);
});

test(
  "stage collects exactly one file of each package format",
  unixOnly,
  (t) => {
    const project = scratch(t);
    const out = join(project, "out");
    const env = {};
    write(join(project, "apps/delidev/package.json"), '{"version":"1.2.3"}');
    const bundle = join(project, "target/release/bundle");
    write(join(bundle, "nsis/DeliDev_1.2.3_x64-setup.exe"), "setup");
    write(join(bundle, "appimage/DeliDev_1.2.3_amd64.AppImage"), "image");
    write(join(bundle, "deb/DeliDev_1.2.3_amd64.deb"), "deb");
    write(join(bundle, "rpm/DeliDev-1.2.3-1.x86_64.rpm"), "rpm");
    for (const target of ["aarch64-apple-darwin", "x86_64-apple-darwin"]) {
      const app = join(
        project,
        "target",
        target,
        "release/bundle/macos/DeliDev.app",
      );
      write(join(app, "Contents/MacOS/delidev"), target);
      symlinkSync("MacOS", join(app, "Contents/Link"));
    }
    const generated = join(project, "apps/delidev/src-tauri/gen");
    write(
      join(
        generated,
        "android/app/build/outputs/bundle/universalRelease/app-universal-release.aab",
      ),
      "aab",
    );
    write(
      join(generated, "apple/build/delidev_iOS.xcarchive/Info.plist"),
      "ios",
    );
    for (const platform of Object.values(Platform))
      stage(platform, out, { env, root: project });
    assert.deepEqual(readdirSync(out).sort(), [
      "DeliDev-arm64.app.tar",
      "DeliDev-x64.app.tar",
      "DeliDev.aab",
      "DeliDev.xcarchive.tar",
      "DeliDev_1.2.3_linux-x64.AppImage",
      "DeliDev_1.2.3_linux-x64.deb",
      "DeliDev_1.2.3_linux-x64.rpm",
      "DeliDev_1.2.3_windows-x64-setup.exe",
    ]);
    const list = execFileSync(
      "tar",
      ["-tvf", join(out, "DeliDev-x64.app.tar")],
      {
        encoding: "utf8",
      },
    );
    assert.match(list, /DeliDev\.app\/Contents\/Link -> MacOS/);

    // A second file can come from a build of another version.
    write(join(bundle, "nsis/DeliDev_1.2.2_x64-setup.exe"), "old");
    assert.throws(
      () => stage(Platform.Windows, out, { env, root: project }),
      /expected one -setup\.exe file .* found 2/,
    );
    assert.throws(() => stage("beos", out, { env, root: project }), /beos/);
  },
);

test("the app is signed from the inside out", unixOnly, (t) => {
  const app = join(scratch(t), "DeliDev.app");
  const frameworks = join(app, "Contents/Frameworks");
  const cef = "Chromium Embedded Framework.framework";
  write(join(frameworks, cef, "Libraries/libvulkan.dylib"));
  write(join(frameworks, cef, "Libraries/vk_swiftshader_icd.json"));
  write(join(frameworks, "delidev Helper.app/Contents/Info.plist"));
  write(join(frameworks, "delidev Helper (Renderer).app/Contents/Info.plist"));
  write(join(app, "Contents/MacOS/delidev"));
  write(join(app, "Contents/MacOS/delidev-byoa"));
  const calls = [];
  const sign = () =>
    signApp(app, {
      identity: "Developer ID Application: Test",
      keychain: "test.keychain-db",
      entitlements: "helper.plist",
      runner: (file, args) => calls.push([file, ...args]),
    });
  sign();
  const signed = calls.filter((call) => call[1] === "--force");
  assert.deepEqual(
    signed.map((call) => call.at(-1).slice(app.length + 1)),
    [
      `Contents/Frameworks/${cef}/Libraries/libvulkan.dylib`,
      `Contents/Frameworks/${cef}`,
      "Contents/Frameworks/delidev Helper (Renderer).app",
      "Contents/Frameworks/delidev Helper.app",
      "Contents/MacOS/delidev-byoa",
      "",
    ],
  );
  for (const call of signed) {
    assert.ok(call.includes("runtime") && call.includes("--timestamp"));
    // Only the CEF helper processes run the JavaScript engine.
    assert.equal(call.includes("helper.plist"), /Helper/.test(call.at(-1)));
  }
  assert.deepEqual(calls.at(-1), [
    "codesign",
    "--verify",
    "--deep",
    "--strict",
    "--verbose=2",
    app,
  ]);
  write(join(frameworks, "unknown.bin"));
  assert.throws(sign, /unexpected file unknown\.bin/);
});

test("a provisioning profile must be for this app and App Store Connect", () => {
  const profile = {
    UUID: "uuid",
    TeamIdentifier: ["TEAM"],
    Entitlements: { "application-identifier": "TEAM.io.delino.delidev" },
    ExpirationDate: "2027-01-01T00:00:00Z",
  };
  const now = Date.parse("2026-12-25T00:00:00Z");
  assert.deepEqual(readProfile(profile, now), { team: "TEAM", uuid: "uuid" });
  for (const [changes, message] of [
    [{ TeamIdentifier: [undefined] }, /not valid/],
    [
      { Entitlements: { "application-identifier": "TEAM.*" } },
      /is for TEAM\.\*/,
    ],
    [{ ProvisionedDevices: "2" }, /App Store Connect profile/],
    [{ ExpirationDate: "2026-12-24T00:00:00Z" }, /expired/],
  ])
    assert.throws(() => readProfile({ ...profile, ...changes }, now), message);
});

test("only an upload of the same version counts as already uploaded", () => {
  const error = (version) =>
    `ERROR: The bundle version must be higher than the previously uploaded version: ‘${version}’. (ID: 1)`;
  assert.equal(hasUploadedBuild(error("1.2.3"), "1.2.3"), true);
  assert.equal(hasUploadedBuild(error("1.2.4"), "1.2.3"), false);
  assert.equal(
    hasUploadedBuild("ERROR: Redundant Binary Upload.", "1.2.3"),
    true,
  );
  assert.equal(hasUploadedBuild("ERROR: Unauthorized", "1.2.3"), false);
});

const hasJava = spawnSync("jarsigner", ["-help"]).status === 0;

test(
  "the app bundle is signed with the upload key",
  { skip: unixOnly.skip || (!hasJava && "jarsigner is not installed") },
  async (t) => {
    const directory = scratch(t);
    const keystore = join(directory, "upload.keystore");
    // prettier-ignore
    execFileSync("keytool", ["-genkeypair", "-keystore", keystore, "-storetype", "PKCS12", "-storepass", "password", "-alias", ANDROID_KEY_ALIAS, "-keyalg", "RSA", "-keysize", "2048", "-validity", "9125", "-dname", "CN=Test"], { stdio: "ignore" });
    const input = join(directory, "in");
    const out = join(directory, "out");
    write(join(input, "content.txt"), "content");
    // prettier-ignore
    execFileSync("jar", ["--create", "--file", join(input, "DeliDev.aab"), "-C", input, "content.txt"]);
    const env = {
      RUNNER_TEMP: directory,
      VERSION: "1.2.3",
      ANDROID_UPLOAD_KEYSTORE: readFileSync(keystore).toString("base64"),
      ANDROID_UPLOAD_KEYSTORE_PASSWORD: "password",
    };
    await signAndroid(input, out, { env });
    assert.match(
      execFileSync("jarsigner", ["-verify", join(out, "DeliDev.aab")], {
        encoding: "utf8",
      }),
      /jar verified/,
    );
    cpSync(join(input, "DeliDev.aab"), join(input, "Lino.aab"));
    await signAndroid(input, out, { ...lino, env });
    assert.match(
      execFileSync("jarsigner", ["-verify", join(out, "Lino.aab")], {
        encoding: "utf8",
      }),
      /jar verified/,
    );
    await assert.rejects(
      signAndroid(input, out, {
        env: { ...env, ANDROID_UPLOAD_KEYSTORE_PASSWORD: "wrong" },
      }),
      /jarsigner exited/,
    );
    // No key file stays on the runner.
    assert.deepEqual(readdirSync(directory).sort(), [
      "in",
      "out",
      "upload.keystore",
    ]);
  },
);

// --- Google Play -----------------------------------------------------------

const { privateKey } = generateKeyPairSync("rsa", {
  modulusLength: 2048,
  privateKeyEncoding: { type: "pkcs8", format: "pem" },
  publicKeyEncoding: { type: "spki", format: "pem" },
});
const playKey = JSON.stringify({
  client_email: "release@example.iam.gserviceaccount.com",
  private_key: privateKey,
  token_uri: "https://oauth2.googleapis.com/token",
});

function play({
  releases = [],
  bundles = [],
  draftApp = false,
  track = "qa",
  identifier = "io.delino.delidev",
}) {
  const calls = [];
  let status;
  const answer = (value, code = 200) =>
    new Response(JSON.stringify(value), { status: code });
  const fetcher = async (url, { method, body, headers }) => {
    const { pathname, search } = new URL(url);
    if (pathname === "/token") return answer({ access_token: "token" });
    assert.equal(headers.authorization, "Bearer token");
    const prefix = `/androidpublisher/v3/applications/${identifier}/edits`;
    const path = pathname.replace(prefix, "");
    assert.notEqual(path, pathname);
    // Google rejects raw bytes without the upload type.
    assert.equal(
      search,
      pathname.startsWith("/upload/") ? "?uploadType=media" : "",
    );
    calls.push(`${method} ${path}`);
    if (path === "" || path === "/") return answer({ id: "e" });
    if (path === "/e/tracks") return answer({ tracks: [{ track, releases }] });
    if (path === "/e/bundles") return answer({ bundles });
    if (path === "/upload/e/bundles") {
      assert.equal(String(body), "bundle");
      return answer({ versionCode: 1_002_003 });
    }
    if (path === `/e/tracks/${track}`) {
      ({ status } = JSON.parse(body).releases[0]);
      calls.push(`${status} ${JSON.parse(body).releases[0].versionCodes}`);
      return answer({});
    }
    if (path === "/e:commit") {
      return draftApp && status !== "draft"
        ? answer(
            {
              error: {
                message:
                  "Only releases with status draft may be created on draft app.",
              },
            },
            400,
          )
        : answer({});
    }
    return new Response(null, { status: 204 });
  };
  return { calls, fetcher };
}

function playInput(t) {
  const directory = scratch(t);
  write(join(directory, "DeliDev.aab"), "bundle");
  const env = {
    VERSION: "1.2.3",
    GOOGLE_PLAY_SERVICE_ACCOUNT_KEY: playKey,
    GITHUB_STEP_SUMMARY: join(directory, "summary"),
  };
  return { directory, env };
}

test("the app bundle is released to the internal testing track", async (t) => {
  const { directory, env } = playInput(t);
  for (const track of ["qa", "internal"]) {
    const f = play({ track });
    await uploadPlay(directory, { env, fetcher: f.fetcher });
    assert.deepEqual(f.calls, [
      "POST ",
      "GET /e/tracks",
      "GET /e/bundles",
      "POST /upload/e/bundles",
      `PUT /e/tracks/${track}`,
      "completed 1002003",
      "POST /e:commit",
    ]);
  }
});

test("a repeated Google Play upload changes nothing or continues", async (t) => {
  const { directory, env } = playInput(t);
  const released = play({ releases: [{ versionCodes: ["1002003"] }] });
  await uploadPlay(directory, { env, fetcher: released.fetcher });
  assert.deepEqual(released.calls, ["POST ", "GET /e/tracks", "DELETE /e"]);

  const uploaded = play({ bundles: [{ versionCode: 1_002_003 }] });
  await uploadPlay(directory, { env, fetcher: uploaded.fetcher });
  assert.ok(!uploaded.calls.includes("POST /upload/e/bundles"));
  assert.equal(uploaded.calls.at(-1), "POST /e:commit");
});

test("an app without a complete setup gets a draft release", async (t) => {
  const { directory, env } = playInput(t);
  const f = play({ draftApp: true });
  await uploadPlay(directory, { env, fetcher: f.fetcher });
  assert.deepEqual(f.calls.slice(-3), [
    "PUT /e/tracks/qa",
    "draft 1002003",
    "POST /e:commit",
  ]);
  assert.match(readFileSync(env.GITHUB_STEP_SUMMARY, "utf8"), /is a draft/);
});

test("the Google Play check changes nothing and never shows the key", async () => {
  const f = play({});
  const env = { GOOGLE_PLAY_SERVICE_ACCOUNT_KEY: playKey };
  await checkPlay({ env, fetcher: f.fetcher });
  assert.deepEqual(f.calls, ["POST ", "GET /e/tracks", "DELETE /e"]);
  await assert.rejects(
    checkPlay({
      env,
      fetcher: async () =>
        new Response('{"error":{"message":"Package not found"}}', {
          status: 404,
        }),
    }),
    /Google answered 404: Package not found/,
  );
  await assert.rejects(
    checkPlay({ env: { GOOGLE_PLAY_SERVICE_ACCOUNT_KEY: "secret-text" } }),
    (error) => !error.message.includes("secret-text"),
  );
});

// --- Updates and the GitHub Release ----------------------------------------

const updateFiles = releaseAssets("1.2.3").filter(({ updater }) => updater);

function desktopFixtures(directory) {
  const macos = join(directory, "macos");
  const windows = join(directory, "windows");
  const linux = join(directory, "linux");
  const file = (dir, suffix) =>
    write(join(dir, `DeliDev_1.2.3_${suffix}`), `content of ${suffix}`);
  for (const arch of ["arm64", "x64"]) {
    file(macos, `macos-${arch}.dmg`);
    file(macos, `macos-${arch}.app.tar.gz`);
  }
  file(windows, "windows-x64-setup.exe");
  for (const extension of ["AppImage", "deb", "rpm"])
    file(linux, `linux-x64.${extension}`);
  return { macos, windows, linux };
}

test("every updater platform has one release asset", () => {
  assert.deepEqual(updateFiles.map(({ updater }) => updater).sort(), [
    "darwin-aarch64",
    "darwin-x86_64",
    "linux-x86_64",
    "windows-x86_64",
  ]);
  const signatures = Object.fromEntries(
    updateFiles.map(({ name }) => [name, `signature of ${name}`]),
  );
  const manifest = updateManifest("1.2.3", repository, signatures, "date");
  assert.deepEqual(manifest.platforms["linux-x86_64"], {
    url: "https://github.com/delinoio/mono/releases/download/%40apps/delidev%401.2.3/DeliDev_1.2.3_linux-x64.AppImage",
    signature: "signature of DeliDev_1.2.3_linux-x64.AppImage",
  });
});

test(
  "all desktop artifacts must pass validation before signing",
  unixOnly,
  async (t) => {
    const rpm = "DeliDev_1.2.3_linux-x64.rpm";
    const cases = [
      [
        "missing Linux package",
        ({ linux }) => rmSync(join(linux, rpm)),
        /linux artifact is missing/,
      ],
      [
        "Linux package in the Windows artifact",
        ({ linux, windows }) =>
          renameSync(join(linux, rpm), join(windows, rpm)),
        /windows artifact has unexpected/,
      ],
      [
        "extra file",
        ({ linux }) => write(join(linux, "extra")),
        /linux artifact has unexpected/,
      ],
      [
        "directory in place of a package",
        ({ linux }) => {
          rmSync(join(linux, rpm));
          write(join(linux, rpm, "nested"));
        },
        /must be a regular file with no links/,
      ],
      [
        "symbolic link in place of a package",
        ({ linux, directory }) => {
          rmSync(join(linux, rpm));
          symlinkSync(write(join(directory, rpm)), join(linux, rpm));
        },
        /must be a regular file with no links/,
      ],
      [
        "hard-linked package",
        ({ linux, directory }) =>
          linkSync(join(linux, rpm), join(directory, rpm)),
        /must be a regular file with no links/,
      ],
      [
        "linked platform directory",
        ({ linux }) => {
          renameSync(linux, `${linux}-target`);
          symlinkSync(`${linux}-target`, linux, "dir");
        },
        /linux artifact must be a directory/,
      ],
    ];
    for (const [name, change, expected] of cases) {
      await t.test(name, (t) => {
        const directory = scratch(t);
        const { macos, windows, linux } = desktopFixtures(directory);
        const out = join(directory, "out");
        change({ directory, macos, windows, linux });
        assert.throws(
          () =>
            signUpdates(macos, windows, linux, out, {
              env: { VERSION: "1.2.3" },
              root: directory,
              runner: () =>
                assert.fail("started signing before validating every artifact"),
            }),
          expected,
        );
        assert.equal(existsSync(out), false);
      });
    }
  },
);

// The release job signs with the pinned Tauri CLI, and the updater of the app
// checks the result, so use the real CLI here.
test("the Tauri CLI signs the updates for the public key of the app", (t) => {
  const directory = scratch(t);
  const project = join(directory, "project");
  const { macos, windows, linux } = desktopFixtures(directory);
  const out = join(directory, "out");
  const tauri = (args, options) =>
    execFileSync(
      process.execPath,
      [
        join(root, "apps/delidev/node_modules/@tauri-apps/cli/tauri.js"),
        ...args,
      ],
      { stdio: "ignore", ...options },
    );
  const keyFile = join(directory, "update.key");
  tauri(["signer", "generate", "--ci", "-w", keyFile, "-p", "password"]);
  const config = (pubkey) =>
    write(
      join(project, "apps/delidev/src-tauri/tauri.conf.json"),
      JSON.stringify({
        plugins: { updater: { pubkey, endpoints: ["https://example.com"] } },
      }),
    );
  const pubkey = readFileSync(`${keyFile}.pub`, "utf8");
  config(pubkey);
  for (const name of ["LICENSE-APACHE", "NOTICE"])
    cpSync(join(root, name), join(project, name));
  const env = {
    VERSION: "1.2.3",
    REPOSITORY: repository,
    DELIDEV_UPDATE_SIGNING_KEY: readFileSync(keyFile, "utf8"),
    DELIDEV_UPDATE_SIGNING_KEY_PASSWORD: "password",
  };
  // The package manager is not part of this test.
  const runner = (file, args, options) => {
    assert.deepEqual(
      [file, ...args.slice(0, 4)],
      ["pnpm", "--filter", "@apps/delidev", "exec", "tauri"],
    );
    tauri(args.slice(4), { env: options.env });
  };
  signUpdates(macos, windows, linux, out, { env, root: project, runner });

  const manifest = JSON.parse(readFileSync(join(out, "manifest.json"), "utf8"));
  const [{ name, updater }] = updateFiles;
  const data = readFileSync(join(out, "assets", name));
  const { signature } = manifest.platforms[updater];
  assert.equal(verifyUpdate(data, signature, pubkey, "1.2.3"), true);
  assert.equal(verifyUpdate(data, signature, pubkey, "1.2.4"), false);
  assert.equal(
    verifyUpdate(Buffer.concat([data, data]), signature, pubkey, "1.2.3"),
    false,
  );
  const files = readdirSync(join(out, "assets")).sort();
  assert.deepEqual(
    files,
    [
      ...releaseAssets("1.2.3").map((asset) => asset.name),
      "LICENSE-APACHE",
      "NOTICE",
      "SHA256SUMS",
    ].sort(),
  );
  const sums = readFileSync(join(out, "assets/SHA256SUMS"), "utf8");
  assert.equal(sums.trim().split("\n").length, files.length - 1);
  assert.ok(
    sums.includes(
      `${createHash("sha256").update(data).digest("hex")}  ${name}\n`,
    ),
  );

  // The app has another public key.
  tauri(["signer", "generate", "--ci", "-f", "-w", keyFile, "-p", "password"]);
  config(readFileSync(`${keyFile}.pub`, "utf8"));
  assert.throws(
    () =>
      signUpdates(macos, windows, linux, out, { env, root: project, runner }),
    /does not accept the signature/,
  );
  config("");
  assert.throws(() => readPublicKey(project), /pubkey .* is empty/);
});

const sha = "a".repeat(40);

// Answers the `gh` and `curl` calls of `publish` from this state.
function publication(t, { release, live, parents = [sha] } = {}) {
  const directory = scratch(t);
  const names = [
    ...releaseAssets("1.2.3").map(({ name }) => name),
    "LICENSE-APACHE",
    "NOTICE",
    "SHA256SUMS",
  ];
  for (const name of names) write(join(directory, "assets", name), name);
  write(join(directory, "manifest.json"), '{"version":"1.2.3"}');
  const writes = [];
  const runner = (file, args, options) => {
    if (file === "curl") {
      assert.ok(!args.some((arg) => arg.includes("r2-secret")));
      assert.match(options.input, /r2-secret/);
      const target = args[args.indexOf("-o") + 1];
      if (args.includes("PUT")) {
        writes.push("put manifest");
        return "200";
      }
      if (live === undefined) return "404";
      writeFileSync(target, JSON.stringify({ version: live }));
      return "200";
    }
    if (args[0] === "release") {
      writes.push(
        args
          .filter((arg) => !arg.includes("\n"))
          .map((arg) => arg.replace(`${directory}/assets/`, ""))
          .join(" "),
      );
      return "";
    }
    const path = args[1];
    if (path.endsWith(`git/ref/tags/${releaseTag("1.2.3")}`))
      return '{"object":{"type":"tag","sha":"t"}}';
    if (path.endsWith("git/tags/t")) return '{"object":{"sha":"c"}}';
    if (path.endsWith("git/commits/c"))
      return JSON.stringify({ parents: parents.map((p) => ({ sha: p })) });
    return JSON.stringify([release ? [release] : []]);
  };
  const env = {
    VERSION: "1.2.3",
    REPOSITORY: repository,
    SHA: sha,
    GH_TOKEN: "token",
    RUNNER_TEMP: directory,
    RELEASES_R2_ACCOUNT_ID: "account",
    RELEASES_R2_ACCESS_KEY_ID: "id",
    RELEASES_R2_SECRET_ACCESS_KEY: "r2-secret",
    RELEASES_R2_BUCKET: "bucket",
  };
  const asset = (name) => ({
    name,
    state: "uploaded",
    digest: `sha256:${createHash("sha256").update(name).digest("hex")}`,
  });
  return {
    names,
    writes,
    asset,
    publish: () => publish(directory, { env, runner }),
  };
}

test("publish creates the release before it uploads the manifest", async (t) => {
  const f = publication(t, { live: "1.2.2" });
  await f.publish();
  assert.equal(f.writes.length, 2);
  assert.ok(
    f.writes[0].startsWith(
      `release create ${releaseTag("1.2.3")} ${f.names.join(" ")} --repo ${repository} --verify-tag --latest=false`,
    ),
    f.writes[0],
  );
  assert.equal(f.writes[1], "put manifest");
});

test("a repeated publish uploads only the missing files", async (t) => {
  const { names, asset } = publication(t);
  const release = {
    tag_name: releaseTag("1.2.3"),
    draft: true,
    assets: names.slice(1).map(asset),
  };
  const partial = publication(t, { release });
  await partial.publish();
  assert.deepEqual(partial.writes, [
    `release upload ${releaseTag("1.2.3")} ${names[0]} --repo ${repository} --clobber`,
    `release edit ${releaseTag("1.2.3")} --repo ${repository} --draft=false --latest=false`,
    "put manifest",
  ]);

  release.assets.push({ ...asset(names[0]), digest: "sha256:other" });
  const changed = publication(t, { release });
  await assert.rejects(changed.publish(), /already has another file/);
  assert.deepEqual(changed.writes, []);
});

test("an older run does not replace a newer manifest", async (t) => {
  const f = publication(t, { live: "1.10.0" });
  await f.publish();
  assert.ok(!f.writes.includes("put manifest"));
});

test("publish needs the tag of the deployed revision", async (t) => {
  const f = publication(t, { parents: ["b".repeat(40)] });
  await assert.rejects(f.publish(), /is not the release of a+/);
  assert.deepEqual(f.writes, []);
});

// --- Workflow --------------------------------------------------------------

const deployWorkflow = readFileSync(
  join(root, ".github/workflows/deploy.yml"),
  "utf8",
).replaceAll("\r\n", "\n");
const signingJobs = [
  "sign-delidev-macos",
  "sign-delidev-ios",
  "sign-delidev-android",
  "sign-delidev-updates",
];
const uploadJobs = [
  "publish-delidev",
  "upload-delidev-testflight",
  "upload-delidev-play",
];

test("desktop update signing receives each producer's artifact in its own directory", () => {
  const job = workflowJob(deployWorkflow, "sign-delidev-updates");
  const downloads = [
    ...job.matchAll(
      /artifact-ids: \$\{\{ (.*?) \}\}\n +path: \$\{\{ runner\.temp \}\}(.*)/g,
    ),
  ];
  assert.deepEqual(
    downloads.map(([, id, path]) => [id, path]),
    [
      ["needs.sign-delidev-macos.outputs.artifact_id", "/desktop/macos"],
      ["needs.build-delidev.outputs.windows-artifact", "/desktop/windows"],
      ["needs.build-delidev.outputs.linux-artifact", "/desktop/linux"],
    ],
  );
  assert.match(
    job,
    /delidev-release\.mjs sign-updates\s+"\$RUNNER_TEMP\/desktop\/macos"\s+"\$RUNNER_TEMP\/desktop\/windows"\s+"\$RUNNER_TEMP\/desktop\/linux"\s+"\$RUNNER_TEMP\/release"/,
  );
});

test("the builds have no secrets, and the jobs with secrets build nothing", () => {
  const builds = readFileSync(
    join(root, ".github/workflows/ci-delidev.yml"),
    "utf8",
  );
  assert.doesNotMatch(builds, /secrets\.|environment:|id-token|cache@/);
  assert.doesNotMatch(
    workflowJob(deployWorkflow, "build-delidev"),
    /secrets|environment:/,
  );
  for (const name of [...signingJobs, ...uploadJobs]) {
    const job = workflowJob(deployWorkflow, name);
    assert.match(job, /^ {4}environment: releases$/m, name);
    assert.match(job, /^ {4}timeout-minutes: \d+$/m, name);
    assert.doesNotMatch(job, /cargo|rustup|gradle|tauri (?:build|ios|android)/);
  }
});

test("DeliDev builds and signing can overlap server and site deployments", () => {
  assert.match(
    workflowJob(deployWorkflow, "build-delidev"),
    /^    needs: plan$/m,
  );
  for (const name of ["deploy-servers", "deploy-static-sites"]) {
    assert.doesNotMatch(
      workflowJob(deployWorkflow, name),
      /\b(?:build|sign)-delidev\b/,
      name,
    );
  }
});

test("the version commit waits for DeliDev builds and signatures, and uploads follow it", () => {
  const release = workflowJob(deployWorkflow, "release");
  for (const needed of ["build-delidev", ...signingJobs])
    assert.match(release, new RegExp(`^ {8}${needed},$`, "m"), needed);
  assert.match(release, /!cancelled\(\) && !failure\(\)/);
  for (const name of uploadJobs) {
    const job = workflowJob(deployWorkflow, name);
    assert.match(job, /^ {4}needs: \[plan, sign-delidev-[a-z]+, release\]$/m);
    assert.match(job, /needs\.release\.result == 'success'/, name);
  }
});

test("only the Google Play jobs depend on the Google Play switch", () => {
  const gated = ["sign-delidev-android", "upload-delidev-play"];
  for (const name of [...signingJobs, ...uploadJobs]) {
    const condition = workflowJob(deployWorkflow, name).match(/^ {4}if: .*$/m);
    assert.equal(
      condition?.[0].includes(
        "needs.plan.outputs.delidev_google_play == 'true'",
      ) ?? false,
      gated.includes(name),
      name,
    );
  }
});

test("the app reads the manifest that the release uploads", () => {
  const { plugins } = JSON.parse(
    readFileSync(join(root, "apps/delidev/src-tauri/tauri.conf.json"), "utf8"),
  );
  assert.deepEqual(plugins.updater.endpoints, [
    "https://releases.delino.io/delidev/manifest.json",
  ]);
  assert.ok(
    existsSync(join(root, "apps/delidev/src-tauri/entitlements/helper.plist")),
  );
});

test("Lino sends its own bundle to the Lino app on Google Play", async (t) => {
  const { directory, env } = playInput(t);
  rmSync(join(directory, "DeliDev.aab"));
  write(join(directory, "Lino.aab"), "bundle");
  const service = play({ identifier: "io.delino.lino" });
  const { fetcher } = service;
  await checkPlay({ ...lino, env, fetcher });
  await uploadPlay(directory, { ...lino, env, fetcher });
  assert.ok(service.calls.includes("POST /upload/e/bundles"));
  assert.equal(service.calls.at(-1), "POST /e:commit");
});
