// SPDX-License-Identifier: Apache-2.0
// Workaround: import the namespace instead of `isUtf8`. Node.js before 18.14
// and 19.4 lacks that export, and a missing named export fails at link time,
// before workspace-node.mjs can print the unsupported-runtime diagnostic. Keep
// this import shape for every Node.js API newer than the oldest runtime that
// can reach the guard; replace it only if the guard moves ahead of all imports.
import * as nodeBuffer from "node:buffer";

// Byte length of the UTF-8 sequence that a lead byte announces (1 for a byte
// that cannot lead a sequence; the caller then rejects it as invalid).
function utf8SequenceLength(lead) {
  if (lead >= 0xf0 && lead <= 0xf4) return 4;
  if (lead >= 0xe0 && lead <= 0xef) return 3;
  if (lead >= 0xc2 && lead <= 0xdf) return 2;
  return 1;
}

// Byte-level path identity. Every path is held as a string, so a name that is
// not valid UTF-8 needs a lossless form. Decoding it with U+FFFD would make it
// equal to the valid name that really contains U+FFFD, and a rename from the
// raw `caf\xe9.ts` to the valid `caf\ufffd.ts` would mark the valid
// replacement as invalid. Instead each byte that is not part of a valid UTF-8
// sequence (always 0x80-0xFF) becomes the lone low surrogate U+DC00 + byte, as
// Python's `surrogateescape` does. A decoded valid UTF-8 string never contains
// a lone surrogate, so the mapping is injective: two names are equal exactly
// when their bytes are equal, in every list that Git prints.
const InvalidByteBase = 0xdc00;
const invalidByteEscape = /[\udc80-\udcff]/gu;

// Whether the decoded name holds a byte that is not valid UTF-8.
export const hasInvalidBytes = (name) => /[\udc80-\udcff]/u.test(name);

// Decodes a raw path name. Valid UTF-8 decodes as text (Buffer decoding, unlike
// TextDecoder, keeps a leading U+FEFF) and every other byte is escaped.
export function decodePath(raw) {
  if (nodeBuffer.isUtf8(raw)) return raw.toString("utf8");
  let text = "";
  for (let index = 0; index < raw.length;) {
    const length = Math.min(utf8SequenceLength(raw[index]), raw.length - index);
    const chunk = raw.subarray(index, index + length);
    if (nodeBuffer.isUtf8(chunk)) {
      text += chunk.toString("utf8");
      index += length;
    } else {
      text += String.fromCharCode(InvalidByteBase + raw[index]);
      index += 1;
    }
  }
  return text;
}

// Display form of a decoded name: valid text as is and every byte that is not
// part of a valid sequence as `\xNN`, so the offending byte is visible.
export const displayPath = (name) =>
  name.replace(
    invalidByteEscape,
    (escaped) =>
      `\\x${(escaped.charCodeAt(0) - InvalidByteBase).toString(16).padStart(2, "0")}`,
  );

// The name as Node passes it to a child process or the file system: each
// escaped byte becomes U+FFFD. It is only for the Rstack exclusion probe, which
// matches on the valid directory prefixes and never needs the exact bytes.
export const lossyPath = (name) => name.replace(invalidByteEscape, "\ufffd");

// Decodes a NUL-separated Git path list, skipping empty entries.
export function decodeGitPaths(output) {
  const names = [];
  for (let start = 0; start < output.length;) {
    let end = output.indexOf(0, start);
    if (end === -1) end = output.length;
    const raw = output.subarray(start, end);
    start = end + 1;
    if (raw.length === 0) continue;
    names.push(decodePath(raw));
  }
  return names;
}
