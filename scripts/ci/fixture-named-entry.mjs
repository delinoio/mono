// SPDX-License-Identifier: Apache-2.0

// Shared setup for fixtures that need a file system entry whose name is not
// valid UTF-8 (for example the Latin-1 name `caf\xe9.ts`). Linux file systems
// hold any byte, but APFS and Windows reject or normalize such a name, so the
// fixtures attempt the operation and skip only when the file system rejects
// the name. Every other failure (ENOSPC, EXDEV, EACCES, ...) is a real fault
// and propagates with its original diagnostic.

import { closeSync, openSync, writeFileSync } from "node:fs";
import { join } from "node:path";

// The ASCII entry name that confirms an EINVAL describes the name and not the
// operation.
export const ASCII_CONTROL_NAME = "ascii-name-control";

// `<directory>/<name>` as a Buffer path, so `name` may hold any bytes.
export const entryPath = (directory, name) =>
  Buffer.concat([Buffer.from(`${directory}/`), Buffer.from(name)]);

// Runs `create(path)` for the entry `name` in `directory`. Returns the result
// of `create`, or null when the file system rejects the name: EILSEQ always
// means that, and EINVAL only when the same operation succeeds for an ASCII
// control name in the same directory. Rethrows every other error, and an
// EINVAL that the control also hits, unchanged. The control entry stays in
// `directory`; the caller's cleanup removes it with the fixture directory.
// `closeControl` releases whatever `create` returned for the control.
export function tryNamedEntry(
  directory,
  name,
  create,
  closeControl = () => {},
) {
  const pathFor = typeof name === "string" ? join : entryPath;
  try {
    return create(pathFor(directory, name));
  } catch (error) {
    if (error.code === "EILSEQ") return null;
    if (error.code !== "EINVAL") throw error;
    let control;
    try {
      control = create(pathFor(directory, ASCII_CONTROL_NAME));
    } catch {
      throw error;
    }
    closeControl(control);
    return null;
  }
}

// Writes `text` to the entry `name` in `directory`. Returns false when the
// file system rejects the name, true after the write. A failed write keeps its
// own error even when closing the descriptor also fails.
export function writeNamedEntry(
  directory,
  name,
  text,
  { open = openSync, write = writeFileSync, close = closeSync } = {},
) {
  const fd = tryNamedEntry(directory, name, (path) => open(path, "w"), close);
  if (fd === null) return false;
  try {
    write(fd, text);
  } catch (error) {
    try {
      close(fd);
    } catch {}
    throw error;
  }
  close(fd);
  return true;
}
