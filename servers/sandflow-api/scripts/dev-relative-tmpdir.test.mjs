// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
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
import {
  basename,
  delimiter,
  dirname,
  isAbsolute,
  join,
  resolve,
} from "node:path";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";

const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const buildAndServe = fileURLToPath(
  new URL("../../../oss-servers/gateway/dev/dev.mjs", import.meta.url),
);
const packageDir = resolve(dirname(launcher), "..");
const repoRoot = resolve(packageDir, "../..");
// The fake `go` is a POSIX shell script.
const skip = process.platform === "win32";

// The "build" records its -o path and TMPDIR, then writes a binary that records
// its own path. FAKE_BUILD_STATUS makes the build fail after it wrote output.
const fakeGo = `#!/bin/sh
while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done
printf '%s\\n%s\\n' "$out" "\${TMPDIR:-\${TMP:-\$TEMP}}" > "$RECORD_DIR/build" || exit 1
cat > "$out" <<'BINARY' || exit 1
#!/bin/sh
printf '%s\\n' "$0" > "$RECORD_DIR/server"
BINARY
chmod 755 "$out" || exit 1
exit "$FAKE_BUILD_STATUS"
`;

// Runs `start` with the real `buildAndServe` and a stub worker build. Only
// `start` mutates the process environment, so the build directory uses the
// resolved temporary directory.
function runStart(scratch, relative, variable, buildStatus) {
  const entry = join(scratch, "run.mjs");
  writeFileSync(
    entry,
    `import { start } from ${JSON.stringify(pathToFileURL(launcher).href)};
import { buildAndServe } from ${JSON.stringify(pathToFileURL(buildAndServe).href)};
process.exitCode = await start(process.env, buildAndServe, () => "fixture-worker");
`,
  );
  const env = { ...process.env };
  for (const name of ["TMPDIR", "TMP", "TEMP"]) delete env[name];
  env[variable] = relative;
  env.DATABASE_URL = "postgres://launcher@127.0.0.1:1/launcher";
  env.FAKE_BUILD_STATUS = String(buildStatus);
  env.PATH = `${join(scratch, "bin")}${delimiter}${process.env.PATH}`;
  env.RECORD_DIR = scratch;
  return spawnSync(process.execPath, [entry], {
    cwd: scratch,
    encoding: "utf8",
    timeout: 45_000,
    env,
  });
}

for (const variable of ["TMPDIR", "TMP", "TEMP"]) {
  for (const [label, buildStatus] of [
    ["a successful build", 0],
    ["a failed build", 7],
  ]) {
    test(
      `a relative ${variable} resolves against the invoking directory with ${label}`,
      { skip, timeout: 60_000 },
      (t) => {
        const scratch = realpathSync(
          mkdtempSync(join(tmpdir(), "sandflow-api-dev-relative-")),
        );
        t.after(() => rmSync(scratch, { recursive: true, force: true }));
        // A unique name, so that the package directory check cannot see the
        // directory of another run.
        const relative = `rel-${basename(scratch)}`;
        const bin = join(scratch, "bin");
        const temporary = join(scratch, relative);
        mkdirSync(bin);
        mkdirSync(temporary);
        writeFileSync(join(bin, "go"), fakeGo);
        chmodSync(join(bin, "go"), 0o755);

        const run = runStart(scratch, relative, variable, buildStatus);
        const output = `${run.stdout}${run.stderr}`;
        assert.equal(run.status, buildStatus, output);

        const [binary, buildTmpdir] = readFileSync(
          join(scratch, "build"),
          "utf8",
        ).split("\n");
        assert.equal(buildTmpdir, temporary, output);
        assert.equal(isAbsolute(binary), true, output);
        assert.equal(dirname(dirname(binary)), temporary, output);
        if (buildStatus === 0) {
          const server = readFileSync(join(scratch, "server"), "utf8").trim();
          assert.equal(server, binary, output);
        } else {
          assert.equal(existsSync(join(scratch, "server")), false, output);
        }
        assert.deepEqual(readdirSync(temporary), [], output);
        assert.equal(existsSync(join(packageDir, relative)), false, output);
        assert.equal(existsSync(join(repoRoot, relative)), false, output);
      },
    );
  }
}
