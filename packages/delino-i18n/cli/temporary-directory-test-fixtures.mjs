// SPDX-License-Identifier: Apache-2.0
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

async function temporary(t) {
  const directory = await mkdtemp(join(tmpdir(), "delino-localization-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  return directory;
}

export { temporary };
