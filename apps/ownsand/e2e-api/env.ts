// SPDX-License-Identifier: Apache-2.0

/** Variables that TestConsole of servers/ownsand-api/e2e sets. */
export type HarnessVariable =
  | "OWNSAND_E2E_API_URL"
  | "OWNSAND_E2E_CONSOLE_URL"
  | "OWNSAND_E2E_CONTROL_URL"
  | "OWNSAND_E2E_LOGTO_APP_ID"
  | "OWNSAND_E2E_LOGTO_ENDPOINT"
  | "OWNSAND_E2E_ORG"
  | "OWNSAND_E2E_SANDBOXES";

export function requiredEnv(name: HarnessVariable): string {
  const value = process.env[name];
  if (value === undefined || value === "") {
    throw new Error(
      `${name} is not set. Run this suite through the Go test TestConsole in servers/ownsand-api/e2e (docs/project-ownsand.md#end-to-end-test).`,
    );
  }
  return value;
}
