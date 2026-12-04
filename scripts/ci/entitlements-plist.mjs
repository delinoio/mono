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

function decodeText(text) {
  return text.replace(/&(#x[0-9a-fA-F]+|#[0-9]+|[a-z]+);/g, (match, body) => {
    if (body[0] !== "#") return entities[body] ?? match;
    const code =
      body[1] === "x"
        ? Number.parseInt(body.slice(2), 16)
        : Number(body.slice(1));
    return Number.isInteger(code) && code >= 0 && code <= 0x10ffff
      ? String.fromCodePoint(code)
      : match;
  });
}

// Splits the document into tags and text, dropping the XML declaration, the
// doctype and comments. Throws on an unterminated construct.
function tokenize(source) {
  const tokens = [];
  let i = 0;
  while (i < source.length) {
    if (source[i] !== "<") {
      const end = source.indexOf("<", i);
      const stop = end === -1 ? source.length : end;
      tokens.push({ text: source.slice(i, stop) });
      i = stop;
    } else if (source.startsWith("<!--", i)) {
      const end = source.indexOf("-->", i + 4);
      if (end === -1) throw new Error("unterminated comment");
      i = end + 3;
    } else if (source.startsWith("<?", i)) {
      const end = source.indexOf("?>", i + 2);
      if (end === -1) throw new Error("unterminated processing instruction");
      i = end + 2;
    } else if (source.startsWith("<!", i)) {
      // A doctype. Its internal subset (`[...]`) is not part of a plist.
      const end = source.indexOf(">", i + 2);
      if (end === -1 || source.slice(i, end).includes("[")) {
        throw new Error("unsupported or unterminated doctype");
      }
      i = end + 1;
    } else {
      const end = source.indexOf(">", i + 1);
      if (end === -1) throw new Error("unterminated tag");
      const raw = source.slice(i + 1, end);
      const match = /^(\/?)([A-Za-z][A-Za-z0-9]*)(?:\s[^<>]*?)?(\/?)$/.exec(
        raw,
      );
      if (!match) throw new Error(`invalid tag <${raw}>`);
      const [, closing, name, selfClosing] = match;
      if (closing && selfClosing) throw new Error(`invalid tag <${raw}>`);
      tokens.push({
        tag: name,
        kind: closing ? "close" : selfClosing ? "empty" : "open",
      });
      i = end + 1;
    }
  }
  return tokens;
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
    if (kind !== "empty") {
      expectClose(state, tag, kind);
    }
    return { type: "boolean", value: tag === "true" };
  }
  if (scalarTags.has(tag)) {
    if (kind === "empty") return { type: tag };
    if (kind !== "open") throw new Error(`unexpected </${tag}>`);
    let text = "";
    while (state.peek()?.text !== undefined) text += state.next().text;
    expectClose(state, tag, "open");
    return { type: tag, value: decodeText(text) };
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
      if (key?.tag !== "key" || key.kind !== "open") {
        throw new Error("expected <key> in <dict>");
      }
      let name = "";
      while (state.peek()?.text !== undefined) name += state.next().text;
      expectClose(state, "key", "open");
      skipSpace(state);
      entries.set(decodeText(name), parseValue(state));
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

function skipSpace(state) {
  while (state.peek()?.text !== undefined && state.peek().text.trim() === "") {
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
