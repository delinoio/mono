// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { AuditAction } from "@delino/sandrun-protos/v1/audit_pb";
import { auditActionMessageKey } from "./audit-action.ts";

const knownActions = [
  AuditAction.ORGANIZATION_CREATED,
  AuditAction.ORGANIZATION_DELETED,
  AuditAction.OWNERSHIP_TRANSFERRED,
  AuditAction.INVITATION_CREATED,
  AuditAction.INVITATION_REVOKED,
  AuditAction.MEMBER_JOINED,
  AuditAction.MEMBER_ROLE_CHANGED,
  AuditAction.MEMBER_REMOVED,
  AuditAction.OWNSAND_LINK_SET,
  AuditAction.OWNSAND_LINK_REMOVED,
  AuditAction.GITHUB_INSTALLATION_LINKED,
  AuditAction.GITHUB_INSTALLATION_UPDATED,
  AuditAction.GITHUB_INSTALLATION_UNLINKED,
  AuditAction.AGENT_INTEGRATION_CREATED,
  AuditAction.AGENT_INTEGRATION_UPDATED,
  AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED,
  AuditAction.AGENT_INTEGRATION_DELETED,
  AuditAction.RUNNER_PROFILE_CREATED,
  AuditAction.RUNNER_PROFILE_UPDATED,
  AuditAction.RUNNER_PROFILE_DELETED,
  AuditAction.REQUEST_CANCELED,
  AuditAction.RUNNER_DELETED,
  AuditAction.ORGANIZATION_SETTINGS_CHANGED,
  AuditAction.API_KEY_CREATED,
  AuditAction.API_KEY_REVOKED,
  AuditAction.DEV_SESSION_CREATED,
  AuditAction.DEV_SESSION_DELETED,
  AuditAction.DEV_SESSION_PAUSED,
  AuditAction.DEV_SESSION_RESUMED,
];

describe("audit action labels", () => {
  test("maps every known action to a distinct catalog key", () => {
    const keys = knownActions.map(auditActionMessageKey);

    expect(keys).toHaveLength(29);
    expect(new Set(keys).size).toBe(29);
    expect(auditActionMessageKey(AuditAction.REQUEST_CANCELED)).toBe(
      "enum.auditAction.requestCanceled",
    );
    expect(keys.every((key) => key !== "enum.unknown")).toBe(true);
  });

  test("uses the unknown label for unspecified and unrecognized values", () => {
    expect(auditActionMessageKey(AuditAction.UNSPECIFIED)).toBe("enum.unknown");
    expect(auditActionMessageKey(999 as AuditAction)).toBe("enum.unknown");
  });
});
