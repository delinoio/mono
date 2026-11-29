// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { test } from "node:test";
import { patchCefLinuxDependencies } from "./tauri-cef-cli.mjs";

function fixture(t, platform = process.platform) {
  const workspace = mkdtempSync(join(tmpdir(), "delidev-tauri-test-"));
  const root = join(
    workspace,
    "apps",
    platform === "win32" ? "DeliDev & (CEF) %missing%" : "delidev",
  );
  t.after(() => rmSync(workspace, { recursive: true, force: true }));
  const configDir = join(root, "src-tauri");
  const npmCli = join(root, "node_modules", "@tauri-apps", "cli");
  const staging = join(root, "temp");
  mkdirSync(configDir, { recursive: true });
  mkdirSync(npmCli, { recursive: true });
  mkdirSync(staging);
  for (const file of ["tauri.mjs", "cef-notices.mjs"])
    copyFileSync(new URL(`./${file}`, import.meta.url), join(root, file));
  writeFileSync(
    join(root, "platform.cjs"),
    `Object.defineProperty(process, "platform", { value: ${JSON.stringify(platform)} });`,
  );
  writeFileSync(
    join(workspace, "Cargo.lock"),
    '[[package]]\nname = "cef"\nversion = "1.2.3+4.5.6"\n',
  );

  writeFileSync(
    join(configDir, "tauri.conf.json"),
    JSON.stringify({
      build: { beforeBuildCommand: "pnpm build", frontendDist: "../dist" },
      bundle: { active: true, targets: "all" },
    }),
  );
  writeFileSync(
    join(configDir, "tauri.macos.conf.json"),
    JSON.stringify({ bundle: { cef: { embed: false }, targets: ["dmg"] } }),
  );
  writeFileSync(
    join(configDir, "tauri.linux.conf.json"),
    JSON.stringify({
      build: { devUrl: "http://127.0.0.1:13200" },
      bundle: { cef: { embed: false }, targets: ["deb"] },
    }),
  );

  writeFileSync(join(npmCli, "package.json"), '{"main":"index.js"}');
  writeFileSync(
    join(npmCli, "index.js"),
    'exports.run = (args) => console.log(JSON.stringify({ cli: "stock", args }));',
  );
  writeFileSync(
    join(npmCli, "tauri.js"),
    `const { spawnSync } = require("node:child_process");
const { copyFileSync, mkdirSync } = require("node:fs");
const { dirname, join } = require("node:path");
const args = process.argv.slice(2);
const patch = JSON.parse(args[args.lastIndexOf("--config") + 1]);
const hook = patch.build.beforeBundleCommand;
if (process.env.DELIDEV_TEST_RUN_HOOK) {
  const result = spawnSync("sh", ["-c", hook.script ?? hook], {
    cwd: hook.cwd ?? process.cwd(),
    stdio: "inherit",
    env: { ...process.env, TAURI_ENV_TARGET_TRIPLE: "aarch64-apple-darwin" },
  });
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status ?? 1);
  const files = (patch.bundle.macOS ?? patch.bundle.macos).files;
  for (const [path, source] of Object.entries(files)) {
    if (!source) continue;
    const destination = join("fixture.app", "Contents", path);
    mkdirSync(dirname(destination), { recursive: true });
    copyFileSync(source, destination);
  }
}
console.log(JSON.stringify({ cli: "stock", args }));
`,
  );
  writeFileSync(
    join(root, "tauri-cef-cli.mjs"),
    `import { fileURLToPath } from "node:url";
export const patchedCefCli = () => ${platform === "win32" ? "process.execPath" : 'fileURLToPath(new URL("./cargo-tauri", import.meta.url))'};`,
  );
  if (platform === "win32") {
    const mock = `const { spawnSync } = require("node:child_process");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const args = [process.env.DELIDEV_TEST_COMMAND, ...process.argv.slice(2)];
let notices;
if (process.env.DELIDEV_TEST_RUN_HOOK) {
  const patch = JSON.parse(args[args.lastIndexOf("--config") + 1]);
  const hook = patch.build.beforeBundleCommand;
  const script = hook.script ?? hook;
  const options = {
    cwd: hook.cwd ?? process.cwd(),
    stdio: "inherit",
    env: { ...process.env, TAURI_ENV_TARGET_TRIPLE: process.env.DELIDEV_TEST_TARGET },
  };
  const result = process.platform === "win32"
    ? spawnSync("cmd", ["/S", "/C", script], options)
    : spawnSync(process.env[script.slice(1, -1)], { ...options, shell: true });
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status ?? 1);
  notices = ["LICENSE.txt", "CREDITS.html"].map((name) =>
    readFileSync(join(process.env.DELIDEV_CEF_NOTICE_DIR, name)).toString("base64")
  );
}
console.log(JSON.stringify({ cli: "patched", args, notices }));
`;
    writeFileSync(join(root, "package.json"), '{"type":"commonjs"}');
    for (const command of ["build", "bundle"])
      writeFileSync(join(root, command), mock);
  }
  writeFileSync(
    join(root, "cargo-tauri"),
    '#!/usr/bin/env node\nconsole.log(JSON.stringify({ cli: "patched", args: process.argv.slice(2) }));\n',
    { mode: 0o755 },
  );

  const launch = (spawner, args, env, options) =>
    spawner(
      process.execPath,
      ["--require", "./platform.cjs", "tauri.mjs", ...args],
      {
        cwd: root,
        encoding: "utf8",
        env: {
          ...process.env,
          TMPDIR: staging,
          TEMP: staging,
          DELIDEV_TEST_COMMAND: args[0],
          DELIDEV_TEST_TARGET: "x86_64-pc-windows-msvc",
          ...env,
        },
        ...options,
      },
    );
  const invoke = (args, env = {}) => launch(spawnSync, args, env);
  const start = (args) =>
    launch(
      spawn,
      args,
      {},
      {
        detached: true,
        stdio: ["pipe", "pipe", "inherit"],
      },
    );
  const run = (...args) => {
    const result = invoke(args);
    assert.equal(result.status, 0, result.stderr);
    return JSON.parse(result.stdout);
  };
  return { root, staging, invoke, run, start };
}

const linuxOnly = { skip: process.platform !== "linux" };
const unixOnly = { skip: !["darwin", "linux"].includes(process.platform) };
const embedCef = '{"bundle":{"cef":{"embed":true}}}';

function killFixtureGroups(...pids) {
  for (const pid of pids) {
    if (pid === undefined) continue;
    try {
      process.kill(-pid, "SIGKILL");
    } catch (error) {
      if (error.code !== "ESRCH") throw error;
    }
  }
}

test("uses one Windows notice hook for embedded installers", (t) => {
  const { run } = fixture(t, "win32");
  const resourceMap = { "assets/*.txt": "docs", "../README.md": "readme.txt" };
  const resourceList = ["assets/**/*", "../README.md", "static/"];
  const installerCommands = [
    ["build"],
    ["build", "--bundles", "msi"],
    ["build", "--bundles=nsis"],
    ["bundle", "--bundles", "msi,nsis"],
  ];
  for (const [index, command] of installerCommands.entries()) {
    const resources = index % 2 === 0 ? resourceMap : resourceList;
    const config = JSON.stringify({ bundle: { resources } });
    const { args, cli } = run(...command, "--config", config);
    assert.equal(cli, "patched", command.join(" "));
    assert.deepEqual(args.slice(command.length), [
      "--config",
      config,
      "--config",
      '{"build":{"beforeBundleCommand":"%DELIDEV_CEF_NOTICE_COMMAND%"}}',
    ]);
  }

  for (const args of [
    ["build", "--no-bundle"],
    ["build", "--version"],
    ["build", "--bundles"],
    ["build", "--config", '{"bundle":{"active":false}}'],
    ["build", "--config", '{"bundle":{"cef":{"embed":false}}}'],
    ["build", "--bundles", "deb"],
    ["bundle", "--target", "x86_64-unknown-linux-gnu", "--bundles", "nsis"],
  ]) {
    assert.deepEqual(run(...args), { args, cli: "stock" });
  }
});

test("stages both Windows notices before the caller hook in its working directory", (t) => {
  const { root, staging, invoke } = fixture(t, "win32");
  const distribution = join(root, "direct CEF");
  const cwd = join(root, "hook folder");
  mkdirSync(distribution);
  mkdirSync(cwd);
  writeFileSync(join(distribution, "libcef.dll"), "");
  const license = Buffer.from("CEF license\r\n");
  const credits = Buffer.from("<html>CEF credits</html>\r\n");
  writeFileSync(join(distribution, "LICENSE.txt"), license);
  writeFileSync(join(distribution, "CREDITS.html"), credits);
  writeFileSync(
    join(cwd, "record.cjs"),
    `const { appendFileSync, readFileSync } = require("node:fs");
const { join } = require("node:path");
const notices = ["LICENSE.txt", "CREDITS.html"].map((name) =>
  readFileSync(join(process.env.DELIDEV_CEF_NOTICE_DIR, name))
);
appendFileSync("called", Buffer.concat(notices));
`,
  );
  const config = JSON.stringify({
    build: { beforeBundleCommand: { script: "node record.cjs", cwd } },
  });
  const args = ["bundle", "--bundles", "msi,nsis", "--config", config];
  const env = { CEF_PATH: "../direct CEF", DELIDEV_TEST_RUN_HOOK: "1" };
  const result = invoke(args, env);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(
    JSON.parse(result.stdout).notices.map((value) =>
      Buffer.from(value, "base64"),
    ),
    [license, credits],
  );
  assert.deepEqual(
    readFileSync(join(cwd, "called")),
    Buffer.concat([license, credits]),
  );
  assert.deepEqual(readdirSync(staging), []);

  rmSync(join(distribution, "CREDITS.html"));
  const missingCredits = invoke(args, env);
  assert.notEqual(missingCredits.status, 0);
  assert.match(
    missingCredits.stderr,
    /Cannot bundle the original CEF notices for Windows:.*CREDITS\.html/,
  );
  assert.equal(missingCredits.stdout, "");
  assert.deepEqual(
    readFileSync(join(cwd, "called")),
    Buffer.concat([license, credits]),
  );
  assert.deepEqual(readdirSync(staging), []);
});

test("verifies the pinned Windows cache archive before reading its license", (t) => {
  const { root, staging, invoke } = fixture(t, "win32");
  const cacheHome = join(root, "local app data");
  const cache = join(cacheHome, "tauri-cef", "4.5.6");
  const distribution = join(cache, "cef_windows_x86");
  mkdirSync(distribution, { recursive: true });
  writeFileSync(join(distribution, "libcef.dll"), "");
  const credits = Buffer.from("Windows credits\r\n");
  const license = Buffer.from("Original Windows license\r\n");
  writeFileSync(join(distribution, "CREDITS.html"), credits);
  const stem = "cef_binary_fixture_windows32_minimal";
  mkdirSync(join(root, stem));
  writeFileSync(join(root, stem, "LICENSE.txt"), license);
  const name = `${stem}.tar.bz2`;
  const archive = join(cache, name);
  execFileSync("tar", ["-cjf", archive, "-C", root, stem]);
  const sha1 = createHash("sha1").update(readFileSync(archive)).digest("hex");
  const archiveMetadata = join(distribution, "archive.json");
  writeFileSync(archiveMetadata, JSON.stringify({ name, sha1 }));

  const args = ["build", "--bundles", "msi"];
  const env = {
    CEF_PATH: undefined,
    LOCALAPPDATA: cacheHome,
    DELIDEV_TEST_RUN_HOOK: "1",
    DELIDEV_TEST_TARGET: "i686-pc-windows-msvc",
  };
  const result = invoke(args, env);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(
    JSON.parse(result.stdout).notices.map((value) =>
      Buffer.from(value, "base64"),
    ),
    [license, credits],
  );

  writeFileSync(
    archiveMetadata,
    JSON.stringify({ name, sha1: "0".repeat(40) }),
  );
  const badArchive = invoke(args, env);
  assert.notEqual(badArchive.status, 0);
  assert.match(
    badArchive.stderr,
    /CEF archive checksum mismatch.*cef_binary_fixture/,
  );
  assert.equal(badArchive.stdout, "");

  writeFileSync(archiveMetadata, JSON.stringify({ name, sha1 }));
  rmSync(archive);
  const missingArchive = invoke(args, env);
  assert.notEqual(missingArchive.status, 0);
  assert.match(
    missingArchive.stderr,
    /Cannot bundle the original CEF notices for Windows: could not recover LICENSE\.txt:.*cef_binary_fixture/,
  );
  assert.equal(missingArchive.stdout, "");
  assert.deepEqual(readdirSync(staging), []);
});

test("changes only the CEF arm of the pinned Linux dependency mapping", () => {
  const pinned = `    match self {
      Self::Wry => &[WEBKIT2GTK, GTK],
      // CEF is shipped with the app
      Self::Cef | Self::Other => &[GTK],
    }`;
  assert.equal(
    patchCefLinuxDependencies(pinned),
    `    match self {
      Self::Wry => &[WEBKIT2GTK, GTK],
      Self::Cef => &[LinuxDependency {
        deb_package: "libgtk-4-1",
        library: "libgtk-4.so.1",
      }],
      Self::Other => &[GTK],
    }`,
  );
  for (const source of ["", pinned + pinned]) {
    assert.throws(
      () => patchCefLinuxDependencies(source),
      /Could not locate the pinned CEF Linux dependency mapping/,
    );
  }
});

test(
  "uses the stock CLI for requests outside the Linux backport",
  linuxOnly,
  (t) => {
    const { run } = fixture(t);
    for (const args of [
      ["bundle", "--bundles", "appimage"],
      ["bundle", "--config", embedCef, "--bundles", "dmg"],
      ["bundle", "--config", embedCef, "--bundles"],
      ["build", "--config", embedCef, "--no-bundle"],
      ["build", "--help", "--bundles", "rpm"],
      ["build", "--config", '{"bundle":{"active":false,"cef":null}}'],
      ["build", "--target", "aarch64-linux-android", "--bundles", "rpm"],
      ["bundle", "--target", "x86_64-pc-windows-msvc", "--bundles", "appimage"],
    ]) {
      assert.deepEqual(run(...args), { cli: "stock", args });
    }
  },
);

test("passes subcommand version queries directly to the stock CLI", (t) => {
  for (const [platform, format] of [
    ["linux", "deb"],
    ["darwin", "app"],
  ]) {
    const { run, staging } = fixture(t, platform);
    for (const command of ["build", "bundle"]) {
      for (const version of ["--version", "-V"]) {
        const args = [
          command,
          "--config",
          embedCef,
          "--bundles",
          format,
          version,
        ];
        assert.deepEqual(run(...args), { cli: "stock", args });
        assert.deepEqual(readdirSync(staging), []);
      }
    }
    const args = ["build", "--config", "missing-config.json", "--version"];
    assert.deepEqual(run(...args), { cli: "stock", args });
  }
});

test(
  "uses the backport without staging notices for shared CEF Debian and RPM",
  linuxOnly,
  (t) => {
    const { run, staging } = fixture(t);
    for (const command of ["build", "bundle"]) {
      for (const selection of [
        [], // Selects Debian from the Linux config.
        ["--bundles", "deb"],
        ["--bundles", "rpm,appimage"],
        ["--config", '{"bundle":{"targets":["rpm"]}}'],
        [
          "--config",
          embedCef,
          "--config",
          '{"bundle":{"cef":{"embed":false}}}',
        ],
      ]) {
        const args = [command, ...selection];
        assert.deepEqual(run(...args), { cli: "patched", args });
        assert.deepEqual(readdirSync(staging), []);
      }
    }
  },
);

test(
  "maps staged notices only into the selected embedded Linux bundles",
  linuxOnly,
  (t) => {
    const { run, staging } = fixture(t);
    const docDir = "usr/share/doc/delidev/cef";
    for (const command of ["build", "bundle"]) {
      for (const [selection, formats] of [
        [["--bundles", "rpm"], ["rpm"]],
        [["--bundles=appimage"], ["appimage"]],
        [["-brpm,appimage"], ["rpm", "appimage"]],
        [
          ["--bundles", "rpm", "appimage"],
          ["rpm", "appimage"],
        ],
        [["--config", '{"bundle":{"targets":"rpm"}}'], ["rpm"]],
        [["--config", '{"bundle":{"targets":["appimage"]}}'], ["appimage"]],
        [
          ["--config", '{"bundle":{"targets":null}}'],
          ["deb", "rpm", "appimage"],
        ],
      ]) {
        const args = [command, "--config", embedCef, ...selection];
        const result = run(...args);
        assert.equal(result.cli, "patched");
        const patch = JSON.parse(
          result.args[result.args.lastIndexOf("--config") + 1],
        );
        assert.match(
          patch.build?.beforeBundleCommand ?? "",
          /cef-notices\.mjs/,
        );
        const linux = patch.bundle.linux;
        assert.deepEqual(
          Object.keys(linux),
          formats.filter((format) => format !== "deb"),
        );
        if (formats.includes("deb")) {
          const deb = JSON.parse(result.args[2]).bundle.linux.deb;
          assert.deepEqual(deb.files, {
            [`/${docDir}/LICENSE.txt`]: Object.values(linux.rpm.files)[0],
            [`/${docDir}/CREDITS.html`]: Object.values(linux.rpm.files)[1],
          });
        } else {
          assert.deepEqual(result.args.slice(0, 3), args.slice(0, 3));
        }
        const sources = [];
        for (const format of Object.keys(linux)) {
          const dir = format === "rpm" ? `/${docDir}` : docDir;
          const { files } = linux[format];
          assert.deepEqual(Object.keys(files), [
            `${dir}/LICENSE.txt`,
            `${dir}/CREDITS.html`,
          ]);
          sources.push(Object.values(files));
        }
        for (const paths of sources) assert.deepEqual(paths, sources[0]);
        assert.deepEqual(readdirSync(staging), []);
      }
    }
  },
);

test(
  "selects notice staging for embedded macOS apps and DMGs",
  unixOnly,
  (t) => {
    const { run } = fixture(t, "darwin");
    for (const args of [
      ["bundle", "--bundles", "dmg"],
      ["bundle", "--config", embedCef, "--bundles"],
      ["bundle", "--config", embedCef, "--bundles", "ios"],
      ["build", "--config", embedCef, "--no-bundle"],
      ["build", "--config", embedCef, "--target", "aarch64-apple-ios"],
      [
        "build",
        "--config",
        embedCef,
        "--config",
        '{"bundle":{"active":false}}',
      ],
    ]) {
      assert.deepEqual(run(...args), { cli: "stock", args });
    }

    for (const args of [
      ["build", "--config", embedCef, "--bundles", "app"],
      ["bundle", "--config", embedCef, "--bundles", "dmg"],
      ["build", "--config", embedCef], // Selects DMG from the macOS config.
    ]) {
      const result = run(...args);
      assert.equal(result.cli, "stock");
      const index = result.args.lastIndexOf("--config");
      assert.deepEqual(
        [...result.args.slice(0, index), ...result.args.slice(index + 2)],
        args,
      );
      const patch = JSON.parse(result.args[index + 1]);
      assert.deepEqual(Object.keys(patch.bundle.macOS.files), [
        "Resources/cef/LICENSE.txt",
        "Resources/cef/CREDITS.html",
      ]);
    }
  },
);

test("preserves caller macOS file mappings and resources", unixOnly, (t) => {
  const { root, run } = fixture(t, "darwin");
  writeFileSync(
    join(root, "src-tauri", "tauri.macos.conf.json"),
    JSON.stringify({
      bundle: { macOS: { files: { "Resources/old.txt": "old.txt" } } },
    }),
  );
  for (const resources of [["existing.txt"], { "existing.txt": "moved.txt" }]) {
    const custom = JSON.stringify({ bundle: { resources } });
    const result = run("bundle", "--config", custom, "--bundles", "app");
    assert.equal(result.args[2], custom);
    const bundle = JSON.parse(
      result.args[result.args.lastIndexOf("--config") + 1],
    ).bundle;
    assert.deepEqual(Object.keys(bundle), ["macOS"]);
    assert.equal(Object.hasOwn(bundle.macOS.files, "Resources/old.txt"), false);
  }
  const clear = '{"bundle":{"macOS":{"files":null}}}';
  const result = run("bundle", "--config", clear, "--bundles", "app");
  const files = JSON.parse(result.args[result.args.lastIndexOf("--config") + 1])
    .bundle.macOS.files;
  assert.equal(files["Resources/old.txt"], null);
});

test(
  "stages direct macOS notices and runs the caller hook in its cwd",
  unixOnly,
  (t) => {
    const { root, staging, invoke } = fixture(t, "darwin");
    const distribution = join(root, "direct CEF");
    const hookCwd = join(root, "caller hook");
    mkdirSync(join(distribution, "Chromium Embedded Framework.framework"), {
      recursive: true,
    });
    mkdirSync(hookCwd);
    const license = Buffer.from("direct license\r\n");
    const credits = Buffer.from("<p>direct credits</p>\n");
    writeFileSync(join(distribution, "LICENSE.txt"), license);
    writeFileSync(join(distribution, "CREDITS.html"), credits);
    const custom = JSON.stringify({
      build: {
        beforeBundleCommand: {
          cwd: hookCwd,
          script:
            'test -f "$DELIDEV_CEF_NOTICE_DIR/LICENSE.txt" && pwd > called',
        },
      },
    });
    const result = invoke(
      ["build", "--config", embedCef, "--config", custom, "--bundles", "app"],
      {
        CEF_PATH: "../direct CEF",
        DELIDEV_TEST_RUN_HOOK: "1",
      },
    );
    assert.equal(result.status, 0, result.stderr);
    const resourceDir = join(
      root,
      "fixture.app",
      "Contents",
      "Resources",
      "cef",
    );
    assert.deepEqual(readFileSync(join(resourceDir, "LICENSE.txt")), license);
    assert.deepEqual(readFileSync(join(resourceDir, "CREDITS.html")), credits);
    assert.equal(
      readFileSync(join(hookCwd, "called"), "utf8").trim(),
      realpathSync(hookCwd),
    );
    assert.deepEqual(readdirSync(staging), []);
  },
);

test(
  "recovers a cached macOS license and fails before packaging on invalid inputs",
  unixOnly,
  (t) => {
    const { root, staging, invoke } = fixture(t, "darwin");
    const home = join(root, "home");
    const cache = join(home, "Library", "Caches", "tauri-cef", "4.5.6");
    const distribution = join(cache, "cef_macos_aarch64");
    mkdirSync(join(distribution, "Chromium Embedded Framework.framework"), {
      recursive: true,
    });
    const credits = Buffer.from("<p>cached credits</p>\n");
    writeFileSync(join(distribution, "CREDITS.html"), credits);
    const archiveStem = "cef_binary_fixture_macosarm64_minimal";
    const member = join(archiveStem, "LICENSE.txt");
    const archive = join(cache, `${archiveStem}.tar.bz2`);
    const license = Buffer.from("archived license\r\n");
    mkdirSync(join(root, archiveStem));
    writeFileSync(join(root, member), license);
    execFileSync("tar", ["-cjf", archive, member], { cwd: root });
    const contents = readFileSync(archive);
    writeFileSync(
      join(distribution, "archive.json"),
      JSON.stringify({
        name: `${archiveStem}.tar.bz2`,
        sha1: createHash("sha1").update(contents).digest("hex"),
      }),
    );
    const args = ["bundle", "--config", embedCef, "--bundles", "dmg"];
    const env = { CEF_PATH: undefined, HOME: home, DELIDEV_TEST_RUN_HOOK: "1" };
    const result = invoke(args, env);
    assert.equal(result.status, 0, result.stderr);
    const app = join(root, "fixture.app");
    const resourceDir = join(app, "Contents", "Resources", "cef");
    assert.deepEqual(readFileSync(join(resourceDir, "LICENSE.txt")), license);
    assert.deepEqual(readFileSync(join(resourceDir, "CREDITS.html")), credits);
    assert.deepEqual(readdirSync(staging), []);
    rmSync(app, { recursive: true });

    writeFileSync(archive, "corrupt");
    const corrupt = invoke(args, env);
    assert.equal(corrupt.status, 1);
    assert.match(
      corrupt.stderr,
      /CEF archive checksum mismatch.*cef_binary_fixture/,
    );
    assert.equal(existsSync(app), false);
    assert.deepEqual(readdirSync(staging), []);

    rmSync(archive);
    const missingArchive = invoke(args, env);
    assert.equal(missingArchive.status, 1);
    assert.match(missingArchive.stderr, /ENOENT.*cef_binary_fixture/);
    assert.equal(existsSync(app), false);
    assert.deepEqual(readdirSync(staging), []);

    writeFileSync(archive, contents);
    rmSync(join(distribution, "CREDITS.html"));
    const missingCredits = invoke(args, env);
    assert.equal(missingCredits.status, 1);
    assert.match(missingCredits.stderr, /ENOENT.*CREDITS\.html/);
    assert.equal(existsSync(app), false);
    assert.deepEqual(readdirSync(staging), []);
  },
);

test(
  "applies platform and CLI bundle overrides before selecting the backport",
  linuxOnly,
  (t) => {
    const { run } = fixture(t);
    const embed = '{"bundle":{"cef":{"embed":true}}}';
    const rpm = '{"bundle":{"targets":["rpm"]}}';
    for (const args of [
      ["bundle", "--config", embed],
      [
        "bundle",
        "--config",
        embed,
        "--config",
        rpm,
        "--config",
        '{"bundle":{"targets":["deb","rpm","appimage"]}}',
      ],
      ["bundle", "--config", embed, "--config", rpm, "-bdeb"],
      [
        "bundle",
        "--config",
        '{"bundle":{"cef":{"embed":null},"targets":null}}',
      ],
    ]) {
      const result = run(...args);
      assert.equal(result.cli, "patched");
      const hookIndex = result.args.findIndex((arg) =>
        arg.includes("cef-notices.mjs"),
      );
      assert.ok(hookIndex > 3);
      assert.deepEqual(
        [
          ...result.args.slice(3, hookIndex - 1),
          ...result.args.slice(hookIndex + 1),
        ],
        args.slice(1),
      );
      const files = JSON.parse(result.args[2]).bundle.linux.deb.files;
      assert.deepEqual(Object.keys(files), [
        "/usr/share/doc/delidev/cef/LICENSE.txt",
        "/usr/share/doc/delidev/cef/CREDITS.html",
      ]);
    }
  },
);

test(
  "preserves a cleared build section when adding the notice hook",
  linuxOnly,
  (t) => {
    const { run } = fixture(t);
    const embed = '{"bundle":{"cef":{"embed":true}}}';
    const clearedBuild = '{"build":null}';
    const result = run("build", "--config", embed, "--config", clearedBuild);
    const build = JSON.parse(result.args.at(-1)).build;
    assert.deepEqual(Object.keys(build).sort(), [
      "beforeBuildCommand",
      "beforeBundleCommand",
      "devUrl",
      "frontendDist",
    ]);
    assert.equal(build.beforeBuildCommand, null);
    assert.equal(build.devUrl, null);
    assert.equal(build.frontendDist, null);
    assert.match(build.beforeBundleCommand, /cef-notices\.mjs/);

    const custom =
      '{"build":{"frontendDist":"../custom-dist","beforeBundleCommand":{"script":"echo custom","cwd":"."}}}';
    const restored = run(
      "build",
      "--config",
      embed,
      "--config",
      clearedBuild,
      "--config",
      custom,
    );
    assert.equal(restored.args.at(-3), custom);
    const restoredBuild = JSON.parse(restored.args.at(-1)).build;
    assert.deepEqual(Object.keys(restoredBuild), ["beforeBundleCommand"]);
    assert.equal(restoredBuild.beforeBundleCommand.cwd, ".");
    assert.match(restoredBuild.beforeBundleCommand.script, /before-bundle\.sh/);
  },
);

const debianArgs = (command) => [
  command,
  "--config",
  embedCef,
  "--bundles",
  "deb",
];

test(
  "forwards -V after -- when building an embedded Debian bundle",
  linuxOnly,
  (t) => {
    const { run, staging } = fixture(t);
    const args = [...debianArgs("build"), "--", "-V"];
    const result = run(...args);
    assert.equal(result.cli, "patched");
    assert.deepEqual(result.args.slice(-2), ["--", "-V"]);
    const patch = JSON.parse(
      result.args[result.args.lastIndexOf("--config") + 1],
    );
    assert.match(patch.build.beforeBundleCommand, /cef-notices\.mjs/);
    const deb = JSON.parse(result.args[2]).bundle.linux.deb;
    assert.deepEqual(Object.keys(deb.files), [
      "/usr/share/doc/delidev/cef/LICENSE.txt",
      "/usr/share/doc/delidev/cef/CREDITS.html",
    ]);
    assert.deepEqual(readdirSync(staging), []);
  },
);

test(
  "restores Debian notices after a caller clears the file map",
  linuxOnly,
  (t) => {
    const { root, run } = fixture(t);
    const configDir = join(root, "src-tauri");
    const baseFile = "/usr/share/delidev/base.txt";
    const platformFile = "/usr/share/delidev/platform.txt";
    const customFile = "/usr/share/delidev/custom.txt";
    const licenseFile = "/usr/share/doc/delidev/cef/LICENSE.txt";
    const creditsFile = "/usr/share/doc/delidev/cef/CREDITS.html";
    const debConfig = (deb) => JSON.stringify({ bundle: { linux: { deb } } });
    writeFileSync(
      join(configDir, "tauri.conf.json"),
      debConfig({ files: { [baseFile]: "base.txt" }, depends: ["libexample"] }),
    );
    writeFileSync(
      join(configDir, "tauri.linux.conf.json"),
      debConfig({ files: { [platformFile]: "platform.txt" } }),
    );
    const clear = debConfig({ files: null });
    const custom = debConfig({
      files: {
        [customFile]: "custom.txt",
        [licenseFile]: "custom-license.txt",
      },
    });

    for (const command of ["build", "bundle"]) {
      for (const [callerPatches, deletedFiles] of [
        [[clear], { [baseFile]: null, [platformFile]: null }],
        [[clear, custom], {}],
      ]) {
        const args = [
          ...debianArgs(command),
          ...callerPatches.flatMap((patch) => ["--config", patch]),
        ];
        const result = run(...args);
        assert.equal(result.cli, "patched");
        assert.deepEqual(result.args.slice(0, -2), args);
        const patch = JSON.parse(result.args.at(-1));
        assert.match(patch.build.beforeBundleCommand, /cef-notices\.mjs/);
        const { files } = patch.bundle.linux.deb;
        assert.match(files[licenseFile], /delidev-cef-.*\/LICENSE\.txt$/);
        assert.match(files[creditsFile], /delidev-cef-.*\/CREDITS\.html$/);
        assert.deepEqual(patch.bundle.linux.deb, {
          files: {
            ...deletedFiles,
            [licenseFile]: files[licenseFile],
            [creditsFile]: files[creditsFile],
          },
        });
      }

      const ordinary = run(...debianArgs(command), "--config", custom);
      const defaults = JSON.parse(ordinary.args[2]).bundle.linux.deb.files;
      assert.deepEqual(Object.keys(defaults), [licenseFile, creditsFile]);
      assert.equal(ordinary.args.at(-3), custom);
      assert.equal(JSON.parse(ordinary.args.at(-1)).bundle, undefined);
    }
  },
);

// Tauri combines CLI overrides before applying them as a JSON Merge Patch.
function mergeFixtureConfig(base, patch, applyClears) {
  if (!patch || typeof patch !== "object" || Array.isArray(patch)) return patch;
  const merged =
    base && typeof base === "object" && !Array.isArray(base) ? { ...base } : {};
  for (const [key, value] of Object.entries(patch)) {
    if (value === null && applyClears) delete merged[key];
    else merged[key] = mergeFixtureConfig(merged[key], value, applyClears);
  }
  return merged;
}

test(
  "retains Debian notices when the caller clears Debian or Linux settings",
  linuxOnly,
  (t) => {
    const { root, run } = fixture(t);
    const rpm = { release: "2" };
    const base = {
      bundle: {
        linux: {
          deb: { depends: ["libexample"] },
          rpm,
        },
      },
    };
    const platform = {
      bundle: {
        linux: {
          deb: { files: { "/usr/share/delidev/custom.txt": "custom.txt" } },
        },
      },
    };
    const configDir = join(root, "src-tauri");
    writeFileSync(join(configDir, "tauri.conf.json"), JSON.stringify(base));
    writeFileSync(
      join(configDir, "tauri.linux.conf.json"),
      JSON.stringify(platform),
    );
    const platformConfig = mergeFixtureConfig(base, platform, true);

    for (const command of ["build", "bundle"]) {
      for (const [linuxPatch, expectedRpm] of [
        [{ deb: null }, rpm],
        [null, undefined],
      ]) {
        const clear = JSON.stringify({ bundle: { linux: linuxPatch } });
        const result = run(...debianArgs(command), "--config", clear);
        assert.equal(result.cli, "patched");
        const overrides = result.args.reduce(
          (merged, arg, index, args) =>
            arg === "--config"
              ? mergeFixtureConfig(merged, JSON.parse(args[index + 1]), false)
              : merged,
          {},
        );
        const effective = mergeFixtureConfig(platformConfig, overrides, true);
        assert.match(effective.build.beforeBundleCommand, /cef-notices\.mjs/);
        const { deb, rpm: actualRpm } = effective.bundle.linux;
        const license = "/usr/share/doc/delidev/cef/LICENSE.txt";
        const credits = "/usr/share/doc/delidev/cef/CREDITS.html";
        assert.deepEqual(Object.keys(deb), ["files"]);
        assert.deepEqual(Object.keys(deb.files).sort(), [credits, license]);
        assert.match(deb.files[license], /delidev-cef-.*\/LICENSE\.txt$/);
        assert.match(deb.files[credits], /delidev-cef-.*\/CREDITS\.html$/);
        assert.deepEqual(actualRpm, expectedRpm);
      }
    }
  },
);

test(
  "cleans Debian notice staging on CLI exit and spawn failure",
  linuxOnly,
  (t) => {
    const { root, staging, invoke } = fixture(t);
    const cli = join(root, "cargo-tauri");
    writeFileSync(
      cli,
      `#!/usr/bin/env node
import { existsSync } from "node:fs";
if (!existsSync(process.env.DELIDEV_CEF_NOTICE_DIR)) process.exit(99);
process.exitCode = Number(process.env.FIXTURE_STATUS);
`,
    );
    for (const code of [0, 2]) {
      const result = invoke(debianArgs("build"), {
        FIXTURE_STATUS: String(code),
      });
      assert.equal(result.status, code, result.stderr);
      assert.deepEqual(readdirSync(staging), []);
    }

    rmSync(cli);
    const result = invoke(debianArgs("bundle"));
    assert.equal(result.status, 1);
    assert.match(result.stderr, /spawn.*cargo-tauri ENOENT/);
    assert.deepEqual(readdirSync(staging), []);
  },
);

for (const [command, signal, status] of [
  ["build", "SIGTERM", 143],
  ["bundle", "SIGTERM", 143],
  ["bundle", "SIGINT", 130],
]) {
  test(
    `waits for Debian ${command} to handle ${signal} before removing notices`,
    { ...linuxOnly, timeout: 5000 },
    async (t) => {
      const { root, staging, start } = fixture(t);
      writeFileSync(
        join(root, "cargo-tauri"),
        `#!/usr/bin/env node
import { existsSync } from "node:fs";
const noticeDir = process.env.DELIDEV_CEF_NOTICE_DIR;
let deliveries = 0;
for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => {
    deliveries++;
    console.log(JSON.stringify({ signal, staged: existsSync(noticeDir) }));
  });
}
process.stdin.resume();
process.stdin.on("end", () => console.log(JSON.stringify({ deliveries })));
console.log(JSON.stringify({ noticeDir, cliPid: process.pid }));
`,
      );
      const wrapper = start(debianArgs(command));
      const exited = once(wrapper, "exit");
      const closed = once(wrapper, "close");
      let completed = false;
      let cliPid;
      t.after(async () => {
        wrapper.stdin.destroy();
        // An early wrapper exit can leave the CLI holding the fixture pipes open.
        if (!completed) killFixtureGroups(cliPid, wrapper.pid);
        await closed;
      });

      const lines = createInterface({ input: wrapper.stdout })[
        Symbol.asyncIterator
      ]();
      const ready = JSON.parse((await lines.next()).value);
      cliPid = ready.cliPid;
      const { noticeDir } = ready;
      assert.ok(existsSync(noticeDir));
      // A terminal Ctrl-C goes to the entire foreground process group.
      process.kill(signal === "SIGINT" ? -wrapper.pid : wrapper.pid, signal);
      const shutdown = await Promise.race([
        lines.next(),
        exited.then(([code, endingSignal]) => {
          throw new Error(`Wrapper exited early: ${code ?? endingSignal}`);
        }),
      ]);
      assert.deepEqual(JSON.parse(shutdown.value), { signal, staged: true });
      assert.equal(wrapper.exitCode, null);
      assert.ok(existsSync(noticeDir));
      wrapper.stdin.end();
      assert.deepEqual(JSON.parse((await lines.next()).value), {
        deliveries: 1,
      });
      assert.deepEqual(await closed, [status, null]);
      assert.deepEqual(readdirSync(staging), []);
      completed = true;
    },
  );
}

test(
  "waits for active Linux hook processes after the CLI exits on SIGTERM",
  { ...linuxOnly, timeout: 5000 },
  async (t) => {
    const { root, staging, start } = fixture(t);
    const hook = join(root, "held-hook.mjs");
    const hookExit = join(root, "hook-exit");
    writeFileSync(
      hook,
      `import { existsSync, writeFileSync } from "node:fs";
const [mode, hookExit] = process.argv.slice(2);
const hold = setInterval(() => {}, 1000);
process.on("SIGTERM", () => {
  if (mode === "stubborn") return;
  setTimeout(() => {
    writeFileSync(hookExit, String(existsSync(process.env.DELIDEV_CEF_NOTICE_DIR)));
    clearInterval(hold);
  }, 100);
});
console.log(process.pid);`,
    );
    writeFileSync(
      join(root, "cargo-tauri"),
      `#!/usr/bin/env node
import { spawn } from "node:child_process";
import { once } from "node:events";

const children = await Promise.all(["cooperative", "stubborn"].map(async (mode) => {
  const child = spawn(process.execPath, [${JSON.stringify(hook)}, mode, ${JSON.stringify(hookExit)}], {
    stdio: ["ignore", "pipe", "inherit"],
  });
  await once(child.stdout, "data");
  return child.pid;
}));
console.log(JSON.stringify({ cliPid: process.pid, children }));`,
    );
    const wrapper = start(debianArgs("bundle"));
    const closed = once(wrapper, "close");
    let cliPid;
    let completed = false;
    t.after(async () => {
      if (!completed) killFixtureGroups(cliPid, wrapper.pid);
      await closed;
    });

    const lines = createInterface({ input: wrapper.stdout })[
      Symbol.asyncIterator
    ]();
    const ready = JSON.parse((await lines.next()).value);
    cliPid = ready.cliPid;
    wrapper.kill("SIGTERM");
    assert.deepEqual(await closed, [143, null]);
    assert.equal(readFileSync(hookExit, "utf8"), "true");
    for (const pid of ready.children) {
      try {
        const stat = readFileSync(`/proc/${pid}/stat`, "utf8");
        assert.equal(stat[stat.lastIndexOf(")") + 2], "Z");
      } catch (error) {
        if (error.code !== "ENOENT") throw error;
      }
    }
    assert.deepEqual(readdirSync(staging), []);
    completed = true;
  },
);
