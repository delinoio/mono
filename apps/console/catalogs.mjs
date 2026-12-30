// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import { readdirSync } from "node:fs";
import { join } from "node:path";

const cli = join(import.meta.dirname, "node_modules/delino-i18n/cli/cli.mjs");
const products = readdirSync("products", { withFileTypes: true })
  .filter((entry) => entry.isDirectory())
  .map((entry) => join("products", entry.name));

for (const cwd of [".", ...products]) {
  console.log(`Console catalogs in ${cwd}`);
  execFileSync(process.execPath, [cli, ...process.argv.slice(2)], {
    cwd,
    stdio: "inherit",
  });
}
