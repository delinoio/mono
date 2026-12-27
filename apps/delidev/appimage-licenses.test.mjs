// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  linkSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { appImageLicenses, main } from "./appimage-licenses.mjs";

// The fake tools below are scripts with a shebang line.
const unixOnly = { skip: process.platform === "win32" };
const triplet = "x86_64-linux-gnu";
const libraries = `/usr/lib/${triplet}`;
const elf = (content) => `\x7fELF ${content}`;

// A build host with two installed libraries and a data package, and the AppDir
// that the script made from it.
function fixture(t) {
  const workspace = realpathSync(
    mkdtempSync(join(tmpdir(), "delidev-appimage-licenses-")),
  );
  t.after(() => rmSync(workspace, { recursive: true, force: true }));
  const write = (path, content, options) => {
    const file = join(workspace, path);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, content, options);
    return file;
  };
  const owners = {
    [`${libraries}/libgtk-4.so.1.2`]: "libgtk-4-1:amd64",
    [`/lib/${triplet}/libz.so.1.3`]: "zlib1g:amd64",
    "/usr/share/mime/packages/freedesktop.org.xml": "shared-mime-info",
    "/etc/fonts/fonts.conf": "fontconfig-config, other",
  };
  const packages = {
    "libgtk-4-1:amd64": ["libgtk-4-1", "4.14", "gtk4", "4.14"],
    "zlib1g:amd64": ["zlib1g", "1:1.3", "zlib", "1:1.3"],
    "shared-mime-info": ["shared-mime-info", "2.4", "shared-mime-info", "2.4"],
    "fontconfig-config": ["fontconfig-config", "2.15", "fontconfig", "2.15"],
    other: ["other", "1", "other", "1"],
  };
  for (const path of Object.keys(owners)) write(`host${path}`, "");
  for (const [name] of Object.values(packages)) {
    write(`host/usr/share/doc/${name}/copyright`, `Copyright of ${name}\n`);
  }
  write(
    "host/usr/share/doc/libgtk-4-1/copyright",
    "Copyright of GTK\n See '/usr/share/common-licenses/LGPL-2.1'.\n See /usr/share/common-licenses/LGPL-2.1.\n",
  );
  write("host/usr/share/common-licenses/LGPL-2.1", "LGPL text\n");
  write(
    "host/etc/os-release",
    'NAME="Ubuntu"\nVERSION_ID="24.04"\nID=ubuntu\n',
  );
  write(
    "bin/dpkg-query",
    `#!${process.execPath}
const [mode, ...args] = process.argv.slice(2);
const names = args.slice(args.indexOf("--") + 1);
const owners = ${JSON.stringify(owners)};
const packages = ${JSON.stringify(packages)};
if (mode === "--search") {
  for (const path of names) {
    if (owners[path]) console.log(owners[path] + ": " + path);
    else process.exitCode = 1;
  }
} else {
  for (const name of names) console.log(packages[name].join("\\t"));
}
`,
    { mode: 0o755 },
  );
  const path = process.env.PATH;
  t.after(() => {
    process.env.PATH = path;
  });
  process.env.PATH = [join(workspace, "bin"), path].join(delimiter);

  const appDir = join(workspace, "DeliDev.AppDir");
  const add = (file, content) => write(`DeliDev.AppDir/${file}`, content);
  add("sharun", elf("sharun"));
  add("bin/libcef.so", elf("cef"));
  linkSync(join(appDir, "sharun"), join(appDir, "bin/delidev"));
  linkSync(join(appDir, "sharun"), join(appDir, "bin/gio-launch-desktop"));
  add("shared/bin/delidev", elf("app"));
  add(`lib${appDir}/bin/libcef.so`, elf("cef"));
  add("lib/sharun-preload/anylinux.so", elf("tool"));
  add("lib/DeliDev/licenses/npm/LICENSES.txt", "npm");
  add("lib/libgtk-4.so.1.2", elf("stripped"));
  add("lib/libz.so.1.3", elf("stripped"));
  add("share/mime/packages/freedesktop.org.xml", "<xml/>");
  add("share/mime/mime.cache", "generated");
  add("etc/fonts/fonts.conf", "changed");
  // The script makes this link on Debian.
  symlinkSync(".", join(appDir, "lib", triplet));
  return {
    workspace,
    appDir,
    write,
    add,
    licenses: () =>
      appImageLicenses(appDir, { root: join(workspace, "host"), triplet }),
  };
}

test(
  "Lino includes its own notices and does not exempt the DeliDev sidecar",
  unixOnly,
  (t) => {
    const { appDir, add, workspace } = fixture(t);
    rmSync(join(appDir, "shared/bin/delidev"));
    add("shared/bin/lino", elf("app"));
    const read = () =>
      appImageLicenses(appDir, {
        root: join(workspace, "host"),
        triplet,
        product: "Lino",
      });
    assert.match(read(), /Copyright of GTK/);
    add("shared/bin/delidev-byoa", elf("unknown"));
    assert.throws(read, /delidev-byoa/);
  },
);

test("lists the packages that own the copied files", unixOnly, (t) => {
  const { licenses } = fixture(t);
  const text = licenses();
  // The numbers of the texts depend on the list of the tools.
  const entries = text.replaceAll(/ \[\d+\]/g, "").split("\n\n");
  assert.deepEqual(
    entries.filter((entry) => /launchpad/.test(entry)),
    [
      "fontconfig-config 2.15\n  License: see the license texts\n  Source code: https://launchpad.net/ubuntu/+source/fontconfig/2.15\n  Texts: copyright",
      "libgtk-4-1 4.14\n  License: see the license texts\n  Source code: https://launchpad.net/ubuntu/+source/gtk4/4.14\n  Texts: copyright, LGPL-2.1",
      "other 1\n  License: see the license texts\n  Source code: https://launchpad.net/ubuntu/+source/other/1\n  Texts: copyright",
      "shared-mime-info 2.4\n  License: see the license texts\n  Source code: https://launchpad.net/ubuntu/+source/shared-mime-info/2.4\n  Texts: copyright",
      "zlib1g 1:1.3\n  License: see the license texts\n  Source code: https://launchpad.net/ubuntu/+source/zlib/1:1.3\n  Texts: copyright",
    ],
  );
  assert.match(text, /^===== \[\d+\] =====\n\nLGPL text$/m);
  for (const name of ["Anylinux-sharun", "DwarFS", "dash", "uruntime"]) {
    assert.match(text, new RegExp(`^${name} \\d`, "m"));
  }
  assert.match(
    text,
    /^libfuse 3\.18\.2\n {2}License: LGPL-2\.1\n {2}Source code: https:.+\.tar\.gz$/m,
  );
});

test("fails for a library without a known license", unixOnly, (t) => {
  const { workspace, write, add, appDir, licenses } = fixture(t);
  // The files of this directory belong to no package.
  write("host/usr/local/lib/liblocal.so.1", "");
  add("lib/local/lib/liblocal.so.1", elf("local"));
  add("bin/unknown", elf("unknown"));
  assert.throws(
    licenses,
    /Cannot find the package of these files in the AppImage: bin\/unknown, lib\/local\/lib\/liblocal\.so\.1$/,
  );
  rmSync(join(appDir, "lib/local"), { recursive: true });
  rmSync(join(appDir, "bin/unknown"));

  const host = join(workspace, "host");
  rmSync(join(host, "usr/share/common-licenses/LGPL-2.1"));
  assert.throws(licenses, /license LGPL-2\.1 that the package libgtk-4-1/);
  rmSync(join(host, "usr/share/doc/libgtk-4-1/copyright"));
  assert.throws(licenses, /license text of the package libgtk-4-1/);
});

test("knows the sources of Debian and Ubuntu only", unixOnly, (t) => {
  const { write, licenses } = fixture(t);
  write("host/etc/os-release", 'ID="debian"\n');
  assert.match(
    licenses(),
    /^ {2}Source code: https:\/\/snapshot\.debian\.org\/package\/gtk4\/4\.14\/$/m,
  );
  write("host/etc/os-release", "ID=linuxmint\nID_LIKE=ubuntu\n");
  assert.throws(licenses, /source packages of linuxmint/);

  process.env.PATH = "/nonexistent";
  assert.throws(licenses, /build the AppImage on Debian or Ubuntu/);
});

test("adds the licenses before the script makes the image", unixOnly, (t) => {
  const { workspace, appDir, add, write } = fixture(t);
  const icons = join(appDir, "share/icons/hicolor");
  add("share/icons/hicolor/index.theme", "theme");
  add("share/icons/hicolor/icon-theme.cache", "cache");
  add("share/icons/hicolor/16x16/apps/firefox.png", "icon");
  const licensesFile = "lib/DeliDev/licenses/appimage/LICENSES.txt";
  const script = `test -s "$APPDIR/${licensesFile}" || exit 1
echo "$1 $OUTNAME \${APPIMAGETOOL-unset}" > "$APPDIR/../log"\n`;
  write("cache/tauri/quick-sharun.sh", script);
  const env = {
    PATH: process.env.PATH,
    APPDIR: appDir,
    APPIMAGETOOL: "this file",
    OUTNAME: "DeliDev.AppImage",
    XDG_CACHE_HOME: join(workspace, "cache"),
  };
  const options = { root: join(workspace, "host"), triplet };

  // Another script can add tools whose licenses nobody reviewed.
  assert.throws(() => main(env, options), /is not the reviewed version/);
  assert.equal(existsSync(join(appDir, licensesFile)), false);

  main(env, {
    ...options,
    scriptHash: createHash("sha256").update(script).digest("hex"),
  });
  assert.match(
    readFileSync(join(appDir, licensesFile), "utf8"),
    /^libgtk-4-1 4\.14$/m,
  );
  assert.equal(
    readFileSync(join(workspace, "log"), "utf8"),
    "--make-appimage DeliDev.AppImage unset\n",
  );
  assert.equal(existsSync(join(icons, "index.theme")), true);
  assert.equal(existsSync(join(icons, "icon-theme.cache")), false);
  assert.equal(existsSync(join(icons, "16x16")), false);
});

test("is a program that reports its errors", unixOnly, (t) => {
  const { appDir, workspace } = fixture(t);
  const program = fileURLToPath(
    new URL("./appimage-licenses.mjs", import.meta.url),
  );
  // The script only starts an executable file.
  assert.notEqual(statSync(program).mode & 0o100, 0);
  const { status, stderr } = spawnSync(program, {
    encoding: "utf8",
    env: { ...process.env, APPDIR: appDir, XDG_CACHE_HOME: workspace },
  });
  assert.equal(status, 1);
  assert.match(stderr, /quick-sharun\.sh/);
});
