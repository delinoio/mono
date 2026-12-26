// SPDX-License-Identifier: Apache-2.0
import { run } from "@tauri-apps/cli";
import { buildThirdPartyLicenses } from "../delidev/third-party-licenses.mjs";

const args = process.argv.slice(2);
const [command] = args;
if (
  ["bundle", "build"].includes(command) &&
  !args.some((arg) => ["--help", "-h"].includes(arg))
) {
  let target;
  for (const [index, arg] of args.entries()) {
    if (arg === "--") break;
    if (arg === "--target" || arg === "-t") target = args[index + 1];
    if (arg.startsWith("--target=")) target = arg.slice("--target=".length);
  }
  const config = buildThirdPartyLicenses(command, target, {
    crate: "lino",
    product: "Lino",
    directory: import.meta.dirname,
  });
  Object.assign(config.bundle.resources, {
    "../../../LICENSE-APACHE": "licenses/LICENSE-APACHE",
    "../../../NOTICE": "licenses/NOTICE",
  });
  args.splice(1, 0, "--config", JSON.stringify(config));
}
await run(args, "pnpm tauri");
