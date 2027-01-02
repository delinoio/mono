// SPDX-License-Identifier: Apache-2.0

/** Prefix of generated footnote IDs for one Markdown render scope. */
export function footnoteIdPrefix(scope: string): string {
  return `sandcrew-footnote-${scope}-`;
}

/**
 * A bounded stable token for a tool content identity. Different content keys
 * get independent scopes so inserting or reordering sibling blocks leaves the
 * footnote IDs of unchanged blocks unchanged.
 */
export function contentScopeToken(identity: string): string {
  let first = 0x811c9dc5;
  let second = 0x9747b28c;
  for (let index = 0; index < identity.length; index += 1) {
    const code = identity.charCodeAt(index);
    first = Math.imul(first ^ code, 0x01000193);
    second = Math.imul(second ^ code, 0x85ebca6b);
  }
  return (
    (first >>> 0).toString(16).padStart(8, "0") +
    (second >>> 0).toString(16).padStart(8, "0")
  );
}

/** IDs a URL hash can name, trying the literal text and percent-decoded form. */
export function fragmentIdsFromHash(hash: string): string[] {
  const fragment = hash.startsWith("#") ? hash.slice(1) : hash;
  if (fragment === "") return [];
  const ids = [fragment];
  try {
    const decoded = decodeURIComponent(fragment);
    if (decoded !== fragment) ids.push(decoded);
  } catch {
    // A malformed escape cannot name a generated ID; keep the literal text.
  }
  return ids;
}

/** Whether any candidate ID names a generated footnote of `scope`. */
export function ownsFootnoteFragment(
  scope: string,
  ids: readonly string[],
): boolean {
  const prefix = footnoteIdPrefix(scope);
  return ids.some((id) => {
    if (!id.startsWith(prefix)) return false;
    const rest = id.slice(prefix.length);
    return (
      rest === "label" || rest.startsWith("fn-") || rest.startsWith("fnref-")
    );
  });
}
