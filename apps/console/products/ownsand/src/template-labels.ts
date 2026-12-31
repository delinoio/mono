// SPDX-License-Identifier: Apache-2.0
import type { Template } from "@delino/ownsand-protos/v1/snapshot_pb";
import { shortIdText } from "./components/ui.tsx";

// Rendered text collapses whitespace runs and shows canonically equivalent
// spellings the same way. The API accepts interior runs of spaces and stores
// names unchanged, so "Base image" and "Base  image", and "Café" with U+00E9
// and with "e" followed by U+0301, are two templates with one visible name.
const renderedName = (name: string) =>
  name.normalize("NFC").replace(/\s+/g, " ").trim();

/**
 * The ID text of each template whose name looks like the name of another
 * template in `templates`, by template ID. The text is the shortened ID, or the
 * full ID when another template in `templates` shortens to the same text. A
 * template with a distinct name has no entry, so it keeps its ordinary wording.
 */
export function collidingTemplateIdLabels(
  templates: readonly Template[],
): ReadonlyMap<string, string> {
  return collidingTemplateIdLabelsWith(templates, (templateId) => templateId);
}

/**
 * The ID text of each template whose name looks like the name of another
 * template in `templates`, for the Create sandbox dialog's source picker, by
 * template ID. When another template has the same shortened ID, the text is the
 * shortest suffix of the ID that differs from every other loaded template ID,
 * marked with a leading `…`, so the one-line trigger keeps the distinguishing
 * part when it cuts off the rest of the label. A template with a distinct name
 * has no entry.
 */
export function sourcePickerTemplateIdLabels(
  templates: readonly Template[],
): ReadonlyMap<string, string> {
  return collidingTemplateIdLabelsWith(templates, (templateId, templateIds) =>
    distinguishingIdSuffix(templateId, templateIds),
  );
}

function collidingTemplateIdLabelsWith(
  templates: readonly Template[],
  collidingIdText: (
    templateId: string,
    templateIds: readonly string[],
  ) => string,
): ReadonlyMap<string, string> {
  const templateIds = templates.map(({ templateId }) => templateId);
  const nameCounts = new Map<string, number>();
  const shortIdCounts = new Map<string, number>();
  for (const { templateId, name } of templates) {
    const key = renderedName(name);
    nameCounts.set(key, (nameCounts.get(key) ?? 0) + 1);
    const shortId = shortIdText(templateId);
    shortIdCounts.set(shortId, (shortIdCounts.get(shortId) ?? 0) + 1);
  }
  const idLabels = new Map<string, string>();
  for (const { templateId, name } of templates) {
    if (nameCounts.get(renderedName(name))! < 2) continue;
    const shortId = shortIdText(templateId);
    idLabels.set(
      templateId,
      shortIdCounts.get(shortId) === 1
        ? shortId
        : collidingIdText(templateId, templateIds),
    );
  }
  return idLabels;
}

/**
 * The shortest suffix of `templateId`, marked with a leading `…`, that no
 * other ID ends with. The full ID when no shorter suffix is unique.
 */
function distinguishingIdSuffix(
  templateId: string,
  templateIds: readonly string[],
): string {
  for (let length = 1; length < templateId.length; length++) {
    const suffix = templateId.slice(-length);
    if (
      templateIds.every(
        (other) => other === templateId || !other.endsWith(suffix),
      )
    ) {
      return `…${suffix}`;
    }
  }
  return templateId;
}
