// SPDX-License-Identifier: Apache-2.0

/** One advertised agent choice that a select shows as one menu option. */
export interface AdvertisedChoice {
  /** The value ID that the session request sends for this choice. */
  id: string;
  /** The display name that the agent advertises. */
  name: string;
  /** The description that the agent advertises. */
  description: string;
}

// A rendered option collapses whitespace runs.
const renderedText = (text: string) => text.replace(/\s+/g, " ").trim();

/**
 * The visible text of one advertised agent choice. A rendered name that is
 * empty falls back to the rendered choice ID.
 */
export function agentChoiceLabel(choice: AdvertisedChoice): string {
  return renderedText(choice.name) || renderedText(choice.id);
}

/**
 * The menu text of each advertised agent choice, by choice ID. A choice whose
 * rendered name another choice or reserved label shares gets its description
 * in parentheses, and then its ID, until no menu text is shared. A choice
 * with a unique name keeps its name. An empty name uses the choice ID. The
 * option value stays the choice ID.
 */
export function agentChoiceLabels(
  choices: readonly AdvertisedChoice[],
  reservedLabels: readonly string[] = [],
): Map<string, string> {
  const reserved = reservedLabels.map(renderedText);
  let labels = choices.map(agentChoiceLabel);
  for (let round = 0; round <= choices.length + reserved.length; round += 1) {
    const counts = new Map<string, number>();
    for (const label of [...labels, ...reserved]) {
      counts.set(label, (counts.get(label) ?? 0) + 1);
    }
    const shared = new Set<string>();
    for (const [label, count] of counts) {
      if (count > 1) shared.add(label);
    }
    if (shared.size === 0) break;
    labels = labels.map((label, index) => {
      if (!shared.has(label)) return label;
      const choice = choices[index]!;
      const description = renderedText(choice.description);
      const detail =
        round === 0 && description !== "" ? description : choice.id;
      return `${label} (${detail})`;
    });
  }
  return new Map(choices.map(({ id }, index) => [id, labels[index]!]));
}

/** One advertised agent configuration option that a select shows as a field. */
export interface AdvertisedOption {
  /** The config option ID that the session request sends for this field. */
  id: string;
  /** The display name that the agent advertises. */
  name: string;
  /** The description that the agent advertises. */
  description: string;
}

/**
 * The visible and accessible field label of an advertised configuration
 * option. A blank name uses the advertised description, then the option ID.
 */
export function agentOptionLabel(option: AdvertisedOption): string {
  if (renderedText(option.name) !== "") return option.name;
  if (renderedText(option.description) !== "") return option.description;
  return renderedText(option.id);
}
