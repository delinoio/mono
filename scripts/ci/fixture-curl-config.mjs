// SPDX-License-Identifier: Apache-2.0
//
// Reads one option of a curl configuration file with the quote and backslash
// rules of curl, so a fixture that stands in for curl sees the same value that
// curl sees. In a double-quoted value, a backslash escapes the next character
// (`\t`, `\n`, `\r` and `\v` stand for their control characters, and any other
// character stands for itself), and the first double quote that no backslash
// escapes ends the value. An unquoted value ends at the first white space.
//
// Usage: node fixture-curl-config.mjs <config-file> <option>
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const controls = { t: "\t", n: "\n", r: "\r", v: "\v" };

export function parseCurlConfigValue(config, option) {
  for (const line of config.split("\n")) {
    const match = /^([a-z-]+) = (.*)$/.exec(line);
    if (match?.[1] !== option) continue;
    const text = match[2];
    if (!text.startsWith('"')) return text.split(/\s/)[0];
    let value = "";
    for (let i = 1; i < text.length && text[i] !== '"'; i++) {
      if (text[i] === "\\" && i + 1 < text.length) {
        i++;
        value += controls[text[i]] ?? text[i];
      } else {
        value += text[i];
      }
    }
    return value;
  }
  return undefined;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [file, option] = process.argv.slice(2);
  const value = parseCurlConfigValue(readFileSync(file, "utf8"), option);
  if (value === undefined) process.exit(1);
  process.stdout.write(value);
}
