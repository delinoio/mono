// SPDX-License-Identifier: Apache-2.0
import type { MessageKey } from "./i18n.ts";

const SECRET_NAME_PATTERN = /^[A-Za-z_][A-Za-z0-9_]{0,127}$/;

// Match the reserved environment names in the SandCrew bridge contract.
const RESERVED_SECRET_NAMES = new Set([
  "ANTHROPIC_API_KEY",
  "CLAUDE_CODE_OAUTH_TOKEN",
  "OPENAI_API_KEY",
  "CODEX_API_KEY",
  "CODEX_HOME",
  "IS_SANDBOX",
]);

/** Returns the message key for an invalid session secret name. */
export function secretNameError(name: string): MessageKey | undefined {
  if (!SECRET_NAME_PATTERN.test(name)) {
    return "secrets.error.namePattern";
  }
  const upperName = name.toUpperCase();
  if (
    upperName.startsWith("SANDCREW_") ||
    RESERVED_SECRET_NAMES.has(upperName)
  ) {
    return "secrets.error.nameReserved";
  }
  return undefined;
}
