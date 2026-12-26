// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import {
  appendFileSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { test } from "node:test";
import {
  decodePng,
  encodeRgbaPng,
  flattenPng,
  hasAlphaChannel,
  readPngHeader,
} from "./mobile-icons.mjs";
import { stopProcessGroup } from "./process-group.mjs";
import {
  patchAppImageTools,
  patchBundlerDownload,
  patchCefLinuxDependencies,
} from "./tauri-debian-cli.mjs";

// `workspacePrefix` names the temporary workspace directory. `preloads` lists
// files (relative to the fixture root) that the launched CLI loads with
// `--require`. Pass them as separate arguments instead of through
// `NODE_OPTIONS`: Node splits that variable on spaces, so it cannot load a
// file from a path that contains one.
function fixture(
  t,
  platform = process.platform,
  { workspacePrefix = "delidev-tauri-test-", preloads = [] } = {},
) {
  const workspace = mkdtempSync(join(tmpdir(), workspacePrefix));
  const root = join(workspace, "apps", "delidev");
  t.after(() => rmSync(workspace, { recursive: true, force: true }));
  const configDir = join(root, "src-tauri");
  const npmCli = join(root, "node_modules", "@tauri-apps", "cli");
  const staging = join(root, "temp");
  mkdirSync(configDir, { recursive: true });
  mkdirSync(npmCli, { recursive: true });
  mkdirSync(staging);
  for (const file of [
    "tauri.mjs",
    "cef-notices.mjs",
    "mobile-icons.mjs",
    "notice-destinations.mjs",
    "process-group.mjs",
  ])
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
    `const { existsSync, mkdirSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
exports.run = (args) => {
  if (process.env.DELIDEV_TEST_CLI_FAIL) throw new Error("stock CLI failed");
  // The pinned CLI's mobile init writes the Tauri template artwork into a new
  // host project and leaves an existing one alone.
  // Like the real CLI, help and version flags before \`--\` print and exit
  // without creating anything; flags after \`--\` are forwarded to the app.
  const [platform, subcommand] = args;
  const own = args.includes("--") ? args.slice(0, args.indexOf("--")) : args;
  const printsOnly = own.some(
    (arg) =>
      arg === "--help" ||
      arg === "--version" ||
      /^-[dvhV]*[hV][dvhV]*$/.test(arg),
  );
  if (subcommand === "init" && !printsOnly) {
    const gen = join("src-tauri", "gen");
    const host = join(gen, platform === "ios" ? "apple" : "android");
    const icons =
      platform === "ios"
        ? join(host, "Assets.xcassets", "AppIcon.appiconset")
        : join(host, "app", "src", "main", "res", "mipmap-hdpi");
    if (!existsSync(host)) {
      mkdirSync(icons, { recursive: true });
      writeFileSync(
        join(icons, platform === "ios" ? "AppIcon-512@2x.png" : "ic_launcher.png"),
        "template",
      );
      if (platform === "ios") {
        // The template also fills the non-marketing slots.
        writeFileSync(join(icons, "AppIcon-60x60@3x.png"), "template");
      } else {
        const xhdpi = join(host, "app", "src", "main", "res", "mipmap-xhdpi");
        mkdirSync(xhdpi, { recursive: true });
        writeFileSync(join(xhdpi, "ic_launcher.png"), "template");
      }
      if (platform === "ios") {
        writeFileSync(
          join(icons, "Contents.json"),
          process.env.DELIDEV_TEST_CATALOG ??
            JSON.stringify({
              images: [
                { filename: "AppIcon-60x60@3x.png" },
                { filename: "AppIcon-512@2x.png" },
              ],
            }),
        );
      }
    }
  }
  console.log(JSON.stringify({ cli: "stock", args }));
};`,
  );
  writeFileSync(
    join(npmCli, "tauri.js"),
    `const { spawnSync } = require("node:child_process");
const { copyFileSync, existsSync, mkdirSync, readFileSync } = require("node:fs");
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
const result = { cli: process.env.DELIDEV_TEST_CLI ?? "stock", args };
const launcher = process.env.DELIDEV_CEF_NOTICE_DIR
  ? join(process.env.DELIDEV_CEF_NOTICE_DIR, "delidev-cef-notices.cmd")
  : undefined;
if (launcher && existsSync(launcher)) {
  // The Windows hook is a batch launcher that the CLI finds through PATH.
  result.windows = {
    launcher: readFileSync(launcher, "utf8"),
    pathHead: process.env.PATH.split(require("node:path").delimiter)[0],
    callerHook: process.env.DELIDEV_CEF_CALLER_HOOK,
    callerResources: process.env.DELIDEV_CEF_CALLER_RESOURCES,
  };
}
console.log(JSON.stringify(result));
`,
  );
  writeFileSync(
    join(root, "tauri-debian-cli.mjs"),
    'import { fileURLToPath } from "node:url"; export class CliBuildCancelled extends Error {} export const patchedCefCli = () => process.platform === "win32" ? process.execPath : fileURLToPath(new URL("./cargo-tauri", import.meta.url));',
  );
  // The real module needs Go. By default no sidecar changes the arguments that
  // the tests compare. DELIDEV_TEST_SIDECAR holds a configuration to return.
  writeFileSync(
    join(root, "byoa-sidecar.mjs"),
    `export function buildByoaSidecar(target) {
  if (!process.env.DELIDEV_TEST_SIDECAR) return;
  console.error("sidecar target: " + target);
  return JSON.parse(process.env.DELIDEV_TEST_SIDECAR);
}
`,
  );
  // A Windows host cannot start the script below without a shell. The fake
  // Windows CLI is therefore Node, which runs the script that has the name of
  // the command from the wrapper's working directory.
  if (platform === "win32") {
    for (const command of ["build", "bundle"]) {
      writeFileSync(
        join(root, command),
        `process.env.DELIDEV_TEST_CLI = "patched";
process.argv.splice(2, 0, ${JSON.stringify(command)});
require(${JSON.stringify(join(npmCli, "tauri.js"))});
`,
      );
    }
  }
  writeFileSync(
    join(root, "cargo-tauri"),
    '#!/usr/bin/env node\nconsole.log(JSON.stringify({ cli: "patched", args: process.argv.slice(2) }));\n',
    { mode: 0o755 },
  );

  const launch = (spawner, args, env, options) =>
    spawner(
      process.execPath,
      [
        "--require",
        "./platform.cjs",
        ...preloads.flatMap((file) => ["--require", join(root, file)]),
        "tauri.mjs",
        ...args,
      ],
      {
        cwd: root,
        encoding: "utf8",
        // The fixture owns the icon refresh selector so that a value in the
        // invoking shell cannot change which branch a default-mode check
        // exercises. A call opts in through its own `env`.
        env: {
          ...process.env,
          DELIDEV_REFRESH_LAUNCHER_ICONS: undefined,
          TMPDIR: staging,
          ...env,
        },
        ...options,
      },
    );
  const invoke = (args, env = {}) => launch(spawnSync, args, env);
  const start = (args, env = {}, options = {}) =>
    launch(spawn, args, env, {
      detached: true,
      stdio: ["pipe", "pipe", "inherit"],
      ...options,
    });
  const run = (...args) => {
    const result = invoke(args);
    assert.equal(result.status, 0, result.stderr);
    return JSON.parse(result.stdout);
  };
  return { root, workspace, staging, invoke, run, start };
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

const appImageBundler = `    "https://raw.githubusercontent.com/FabianLars/Anylinux-AppImages/refs/heads/main/useful-tools/quick-sharun.sh",
    .env("HOOKSRC", "https://raw.githubusercontent.com/FabianLars/Anylinux-AppImages/refs/heads/main/useful-tools/hooks")
    .env("ADD_HOOKS", "fix-namespaces.hook");
`;

test("downloads the AppImage tools from fixed versions", () => {
  const patched = patchAppImageTools(appImageBundler);
  assert.doesNotMatch(patched, /refs\/heads|releases\/latest/);
  assert.equal(
    patched.match(/Anylinux-AppImages\/[0-9a-f]{40}\/useful-tools\//g).length,
    4,
  );
  for (const name of [
    "ANYLINUX_LIB_SOURCE",
    "GTK_CLASS_FIX_SOURCE",
    "APPIMAGETOOL_LINK",
  ]) {
    assert.ok(patched.includes(`.env("${name}", `), name);
  }
  // The file has the machine name `x86_64`, not the package name `amd64`.
  assert.match(patched, /appimagetool-\{\}-linux", std::env::consts::ARCH/);
  for (const source of [
    "",
    appImageBundler + appImageBundler,
    appImageBundler.replace("ADD_HOOKS", "HOOKS"),
  ]) {
    assert.throws(
      () => patchAppImageTools(source),
      /Could not locate the pinned AppImage tool sources/,
    );
  }
});

const bundlerDownload =
  "  let response = agent.get(&final_url).call().map_err(Box::new)?;\n";

test("repeats a bundler download only after a server error", () => {
  const patched = patchBundlerDownload(bundlerDownload);
  assert.match(patched, /status @ 500\.\.=599\)\) if attempt < 5 =>/);
  assert.match(patched, /result => break result,/);
  for (const source of ["", bundlerDownload + bundlerDownload]) {
    assert.throws(
      () => patchBundlerDownload(source),
      /Could not locate the pinned bundler download/,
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

test("adds the byoa sidecar below the caller's overrides", unixOnly, (t) => {
  const sidecar = '{"bundle":{"externalBin":["binaries/delidev-byoa"]}}';
  const { invoke } = fixture(t, "darwin");
  const run = (...args) => {
    const result = invoke(args, { DELIDEV_TEST_SIDECAR: sidecar });
    assert.equal(result.status, 0, result.stderr);
    return { ...result, args: JSON.parse(result.stdout).args };
  };

  for (const [target, command, ...rest] of [
    ["undefined", "dev", "--", "--target", "ignored"],
    ["undefined", "build", "--no-bundle"],
    ["aarch64-apple-darwin", "dev", "--target", "aarch64-apple-darwin"],
    ["x86_64-apple-darwin", "bundle", "-tx86_64-apple-darwin", "-bdmg"],
  ]) {
    const { args, stderr } = run(command, ...rest);
    assert.deepEqual(args, [command, "--config", sidecar, ...rest]);
    assert.equal(stderr.trim(), `sidecar target: ${target}`);
  }

  // The notice patch keeps its place after the caller's overrides.
  const { args } = run("build", "--config", embedCef, "--bundles", "app");
  assert.deepEqual(args.slice(0, 5), [
    "build",
    "--config",
    sidecar,
    "--config",
    embedCef,
  ]);
  assert.equal(args[5], "--config");
  assert.match(args[6], /cef-notices\.mjs/);
  assert.deepEqual(args.slice(7), ["--bundles", "app"]);

  for (const args of [
    ["build", "--help"],
    ["--version", "dev"],
    ["android", "build"],
    ["ios", "dev"],
    ["info"],
  ]) {
    const result = run(...args);
    assert.deepEqual(result.args, args);
    assert.equal(result.stderr, "");
  }
});

test("passes leading help and version flags directly to the stock CLI", (t) => {
  for (const [platform, format] of [
    ["linux", "deb"],
    ["darwin", "app"],
  ]) {
    const { run, staging } = fixture(t, platform);
    for (const command of ["build", "bundle"]) {
      for (const flag of ["--help", "-h", "--version", "-V", "-vh", "-dV"]) {
        const args = [flag, command, "--config", embedCef, "--bundles", format];
        assert.deepEqual(run(...args), { cli: "stock", args });
        assert.deepEqual(readdirSync(staging), []);
      }
    }
  }
});

test("passes subcommand version queries directly to the stock CLI", (t) => {
  for (const [platform, format] of [
    ["linux", "deb"],
    ["darwin", "app"],
  ]) {
    const { run, staging } = fixture(t, platform);
    for (const command of ["build", "bundle"]) {
      for (const version of ["--version", "-V", "-dV", "-vV"]) {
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
  "treats attached multiline JSON like the separated config option",
  linuxOnly,
  (t) => {
    const { run, staging } = fixture(t);
    const multiline = (embed) =>
      `{\n  "bundle": {\n    "cef": { "embed": ${embed} }\n  }\n}`;
    // Each form carries the same JSON value in the same position.
    const forms = [
      (json) => ["--config", json],
      (json) => [`--config=${json}`],
      (json) => [`-c${json}`],
      (json) => [`-c=${json}`],
    ];
    for (const command of ["build", "bundle"]) {
      for (const form of forms) {
        // An attached multiline opt-out keeps the shared CEF backport and
        // skips notice staging, like the separated form.
        const optOut = [
          command,
          ...form(embedCef),
          ...form(multiline(false)),
          "--bundles",
          "deb",
        ];
        assert.deepEqual(run(...optOut), { cli: "patched", args: optOut });
        assert.deepEqual(readdirSync(staging), []);

        // The last config wins, so an attached opt-in after an opt-out stages
        // notices. The wrapper inserts its patch right after the caller's
        // config options and keeps the caller's arguments unchanged.
        const callerConfigs = [
          ...form(multiline(false)),
          ...form(multiline(true)),
        ];
        const result = run(command, ...callerConfigs, "--bundles", "deb");
        assert.equal(result.cli, "patched");
        const patchIndex = 3 + callerConfigs.length;
        assert.deepEqual(result.args.slice(3, patchIndex), callerConfigs);
        assert.equal(result.args[patchIndex], "--config");
        assert.match(
          JSON.parse(result.args[patchIndex + 1]).build.beforeBundleCommand,
          /cef-notices\.mjs/,
        );
        assert.deepEqual(result.args.slice(patchIndex + 2), [
          "--bundles",
          "deb",
        ]);
        assert.deepEqual(
          Object.keys(JSON.parse(result.args[2]).bundle.linux.deb.files),
          [
            "/usr/share/doc/delidev/cef/LICENSE.txt",
            "/usr/share/doc/delidev/cef/CREDITS.html",
          ],
        );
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

const windowsTriple = "x86_64-pc-windows-msvc";

// The patch the wrapper adds is the last --config option.
function lastConfig(result) {
  return JSON.parse(result.args[result.args.lastIndexOf("--config") + 1]);
}

test("selects notice staging for embedded Windows installers", (t) => {
  const { root, run } = fixture(t, "win32");
  const stagingRoot = join(root, "src-tauri", "target");
  for (const args of [
    ["bundle", "--bundles", "app"],
    ["bundle", "--config", embedCef, "--bundles"],
    ["build", "--config", embedCef, "--no-bundle"],
    ["build", "--config", embedCef, "--target", "x86_64-unknown-linux-gnu"],
    ["build", "--config", '{"bundle":{"cef":{"embed":false}}}'],
    ["build", "--config", '{"bundle":{"active":false}}'],
    ["build", "--config", '{"bundle":{"targets":["app"]}}'],
    ["build", "--bundles", "msi", "--version"],
  ]) {
    assert.deepEqual(run(...args), { cli: "stock", args });
    assert.equal(existsSync(stagingRoot), false);
  }

  for (const args of [
    ["build"], // The base configuration selects every format.
    ["build", "--bundles", "msi"],
    ["build", "--bundles=nsis"],
    ["bundle", "--bundles", "msi,nsis"],
    ["bundle", "--bundles", "msi", "nsis"],
    ["bundle", "-bnsis"],
    ["bundle", "--bundles", "nsis,app"],
    ["build", "--config", '{"bundle":{"targets":"msi"}}'],
    ["build", "--config", '{"bundle":{"targets":["nsis"]}}'],
    ["build", "--target", "aarch64-pc-windows-msvc", "--bundles", "msi"],
  ]) {
    const result = run(...args);
    assert.equal(result.cli, "patched");
    const patch = lastConfig(result);
    // One staging pass serves every selected installer format.
    assert.equal(patch.build.beforeBundleCommand, "delidev-cef-notices.cmd");
    const sources = Object.keys(patch.bundle.resources);
    assert.deepEqual(Object.values(patch.bundle.resources), [
      "licenses/cef/LICENSE.txt",
      "licenses/cef/CREDITS.html",
    ]);
    // Only the target directory is created beside the sources, and the
    // wrapper removes the staging directory once the CLI exits.
    for (const source of sources) {
      assert.equal(dirname(dirname(source)), stagingRoot);
    }
    assert.deepEqual(readdirSync(stagingRoot), []);
    assert.deepEqual(Object.keys(patch.bundle), ["resources"]);
  }
});

test("runs Windows notice staging through a quote-free batch launcher", (t) => {
  const { root, run } = fixture(t, "win32");
  const result = run("bundle", "--bundles", "nsis");
  // The CLI escapes double quotes in a hook script for cmd.exe, so the script
  // names a launcher on PATH instead of quoting the Node and helper paths.
  const patch = lastConfig(result);
  assert.doesNotMatch(patch.build.beforeBundleCommand, /["' ]/);
  const { launcher, pathHead, callerHook } = result.windows;
  assert.equal(callerHook, undefined);
  assert.equal(
    launcher,
    [
      "@echo off",
      `@"${process.execPath}" "${join(root, "cef-notices.mjs")}"`,
      "@exit /b %ERRORLEVEL%",
      "",
    ].join("\r\n"),
  );
  assert.equal(dirname(Object.keys(patch.bundle.resources)[0]), pathHead);
});

test("hands the caller's Windows hook to the notice helper", (t) => {
  const { root, run } = fixture(t, "win32");
  for (const hook of [
    'echo "quoted" && exit 3',
    { script: "echo caller", cwd: "caller dir" },
  ]) {
    const custom = JSON.stringify({ build: { beforeBundleCommand: hook } });
    const result = run("bundle", "--config", custom, "--bundles", "msi");
    const script = typeof hook === "string" ? hook : hook.script;
    assert.equal(result.windows.callerHook, script);
    const composed = lastConfig(result).build.beforeBundleCommand;
    // The caller's script never reaches the CLI hook, and its cwd is kept.
    if (typeof hook === "string") {
      assert.equal(composed, "delidev-cef-notices.cmd");
    } else {
      assert.deepEqual(composed, {
        script: "delidev-cef-notices.cmd",
        cwd: hook.cwd,
      });
    }
  }
  assert.deepEqual(readdirSync(join(root, "src-tauri", "target")), []);
});

test("keeps caller Windows resource maps and rejects resource lists", (t) => {
  const { run, invoke } = fixture(t, "win32");
  const custom = JSON.stringify({
    bundle: { resources: { "docs/*": "docs/", "extra.txt": "" } },
  });
  const result = run("bundle", "--config", custom, "--bundles", "msi");
  assert.equal(result.args[result.args.indexOf("--config") + 1], custom);
  // The merge patch only adds the two notices to the caller's map.
  assert.deepEqual(Object.values(lastConfig(result).bundle.resources), [
    "licenses/cef/LICENSE.txt",
    "licenses/cef/CREDITS.html",
  ]);

  const list = invoke([
    "bundle",
    "--config",
    '{"bundle":{"resources":["docs/*"]}}',
    "--bundles",
    "nsis",
  ]);
  assert.equal(list.status, 1);
  assert.match(list.stderr, /list form of bundle\.resources/);
  assert.doesNotMatch(list.stdout, /"cli"/);
});

test("clears inherited Windows resources for an empty resource list", (t) => {
  const notices = ["licenses/cef/CREDITS.html", "licenses/cef/LICENSE.txt"];
  const bundleSettings = { active: true, targets: "all" };
  const inherited = { "old.txt": "old.txt" };
  for (const source of ["base", "platform"]) {
    const { root, run } = fixture(t, "win32");
    const configDir = join(root, "src-tauri");
    const base = {
      bundle: {
        ...bundleSettings,
        ...(source === "base" && { resources: inherited }),
      },
    };
    const platform =
      source === "platform" ? { bundle: { resources: inherited } } : {};
    writeFileSync(join(configDir, "tauri.conf.json"), JSON.stringify(base));
    writeFileSync(
      join(configDir, "tauri.windows.conf.json"),
      JSON.stringify(platform),
    );
    const platformConfig = mergeFixtureConfig(base, platform, true);
    const effectiveResources = (args) => {
      const overrides = args.reduce(
        (merged, arg, index) =>
          arg === "--config"
            ? mergeFixtureConfig(merged, JSON.parse(args[index + 1]), false)
            : merged,
        {},
      );
      return mergeFixtureConfig(platformConfig, overrides, true).bundle
        .resources;
    };

    for (const format of ["msi", "nsis"]) {
      const bundle = ["bundle", "--bundles", format];
      const cleared = run(...bundle, "--config", '{"bundle":{"resources":[]}}');
      assert.deepEqual(
        Object.values(effectiveResources(cleared.args)).sort(),
        notices,
        `${source} ${format}`,
      );
      // Without a clear, inherited map entries stay beside the notices.
      const kept = effectiveResources(run(...bundle).args);
      assert.equal(kept["old.txt"], "old.txt", `${source} ${format}`);
      assert.deepEqual(
        Object.values(kept).sort(),
        [...notices, "old.txt"].sort(),
      );
    }
  }
});

// Write files relative to src-tauri, where the bundler resolves sources.
function writeResources(root, ...files) {
  for (const file of files) {
    const path = join(root, "src-tauri", file);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, file);
  }
}

function resourceConfig(resources) {
  return JSON.stringify({ bundle: { resources } });
}

test("rejects Windows resources that conflict with a CEF notice", (t) => {
  const { root, invoke } = fixture(t, "win32");
  writeResources(
    root,
    "my.txt",
    "flat/license.TXT",
    "tree/cef/CREDITS.html",
    "cef-file/cef",
    "dot-dir/.hidden/CREDITS.html",
  );
  const license = "licenses/cef/LICENSE.txt";
  const credits = "licenses/cef/CREDITS.html";
  for (const [resources, destination] of [
    [{ "my.txt": license }, license],
    [{ "my.txt": credits }, credits],
    [{ "my.txt": "Licenses\\CEF\\license.TXT" }, license],
    [{ "my.txt": "./licenses//cef/./CREDITS.html. " }, credits],
    // A file in place of a parent directory, or content below a notice.
    [{ "my.txt": "licenses/cef" }, license],
    [{ "my.txt": "licenses/cef/" }, license],
    [{ "my.txt": "licenses" }, license],
    [{ "my.txt": `${license}/extra.txt` }, license],
    // A source that does not exist yet still has a conflicting target.
    [{ "missing.txt": license }, license],
    // Directory and glob sources put their files below the target.
    [{ flat: "licenses/cef/" }, license],
    [{ tree: "licenses" }, credits],
    [{ "flat/*": "licenses/cef/" }, license],
    [{ "tree/**/*": "licenses/cef" }, credits],
    [{ "cef-file/*": "licenses" }, license],
    // Like the bundler, wildcards match names that start with a dot.
    [{ "dot-dir/**/*": "licenses/cef" }, credits],
    [{ "dot-dir/*/*": "licenses/cef" }, credits],
    [{ "flat/?icense.[!a]*": "licenses/cef" }, license],
  ]) {
    for (const format of ["msi", "nsis"]) {
      const result = invoke([
        "bundle",
        "--config",
        resourceConfig(resources),
        "--bundles",
        format,
      ]);
      const label = `${format} ${JSON.stringify(resources)}`;
      assert.equal(result.status, 1, label);
      assert.ok(
        result.stderr.includes(`CEF notice destination ${destination};`),
        `${label}: ${result.stderr}`,
      );
      assert.doesNotMatch(result.stdout, /"cli"/);
      assert.equal(existsSync(join(root, "src-tauri", "target")), false);
    }
  }
});

test("rejects a conflicting Windows resource from a platform file", (t) => {
  const { root, invoke } = fixture(t, "win32");
  writeFileSync(
    join(root, "src-tauri", "tauri.windows.conf.json"),
    resourceConfig({ "my.txt": "licenses/cef/CREDITS.html" }),
  );
  const result = invoke(["build", "--bundles", "nsis"]);
  assert.equal(result.status, 1);
  assert.match(result.stderr, /licenses\/cef\/CREDITS\.html; remove/);
  assert.doesNotMatch(result.stdout, /"cli"/);
});

test(
  "rejects a Windows resource glob that reaches a notice through a link",
  unixOnly,
  (t) => {
    const { root, invoke } = fixture(t, "win32");
    writeResources(root, "outside/inner/CREDITS.html", "linked/other.txt");
    const source = join(root, "src-tauri", "linked");
    symlinkSync(join(root, "src-tauri", "outside"), join(source, "link"));
    // A link cycle must not make the check run without end.
    symlinkSync(source, join(source, "cycle"));
    const result = invoke([
      "bundle",
      "--config",
      resourceConfig({ "linked/**/*": "licenses/cef" }),
      "--bundles",
      "nsis",
    ]);
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /licenses\/cef\/CREDITS\.html; remove/);
  },
);

test("accepts Windows resources beside the CEF notices", (t) => {
  const { root, run } = fixture(t, "win32");
  writeResources(root, "my.txt", "flat/other.txt", "tree/cef/other.txt");
  const resources = {
    "my.txt": "licenses/cef/OTHER.txt",
    "flat/other.txt": "",
    "flat/*": "licenses/cef/",
    "flat/": "licenses",
    tree: "licenses",
    "tree/**/*": "",
    "missing/": "licenses",
    "absent.txt": "licenses-extra/cef/LICENSE.txt",
    "up.txt": "../licenses/cef/LICENSE.txt",
    "root.txt": "/licenses/cef/LICENSE.txt",
  };
  for (const format of ["msi", "nsis"]) {
    const result = run(
      "bundle",
      "--config",
      resourceConfig(resources),
      "--bundles",
      format,
    );
    assert.deepEqual(Object.values(lastConfig(result).bundle.resources), [
      "licenses/cef/LICENSE.txt",
      "licenses/cef/CREDITS.html",
    ]);
    assert.deepEqual(
      JSON.parse(result.windows.callerResources),
      resources,
      format,
    );
  }
});

// Run the notice helper the way the Windows launcher does.
function runWindowsHelper(root, noticeDir, env) {
  return spawnSync(process.execPath, [join(root, "cef-notices.mjs")], {
    cwd: root,
    encoding: "utf8",
    env: {
      ...process.env,
      CEF_PATH: undefined,
      DELIDEV_CEF_CALLER_HOOK: undefined,
      DELIDEV_CEF_CALLER_RESOURCES: undefined,
      DELIDEV_CEF_NOTICE_DIR: noticeDir,
      TAURI_ENV_TARGET_TRIPLE: windowsTriple,
      ...env,
    },
  });
}

test("stages direct Windows notices byte for byte", (t) => {
  const { root } = fixture(t, "win32");
  const distribution = join(root, "direct CEF");
  const noticeDir = join(root, "notices");
  mkdirSync(distribution);
  mkdirSync(noticeDir);
  writeFileSync(join(distribution, "libcef.dll"), "");
  const license = Buffer.from("direct license\r\né");
  const credits = Buffer.from([0x3c, 0x70, 0xff, 0x00, 0x0d, 0x0a]);
  writeFileSync(join(distribution, "LICENSE.txt"), license);
  writeFileSync(join(distribution, "CREDITS.html"), credits);
  const result = runWindowsHelper(root, noticeDir, {
    CEF_PATH: "../direct CEF",
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(readFileSync(join(noticeDir, "LICENSE.txt")), license);
  assert.deepEqual(readFileSync(join(noticeDir, "CREDITS.html")), credits);

  // A distribution without libcef.dll is not a Windows distribution.
  rmSync(join(distribution, "libcef.dll"));
  const missing = runWindowsHelper(root, noticeDir, {
    CEF_PATH: "../direct CEF",
  });
  assert.equal(missing.status, 1);
  assert.match(missing.stderr, /for Windows: no libcef\.dll in .*direct CEF/);
});

test("recovers a cached Windows license for every target arch", (t) => {
  const { root } = fixture(t, "win32");
  const localAppData = join(root, "AppData", "Local");
  const cache = join(localAppData, "tauri-cef", "4.5.6");
  const noticeDir = join(root, "notices");
  mkdirSync(noticeDir);
  mkdirSync(cache, { recursive: true });
  // Every arch has its own distribution directory, archive and notices, all
  // present in the cache together, so a helper that resolves the wrong arch
  // stages the wrong bytes (or fails) instead of passing by accident.
  const fixtures = [
    [windowsTriple, "x86_64", "cef_windows_x86_64"],
    ["aarch64-pc-windows-msvc", "aarch64", "cef_windows_aarch64"],
    // download-cef names the 32-bit directory x86.
    ["i686-pc-windows-msvc", "x86", "cef_windows_x86"],
  ].map(([triple, label, directory]) => {
    const archiveStem = `cef_binary_fixture_${label}_windows_minimal`;
    const member = `${archiveStem}/LICENSE.txt`;
    mkdirSync(join(root, archiveStem));
    const license = Buffer.from(`archived ${label} license\r\n`);
    writeFileSync(join(root, member), license);
    const archive = join(cache, `${archiveStem}.tar.bz2`);
    execFileSync("tar", ["-cjf", archive, member], { cwd: root });
    const contents = readFileSync(archive);
    const credits = Buffer.from(`<p>cached ${label} credits</p>\n`);
    const distribution = join(cache, directory);
    mkdirSync(distribution);
    writeFileSync(join(distribution, "libcef.dll"), "");
    writeFileSync(join(distribution, "CREDITS.html"), credits);
    writeFileSync(
      join(distribution, "archive.json"),
      JSON.stringify({
        name: `${archiveStem}.tar.bz2`,
        sha1: createHash("sha1").update(contents).digest("hex"),
      }),
    );
    return { triple, archive, contents, credits, distribution, license };
  });
  for (const { triple, credits, license } of fixtures) {
    const env = { LOCALAPPDATA: localAppData, TAURI_ENV_TARGET_TRIPLE: triple };
    const result = runWindowsHelper(root, noticeDir, env);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(readFileSync(join(noticeDir, "LICENSE.txt")), license);
    assert.deepEqual(readFileSync(join(noticeDir, "CREDITS.html")), credits);
    rmSync(join(noticeDir, "LICENSE.txt"));
    rmSync(join(noticeDir, "CREDITS.html"));
  }
  const [{ archive, contents, distribution }] = fixtures;

  // Every invalid input stops the helper, and so the CLI hook, with a
  // diagnostic that names the input.
  const env = { LOCALAPPDATA: localAppData };
  writeFileSync(archive, "corrupt");
  const corrupt = runWindowsHelper(root, noticeDir, env);
  assert.equal(corrupt.status, 1);
  assert.match(
    corrupt.stderr,
    /CEF archive checksum mismatch.*cef_binary_fixture/,
  );
  rmSync(archive);
  const noArchive = runWindowsHelper(root, noticeDir, env);
  assert.equal(noArchive.status, 1);
  assert.match(noArchive.stderr, /ENOENT.*cef_binary_fixture/);
  writeFileSync(archive, contents);
  rmSync(join(distribution, "archive.json"));
  const noMetadata = runWindowsHelper(root, noticeDir, env);
  assert.equal(noMetadata.status, 1);
  assert.match(noMetadata.stderr, /ENOENT.*archive\.json/);
  writeFileSync(
    join(distribution, "archive.json"),
    '{"name":"../x","sha1":""}',
  );
  const invalid = runWindowsHelper(root, noticeDir, env);
  assert.equal(invalid.status, 1);
  assert.match(
    invalid.stderr,
    /invalid CEF archive metadata in .*cef_windows_x86_64/,
  );
  rmSync(join(distribution, "CREDITS.html"));
  const noCredits = runWindowsHelper(root, noticeDir, env);
  assert.equal(noCredits.status, 1);
  assert.match(noCredits.stderr, /ENOENT.*CREDITS\.html/);
  assert.equal(existsSync(join(noticeDir, "LICENSE.txt")), false);
});

test("runs the caller's Windows hook after staging and keeps its status", (t) => {
  const { root } = fixture(t, "win32");
  const distribution = join(root, "direct CEF");
  const noticeDir = join(root, "notices");
  mkdirSync(distribution);
  mkdirSync(noticeDir);
  for (const file of ["libcef.dll", "LICENSE.txt", "CREDITS.html"]) {
    writeFileSync(join(distribution, file), file);
  }
  const env = { CEF_PATH: "../direct CEF" };
  // The helper runs the hook through the platform shell (cmd.exe on Windows),
  // so the hook only starts a Node script instead of using shell syntax.
  const script = join(root, "caller-hook.cjs");
  writeFileSync(
    script,
    `const fs = require("node:fs");
const [mode, code] = process.argv.slice(2);
if (mode === "marker") {
  const notice = process.env.DELIDEV_CEF_NOTICE_DIR;
  if (!fs.existsSync(notice + "/CREDITS.html")) process.exit(2);
  fs.writeFileSync("called", fs.realpathSync(process.cwd()));
} else if (mode === "ran") {
  fs.writeFileSync("ran", "");
} else if (mode === "generate") {
  fs.mkdirSync("src-tauri/generated/cef", { recursive: true });
  fs.writeFileSync("src-tauri/generated/cef/LICENSE.txt", "");
} else {
  process.exit(Number(code));
}
`,
  );
  const hook = (...args) =>
    runWindowsHelper(root, noticeDir, {
      ...env,
      DELIDEV_CEF_CALLER_HOOK: [process.execPath, script, ...args]
        .map((value) => `"${value}"`)
        .join(" "),
    });
  const ok = hook("marker");
  assert.equal(ok.status, 0, ok.stderr);
  assert.equal(readFileSync(join(root, "called"), "utf8"), realpathSync(root));
  assert.equal(hook("exit", "7").status, 7);

  // A source that the hook fills is checked after the hook.
  const resources = {
    DELIDEV_CEF_CALLER_RESOURCES: '{"generated":"licenses"}',
  };
  const before = runWindowsHelper(root, noticeDir, { ...env, ...resources });
  assert.equal(before.status, 0, before.stderr);
  Object.assign(env, resources);
  const generated = hook("generate");
  assert.equal(generated.status, 1);
  assert.match(
    generated.stderr,
    /"generated": "licenses" conflicts with the CEF notice destination licenses\/cef\/LICENSE\.txt/,
  );

  // The caller's hook does not run when staging fails.
  rmSync(join(distribution, "CREDITS.html"));
  const failed = hook("ran");
  assert.equal(failed.status, 1);
  assert.match(failed.stderr, /ENOENT.*CREDITS\.html/);
  assert.equal(existsSync(join(root, "ran")), false);
});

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
    const bundleClear = JSON.stringify({ bundle: null });
    const custom = debConfig({
      files: {
        [customFile]: "custom.txt",
        [licenseFile]: "custom-license.txt",
      },
    });

    for (const command of ["build", "bundle"]) {
      for (const [callerPatches, deletedFiles, clearsDepends] of [
        [[clear], { [baseFile]: null, [platformFile]: null }],
        [[clear, custom], {}],
        // A top-level bundle reset also clears the base Debian dependencies.
        [[bundleClear], { [baseFile]: null, [platformFile]: null }, true],
        [[bundleClear, custom], {}],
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
          ...(clearsDepends ? { depends: null } : {}),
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
      for (const [topPatch, expectedRpm] of [
        [{ bundle: { linux: { deb: null } } }, rpm],
        [{ bundle: { linux: null } }, undefined],
        [{ bundle: null }, undefined],
      ]) {
        const clear = JSON.stringify(topPatch);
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

const READINESS_TIMEOUT_MS = 3000;
const CLEANUP_TIMEOUT_MS = 2000;
const PS_PROBE_TIMEOUT_MS = 2000;

// Reject when the next fixture line does not arrive before the deadline, so a
// held hook fails the test instead of hanging it until the test timeout.
async function nextLine(lines, timeoutMs, what) {
  let timer;
  try {
    const line = await Promise.race([
      lines.next(),
      new Promise((_, reject) => {
        timer = setTimeout(
          () => reject(new Error(`Timed out waiting for ${what}`)),
          timeoutMs,
        );
      }),
    ]);
    return JSON.parse(line.value);
  } finally {
    clearTimeout(timer);
  }
}

// Report whether a process is alive. Linux reads procfs; other Unix systems
// (macOS has no /proc) ask ps. A probe that cannot answer throws, so a broken
// probe fails the assertion instead of reporting a live process as gone.
function isAlive(pid) {
  return process.platform === "linux" ? isAliveProcfs(pid) : isAlivePs(pid);
}

function isAliveProcfs(pid) {
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, "utf8");
    // Z is a zombie and X a dead process: both have already exited.
    return !["Z", "X"].includes(stat[stat.lastIndexOf(")") + 2]);
  } catch (error) {
    // ENOENT: the pid is gone. ESRCH: open() succeeded, then the process was
    // reaped before read() ran, so procfs reports the task as already gone.
    if (error.code === "ENOENT" || error.code === "ESRCH") return false;
    throw error;
  }
}

// Report whether procfs still lists a process as an unreaped zombie. Only
// Linux has procfs, so only Linux-only tests call this.
function isUnreapedZombieProcfs(pid) {
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, "utf8");
    return stat[stat.lastIndexOf(")") + 2] === "Z";
  } catch (error) {
    if (error.code === "ENOENT" || error.code === "ESRCH") return false;
    throw error;
  }
}

// `ps -o stat= -p <pid>` prints the state and exits 0 for a listed process.
// It prints nothing and exits 1 for an absent one.
// spawnSync also blocks the test timeout, so the probe needs its own.
function isAlivePs(pid) {
  const result = spawnSync("ps", ["-o", "stat=", "-p", String(pid)], {
    encoding: "utf8",
    timeout: PS_PROBE_TIMEOUT_MS,
    killSignal: "SIGKILL",
  });
  if (result.error) throw result.error;
  const state = String(result.stdout ?? "").trim();
  if (result.status === 1 && state === "") return false;
  if (result.status !== 0 || !/^[A-Za-z]/.test(state)) {
    throw new Error(
      `Unexpected ps result for ${pid}: status ${result.status}, output ${JSON.stringify(state)}, stderr ${JSON.stringify(String(result.stderr ?? ""))}`,
    );
  }
  // Z is a zombie and X a dead process: both have already exited.
  return !/^[ZX]/.test(state);
}

// Wait until a killed process has left the process table or become a zombie.
// SIGKILL is asynchronous and a dying process closes its file descriptors
// before the kernel marks it a zombie, so a wrapper "close" event can arrive
// while /proc still lists a live process. Bound the wait so a process that
// survives SIGKILL still fails the test.
async function waitUntilDead(pid) {
  const deadline = Date.now() + CLEANUP_TIMEOUT_MS;
  while (isAlive(pid) && Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
}

// Kill every tracked fixture group and bound the wait for the wrapper to
// close, so a process that never reports ready cannot hang cleanup.
async function reapFixture(wrapper, closed, pids) {
  killFixtureGroups(...pids, wrapper.pid);
  for (const pid of pids) {
    try {
      process.kill(pid, "SIGKILL");
    } catch (error) {
      if (error.code !== "ESRCH") throw error;
    }
  }
  let timer;
  try {
    await Promise.race([
      closed,
      new Promise((_, reject) => {
        timer = setTimeout(
          () => reject(new Error("Fixture did not close after SIGKILL")),
          CLEANUP_TIMEOUT_MS,
        );
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

// The fixture CLI reports its own pid first and each hook pid as soon as the
// hook is spawned, before it waits for the hooks to become ready.
function writeHookFixture(root, hook, hookExit) {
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

console.log(JSON.stringify({ cliPid: process.pid }));
const children = await Promise.all(["cooperative", "stubborn"].map(async (mode) => {
  const child = spawn(process.execPath, [${JSON.stringify(hook)}, mode, ${JSON.stringify(hookExit)}], {
    stdio: ["ignore", "pipe", "inherit"],
  });
  console.log(JSON.stringify({ hookPid: child.pid }));
  await once(child.stdout, "data");
  return child.pid;
}));
console.log(JSON.stringify({ children }));`,
  );
}

// Preload that, with DELIDEV_TEST_NO_GROUP_KILL set, makes SIGKILL to a process
// group fail with EPERM, so a group
// that ignores SIGTERM stays alive and its shutdown cannot be verified. Signal
// zero and other signals still pass, and so does a SIGKILL to a single pid,
// which the fixture teardown uses.
function writeNoGroupKillShim(root) {
  writeFileSync(
    join(root, "no-group-kill.cjs"),
    `const kill = process.kill;
process.kill = (pid, signal) => {
  if (process.env.DELIDEV_TEST_NO_GROUP_KILL && pid < 0 && signal === "SIGKILL") {
    throw Object.assign(new Error("EPERM: not permitted"), { code: "EPERM" });
  }
  return kill.call(process, pid, signal);
};
`,
  );
}

// Preload that makes the process-table probes fail the way an unreadable
// procfs does. DELIDEV_TEST_NO_GROUP_PROBE also blocks the presence-only
// kill(-group, 0) probe with EPERM, so no probe can answer.
function writeProbeFailureShim(root) {
  writeFileSync(
    join(root, "probe-failure.cjs"),
    `const fs = require("node:fs");
const readdirSync = fs.readdirSync;
fs.readdirSync = (path, ...rest) => {
  if (path === "/proc") {
    throw Object.assign(new Error("EACCES: procfs is unreadable"), { code: "EACCES" });
  }
  return readdirSync(path, ...rest);
};
const kill = process.kill;
process.kill = (pid, signal) => {
  if (process.env.DELIDEV_TEST_NO_GROUP_PROBE && pid < 0 && signal === 0) {
    throw Object.assign(new Error("EPERM: not permitted"), { code: "EPERM" });
  }
  return kill.call(process, pid, signal);
};
`,
  );
}

// Preload that, with DELIDEV_TEST_HIDE_PROC set, makes procfs list no process
// entry, like hidepid=2 does for a member of another user. The presence-only
// kill(-group, 0) probe still sees the group, so the wrapper must treat the
// empty listing as unverified.
function writeHiddenProcfsShim(root) {
  writeFileSync(
    join(root, "hidden-procfs.cjs"),
    `const fs = require("node:fs");
const readdirSync = fs.readdirSync;
fs.readdirSync = (path, ...rest) => {
  const entries = readdirSync(path, ...rest);
  if (path === "/proc" && process.env.DELIDEV_TEST_HIDE_PROC) {
    return entries.filter((entry) => !/^\\d+$/.test(String(entry)));
  }
  return entries;
};
`,
  );
}

// A PATH that finds node but not ps.
function pathWithoutPs(root) {
  const bin = join(root, "bin-without-ps");
  mkdirSync(bin);
  symlinkSync(process.execPath, join(bin, "node"));
  return bin;
}

async function startHookFixture(t, { preloads, env, stdio } = {}) {
  const { root, staging, start } = fixture(t, process.platform, { preloads });
  const hookExit = join(root, "hook-exit");
  writeHookFixture(root, join(root, "hook.mjs"), hookExit);
  if (preloads) {
    writeProbeFailureShim(root);
    writeNoGroupKillShim(root);
    writeHiddenProcfsShim(root);
  }
  const wrapper = start(debianArgs("bundle"), env?.(root), stdio && { stdio });
  let stderr = "";
  wrapper.stderr?.on("data", (chunk) => {
    stderr += chunk;
  });
  const closed = once(wrapper, "close");
  const tracked = [];
  let completed = false;
  t.after(async () => {
    if (!completed) await reapFixture(wrapper, closed, tracked);
  });
  const lines = createInterface({ input: wrapper.stdout })[
    Symbol.asyncIterator
  ]();
  return {
    staging,
    hookExit,
    wrapper,
    closed,
    lines,
    tracked,
    stderr: () => stderr,
    complete: () => {
      completed = true;
    },
  };
}

test(
  "waits for active Linux hook processes after the CLI exits on SIGTERM",
  { ...linuxOnly, timeout: 10000 },
  async (t) => {
    const fx = await startHookFixture(t);
    const { cliPid } = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "cliPid");
    fx.tracked.push(cliPid);
    let ready;
    while (!ready) {
      const message = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "hooks");
      if (message.hookPid) fx.tracked.push(message.hookPid);
      else ready = message;
    }
    fx.wrapper.kill("SIGTERM");
    assert.deepEqual(await fx.closed, [143, null]);
    assert.equal(readFileSync(fx.hookExit, "utf8"), "true");
    for (const pid of ready.children) {
      await waitUntilDead(pid);
      assert.equal(isAlive(pid), false);
    }
    assert.deepEqual(readdirSync(fx.staging), []);
    fx.complete();
  },
);

test(
  "still escalates to SIGKILL on SIGTERM when procfs cannot be enumerated",
  { ...linuxOnly, timeout: 10000 },
  async (t) => {
    const fx = await startHookFixture(t, {
      preloads: ["probe-failure.cjs"],
    });
    const { cliPid } = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "cliPid");
    fx.tracked.push(cliPid);
    let ready;
    while (!ready) {
      const message = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "hooks");
      if (message.hookPid) fx.tracked.push(message.hookPid);
      else ready = message;
    }
    const canceledAt = Date.now();
    fx.wrapper.kill("SIGTERM");
    assert.deepEqual(await fx.closed, [143, null]);
    // The stubborn hook ignores SIGTERM, so only the SIGKILL escalation after
    // one second can end it. The ps probe keeps the wrapper waiting until then.
    assert.ok(Date.now() - canceledAt >= 900);
    for (const pid of ready.children) {
      await waitUntilDead(pid);
      assert.equal(isAlive(pid), false);
    }
    assert.deepEqual(readdirSync(fx.staging), []);
    fx.complete();
  },
);

test(
  "still escalates to SIGKILL on SIGTERM when procfs hides the live hook processes",
  { ...linuxOnly, timeout: 10000 },
  async (t) => {
    const fx = await startHookFixture(t, {
      preloads: ["hidden-procfs.cjs"],
      env: () => ({ DELIDEV_TEST_HIDE_PROC: "1" }),
    });
    const { cliPid } = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "cliPid");
    fx.tracked.push(cliPid);
    let ready;
    while (!ready) {
      const message = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "hooks");
      if (message.hookPid) fx.tracked.push(message.hookPid);
      else ready = message;
    }
    const canceledAt = Date.now();
    fx.wrapper.kill("SIGTERM");
    assert.deepEqual(await fx.closed, [143, null]);
    // The empty listing proves nothing. The wrapper keeps waiting for the
    // stubborn hook, which only the SIGKILL after one second ends, and then
    // verifies the exit through the presence probe.
    assert.ok(Date.now() - canceledAt >= 900);
    for (const pid of ready.children) {
      await waitUntilDead(pid);
      assert.equal(isAlive(pid), false);
    }
    // The fixture CLI exits on SIGTERM, so the killed hooks are orphaned. Where
    // PID 1 does not reap orphans (some containers), they stay zombies and the
    // presence probe kill(-group, 0) keeps reporting the group. The hidden
    // procfs gives the wrapper no way to tell them from live processes, so it
    // correctly retains the staging directory after the verification deadline.
    // The test's own procfs view is not hidden, so it can tell the cases apart.
    const unreaped = ready.children.filter(isUnreapedZombieProcfs);
    const staging = readdirSync(fx.staging);
    if (unreaped.length === 0) assert.deepEqual(staging, []);
    else assert.equal(staging.length, 1);
    fx.complete();
  },
);

test(
  "keeps notice staging when procfs hides a live hook process that SIGKILL cannot reach",
  { ...linuxOnly, timeout: 15000 },
  async (t) => {
    const fx = await startHookFixture(t, {
      preloads: ["hidden-procfs.cjs", "no-group-kill.cjs"],
      env: () => ({
        DELIDEV_TEST_HIDE_PROC: "1",
        DELIDEV_TEST_NO_GROUP_KILL: "1",
      }),
      stdio: ["pipe", "pipe", "pipe"],
    });
    const { cliPid } = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "cliPid");
    fx.tracked.push(cliPid);
    let ready;
    while (!ready) {
      const message = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "hooks");
      if (message.hookPid) fx.tracked.push(message.hookPid);
      else ready = message;
    }
    const canceledAt = Date.now();
    fx.wrapper.kill("SIGTERM");
    // The surviving hook holds the output pipes open, so "close" never fires.
    assert.deepEqual(await once(fx.wrapper, "exit"), [143, null]);
    // One second of escalation plus five seconds of verification.
    const elapsed = Date.now() - canceledAt;
    assert.ok(elapsed >= 5900, `finished before the bounded phase: ${elapsed}`);
    assert.ok(elapsed < 12000, `exceeded the bounded phase: ${elapsed}`);
    // The stubborn hook still runs, so the staging directory must remain.
    assert.ok(ready.children.some((pid) => isAlive(pid)));
    const kept = readdirSync(fx.staging);
    assert.equal(kept.length, 1);
    assert.ok(
      fx
        .stderr()
        .includes(
          `Could not verify that the Tauri CLI process group ended after SIGKILL. Kept the staging directory ${join(fx.staging, kept[0])};`,
        ),
      fx.stderr(),
    );
    // The fixture teardown ends the surviving hook.
  },
);

test(
  "keeps notice staging when no probe can verify that the group ended",
  { ...linuxOnly, timeout: 15000 },
  async (t) => {
    const fx = await startHookFixture(t, {
      preloads: ["probe-failure.cjs"],
      env: (root) => ({
        PATH: pathWithoutPs(root),
        DELIDEV_TEST_NO_GROUP_PROBE: "1",
      }),
      stdio: ["pipe", "pipe", "pipe"],
    });
    const { cliPid } = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "cliPid");
    fx.tracked.push(cliPid);
    let ready;
    while (!ready) {
      const message = await nextLine(fx.lines, READINESS_TIMEOUT_MS, "hooks");
      if (message.hookPid) fx.tracked.push(message.hookPid);
      else ready = message;
    }
    fx.wrapper.kill("SIGTERM");
    assert.deepEqual(await fx.closed, [143, null]);
    // SIGKILL still ended every process, but the wrapper could not verify it.
    for (const pid of ready.children) {
      await waitUntilDead(pid);
      assert.equal(isAlive(pid), false);
    }
    assert.equal(readdirSync(fx.staging).length, 1);
    assert.match(fx.stderr(), /Could not verify .* Kept the staging directory/);
    fx.complete();
  },
);

// The wrapper must finish a cancellation when the group stays unverified, also
// while the CLI is still open. Waiting for its "close" would keep the staging
// diagnostic and the signal status pending, and a referenced child handle would
// keep the wrapper process alive.
for (const [signal, status] of [
  ["SIGTERM", 143],
  ["SIGINT", 130],
]) {
  test(
    `finishes ${signal} cancellation with the staging directory kept when the CLI stays open`,
    { ...linuxOnly, timeout: 20000 },
    async (t) => {
      const { root, staging, start } = fixture(t, process.platform, {
        preloads: ["no-group-kill.cjs"],
      });
      writeNoGroupKillShim(root);
      writeFileSync(
        join(root, "cargo-tauri"),
        `#!/usr/bin/env node
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => {});
setInterval(() => {}, 1000);
console.log(JSON.stringify({ cliPid: process.pid }));
`,
      );
      const wrapper = start(
        debianArgs("bundle"),
        { DELIDEV_TEST_NO_GROUP_KILL: "1" },
        { stdio: ["ignore", "pipe", "pipe"] },
      );
      let stderr = "";
      wrapper.stderr.on("data", (chunk) => {
        stderr += chunk;
      });
      const exited = once(wrapper, "exit");
      const lines = createInterface({ input: wrapper.stdout })[
        Symbol.asyncIterator
      ]();
      let cliPid;
      t.after(async () => {
        // The stubborn CLI outlives the wrapper by design.
        killFixtureGroups(cliPid, wrapper.pid);
        await exited;
      });
      ({ cliPid } = await nextLine(lines, READINESS_TIMEOUT_MS, "cliPid"));

      const canceledAt = Date.now();
      process.kill(signal === "SIGINT" ? -wrapper.pid : wrapper.pid, signal);
      // The wrapper process itself must end although the CLI is still open.
      assert.deepEqual(await exited, [status, null]);
      const elapsed = Date.now() - canceledAt;
      // One second of escalation plus five seconds of verification.
      assert.ok(
        elapsed >= 5900,
        `finished before the bounded phase: ${elapsed}`,
      );
      assert.ok(elapsed < 12000, `exceeded the bounded phase: ${elapsed}`);
      assert.equal(isAlive(cliPid), true);
      const kept = readdirSync(staging);
      assert.equal(kept.length, 1);
      assert.ok(
        stderr.includes(
          `Could not verify that the Tauri CLI process group ended after SIGKILL. Kept the staging directory ${join(staging, kept[0])};`,
        ),
        stderr,
      );
    },
  );
}

const macosArgs = (command) => [
  command,
  "--config",
  embedCef,
  "--bundles",
  "app",
];

function stockCliPath(root) {
  return join(root, "node_modules", "@tauri-apps", "cli", "tauri.js");
}

test(
  "cleans macOS notice staging after the stock CLI exits or cannot start",
  unixOnly,
  (t) => {
    const { root, staging, invoke } = fixture(t, "darwin");
    writeFileSync(
      stockCliPath(root),
      `const { existsSync } = require("node:fs");
if (!existsSync(process.env.DELIDEV_CEF_NOTICE_DIR)) process.exit(99);
process.exitCode = Number(process.env.FIXTURE_STATUS);
`,
    );
    for (const code of [0, 2]) {
      const result = invoke(macosArgs("build"), {
        FIXTURE_STATUS: String(code),
      });
      assert.equal(result.status, code, result.stderr);
      assert.deepEqual(readdirSync(staging), []);
    }

    // A CLI that cannot be started still leaves no staging behind.
    rmSync(stockCliPath(root));
    const result = invoke(macosArgs("bundle"), { FIXTURE_STATUS: "0" });
    assert.equal(result.status, 1);
    assert.deepEqual(readdirSync(staging), []);
  },
);

for (const [command, signal, status] of [
  ["build", "SIGTERM", 143],
  ["bundle", "SIGTERM", 143],
  ["bundle", "SIGINT", 130],
]) {
  test(
    `waits for the macOS stock CLI ${command} to handle ${signal} before removing notices`,
    { ...unixOnly, timeout: 5000 },
    async (t) => {
      const { root, staging, start } = fixture(t, "darwin");
      writeFileSync(
        stockCliPath(root),
        `const { existsSync } = require("node:fs");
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
      const wrapper = start(macosArgs(command));
      const exited = once(wrapper, "exit");
      const closed = once(wrapper, "close");
      let completed = false;
      let cliPid;
      t.after(async () => {
        wrapper.stdin.destroy();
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
  "stops active macOS hook processes before removing notices on SIGTERM",
  { ...unixOnly, timeout: 10000 },
  async (t) => {
    const { root, staging, start } = fixture(t, "darwin");
    const hookExit = join(root, "hook-exit");
    // The hook ignores SIGTERM until the staging directory check is recorded,
    // then ends. It reads the staging directory after the CLI itself is gone.
    writeFileSync(
      join(root, "hook.mjs"),
      `import { existsSync, writeFileSync } from "node:fs";
const hold = setInterval(() => {}, 1000);
process.on("SIGTERM", () => {
  setTimeout(() => {
    writeFileSync(${JSON.stringify(hookExit)}, String(existsSync(process.env.DELIDEV_CEF_NOTICE_DIR)));
    clearInterval(hold);
  }, 200);
});
console.log(process.pid);`,
    );
    writeFileSync(
      stockCliPath(root),
      `const { spawn } = require("node:child_process");
console.log(JSON.stringify({ cliPid: process.pid }));
const hook = spawn(process.execPath, [${JSON.stringify(join(root, "hook.mjs"))}], {
  stdio: ["ignore", "pipe", "inherit"],
});
hook.stdout.once("data", () => {
  console.log(JSON.stringify({ hookPid: hook.pid }));
});
// Exit on SIGTERM at once, leaving the hook behind in the group.
process.on("SIGTERM", () => process.exit(0));
setInterval(() => {}, 1000);
`,
    );
    const wrapper = start(macosArgs("bundle"));
    const closed = once(wrapper, "close");
    const tracked = [];
    let completed = false;
    t.after(async () => {
      if (!completed) await reapFixture(wrapper, closed, tracked);
    });
    const lines = createInterface({ input: wrapper.stdout })[
      Symbol.asyncIterator
    ]();
    const { cliPid } = await nextLine(lines, READINESS_TIMEOUT_MS, "cliPid");
    tracked.push(cliPid);
    const { hookPid } = await nextLine(lines, READINESS_TIMEOUT_MS, "hookPid");
    tracked.push(hookPid);
    // Prove the probe sees the hook before the signal, so a probe that always
    // answers "gone" cannot pass the exit assertion below.
    assert.equal(isAlive(hookPid), true);
    wrapper.kill("SIGTERM");
    assert.deepEqual(await closed, [143, null]);
    assert.equal(readFileSync(hookExit, "utf8"), "true");
    assert.equal(isAlive(hookPid), false);
    assert.deepEqual(readdirSync(staging), []);
    completed = true;
  },
);

// Simulate a process group for stopProcessGroup. The clock only advances
// through delay() and through a ps probe that times out, so the one-second
// escalation and the bounded verification phase run instantly. `diesOn` lists
// the signals that end the group.
function groupDoubles({
  diesOn = ["SIGKILL"],
  diesAfterMs,
  platform = "linux",
  procfs = "readable",
  mounts = "plain",
  ps = "readable",
  presence = "readable",
} = {}) {
  const group = 4242;
  const state = {
    time: 0,
    alive: true,
    signals: [],
    killedAt: undefined,
    psTimeouts: [],
  };
  const end = () => {
    state.alive = false;
  };
  const live = () =>
    state.alive &&
    (diesAfterMs === undefined || state.time < diesAfterMs || !diesOn.length);
  const operations = {
    platform: () => platform,
    listProcesses: () => {
      if (procfs === "unreadable") throw new Error("EACCES: /proc");
      // hidepid=2 omits the live member from the listing.
      if (procfs === "omitted") return ["1"];
      return ["1", String(group + 1)];
    },
    readMountInfo: () => {
      if (mounts === "unreadable") throw new Error("ENOENT: mountinfo");
      const options = {
        plain: "rw",
        "hidepid-number": "rw,hidepid=2",
        "hidepid-name": "rw,gid=100,hidepid=invisible",
        "hidepid-off": "rw,hidepid=off",
      }[mounts];
      return [
        "26 1 0:23 / / rw,relatime shared:1 - ext4 /dev/sda1 rw,hidepid=2",
        // A hidepid option on another mount must not count.
        `31 26 0:28 / /proc rw,nosuid,nodev,noexec,relatime shared:12 - proc proc ${options}`,
      ].join("\n");
    },
    readStat: (pid) => {
      if (procfs === "entry-error") {
        throw Object.assign(new Error("EIO"), { code: "EIO" });
      }
      if (pid === "1") return "1 (init) S 0 1 1 0";
      // hidepid=1 lists the entry but denies reading it.
      if (procfs === "denied" && live()) {
        throw Object.assign(new Error("EACCES"), { code: "EACCES" });
      }
      // The visible record of a group that only has an unreaped zombie
      // while another member stays hidden.
      if (procfs === "zombie-only") {
        return `${pid} (node) Z 1 ${group} ${group} 0`;
      }
      return `${pid} (node) ${live() ? "S" : "Z"} 1 ${group} ${group} 0`;
    },
    psTable: (timeout) => {
      state.psTimeouts.push(timeout);
      if (ps === "unavailable") throw new Error("ENOENT: ps");
      if (ps === "timeout") {
        // Like execFileSync, block for the whole timeout. A caller that gives
        // none gets the two-second maximum, so the clock stays a number.
        state.time += timeout ?? 2000;
        throw Object.assign(new Error("spawnSync ps ETIMEDOUT"), {
          code: "ETIMEDOUT",
        });
      }
      return `1 Ss\n${live() ? group : 7} S\n`;
    },
    kill: (pid, signal) => {
      assert.equal(pid, -group);
      if (signal === 0) {
        if (presence === "forbidden") {
          throw Object.assign(new Error("EPERM"), { code: "EPERM" });
        }
      } else {
        state.signals.push(signal);
        if (signal === "SIGKILL") state.killedAt ??= state.time;
      }
      if (!state.alive || (signal === 0 && !live())) {
        throw Object.assign(new Error("ESRCH"), { code: "ESRCH" });
      }
      if (diesOn.includes(signal)) {
        if (diesAfterMs === undefined) end();
        else state.alive = state.time < diesAfterMs;
      }
    },
    now: () => state.time,
    delay: async (milliseconds) => {
      state.time += milliseconds;
      if (diesAfterMs !== undefined && state.time >= diesAfterMs) {
        if (state.signals.some((signal) => diesOn.includes(signal))) end();
      }
    },
  };
  return { group, state, operations };
}

test("process group stop skips escalation when the group exits promptly", async () => {
  const { group, state, operations } = groupDoubles({
    diesOn: ["SIGTERM"],
    diesAfterMs: 100,
  });
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), true);
  assert.deepEqual(state.signals, ["SIGTERM"]);
  assert.ok(state.time < 1000);
});

for (const [name, doubles] of [
  [
    "procfs enumeration fails and ps reports the group",
    { procfs: "unreadable" },
  ],
  [
    "a procfs entry cannot be read and ps reports the group",
    { procfs: "entry-error" },
  ],
  [
    "procfs fails and ps times out, so only the presence probe answers",
    { procfs: "unreadable", ps: "timeout" },
  ],
  [
    "procfs and ps are unavailable, so only the presence probe answers",
    { procfs: "unreadable", ps: "unavailable" },
  ],
  ["macOS has no procfs", { platform: "darwin", ps: "unavailable" }],
]) {
  test(`process group stop escalates to SIGKILL when ${name}`, async () => {
    const { group, state, operations } = groupDoubles(doubles);
    assert.equal(await stopProcessGroup(group, "SIGTERM", operations), true);
    assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
    assert.ok(state.killedAt >= 1000, `escalated after ${state.killedAt} ms`);
    assert.ok(state.killedAt < 1100, `escalated after ${state.killedAt} ms`);
  });
}

// Linux procfs can be incomplete: hidepid=2 omits entries of other users and
// hidepid=1 denies reading them. A live member that the listing hides must not
// verify the shutdown, and the escalation must still run on schedule.
for (const [name, doubles] of [
  ["procfs omits a live member", { procfs: "omitted" }],
  ["a procfs entry of a live member is denied", { procfs: "denied" }],
  [
    "procfs shows only a zombie while /proc is mounted with hidepid=2",
    { procfs: "zombie-only", mounts: "hidepid-number" },
  ],
  [
    "procfs shows only a zombie while /proc is mounted with hidepid=invisible",
    { procfs: "zombie-only", mounts: "hidepid-name" },
  ],
]) {
  test(`process group stop does not verify the group when ${name}`, async () => {
    const { group, state, operations } = groupDoubles({
      ...doubles,
      diesOn: ["SIGKILL"],
    });
    // The hidden member is still alive at one second, and only SIGKILL ends it.
    assert.equal(await stopProcessGroup(group, "SIGTERM", operations), true);
    assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
    assert.ok(state.killedAt >= 1000, `escalated after ${state.killedAt} ms`);
    assert.ok(state.killedAt < 1100, `escalated after ${state.killedAt} ms`);
  });

  test(`process group stop reports an unverified group when ${name} and the member survives`, async () => {
    const { group, state, operations } = groupDoubles({
      ...doubles,
      diesOn: [],
    });
    assert.equal(await stopProcessGroup(group, "SIGTERM", operations), false);
    assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
    assert.equal(state.killedAt, 1000);
    assert.ok(state.time >= 6000 && state.time < 6100, `${state.time} ms`);
  });
}

test("process group stop trusts procfs when only an unreaped zombie remains", async () => {
  // PID 1 of a container may never reap orphans, so kill(-group, 0) keeps
  // succeeding. Without an incompleteness signal, procfs answers.
  for (const mounts of ["plain", "hidepid-off", "unreadable"]) {
    const { group, state, operations } = groupDoubles({
      procfs: "zombie-only",
      mounts,
      diesOn: [],
    });
    assert.equal(await stopProcessGroup(group, "SIGTERM", operations), true);
    assert.deepEqual(state.signals, ["SIGTERM"]);
    assert.ok(state.time < 1000);
  }
});

test("process group stop verifies a group that procfs hides once it is gone", async () => {
  // The presence probe proves absence, so an incomplete listing does not
  // delay a group that ended.
  const { group, state, operations } = groupDoubles({
    procfs: "denied",
    mounts: "hidepid-number",
    diesOn: ["SIGTERM"],
    diesAfterMs: 100,
  });
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), true);
  assert.deepEqual(state.signals, ["SIGTERM"]);
  assert.ok(state.time < 1000);
});

test("process group stop does not fall back to ps for an incomplete procfs", async () => {
  // ps reads the same hidden entries, so it must not decide here.
  const { group, state, operations } = groupDoubles({
    procfs: "omitted",
    diesOn: [],
  });
  operations.psTable = () => {
    throw new Error("ps must not be consulted");
  };
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), false);
  assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
});

test("process group stop stays unverified when procfs is incomplete and the presence probe is forbidden", async () => {
  const { group, state, operations } = groupDoubles({
    procfs: "omitted",
    presence: "forbidden",
    diesOn: ["SIGKILL"],
  });
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), false);
  assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
});

test("process group stop reports an unverified group after the bounded phase", async () => {
  // Every probe fails: ps is missing, procfs is unreadable and the presence
  // probe is forbidden. SIGKILL still goes out at one second.
  const { group, state, operations } = groupDoubles({
    procfs: "unreadable",
    ps: "unavailable",
    presence: "forbidden",
  });
  assert.equal(await stopProcessGroup(group, "SIGINT", operations), false);
  assert.deepEqual(state.signals, ["SIGINT", "SIGKILL"]);
  assert.ok(state.time >= 6000 && state.time < 6100, `${state.time} ms`);
});

test("process group stop stays bounded when every ps probe stalls", async () => {
  const { group, state, operations } = groupDoubles({
    platform: "darwin",
    ps: "timeout",
    presence: "forbidden",
  });
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), false);
  assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
  assert.equal(state.killedAt, 1000);
  assert.ok(state.time >= 6000 && state.time < 6100, `${state.time} ms`);
});

test("process group stop gives ps only timeouts that Node accepts", async () => {
  const { group, state, operations } = groupDoubles({
    platform: "darwin",
    diesOn: [],
  });
  // A real clock is fractional. execFileSync rejects a fractional timeout and
  // treats 0 as no timeout.
  operations.delay = async (milliseconds) => {
    state.time += milliseconds + 0.3;
  };
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), false);
  assert.ok(state.psTimeouts.length > 0);
  for (const timeout of state.psTimeouts) {
    assert.ok(Number.isInteger(timeout), `timeout ${timeout}`);
    assert.ok(timeout >= 1 && timeout <= 2000, `timeout ${timeout}`);
  }
});

test("process group stop reports a group that survives SIGKILL", async () => {
  const { group, state, operations } = groupDoubles({ diesOn: [] });
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), false);
  assert.deepEqual(state.signals, ["SIGTERM", "SIGKILL"]);
});

test("process group stop does not escalate for a group that is already gone", async () => {
  const { group, state, operations } = groupDoubles();
  state.alive = false;
  assert.equal(await stopProcessGroup(group, "SIGTERM", operations), true);
  assert.deepEqual(state.signals, ["SIGTERM"]);
});

test("Windows tree stop is verified only when taskkill succeeds", async () => {
  for (const [error, verified] of [
    [null, true],
    [Object.assign(new Error("not found"), { code: 128 }), false],
    [Object.assign(new Error("access denied"), { code: 255 }), false],
    [
      Object.assign(new Error("spawn taskkill ENOENT"), { code: "ENOENT" }),
      false,
    ],
  ]) {
    const calls = [];
    const operations = {
      platform: () => "win32",
      execFile: (file, args, options, callback) => {
        calls.push([file, ...args]);
        callback(error);
      },
    };
    assert.equal(await stopProcessGroup(4242, "SIGINT", operations), verified);
    assert.deepEqual(calls, [["taskkill", "/PID", "4242", "/T", "/F"]]);
  }
});

// Run the wrapper as win32 on every host. The CLI starts a hook that stays
// active. The preload interrupts the wrapper once the hook runs, and replaces
// taskkill with a stand-in that ends only the direct CLI child.
function cancelWindowsBuild(t, env) {
  const { root, invoke } = fixture(t, "win32", {
    preloads: ["windows-cancel.cjs"],
  });
  const hookPid = join(root, "hook.pid");
  t.after(() => {
    if (!existsSync(hookPid)) return;
    try {
      process.kill(Number(readFileSync(hookPid, "utf8")), "SIGKILL");
    } catch (error) {
      if (error.code !== "ESRCH") throw error;
    }
  });
  writeFileSync(
    stockCliPath(root),
    `const { spawn } = require("node:child_process");
const { writeFileSync } = require("node:fs");
const hook = spawn(process.execPath, ["-e", "setTimeout(() => {}, 30000)"], {
  // Windows cannot remove a directory that is the cwd of a live process.
  cwd: require("node:path").dirname(process.execPath),
  detached: true,
  stdio: "ignore",
});
hook.unref();
writeFileSync(${JSON.stringify(hookPid)}, String(hook.pid));
setInterval(() => {}, 1000);
`,
  );
  writeFileSync(
    join(root, "windows-cancel.cjs"),
    `const childProcess = require("node:child_process");
const { existsSync } = require("node:fs");
const { syncBuiltinESMExports } = require("node:module");
const execFile = childProcess.execFile;
childProcess.execFile = (file, args, options, callback) => {
  if (file !== "taskkill") return execFile(file, args, options, callback);
  process.kill(Number(args[1]));
  const error = process.env.DELIDEV_TEST_TASKKILL_FAILS
    ? Object.assign(new Error("taskkill failed"), { code: 128 })
    : null;
  setImmediate(callback, error);
};
syncBuiltinESMExports();
const timer = setInterval(() => {
  if (!existsSync(${JSON.stringify(hookPid)})) return;
  clearInterval(timer);
  process.emit("SIGINT", "SIGINT");
}, 20);
`,
  );
  const result = invoke(
    ["build", "--config", embedCef, "--bundles", "msi"],
    env,
  );
  const targetDir = join(root, "src-tauri", "target");
  const retained = readdirSync(targetDir).map((name) => join(targetDir, name));
  // Signal 0 throws when the hook no longer runs.
  process.kill(Number(readFileSync(hookPid, "utf8")), 0);
  return { result, retained };
}

test("keeps Windows notice staging when taskkill fails", (t) => {
  const { result, retained } = cancelWindowsBuild(t, {
    DELIDEV_TEST_TASKKILL_FAILS: "1",
  });
  assert.equal(result.status, 130, result.stderr);
  assert.equal(retained.length, 1);
  assert.ok(existsSync(join(retained[0], "delidev-cef-notices.cmd")));
  assert.match(
    result.stderr,
    /Could not verify that the Tauri CLI process tree ended.*Kept the staging directory/,
  );
});

test("removes Windows notice staging after taskkill succeeds", (t) => {
  const { result, retained } = cancelWindowsBuild(t, {});
  assert.equal(result.status, 130, result.stderr);
  assert.deepEqual(retained, []);
  assert.doesNotMatch(result.stderr, /Could not verify/);
});

// Install the real Linux CLI builder with offline crates and stub Rust tools.
// The fixture crates carry the pinned patch targets. Their checksums replace
// the published ones, so the builder runs unchanged without the network.
function coldCacheFixture(t, platform = "linux") {
  // The space in the workspace path keeps the fixture honest: every path the
  // builder and the stubs receive must survive whitespace.
  const windows = platform === "win32";
  const base = fixture(t, windows ? platform : process.platform, {
    workspacePrefix: "delidev tauri test-",
    preloads: ["fetch-stub.cjs", "no-group-kill.cjs", "hidden-procfs.cjs"],
  });
  const { root, workspace } = base;
  writeNoGroupKillShim(root);
  writeHiddenProcfsShim(root);
  const source = readFileSync(
    new URL("./tauri-debian-cli.mjs", import.meta.url),
    "utf8",
  );
  const crates = [
    ...source.matchAll(/name: "([\w-]+)",\s+version: "([^"]+)",/g),
  ].map(([, name, version]) => ({ name, version }));
  assert.equal(crates.length, 2);
  const crateDir = join(workspace, "crates");
  const cratePaths = {
    "tauri-cli": {
      "Cargo.toml": '[package]\nname = "tauri-cli"\n',
      "src/runtime/mod.rs": `      // CEF is shipped with the app
      Self::Cef | Self::Other => &[GTK],`,
    },
    "tauri-bundler": Object.fromEntries([
      ["src/utils/http_utils.rs", bundlerDownload],
      ...["debian.rs", "rpm.rs", "appimage/sharun_cef.rs"].map((file) => [
        `src/bundle/linux/${file}`,
        '      // ANGLE support\n      "libEGL.so",\n      "libGLESv2.so",\n' +
          (file.startsWith("appimage/") ? appImageBundler : ""),
      ]),
      ...["msi", "nsis"].map((format) => [
        `src/bundle/windows/${format}/mod.rs`,
        '      "dxil.dll",\n      // ANGLE support\n      "libEGL.dll",\n      "libGLESv2.dll",\n      "vulkan-1.dll",\n',
      ]),
    ]),
  };
  mkdirSync(crateDir);
  const hashes = [];
  for (const { name, version } of crates) {
    const packageName = `${name}-${version}`;
    for (const [path, content] of Object.entries(cratePaths[name])) {
      const file = join(workspace, "crate-src", packageName, path);
      mkdirSync(join(file, ".."), { recursive: true });
      writeFileSync(file, content);
    }
    const archive = join(crateDir, `${packageName}.crate`);
    execFileSync("tar", [
      "-czf",
      archive,
      "-C",
      join(workspace, "crate-src"),
      packageName,
    ]);
    hashes.push(
      createHash("sha256").update(readFileSync(archive)).digest("hex"),
    );
  }
  let index = 0;
  writeFileSync(
    join(root, "tauri-debian-cli.mjs"),
    source.replace(
      /sha256: "[0-9a-f]{64}"/g,
      () => `sha256: "${hashes[index++]}"`,
    ),
  );
  copyFileSync(
    new URL("./package.json", import.meta.url),
    join(root, "package.json"),
  );
  writeFileSync(
    join(root, "fetch-stub.cjs"),
    `const { readFileSync } = require("node:fs");
const { join } = require("node:path");
globalThis.fetch = async (url) => {
  // Record each download, so a test can prove that none started.
  if (process.env.FIXTURE_FETCH_LOG) require("node:fs").appendFileSync(process.env.FIXTURE_FETCH_LOG, url + "\\n");
  return new Response(readFileSync(join(process.env.DELIDEV_TEST_CRATES, String(url).split("/").pop())));
};
`,
  );

  const bin = join(workspace, "bin");
  mkdirSync(bin);
  // The probe modes hold "rustc -vV" like a slow toolchain, with a child in the
  // probe's process group. "term" exits when it receives the forwarded signal.
  // "stubborn" and its child ignore SIGTERM and SIGINT, so only the SIGKILL
  // escalation ends them. "no-host" succeeds without a "host:" line.
  writeFileSync(
    join(bin, "rustc"),
    `#!/usr/bin/env node
import { spawn } from "node:child_process";
import { renameSync, writeFileSync } from "node:fs";
const { FIXTURE_RUSTC_MODE: mode, FIXTURE_RUSTC_PIDS: pids } = process.env;
if (mode === "no-host") {
  console.log("release: 1.0.0");
} else if (mode === "term" || mode === "stubborn") {
  const ignore = mode === "stubborn" ? "process.on('SIGTERM', () => {}); process.on('SIGINT', () => {});" : "";
  const child = spawn(process.execPath, ["-e", ignore + "setTimeout(() => {}, 60000)"], {
    stdio: "ignore",
  });
  for (const signal of ["SIGINT", "SIGTERM"]) {
    process.on(signal, () => {
      // A probe that handles the signal and exits with status zero.
      if (mode === "term") process.exit(0);
    });
  }
  // The pids file is the readiness signal. The wrapper captures the standard output.
  writeFileSync(pids + ".tmp", JSON.stringify({ probePid: process.pid, probeChildPid: child.pid }));
  renameSync(pids + ".tmp", pids);
  // Bound the fixture lifetime so a process that escapes teardown still exits.
  setTimeout(() => process.exit(1), 60000);
} else {
  console.log('host: x86_64-${windows ? "pc-windows-msvc" : "unknown-linux-gnu"}');
}
`,
    { mode: 0o755 },
  );
  writeFileSync(
    join(bin, "cargo"),
    `#!/usr/bin/env node
import { appendFileSync, chmodSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { spawn } from "node:child_process";
import { join } from "node:path";
const { FIXTURE_CARGO_MODE, FIXTURE_CARGO_RUNS, FIXTURE_CARGO_PIDS } = process.env;
// Publish the fixture pids to a file before any readiness line, so a test
// that never sees the line can still stop every fixture process.
const record = (pids) => {
  writeFileSync(FIXTURE_CARGO_PIDS + ".tmp", JSON.stringify(pids));
  renameSync(FIXTURE_CARGO_PIDS + ".tmp", FIXTURE_CARGO_PIDS);
};
// Bound the fixture lifetime so a process that escapes teardown still exits.
const hold = () => setTimeout(() => process.exit(1), 60000);
const build = () => {
  const args = process.argv.slice(2);
  const target = args[args.indexOf("--target") + 1];
  const output = join(args[args.indexOf("--target-dir") + 1], target, "release");
  mkdirSync(output, { recursive: true });
  const suffix = target.includes("-windows-") ? ".exe" : "";
  const executable = join(output, "cargo-tauri" + suffix);
  // Keep the Windows copy lists of the override bundler for the test.
  const paths = args[args.indexOf("--config") + 1];
  const bundlerDir = JSON.parse(paths.slice(paths.indexOf("[")))[0];
  for (const format of ["msi", "nsis"]) {
    const list = join(bundlerDir, "src", "bundle", "windows", format, "mod.rs");
    appendFileSync(FIXTURE_CARGO_RUNS + "-" + format, readFileSync(list));
  }
  writeFileSync(executable, '#!/usr/bin/env node\\nconsole.log(JSON.stringify({ cli: "built", args: process.argv.slice(2) }));\\n');
  chmodSync(executable, 0o755);
  appendFileSync(FIXTURE_CARGO_RUNS, "run\\n");
};
if (FIXTURE_CARGO_MODE === "unkillable") {
  // A Cargo that ignores the forwarded signals. With the group SIGKILL
  // blocked, it stays open after the bounded shutdown phase.
  for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => {});
  record({ cargoPid: process.pid });
  console.log(JSON.stringify({ cargoPid: process.pid }));
  hold();
} else if (FIXTURE_CARGO_MODE === "block" || FIXTURE_CARGO_MODE === "stall") {
  const child = spawn(process.execPath, ["-e", "setTimeout(() => {}, 60000)"], {
    stdio: "ignore",
  });
  record({ cargoPid: process.pid, childPid: child.pid });
  console.log(JSON.stringify({ cargoPid: process.pid, childPid: child.pid }));
  hold();
} else if (FIXTURE_CARGO_MODE === "finish-on-signal") {
  // A Cargo that handles the forwarded signal by finishing its output and
  // exiting with status zero.
  for (const signal of ["SIGINT", "SIGTERM"]) {
    process.on(signal, () => {
      build();
      process.exit(0);
    });
  }
  record({ cargoPid: process.pid });
  console.log(JSON.stringify({ cargoPid: process.pid }));
  hold();
} else {
  build();
}
`,
    { mode: 0o755 },
  );

  const cache = join(workspace, "cache");
  const pidFile = join(workspace, "cargo-pids.json");
  const rustcPidFile = join(workspace, "rustc-pids.json");
  const fetchLog = join(workspace, "fetches");
  const env = (mode, rustcMode = "host") => ({
    PATH: `${bin}:${process.env.PATH}`,
    XDG_CACHE_HOME: cache,
    LOCALAPPDATA: cache,
    DELIDEV_TEST_CRATES: crateDir,
    FIXTURE_CARGO_MODE: mode,
    FIXTURE_CARGO_RUNS: join(workspace, "cargo-runs"),
    FIXTURE_CARGO_PIDS: pidFile,
    FIXTURE_RUSTC_MODE: rustcMode,
    FIXTURE_RUSTC_PIDS: rustcPidFile,
    FIXTURE_FETCH_LOG: fetchLog,
  });
  const cacheEntries = () =>
    existsSync(cache) ? readdirSync(cache, { recursive: true }) : [];
  return { ...base, env, cacheEntries, pidFile, rustcPidFile, fetchLog };
}

// Read the pids that the Cargo stub recorded. A missing or half-written file
// means the stub has not published its pids yet.
function recordedPids(pidFile) {
  try {
    return Object.values(JSON.parse(readFileSync(pidFile, "utf8")));
  } catch (error) {
    if (error.code === "ENOENT" || error instanceof SyntaxError) return [];
    throw error;
  }
}

// Stop the wrapper and every fixture process even when the readiness line
// never arrived. The Cargo group is detached from the wrapper and keeps the
// wrapper's stdout pipe open, so killing only the wrapper group leaves
// "close" pending. The recorded pids cover the Cargo group, and destroying
// the pipe and bounding the wait keep a held pipe from hanging the test.
async function reapColdCacheFixture(wrapper, closed, ...pidFiles) {
  const recorded = () => pidFiles.flatMap(recordedPids);
  wrapper.stdout.destroy();
  try {
    await reapFixture(wrapper, closed, recorded());
  } finally {
    // A Cargo that started while the wrapper was dying records its pids late.
    for (const pid of recorded()) {
      killFixtureGroups(pid);
      try {
        process.kill(pid, "SIGKILL");
      } catch (error) {
        if (error.code !== "ESRCH") throw error;
      }
    }
  }
}

const isRunning = (pid) => isAliveProcfs(pid);

for (const [signal, status] of [
  ["SIGTERM", 143],
  ["SIGINT", 130],
]) {
  test(
    `cancels a cold-cache Linux CLI build on ${signal} and allows a retry`,
    { ...linuxOnly, timeout: 15000 },
    async (t) => {
      const { staging, start, invoke, env, cacheEntries, workspace, pidFile } =
        coldCacheFixture(t);
      const wrapper = start(debianArgs("build"), env("block"));
      const closed = once(wrapper, "close");
      let completed = false;
      t.after(async () => {
        if (completed) await closed;
        else await reapColdCacheFixture(wrapper, closed, pidFile);
      });

      const lines = createInterface({ input: wrapper.stdout })[
        Symbol.asyncIterator
      ]();
      const pids = await nextLine(
        lines,
        READINESS_TIMEOUT_MS,
        "cargoPid and childPid",
      );
      assert.ok(isRunning(pids.cargoPid) && isRunning(pids.childPid));
      assert.ok(cacheEntries().some((entry) => /build-/.test(entry)));
      // A terminal Ctrl-C goes only to the foreground process group.
      process.kill(signal === "SIGINT" ? -wrapper.pid : wrapper.pid, signal);
      assert.deepEqual(await closed, [status, null]);
      assert.equal(isRunning(pids.cargoPid), false);
      assert.equal(isRunning(pids.childPid), false);
      assert.deepEqual(
        cacheEntries().filter((entry) => /build-|cargo-tauri/.test(entry)),
        [],
      );
      assert.deepEqual(readdirSync(staging), []);
      completed = true;

      // The canceled build left the cache ready: a retry builds and
      // publishes the executable once, and later runs reuse it.
      for (let attempt = 0; attempt < 2; attempt++) {
        const result = invoke(debianArgs("build"), env("build"));
        assert.equal(result.status, 0, result.stderr);
        assert.equal(JSON.parse(result.stdout).cli, "built");
        assert.equal(
          readFileSync(join(workspace, "cargo-runs"), "utf8"),
          "run\n",
        );
        assert.deepEqual(
          cacheEntries().filter((entry) => /build-/.test(entry)),
          [],
        );
        assert.equal(
          cacheEntries().filter((entry) => /cargo-tauri$/.test(entry)).length,
          1,
        );
      }
    },
  );
}

// Cancel while "rustc -vV" runs, before the wrapper picks a cache entry. The
// wrapper must stop the probe group before it exits, whether the probe handles
// the signal or ignores it until the SIGKILL escalation.
for (const [signal, status] of [
  ["SIGTERM", 143],
  ["SIGINT", 130],
]) {
  for (const [rustcMode, escalates] of [
    ["term", false],
    ["stubborn", true],
  ]) {
    test(
      `stops the ${rustcMode} Rust host probe on ${signal} before the wrapper exits`,
      { ...linuxOnly, timeout: 15000 },
      async (t) => {
        const {
          staging,
          start,
          invoke,
          env,
          cacheEntries,
          workspace,
          pidFile,
          rustcPidFile,
          fetchLog,
        } = coldCacheFixture(t);
        const wrapper = start(debianArgs("build"), env("build", rustcMode));
        const closed = once(wrapper, "close");
        let stdout = "";
        wrapper.stdout.setEncoding("utf8");
        wrapper.stdout.on("data", (chunk) => {
          stdout += chunk;
        });
        let completed = false;
        t.after(async () => {
          if (completed) await closed;
          else
            await reapColdCacheFixture(wrapper, closed, rustcPidFile, pidFile);
        });

        // The probe records its pids once it runs and holds its child.
        const deadline = Date.now() + READINESS_TIMEOUT_MS;
        while (recordedPids(rustcPidFile).length < 2 && Date.now() < deadline) {
          await new Promise((resolve) => setTimeout(resolve, 10));
        }
        const pids = recordedPids(rustcPidFile);
        assert.equal(pids.length, 2, "the rustc stub never recorded its pids");
        assert.ok(pids.every(isRunning));
        // No cache entry exists before the host is known.
        assert.deepEqual(cacheEntries(), []);

        const canceledAt = Date.now();
        // A terminal Ctrl-C goes only to the foreground process group.
        process.kill(signal === "SIGINT" ? -wrapper.pid : wrapper.pid, signal);
        assert.deepEqual(await closed, [status, null]);
        for (const pid of pids) {
          assert.equal(isRunning(pid), false, `${pid} survived the wrapper`);
        }
        if (escalates) {
          // Only the SIGKILL escalation after one second ends this probe.
          assert.ok(Date.now() - canceledAt >= 900);
        }
        assert.deepEqual(cacheEntries(), []);
        assert.deepEqual(readdirSync(staging), []);
        assert.equal(existsSync(fetchLog), false, "a download started");
        assert.equal(
          existsSync(join(workspace, "cargo-runs")),
          false,
          "Cargo started",
        );
        assert.equal(stdout, "", "the packaging CLI started");
        completed = true;

        // The canceled probe left the cache ready: a retry builds and
        // publishes the executable once, and later runs reuse it.
        for (let attempt = 0; attempt < 2; attempt++) {
          const result = invoke(debianArgs("build"), env("build"));
          assert.equal(result.status, 0, result.stderr);
          assert.equal(JSON.parse(result.stdout).cli, "built");
          assert.equal(
            readFileSync(join(workspace, "cargo-runs"), "utf8"),
            "run\n",
          );
          assert.deepEqual(
            cacheEntries().filter((entry) => /build-/.test(entry)),
            [],
          );
          assert.equal(
            cacheEntries().filter((entry) => /cargo-tauri$/.test(entry)).length,
            1,
          );
        }
      },
    );
  }
}

// The preparation must finish a cancellation when a subprocess group stays
// unverified, also while Cargo is still open: it keeps the build directory,
// publishes no executable and lets the wrapper process end.
for (const [signal, status] of [
  ["SIGTERM", 143],
  ["SIGINT", 130],
]) {
  test(
    `finishes ${signal} cold-cache cancellation with the build directory kept when Cargo stays open`,
    { ...linuxOnly, timeout: 20000 },
    async (t) => {
      const { start, env, cacheEntries } = coldCacheFixture(t);
      const wrapper = start(
        debianArgs("build"),
        { ...env("unkillable"), DELIDEV_TEST_NO_GROUP_KILL: "1" },
        { stdio: ["ignore", "pipe", "pipe"] },
      );
      let stderr = "";
      wrapper.stderr.on("data", (chunk) => {
        stderr += chunk;
      });
      const exited = once(wrapper, "exit");
      const lines = createInterface({ input: wrapper.stdout })[
        Symbol.asyncIterator
      ]();
      let cargoPid;
      t.after(async () => {
        // The stubborn Cargo outlives the wrapper by design.
        killFixtureGroups(cargoPid, wrapper.pid);
        await exited;
      });
      ({ cargoPid } = await nextLine(lines, READINESS_TIMEOUT_MS, "cargoPid"));

      const canceledAt = Date.now();
      process.kill(signal === "SIGINT" ? -wrapper.pid : wrapper.pid, signal);
      assert.deepEqual(await exited, [status, null]);
      const elapsed = Date.now() - canceledAt;
      assert.ok(
        elapsed >= 5900,
        `finished before the bounded phase: ${elapsed}`,
      );
      assert.ok(elapsed < 12000, `exceeded the bounded phase: ${elapsed}`);
      assert.equal(isRunning(cargoPid), true);
      const builds = cacheEntries().filter((entry) =>
        /(^|\/)build-[^/]+$/.test(entry),
      );
      assert.equal(builds.length, 1, cacheEntries().join("\n"));
      assert.match(
        stderr,
        /Could not verify that the Tauri CLI build processes ended after SIGKILL\. Kept the build directory .*build-/,
      );
      assert.deepEqual(
        cacheEntries().filter((entry) => /cargo-tauri$/.test(entry)),
        [],
      );
    },
  );
}

test(
  "keeps the build directory when procfs hides a live Cargo that SIGKILL cannot reach",
  { ...linuxOnly, timeout: 20000 },
  async (t) => {
    const { start, env, cacheEntries } = coldCacheFixture(t);
    const wrapper = start(
      debianArgs("build"),
      {
        ...env("unkillable"),
        DELIDEV_TEST_NO_GROUP_KILL: "1",
        DELIDEV_TEST_HIDE_PROC: "1",
      },
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stderr = "";
    wrapper.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    const exited = once(wrapper, "exit");
    const lines = createInterface({ input: wrapper.stdout })[
      Symbol.asyncIterator
    ]();
    let cargoPid;
    t.after(async () => {
      // The stubborn Cargo outlives the wrapper by design.
      killFixtureGroups(cargoPid, wrapper.pid);
      await exited;
    });
    ({ cargoPid } = await nextLine(lines, READINESS_TIMEOUT_MS, "cargoPid"));

    const canceledAt = Date.now();
    process.kill(wrapper.pid, "SIGTERM");
    assert.deepEqual(await exited, [143, null]);
    const elapsed = Date.now() - canceledAt;
    assert.ok(elapsed >= 5900, `finished before the bounded phase: ${elapsed}`);
    assert.ok(elapsed < 12000, `exceeded the bounded phase: ${elapsed}`);
    assert.equal(isRunning(cargoPid), true);
    const builds = cacheEntries().filter((entry) =>
      /(^|\/)build-[^/]+$/.test(entry),
    );
    assert.equal(builds.length, 1, cacheEntries().join("\n"));
    assert.match(
      stderr,
      /Could not verify that the Tauri CLI build processes ended after SIGKILL\. Kept the build directory .*build-/,
    );
  },
);

test("keeps the host diagnostic when the Rust probe prints no host", (t) => {
  const { invoke, env, cacheEntries, workspace } = coldCacheFixture(t);
  const result = invoke(debianArgs("build"), env("build", "no-host"));
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, /Could not determine the Rust host target/);
  assert.deepEqual(cacheEntries(), []);
  assert.equal(existsSync(join(workspace, "cargo-runs")), false);
});

for (const [signal, status] of [
  ["SIGTERM", 143],
  ["SIGINT", 130],
]) {
  test(
    `publishes no CLI when Cargo exits with status zero after ${signal}`,
    { ...linuxOnly, timeout: 15000 },
    async (t) => {
      const { staging, start, invoke, env, cacheEntries, workspace, pidFile } =
        coldCacheFixture(t);
      const wrapper = start(debianArgs("build"), env("finish-on-signal"));
      const closed = once(wrapper, "close");
      let completed = false;
      t.after(async () => {
        if (completed) await closed;
        else await reapColdCacheFixture(wrapper, closed, pidFile);
      });

      const lines = createInterface({ input: wrapper.stdout })[
        Symbol.asyncIterator
      ]();
      await nextLine(lines, READINESS_TIMEOUT_MS, "cargoPid");
      process.kill(signal === "SIGINT" ? -wrapper.pid : wrapper.pid, signal);
      assert.deepEqual(await closed, [status, null]);
      // The stub finished its output and exited with status zero, so only the
      // wrapper's cancellation check keeps the executable out of the cache.
      assert.equal(
        readFileSync(join(workspace, "cargo-runs"), "utf8"),
        "run\n",
      );
      assert.deepEqual(
        cacheEntries().filter((entry) => /build-|cargo-tauri/.test(entry)),
        [],
      );
      assert.deepEqual(readdirSync(staging), []);
      completed = true;

      // The retry builds again and later runs reuse that result.
      for (let attempt = 0; attempt < 2; attempt++) {
        const result = invoke(debianArgs("build"), env("build"));
        assert.equal(result.status, 0, result.stderr);
        assert.equal(JSON.parse(result.stdout).cli, "built");
        assert.equal(
          readFileSync(join(workspace, "cargo-runs"), "utf8"),
          "run\nrun\n",
        );
        assert.equal(
          cacheEntries().filter((entry) => /cargo-tauri$/.test(entry)).length,
          1,
        );
      }
    },
  );
}

// The fake Cargo and rustc are scripts, which a Windows host cannot start
// without a shell, so the Windows builder runs here with a simulated platform.
test(
  "builds the Windows CLI without the ANGLE files once and reuses it",
  { skip: process.platform === "win32" },
  (t) => {
    const { invoke, env, cacheEntries, workspace } = coldCacheFixture(
      t,
      "win32",
    );
    for (let attempt = 0; attempt < 2; attempt++) {
      const result = invoke(["build", "--bundles", "msi,nsis"], env("build"));
      assert.equal(result.status, 0, result.stderr);
      assert.equal(JSON.parse(result.stdout).cli, "built");
    }
    assert.equal(readFileSync(join(workspace, "cargo-runs"), "utf8"), "run\n");
    for (const format of ["msi", "nsis"]) {
      assert.equal(
        readFileSync(join(workspace, `cargo-runs-${format}`), "utf8"),
        '      "dxil.dll",\n      "vulkan-1.dll",\n',
      );
    }
    // The cache stays short for the MSVC path limit: no host directory and a
    // shortened hash.
    const entries = cacheEntries().map((entry) => entry.replaceAll("\\", "/"));
    assert.equal(
      entries.filter((entry) =>
        /^delidev\/tauri-cli\/[0-9a-f]{16}\/cargo-tauri\.exe$/.test(entry),
      ).length,
      1,
    );
    assert.deepEqual(
      entries.filter((entry) => /build-/.test(entry)),
      [],
    );
  },
);

// The preload interrupts the wrapper once Cargo runs, and replaces taskkill
// with a stand-in. A failing stand-in ends only Cargo and leaves its child.
for (const fails of [true, false]) {
  test(
    `${fails ? "keeps" : "removes"} the Windows CLI build directory when taskkill ${fails ? "fails" : "succeeds"}`,
    { skip: process.platform === "win32" },
    (t) => {
      const { root, invoke, env, cacheEntries, pidFile } = coldCacheFixture(
        t,
        "win32",
      );
      t.after(() => {
        for (const pid of recordedPids(pidFile)) {
          try {
            process.kill(pid, "SIGKILL");
          } catch (error) {
            if (error.code !== "ESRCH") throw error;
          }
        }
      });
      appendFileSync(
        join(root, "fetch-stub.cjs"),
        `
{
const childProcess = require("node:child_process");
const { existsSync, readFileSync } = require("node:fs");
const { syncBuiltinESMExports } = require("node:module");
const execFile = childProcess.execFile;
childProcess.execFile = (file, args, options, callback) => {
  if (file !== "taskkill") return execFile(file, args, options, callback);
  const pids = JSON.parse(readFileSync(${JSON.stringify(pidFile)}, "utf8"));
  process.kill(pids.cargoPid, "SIGKILL");
  if (!${fails}) process.kill(pids.childPid, "SIGKILL");
  const error = ${fails} ? new Error("taskkill failed") : null;
  setImmediate(callback, error);
};
syncBuiltinESMExports();
const timer = setInterval(() => {
  if (!existsSync(${JSON.stringify(pidFile)})) return;
  try {
    JSON.parse(readFileSync(${JSON.stringify(pidFile)}, "utf8"));
  } catch {
    return;
  }
  clearInterval(timer);
  process.emit("SIGINT", "SIGINT");
}, 20);
}
`,
      );
      const result = invoke(["build", "--bundles", "msi"], env("block"));
      assert.equal(result.status, 130, result.stderr);
      const entries = cacheEntries().map((entry) =>
        entry.replaceAll("\\", "/"),
      );
      assert.equal(
        entries.filter((entry) => /\/build-[^/]+$/.test(entry)).length,
        fails ? 1 : 0,
      );
      assert.equal(
        entries.some((entry) => /[0-9a-f]{16}\/cargo-tauri\.exe$/.test(entry)),
        false,
      );
      if (fails) {
        assert.match(
          result.stderr,
          /build processes ended, because taskkill did not succeed\. Kept the build directory/,
        );
      } else {
        assert.doesNotMatch(result.stderr, /Could not verify/);
      }
    },
  );
}

function mobileIconFixture(t) {
  const context = fixture(t);
  const icons = join(context.root, "src-tauri", "icons");
  const write = (path, content) => {
    mkdirSync(join(path, ".."), { recursive: true });
    writeFileSync(path, content);
  };
  // A marketing icon with a translucent pixel, as `tauri icon` writes it.
  const pixels = new Uint8Array(2 * 2 * 4).fill(255);
  pixels.set([0, 0, 0, 128], 4);
  const marketing = encodeRgbaPng(2, 2, pixels);
  write(join(icons, "ios", "AppIcon-512@2x.png"), marketing);
  write(join(icons, "ios", "AppIcon-60x60@3x.png"), "ios launcher");
  for (const density of ["hdpi", "xhdpi"]) {
    for (const file of [
      "ic_launcher.png",
      "ic_launcher_foreground.png",
      "ic_launcher_round.png",
    ]) {
      write(join(icons, "android", `mipmap-${density}`, file), "launcher");
    }
  }
  write(
    join(icons, "android", "mipmap-anydpi-v26", "ic_launcher.xml"),
    "<adaptive-icon/>",
  );
  write(
    join(icons, "android", "values", "ic_launcher_background.xml"),
    "<resources/>",
  );
  const generated = join(context.root, "src-tauri", "gen");
  return {
    ...context,
    icons,
    marketing,
    appiconset: join(
      generated,
      "apple",
      "Assets.xcassets",
      "AppIcon.appiconset",
    ),
    res: join(generated, "android", "app", "src", "main", "res"),
  };
}

test("applies the DeliDev icons after Android init", (t) => {
  const { invoke, res } = mobileIconFixture(t);
  const result = invoke(["android", "init", "--ci"]);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stdout), {
    cli: "stock",
    args: ["android", "init", "--ci"],
  });
  assert.equal(
    readFileSync(join(res, "mipmap-hdpi", "ic_launcher.png"), "utf8"),
    "launcher",
  );
  assert.equal(
    readFileSync(join(res, "mipmap-anydpi-v26", "ic_launcher.xml"), "utf8"),
    "<adaptive-icon/>",
  );
  assert.equal(
    readFileSync(join(res, "values", "ic_launcher_background.xml"), "utf8"),
    "<resources/>",
  );
});

test("applies the DeliDev icons and an opaque marketing icon after iOS init", (t) => {
  const { invoke, appiconset, icons } = mobileIconFixture(t);
  const result = invoke(["ios", "init"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    readFileSync(join(appiconset, "AppIcon-60x60@3x.png"), "utf8"),
    "ios launcher",
  );
  const marketing = readFileSync(join(appiconset, "AppIcon-512@2x.png"));
  assert.equal(hasAlphaChannel(marketing), false);
  // The tracked icon is not modified by init.
  assert.equal(
    hasAlphaChannel(readFileSync(join(icons, "ios", "AppIcon-512@2x.png"))),
    true,
  );
});

test("keeps the icons of an existing mobile host unless a refresh is requested", (t) => {
  const { invoke, root, res, appiconset } = mobileIconFixture(t);
  const customize = (directory, file) => {
    mkdirSync(directory, { recursive: true });
    writeFileSync(join(directory, file), "custom");
  };
  customize(join(res, "mipmap-hdpi"), "ic_launcher.png");
  customize(appiconset, "AppIcon-60x60@3x.png");

  for (const platform of ["android", "ios"]) {
    const result = invoke([platform, "init"]);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stderr, /Kept the icons of the existing/);
  }
  assert.equal(
    readFileSync(join(res, "mipmap-hdpi", "ic_launcher.png"), "utf8"),
    "custom",
  );
  assert.equal(
    readFileSync(join(appiconset, "AppIcon-60x60@3x.png"), "utf8"),
    "custom",
  );
  assert.equal(existsSync(join(res, "values")), false);

  const refreshed = invoke(["android", "init"], {
    DELIDEV_REFRESH_LAUNCHER_ICONS: "1",
  });
  assert.equal(refreshed.status, 0, refreshed.stderr);
  assert.equal(
    readFileSync(join(res, "mipmap-hdpi", "ic_launcher.png"), "utf8"),
    "launcher",
  );
  // The refresh covers only the platform that init ran for.
  assert.equal(
    readFileSync(join(appiconset, "AppIcon-60x60@3x.png"), "utf8"),
    "custom",
  );
  assert.equal(existsSync(join(root, "src-tauri", "gen", "android")), true);
});

for (const [platform, relative] of [
  ["android", join("android", "mipmap-xhdpi", "ic_launcher.png")],
  ["ios", join("ios", "AppIcon-60x60@3x.png")],
]) {
  test(`retries a failed ${platform} icon refresh on the next plain init`, (t) => {
    const { invoke, root, icons, res, appiconset } = mobileIconFixture(t);
    const marker = join(
      root,
      "src-tauri",
      "gen",
      `.delidev-pending-icons-${platform}`,
    );
    const installed =
      platform === "ios"
        ? join(appiconset, "AppIcon-60x60@3x.png")
        : join(res, "mipmap-xhdpi", "ic_launcher.png");
    const tracked = join(icons, relative);
    const original = readFileSync(tracked);
    assert.equal(invoke([platform, "init"]).status, 0);
    assert.equal(existsSync(marker), false);
    writeFileSync(installed, "custom");

    rmSync(tracked);
    const failed = invoke([platform, "init"], {
      DELIDEV_REFRESH_LAUNCHER_ICONS: "1",
    });
    assert.equal(failed.status, 1);
    assert.ok(failed.stderr.includes(tracked), failed.stderr);
    assert.equal(existsSync(marker), true);

    writeFileSync(tracked, original);
    const retried = invoke([platform, "init"]);
    assert.equal(retried.status, 0, retried.stderr);
    assert.match(retried.stderr, /Applied/);
    assert.equal(readFileSync(installed, "utf8"), original.toString("utf8"));
    assert.equal(existsSync(marker), false);
  });
}

test("initializes only the requested platform's host", (t) => {
  const { invoke, root, appiconset, res } = mobileIconFixture(t);
  const result = invoke(["android", "init"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(existsSync(res), true);
  assert.equal(existsSync(join(root, "src-tauri", "gen", "apple")), false);
  assert.equal(existsSync(appiconset), false);

  // A later iOS init on a fresh iOS host still installs its icons, while the
  // existing Android host keeps what it has.
  writeFileSync(join(res, "mipmap-hdpi", "ic_launcher.png"), "custom");
  const ios = invoke(["ios", "init"]);
  assert.equal(ios.status, 0, ios.stderr);
  assert.equal(
    readFileSync(join(appiconset, "AppIcon-60x60@3x.png"), "utf8"),
    "ios launcher",
  );
  assert.equal(
    readFileSync(join(res, "mipmap-hdpi", "ic_launcher.png"), "utf8"),
    "custom",
  );
});

test("fails iOS init when the generated catalog names an icon that is not tracked", (t) => {
  const { invoke } = mobileIconFixture(t);
  const result = invoke(["ios", "init"], {
    DELIDEV_TEST_CATALOG: JSON.stringify({
      images: [{ filename: "AppIcon-1024.png" }, { idiom: "universal" }],
    }),
  });
  assert.equal(result.status, 1);
  assert.match(
    result.stderr,
    /still lacks the launcher icons AppIcon-1024\.png/,
  );
});

test("fails iOS init when the tracked marketing icon is missing", (t) => {
  const { invoke, icons, appiconset } = mobileIconFixture(t);
  const tracked = join(icons, "ios", "AppIcon-512@2x.png");
  rmSync(tracked);
  const result = invoke(["ios", "init"]);
  assert.equal(result.status, 1);
  // The template slot holds a PNG-named file, but the source is missing.
  assert.equal(
    readFileSync(join(appiconset, "AppIcon-512@2x.png"), "utf8"),
    "template",
  );
  assert.ok(result.stderr.includes(tracked), result.stderr);
  assert.doesNotMatch(result.stderr, /Applied/);
});

test("fails iOS init when a tracked non-marketing icon is missing", (t) => {
  const { invoke, root, icons } = mobileIconFixture(t);
  const tracked = join(icons, "ios", "AppIcon-60x60@3x.png");
  rmSync(tracked);
  const result = invoke(["ios", "init"]);
  assert.equal(result.status, 1);
  assert.ok(result.stderr.includes(tracked), result.stderr);
  assert.doesNotMatch(result.stderr, /Applied/);
  // The failed install stays retryable.
  assert.equal(
    existsSync(join(root, "src-tauri", "gen", ".delidev-pending-icons-ios")),
    true,
  );
});

test("fails Android init when a tracked density launcher is missing", (t) => {
  const { invoke, icons, res } = mobileIconFixture(t);
  const tracked = join(icons, "android", "mipmap-xhdpi", "ic_launcher.png");
  rmSync(tracked);
  const result = invoke(["android", "init"]);
  assert.equal(result.status, 1);
  // The template's xhdpi launcher satisfies the destination check.
  assert.equal(
    readFileSync(join(res, "mipmap-xhdpi", "ic_launcher.png"), "utf8"),
    "template",
  );
  assert.ok(result.stderr.includes(tracked), result.stderr);
  assert.doesNotMatch(result.stderr, /Applied/);
});

for (const [name, relative] of [
  ["round icon", join("mipmap-hdpi", "ic_launcher_round.png")],
  ["background color resource", join("values", "ic_launcher_background.xml")],
]) {
  test(`fails Android init when the tracked ${name} is missing`, (t) => {
    const { invoke, root, icons } = mobileIconFixture(t);
    const tracked = join(icons, "android", relative);
    rmSync(tracked);
    const result = invoke(["android", "init"]);
    assert.equal(result.status, 1);
    assert.ok(result.stderr.includes(tracked), result.stderr);
    assert.doesNotMatch(result.stderr, /Applied/);
    // The pending marker stays so the next init retries.
    assert.equal(
      existsSync(
        join(root, "src-tauri", "gen", ".delidev-pending-icons-android"),
      ),
      true,
    );
  });
}

test("fails Android init when the tracked adaptive launcher is missing", (t) => {
  const { invoke, icons } = mobileIconFixture(t);
  rmSync(join(icons, "android", "mipmap-anydpi-v26", "ic_launcher.xml"));
  const result = invoke(["android", "init"]);
  assert.equal(result.status, 1);
  assert.match(
    result.stderr,
    /still lacks the launcher icons mipmap-anydpi-v26[\\/]ic_launcher\.xml/,
  );
});

test("changes no mobile project for commands other than init", (t) => {
  const { invoke, root, appiconset, res } = mobileIconFixture(t);
  for (const args of [
    ["android", "init", "--help"],
    ["android", "build"],
    ["ios", "dev"],
    ["build", "--no-bundle"],
  ]) {
    const result = invoke(args);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stdout), { cli: "stock", args });
  }
  assert.equal(existsSync(join(root, "src-tauri", "gen")), false);
  assert.equal(existsSync(appiconset), false);
  assert.equal(existsSync(res), false);
});

for (const platform of ["android", "ios"]) {
  for (const flag of ["--help", "-vh", "-V"]) {
    test(`leaves no mobile state for ${flag} before ${platform} init`, (t) => {
      const { invoke, root } = mobileIconFixture(t);
      const args = [flag, platform, "init"];
      const result = invoke(args);
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(JSON.parse(result.stdout), { cli: "stock", args });
      // No pending marker, host project or post-init icon work.
      assert.equal(existsSync(join(root, "src-tauri", "gen")), false);
      assert.doesNotMatch(result.stderr, /Applied|Kept the icons/);
    });
  }
}

// A help or version flag after `init` only prints, so it must not leave the
// pending marker that later lets a real init overwrite customized host icons.
for (const platform of ["android", "ios"]) {
  for (const flag of ["--help", "-hv", "-V"]) {
    test(`leaves no mobile state for ${platform} init ${flag}`, (t) => {
      const { invoke, root } = mobileIconFixture(t);
      const args = [platform, "init", flag];
      const result = invoke(args);
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(JSON.parse(result.stdout), { cli: "stock", args });
      assert.equal(existsSync(join(root, "src-tauri", "gen")), false);
      assert.doesNotMatch(result.stderr, /Applied|Kept the icons/);
    });
  }

  // These are not help or version requests: `-ch` and `--config=--version`
  // carry a config value, and a flag after `--` belongs to the app. The init
  // still creates the host and installs the tracked icons.
  for (const rest of [["-ch"], ["--config=--version"], ["--", "--version"]]) {
    test(`still installs icons for ${platform} init ${rest.join(" ")}`, (t) => {
      const { invoke, root } = mobileIconFixture(t);
      const result = invoke([platform, "init", ...rest]);
      assert.equal(result.status, 0, result.stderr);
      assert.match(result.stderr, /Applied/);
      assert.equal(existsSync(join(root, "src-tauri", "gen")), true);
      assert.equal(
        existsSync(
          join(root, "src-tauri", "gen", `.delidev-pending-icons-${platform}`),
        ),
        false,
      );
    });
  }
}

test("fails mobile init when the tracked icons are missing", (t) => {
  const { invoke, icons } = mobileIconFixture(t);
  rmSync(join(icons, "android"), { recursive: true });
  const result = invoke(["android", "init"]);
  assert.equal(result.status, 1);
  assert.match(result.stderr, /Missing android icons/);
});

for (const platform of ["android", "ios"]) {
  test(`retries the ${platform} icon install after a failed init`, (t) => {
    const { invoke, root, icons, res, appiconset } = mobileIconFixture(t);
    const source = join(icons, platform);
    const hidden = `${source}.hidden`;
    const launcher =
      platform === "ios"
        ? join(appiconset, "AppIcon-60x60@3x.png")
        : join(res, "mipmap-hdpi", "ic_launcher.png");
    const marker = join(
      root,
      "src-tauri",
      "gen",
      `.delidev-pending-icons-${platform}`,
    );
    renameSync(source, hidden);

    // The first init creates a stock host, then fails to install the icons.
    let result = invoke([platform, "init"]);
    assert.equal(result.status, 1);
    assert.match(result.stderr, new RegExp(`Missing ${platform} icons`));
    assert.equal(existsSync(marker), true);
    assert.equal(
      readFileSync(
        platform === "ios"
          ? join(appiconset, "AppIcon-512@2x.png")
          : join(res, "mipmap-hdpi", "ic_launcher.png"),
        "utf8",
      ),
      "template",
    );

    // A retry whose source is still missing stays retryable.
    result = invoke([platform, "init"]);
    assert.equal(result.status, 1);
    assert.match(result.stderr, new RegExp(`Missing ${platform} icons`));
    assert.doesNotMatch(result.stderr, /Kept the icons/);
    assert.equal(existsSync(marker), true);

    // Once the tracked icons are back, the retry installs without a refresh.
    renameSync(hidden, source);
    result = invoke([platform, "init"]);
    assert.equal(result.status, 0, result.stderr);
    assert.doesNotMatch(result.stderr, /Kept the icons/);
    assert.equal(
      readFileSync(launcher, "utf8"),
      platform === "ios" ? "ios launcher" : "launcher",
    );
    if (platform === "ios") {
      assert.equal(
        hasAlphaChannel(readFileSync(join(appiconset, "AppIcon-512@2x.png"))),
        false,
      );
      assert.equal(existsSync(join(appiconset, "Contents.json")), true);
    }
    assert.equal(existsSync(marker), false);

    // The completed host keeps later customizations.
    writeFileSync(launcher, "custom");
    result = invoke([platform, "init"]);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stderr, /Kept the icons of the existing/);
    assert.equal(readFileSync(launcher, "utf8"), "custom");
  });
}

test("keeps the icon install pending per platform", (t) => {
  const { invoke, root, icons } = mobileIconFixture(t);
  const gen = join(root, "src-tauri", "gen");
  renameSync(join(icons, "android"), join(icons, "android.hidden"));
  assert.equal(invoke(["android", "init"]).status, 1);
  const ios = invoke(["ios", "init"]);
  assert.equal(ios.status, 0, ios.stderr);
  // The iOS install does not clear the Android marker.
  assert.equal(existsSync(join(gen, ".delidev-pending-icons-android")), true);
  assert.equal(existsSync(join(gen, ".delidev-pending-icons-ios")), false);
});

test("clears the pending marker when a refresh install succeeds", (t) => {
  const { invoke, root, icons } = mobileIconFixture(t);
  renameSync(join(icons, "android"), join(icons, "android.hidden"));
  assert.equal(invoke(["android", "init"]).status, 1);
  renameSync(join(icons, "android.hidden"), join(icons, "android"));
  const refreshed = invoke(["android", "init"], {
    DELIDEV_REFRESH_LAUNCHER_ICONS: "1",
  });
  assert.equal(refreshed.status, 0, refreshed.stderr);
  assert.equal(
    existsSync(
      join(root, "src-tauri", "gen", ".delidev-pending-icons-android"),
    ),
    false,
  );
});

test("makes the iOS marketing icon opaque after tauri icon", (t) => {
  const { invoke, root, icons, marketing, appiconset } = mobileIconFixture(t);
  const tracked = join(icons, "ios", "AppIcon-512@2x.png");
  let result = invoke(["icon", "public/icon.svg", "-o", "src-tauri/icons"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(hasAlphaChannel(readFileSync(tracked)), false);

  // Once the iOS project exists, `tauri icon` writes only there. The tracked
  // icon is not a destination of that run, so it stays untouched.
  mkdirSync(appiconset, { recursive: true });
  writeFileSync(join(appiconset, "AppIcon-512@2x.png"), marketing);
  writeFileSync(tracked, marketing);
  result = invoke(["icon", "--output=src-tauri/icons"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    hasAlphaChannel(readFileSync(join(appiconset, "AppIcon-512@2x.png"))),
    false,
  );
  assert.deepEqual(readFileSync(tracked), marketing);

  // A malformed file at the unused location cannot fail the run.
  writeFileSync(join(appiconset, "AppIcon-512@2x.png"), marketing);
  writeFileSync(tracked, "not a png");
  result = invoke(["icon", "--output=src-tauri/icons"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    hasAlphaChannel(readFileSync(join(appiconset, "AppIcon-512@2x.png"))),
    false,
  );
  assert.equal(readFileSync(tracked, "utf8"), "not a png");

  // A generated project without the marketing icon is still the only
  // destination: the tracked icon is not flattened in its place.
  rmSync(join(appiconset, "AppIcon-512@2x.png"));
  writeFileSync(tracked, marketing);
  result = invoke(["icon", "--output=src-tauri/icons"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(existsSync(join(appiconset, "AppIcon-512@2x.png")), false);
  assert.deepEqual(readFileSync(tracked), marketing);

  // Without the generated project, the output directory's `ios` is flattened.
  rmSync(join(root, "src-tauri", "gen"), { recursive: true });
  result = invoke(["icon", "--output=src-tauri/icons"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(hasAlphaChannel(readFileSync(tracked)), false);

  // Another output directory is flattened without touching the project.
  const other = join(root, "other");
  mkdirSync(join(other, "ios"), { recursive: true });
  writeFileSync(join(other, "ios", "AppIcon-512@2x.png"), marketing);
  result = invoke(["icon", "-o", "other"]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    hasAlphaChannel(readFileSync(join(other, "ios", "AppIcon-512@2x.png"))),
    false,
  );
});

test("keeps an existing marketing icon when icon selects custom sizes", (t) => {
  const { invoke, marketing, appiconset, icons } = mobileIconFixture(t);
  mkdirSync(appiconset, { recursive: true });
  const slot = join(appiconset, "AppIcon-512@2x.png");
  const tracked = join(icons, "ios", "AppIcon-512@2x.png");
  for (const sizes of [
    ["--png", "128"],
    ["--png=128"],
    ["-p", "128"],
    ["-p=128"],
    ["-p128"],
    ["-vp", "128"],
    ["-vp128"],
    ["-o", "src-tauri/icons", "--png", "128", "--png", "256"],
    // Only options before `--` belong to the wrapper's own parsing.
    ["--png", "128", "--", "--output", "x"],
  ]) {
    writeFileSync(slot, marketing);
    writeFileSync(tracked, marketing);
    const result = invoke(["icon", "public/icon.svg", ...sizes]);
    assert.equal(result.status, 0, `${sizes.join(" ")}: ${result.stderr}`);
    assert.deepEqual(readFileSync(slot), marketing, sizes.join(" "));
    assert.deepEqual(readFileSync(tracked), marketing, sizes.join(" "));
  }
  // A plain `icon` run still flattens the generated marketing icon.
  for (const extra of [[], ["-v"], ["--", "--png", "128"]]) {
    writeFileSync(slot, marketing);
    const result = invoke(["icon", "public/icon.svg", ...extra]);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(hasAlphaChannel(readFileSync(slot)), false, extra.join(" "));
  }
});

test("does not flatten the marketing icon when the icon CLI fails", (t) => {
  const { invoke, marketing, appiconset } = mobileIconFixture(t);
  mkdirSync(appiconset, { recursive: true });
  const slot = join(appiconset, "AppIcon-512@2x.png");
  writeFileSync(slot, marketing);
  const result = invoke(["icon", "public/icon.svg"], {
    DELIDEV_TEST_CLI_FAIL: "1",
  });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /stock CLI failed/);
  assert.deepEqual(readFileSync(slot), marketing);
});

test("flattens translucent pixels over white without an alpha channel", () => {
  const pixels = Uint8Array.from([
    // Opaque red, transparent black, half-transparent black, opaque blue.
    255, 0, 0, 255, 0, 0, 0, 0, 0, 0, 0, 128, 0, 0, 255, 255,
  ]);
  const png = encodeRgbaPng(2, 2, pixels);
  assert.equal(hasAlphaChannel(png), true);
  const flat = flattenPng(png);
  assert.equal(hasAlphaChannel(flat), false);
  assert.equal(readPngHeader(flat).colorType, 2);
  const { channels, pixels: rgb } = decodePng(flat);
  assert.equal(channels, 3);
  assert.deepEqual(
    [...rgb],
    [255, 0, 0, 255, 255, 255, 127, 127, 127, 0, 0, 255],
  );
  // Flattening an opaque PNG leaves it untouched.
  assert.equal(flattenPng(flat), flat);
});

test("declares the CEF minimum macOS version in the bundle config", () => {
  // The pinned CEF framework requires macOS 13.0. Tauri would otherwise write
  // its 10.13 default as LSMinimumSystemVersion. Recheck on CEF pin changes.
  const config = JSON.parse(
    readFileSync(
      new URL("./src-tauri/tauri.conf.json", import.meta.url),
      "utf8",
    ),
  );
  assert.equal(config.bundle.macOS.minimumSystemVersion, "13.0");
});

test("tracks DeliDev mobile icons with an opaque iOS marketing icon", () => {
  const icons = new URL("./src-tauri/icons/", import.meta.url);
  const marketing = readFileSync(new URL("ios/AppIcon-512@2x.png", icons));
  const header = readPngHeader(marketing);
  assert.equal(header.width, 1024);
  assert.equal(header.height, 1024);
  assert.equal(hasAlphaChannel(marketing), false);
  for (const density of ["mdpi", "hdpi", "xhdpi", "xxhdpi", "xxxhdpi"]) {
    for (const file of [
      "ic_launcher",
      "ic_launcher_foreground",
      "ic_launcher_round",
    ]) {
      assert.ok(
        existsSync(new URL(`android/mipmap-${density}/${file}.png`, icons)),
      );
    }
  }
  assert.ok(
    existsSync(new URL("android/mipmap-anydpi-v26/ic_launcher.xml", icons)),
  );
  assert.ok(
    existsSync(new URL("android/values/ic_launcher_background.xml", icons)),
  );
});
