// SPDX-License-Identifier: Apache-2.0
//
// Strict reader for the XML property list that a github-release deployable
// declares as `deploy.entitlements`. `release-binaries.sh` verifies after
// signing that the executable carries the virtualization entitlement as a
// top-level boolean true; this module lets `deploy-plan.mjs --check` apply the
// same rule to the declared file, so a bad file fails its own pull request and
// not a release after the version tags exist. The repository has no plist
// dependency, so this parses the XML subset of the format. Binary property
// lists (`bplist00`) are rejected.

// The entitlement that the signing job verifies on every signed executable.
export const requiredEntitlement = "com.apple.security.virtualization";

const entities = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'" };

// Whether `code` is a character that XML 1.0 allows in a document.
function isXmlChar(code) {
  return (
    code === 0x9 ||
    code === 0xa ||
    code === 0xd ||
    (code >= 0x20 && code <= 0xd7ff) ||
    (code >= 0xe000 && code <= 0xfffd) ||
    (code >= 0x10000 && code <= 0x10ffff)
  );
}

// Throws on the first literal character that XML 1.0 forbids. The rule applies
// to the whole document, so it also covers comments, CDATA sections and
// attribute values, not only the text of an element.
function checkCharacters(source) {
  for (const character of source) {
    const code = character.codePointAt(0);
    if (!isXmlChar(code)) {
      const hex = code.toString(16).toUpperCase().padStart(4, "0");
      throw new Error(`character U+${hex} is not an XML character`);
    }
  }
}

// Decodes the five predefined entities and numeric character references.
// Throws on every other `&`: a bare ampersand, an undeclared entity (the
// doctype internal subset that could declare one is rejected) and a numeric
// reference to a character that XML forbids, such as `&#0;` or a surrogate.
// `plutil` and `plistlib` reject the same text.
function decodeText(text) {
  return text.replace(
    /&(?:(#x[0-9a-fA-F]+|#[0-9]+|[A-Za-z_][\w.-]*);)?/g,
    (match, body) => {
      if (body === undefined) {
        throw new Error("bare ampersand; write &amp;");
      }
      if (body[0] !== "#") {
        if (Object.hasOwn(entities, body)) return entities[body];
        throw new Error(`undeclared entity &${body};`);
      }
      const code =
        body[1] === "x"
          ? Number.parseInt(body.slice(2), 16)
          : Number(body.slice(1));
      if (!isXmlChar(code)) {
        throw new Error(`character reference ${match} is not an XML character`);
      }
      return String.fromCodePoint(code);
    },
  );
}

// Accepts the attributes of an opening tag only as `name="value"` or
// `name='value'` pairs, each separated by whitespace, with no repeated name.
// The XML rules require the quotes, and a parser that reads the plist, such as
// `plutil` or Python's `plistlib`, rejects an unquoted or repeated attribute.
function validAttributes(text) {
  if (text.trim() === "") return true;
  const pair = /\s+([A-Za-z_:][A-Za-z0-9_:.-]*)\s*=\s*(?:"[^"]*"|'[^']*')/y;
  const names = new Set();
  let index = 0;
  while (index < text.length && /\S/.test(text.slice(index))) {
    pair.lastIndex = index;
    const match = pair.exec(text);
    if (!match || names.has(match[1])) return false;
    names.add(match[1]);
    index = pair.lastIndex;
  }
  return true;
}

// The XML declaration: a quoted `1.x` version, then optionally a quoted
// encoding name and a quoted `yes` or `no` standalone value, in this order.
const xmlDeclaration =
  /^<\?xml[ \t\r\n]+version[ \t\r\n]*=[ \t\r\n]*(["'])1\.[0-9]+\1(?:[ \t\r\n]+encoding[ \t\r\n]*=[ \t\r\n]*(["'])[A-Za-z][A-Za-z0-9._-]*\2)?(?:[ \t\r\n]+standalone[ \t\r\n]*=[ \t\r\n]*(["'])(?:yes|no)\3)?[ \t\r\n]*\?>$/;

// A document type declaration without an internal subset: a name, then
// optionally a `SYSTEM` or `PUBLIC` identifier with quoted literals. It is
// sticky, so `lastIndex` selects where it starts.
const doctypeDeclaration =
  /<!DOCTYPE[ \t\r\n]+[A-Za-z_:][A-Za-z0-9_:.-]*(?:[ \t\r\n]+(?:SYSTEM|PUBLIC[ \t\r\n]+(?:"[- \r\nA-Za-z0-9'()+,./:=?;!*#@$_%]*"|'[- \r\nA-Za-z0-9()+,./:=?;!*#@$_%]*'))[ \t\r\n]+(?:"[^"]*"|'[^']*'))?[ \t\r\n]*>/y;

// Checks the text of a scalar element against the form that `plistlib`
// accepts, so a value that a property list parser rejects fails the check. A
// `string` takes any text that passes the XML rules for literal text, which
// `checkCharacters` and `tokenize` apply. Returns false for a value that breaks
// the rule.
function validScalar(tag, text) {
  // plistlib matches dates at the start of the text, so keep leading whitespace.
  const value = tag === "date" ? text.trimEnd() : text.trim();
  switch (tag) {
    case "integer":
      return /^[+-]?\d+$/.test(value);
    case "real":
      return (
        /^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(value) ||
        /^[+-]?(?:inf|infinity|nan)$/i.test(value)
      );
    case "date": {
      const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})Z$/.exec(
        value,
      );
      if (!match) return false;
      const [year, month, day, hour, minute, second] = match
        .slice(1)
        .map(Number);
      // Date.UTC maps the years 0 to 99 to 1900 to 1999, so a valid date such
      // as 0001-01-01 would fail the round trip below. setUTCFullYear keeps
      // the year as written. plistlib rejects year 0000, so require year >= 1.
      const date = new Date(0);
      date.setUTCFullYear(year, month - 1, day);
      date.setUTCHours(hour, minute, second, 0);
      return (
        year >= 1 &&
        date.getUTCFullYear() === year &&
        date.getUTCMonth() === month - 1 &&
        date.getUTCDate() === day &&
        hour < 24 &&
        minute < 60 &&
        second < 60
      );
    }
    case "data": {
      const base64 = value.replace(/\s+/g, "");
      return base64.length % 4 === 0 && /^[A-Za-z0-9+/]*={0,2}$/.test(base64);
    }
    default:
      return true;
  }
}

// Splits the document into tags and text, dropping the XML declaration, the
// doctype and comments. A CDATA section becomes a text token with `cdata`
// set: its content is literal, so `decodeTokens` does not decode it and an
// `&` in it is valid. Throws on an unterminated construct and on a literal
// `]]>` in text outside a CDATA section, which XML forbids.
function tokenize(source) {
  const tokens = [];
  let hasDoctype = false;
  let i = 0;
  while (i < source.length) {
    if (source[i] !== "<") {
      const end = source.indexOf("<", i);
      const stop = end === -1 ? source.length : end;
      const text = source.slice(i, stop);
      if (text.includes("]]>")) {
        throw new Error('"]]>" is not allowed in text; write ]]&gt;');
      }
      tokens.push({ text });
      i = stop;
    } else if (source.startsWith("<!--", i)) {
      const end = source.indexOf("-->", i + 4);
      if (end === -1) throw new Error("unterminated comment");
      // XML forbids `--` inside a comment and a `-` right before `-->`.
      const comment = source.slice(i + 4, end);
      if (comment.includes("--") || comment.endsWith("-")) {
        throw new Error('invalid comment: "--" is not allowed in a comment');
      }
      i = end + 3;
    } else if (source.startsWith("<?", i)) {
      const end = source.indexOf("?>", i + 2);
      if (end === -1) throw new Error("unterminated processing instruction");
      // XML reserves the target `xml`, in any case, for the declaration at the
      // start of the document.
      const instruction = source.slice(i, end + 2);
      if (
        /^<\?xml(?=[ \t\r\n?])/i.test(instruction) &&
        (i !== 0 || !xmlDeclaration.test(instruction))
      ) {
        throw new Error("invalid or misplaced XML declaration");
      }
      i = end + 2;
    } else if (source.startsWith("<![CDATA[", i)) {
      const end = source.indexOf("]]>", i + 9);
      if (end === -1) throw new Error("unterminated CDATA section");
      tokens.push({ text: source.slice(i + 9, end), cdata: true });
      i = end + 3;
    } else if (source.startsWith("<!", i)) {
      // The only other declaration in a plist is the doctype. Its internal
      // subset (`[...]`) is not part of a plist.
      if (!source.startsWith("<!DOCTYPE", i)) {
        throw new Error("unrecognized markup declaration");
      }
      doctypeDeclaration.lastIndex = i;
      if (!doctypeDeclaration.test(source)) {
        throw new Error("unsupported or unterminated doctype");
      }
      // XML allows one doctype, before the root element.
      if (hasDoctype || tokens.some((token) => token.tag !== undefined)) {
        throw new Error("repeated or misplaced doctype");
      }
      hasDoctype = true;
      i = doctypeDeclaration.lastIndex;
    } else {
      const end = source.indexOf(">", i + 1);
      if (end === -1) throw new Error("unterminated tag");
      const raw = source.slice(i + 1, end);
      const match = /^(\/?)([A-Za-z][A-Za-z0-9]*)([^<>]*?)(\/?)$/.exec(raw);
      if (!match) throw new Error(`invalid tag <${raw}>`);
      const [, closing, name, attributes, selfClosing] = match;
      if (closing && selfClosing) throw new Error(`invalid tag <${raw}>`);
      if (closing ? attributes.trim() !== "" : !validAttributes(attributes)) {
        throw new Error(`invalid attributes in tag <${raw}>`);
      }
      tokens.push({
        tag: name,
        kind: closing ? "close" : selfClosing ? "empty" : "open",
      });
      i = end + 1;
    }
  }
  return tokens;
}

// Takes the text tokens (plain text and CDATA sections) at the current
// position. A comment between two of them leaves them separate tokens.
function takeText(state) {
  const tokens = [];
  while (state.peek()?.text !== undefined) tokens.push(state.next());
  return tokens;
}

// Joins text tokens into their value. Each plain token is decoded alone, so a
// reference cannot span a comment or a CDATA section, and a CDATA section is
// used as written.
function decodeTokens(tokens) {
  return tokens
    .map((token) => (token.cdata ? token.text : decodeText(token.text)))
    .join("");
}

const scalarTags = new Set(["string", "integer", "real", "date", "data"]);

// Returns the parsed value as {type, value?, entries?}. `type` is the plist
// element name, or `boolean` with `value`.
function parseValue(state) {
  const token = state.next();
  if (!token || token.tag === undefined) {
    throw new Error("expected a value element");
  }
  const { tag, kind } = token;
  if (tag === "true" || tag === "false") {
    if (kind === "close") throw new Error(`unexpected </${tag}>`);
    expectClose(state, tag, kind);
    return { type: "boolean", value: tag === "true" };
  }
  if (scalarTags.has(tag)) {
    if (kind !== "open" && kind !== "empty") {
      throw new Error(`unexpected </${tag}>`);
    }
    if (kind === "empty") {
      // An empty element has no text; `<string/>` and `<data/>` are valid
      // empty values, but an empty number or date is not.
      if (!validScalar(tag, "")) {
        throw new Error(`invalid <${tag}> value ""`);
      }
      return { type: tag };
    }
    const textTokens = takeText(state);
    expectClose(state, tag, "open");
    const value = decodeTokens(textTokens);
    if (!validScalar(tag, value)) {
      const invalidValue = tag === "date" ? value : value.trim();
      throw new Error(`invalid <${tag}> value ${JSON.stringify(invalidValue)}`);
    }
    return { type: tag, value };
  }
  if (tag === "array") {
    if (kind === "empty") return { type: "array" };
    if (kind !== "open") throw new Error("unexpected </array>");
    skipSpace(state);
    while (!isClose(state.peek(), "array")) {
      parseValue(state);
      skipSpace(state);
    }
    state.next();
    return { type: "array" };
  }
  if (tag === "dict") {
    const entries = new Map();
    if (kind === "empty") return { type: "dict", entries };
    if (kind !== "open") throw new Error("unexpected </dict>");
    skipSpace(state);
    while (!isClose(state.peek(), "dict")) {
      const key = state.next();
      if (key === undefined) throw new Error("unexpected end of document");
      if (key.kind === "close") throw new Error("expected </dict>");
      if (key.tag !== "key") throw new Error("expected <key> in <dict>");
      // `<key/>` is the same empty key as `<key></key>`.
      const nameTokens = key.kind === "empty" ? [] : takeText(state);
      expectClose(state, "key", key.kind);
      skipSpace(state);
      entries.set(decodeTokens(nameTokens), parseValue(state));
      skipSpace(state);
    }
    state.next();
    return { type: "dict", entries };
  }
  throw new Error(`unsupported element <${tag}>`);
}

function isClose(token, tag) {
  return token?.tag === tag && token.kind === "close";
}

function expectClose(state, tag, kind) {
  if (kind === "empty") return;
  const token = state.next();
  if (!isClose(token, tag)) throw new Error(`expected </${tag}>`);
}

// Skips whitespace between elements. A CDATA section is not skipped here: XML
// allows it only inside an element, and this reader takes it only as the text
// of a `<key>` or a scalar element.
function skipSpace(state) {
  while (
    state.peek()?.text !== undefined &&
    !state.peek().cdata &&
    state.peek().text.trim() === ""
  ) {
    state.next();
  }
}

// Returns null when `source` is an XML plist whose top level is a dict with
// `requiredEntitlement` set to the boolean true, and otherwise a short
// description of the first rule it breaks.
export function entitlementsPlistProblem(source) {
  const text = source.replace(/^﻿/, "");
  if (text.startsWith("bplist00")) {
    return "a binary property list is not supported; use an XML property list";
  }
  let tokens;
  let root;
  try {
    checkCharacters(text);
    tokens = tokenize(text);
    let index = 0;
    const state = {
      next: () => tokens[index++],
      peek: () => tokens[index],
    };
    skipSpace(state);
    const plist = state.next();
    if (plist?.tag !== "plist" || plist.kind !== "open") {
      throw new Error("expected a <plist> root element");
    }
    skipSpace(state);
    root = parseValue(state);
    skipSpace(state);
    expectClose(state, "plist", "open");
    skipSpace(state);
    if (index < tokens.length)
      throw new Error("unexpected content after </plist>");
  } catch (error) {
    return `is not a well-formed XML property list (${error.message})`;
  }
  if (root.type !== "dict") {
    return `must have a <dict> at the top level, not <${root.type}>`;
  }
  const value = root.entries.get(requiredEntitlement);
  if (value === undefined) return `does not set ${requiredEntitlement}`;
  if (value.type !== "boolean") {
    return `must set ${requiredEntitlement} to <true/>, not <${value.type}>`;
  }
  if (!value.value)
    return `must set ${requiredEntitlement} to <true/>, not <false/>`;
  return null;
}
