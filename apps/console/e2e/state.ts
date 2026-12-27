// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

export const dir = process.argv[2]!;
export const qa = JSON.parse(
  readFileSync(resolve(dir, "state.json"), "utf8"),
) as {
  console: string;
  accounts: string;
  port: number;
  pin: string;
  password: string;
  env: Record<string, string>;
  services: string[];
};
