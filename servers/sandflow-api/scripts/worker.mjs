// SPDX-License-Identifier: FSL-1.1-ALv2
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { buildThirdPartyLicenses } from "../../../apps/delidev/third-party-licenses.mjs";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";

const crate = "sandflow-worker";
const linuxTarget = "x86_64-unknown-linux-musl";

export function buildWorker(target) {
  // Use Cargo's path so development also supports a custom target directory.
  const lines = execFileSync(
    "cargo",
    [
      "build",
      "--locked",
      "-p",
      crate,
      "--message-format=json-render-diagnostics",
      ...(target ? ["--target", target, "--release"] : []),
    ],
    {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "inherit"],
      maxBuffer: 16 << 20,
    },
  );
  for (const line of lines.trim().split("\n")) {
    const artifact = JSON.parse(line);
    if (artifact.target?.name === crate && artifact.executable)
      return artifact.executable;
  }
  throw new Error("Cargo did not produce the SandFlow worker");
}

if (isWorkspaceCli(import.meta)) {
  const deploy = process.env.GOOS === "linux" && process.env.GOARCH === "amd64";
  const binary = buildWorker(deploy ? linuxTarget : undefined);
  mkdirSync("dist", { recursive: true });
  copyFileSync(binary, join("dist", basename(binary)));
  if (deploy) {
    copyFileSync(
      new URL("../../../LICENSE-APACHE", import.meta.url),
      "dist/LICENSE-APACHE",
    );
    copyFileSync(new URL("../../../NOTICE", import.meta.url), "dist/NOTICE");
    const directory = mkdtempSync(join(tmpdir(), "sandflow-notices-"));
    try {
      buildThirdPartyLicenses("linux", linuxTarget, {
        product: "SandFlow",
        crate,
        directory,
      });
      const source = join(directory, "src-tauri", "licenses");
      copyFileSync(join(source, "rust.txt"), "dist/LICENSES.txt");
      copyFileSync(
        join(source, "rust-standard-library.html"),
        "dist/STANDARD-LIBRARY.html",
      );
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  }
}
