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
 * The ID text of each template whose rendered label collides with another
 * template's rendered label, by template ID. A template with a shared rendered
 * name gets the shortened ID, or the full ID when another template shortens to
 * the same text. A template whose literal name equals the complete rendered
 * label of another template, such as `Base image (01999aaa…0021)` beside two
 * templates named `Base image`, also gets its own ID text so the Delete names
 * and confirmation titles differ. A template with a distinct label has no
 * entry, so it keeps its ordinary wording.
 */
export function collidingTemplateIdLabels(
  templates: readonly Template[],
): ReadonlyMap<string, string> {
  const idTexts = templateIdTexts(templates, (templateId) => templateId);
  const idLabels = nameCollidingTemplateIdLabels(templates, idTexts);
  const labels = templates.map(({ templateId, name }) =>
    renderedLabel(name, idLabels.get(templateId)),
  );
  for (let round = 0; round < templates.length; round += 1) {
    const labelCounts = new Map<string, number>();
    for (const label of labels) {
      labelCounts.set(label, (labelCounts.get(label) ?? 0) + 1);
    }
    let added = false;
    for (const [index, { templateId, name }] of templates.entries()) {
      if (idLabels.has(templateId)) continue;
      if (labelCounts.get(labels[index]!)! < 2) continue;
      const idLabel = idTexts.get(templateId)!;
      idLabels.set(templateId, idLabel);
      labels[index] = renderedLabel(name, idLabel);
      added = true;
    }
    if (!added) break;
  }
  return idLabels;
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
  return nameCollidingTemplateIdLabels(
    templates,
    templateIdTexts(templates, (templateId, templateIds) =>
      distinguishingIdSuffix(templateId, templateIds),
    ),
  );
}

// The rendered label that carries a template name and, when present, the
// template ID in parentheses. The Delete name and confirmation title use this
// text, so a literal name can equal the generated label of another template.
const renderedLabel = (name: string, idLabel: string | undefined) =>
  idLabel === undefined
    ? renderedName(name)
    : renderedName(`${name} (${idLabel})`);

function templateIdTexts(
  templates: readonly Template[],
  collidingIdText: (
    templateId: string,
    templateIds: readonly string[],
  ) => string,
): ReadonlyMap<string, string> {
  const templateIds = templates.map(({ templateId }) => templateId);
  const shortIdCounts = new Map<string, number>();
  for (const templateId of templateIds) {
    const shortId = shortIdText(templateId);
    shortIdCounts.set(shortId, (shortIdCounts.get(shortId) ?? 0) + 1);
  }
  const idTexts = new Map<string, string>();
  for (const templateId of templateIds) {
    const shortId = shortIdText(templateId);
    idTexts.set(
      templateId,
      shortIdCounts.get(shortId) === 1
        ? shortId
        : collidingIdText(templateId, templateIds),
    );
  }
  return idTexts;
}

function nameCollidingTemplateIdLabels(
  templates: readonly Template[],
  idTexts: ReadonlyMap<string, string>,
): Map<string, string> {
  const nameCounts = new Map<string, number>();
  for (const { name } of templates) {
    const key = renderedName(name);
    nameCounts.set(key, (nameCounts.get(key) ?? 0) + 1);
  }
  const idLabels = new Map<string, string>();
  for (const { templateId, name } of templates) {
    if (nameCounts.get(renderedName(name))! >= 2) {
      idLabels.set(templateId, idTexts.get(templateId)!);
    }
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
