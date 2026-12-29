// SPDX-License-Identifier: Apache-2.0
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { run } from "@tauri-apps/cli";
import {
  requestedTarget,
  tauriCommandIndex,
} from "../delidev/tauri-arguments.mjs";
import { buildThirdPartyLicenses } from "../delidev/third-party-licenses.mjs";

let noticeDir;
const args = process.argv.slice(2);
const commandIndex = tauriCommandIndex(args);
const command = args[commandIndex];
const mobile = command === "ios" || command === "android";
const action = mobile ? args[commandIndex + 1] : command;
if (mobile && ["build", "dev", "open"].includes(action)) {
  for (const key of ["LINO_LOGTO_ENDPOINT", "LINO_LOGTO_APP_ID"]) {
    process.env[`TAURI_${key}`] = process.env[key] ?? "";
  }
}
if (
  ["bundle", "build"].includes(action) &&
  !args.some((arg) => ["--help", "-h"].includes(arg))
) {
  const target = requestedTarget(args);
  const config = buildThirdPartyLicenses(command, target, {
    crate: "lino",
    product: "Lino",
    directory: import.meta.dirname,
  });
  Object.assign(config.bundle.resources, {
    "../../../LICENSE-APACHE": "licenses/LICENSE-APACHE",
    "../../../NOTICE": "licenses/NOTICE",
  });
  if (
    !mobile &&
    process.platform === "linux" &&
    (!target || target.includes("-linux-"))
  ) {
    noticeDir = mkdtempSync(join(tmpdir(), "lino-cef-"));
    process.env.DELIDEV_CEF_NOTICE_DIR = noticeDir;
    if (process.env.CEF_PATH)
      process.env.CEF_PATH = resolve(
        import.meta.dirname,
        "src-tauri",
        process.env.CEF_PATH,
      );
    process.env.APPIMAGETOOL = join(
      import.meta.dirname,
      "appimage-licenses.mjs",
    );
    config.build = { beforeBundleCommand: "node ../delidev/cef-notices.mjs" };
    const notices = (prefix) => ({
      files: Object.fromEntries(
        ["LICENSE.txt", "CREDITS.html"].map((file) => [
          `${prefix}usr/share/doc/lino/cef/${file}`,
          join(noticeDir, file),
        ]),
      ),
    });
    config.bundle.linux = {
      deb: notices("/"),
      rpm: notices("/"),
      appimage: notices(""),
    };
  }
  args.splice(
    commandIndex + (mobile ? 2 : 1),
    0,
    "--config",
    JSON.stringify(config),
  );
}
try {
  await run(args, "pnpm tauri");
} finally {
  if (noticeDir) rmSync(noticeDir, { recursive: true, force: true });
}
