// SPDX-License-Identifier: Apache-2.0

/**
 * The longest agent choice ID that SandCrew accepts. The control plane counts
 * Unicode code points and rejects control characters in `sessions.ValidText`
 * (servers/sandcrew-api/internal/sessions/create.go), and rejects an empty
 * configuration option ID or value ID.
 */
export const MAX_CHOICE_ID_CHARACTERS = 200;

/** Reports whether SandCrew accepts an agent choice ID. */
export function validChoiceId(id: string): boolean {
  return (
    id !== "" &&
    !/\p{Cc}/u.test(id) &&
    (id.length <= MAX_CHOICE_ID_CHARACTERS ||
      Array.from(id).length <= MAX_CHOICE_ID_CHARACTERS)
  );
}
