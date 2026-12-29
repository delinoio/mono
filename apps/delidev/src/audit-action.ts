// SPDX-License-Identifier: Apache-2.0
import { AuditAction } from "@delino/sandrun-protos/v1/audit_pb";
import type { MessageKey } from "./i18n.ts";

const auditActionKeys: Partial<Record<AuditAction, MessageKey>> = {
  [AuditAction.ORGANIZATION_CREATED]: "enum.auditAction.organizationCreated",
  [AuditAction.ORGANIZATION_DELETED]: "enum.auditAction.organizationDeleted",
  [AuditAction.OWNERSHIP_TRANSFERRED]: "enum.auditAction.ownershipTransferred",
  [AuditAction.INVITATION_CREATED]: "enum.auditAction.invitationCreated",
  [AuditAction.INVITATION_REVOKED]: "enum.auditAction.invitationRevoked",
  [AuditAction.MEMBER_JOINED]: "enum.auditAction.memberJoined",
  [AuditAction.MEMBER_ROLE_CHANGED]: "enum.auditAction.memberRoleChanged",
  [AuditAction.MEMBER_REMOVED]: "enum.auditAction.memberRemoved",
  [AuditAction.OWNSAND_LINK_SET]: "enum.auditAction.ownSandLinkSet",
  [AuditAction.OWNSAND_LINK_REMOVED]: "enum.auditAction.ownSandLinkRemoved",
  [AuditAction.GITHUB_INSTALLATION_LINKED]:
    "enum.auditAction.gitHubInstallationLinked",
  [AuditAction.GITHUB_INSTALLATION_UPDATED]:
    "enum.auditAction.gitHubInstallationUpdated",
  [AuditAction.GITHUB_INSTALLATION_UNLINKED]:
    "enum.auditAction.gitHubInstallationUnlinked",
  [AuditAction.AGENT_INTEGRATION_CREATED]:
    "enum.auditAction.agentIntegrationCreated",
  [AuditAction.AGENT_INTEGRATION_UPDATED]:
    "enum.auditAction.agentIntegrationUpdated",
  [AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED]:
    "enum.auditAction.agentIntegrationCredentialsReplaced",
  [AuditAction.AGENT_INTEGRATION_DELETED]:
    "enum.auditAction.agentIntegrationDeleted",
  [AuditAction.RUNNER_PROFILE_CREATED]: "enum.auditAction.runnerProfileCreated",
  [AuditAction.RUNNER_PROFILE_UPDATED]: "enum.auditAction.runnerProfileUpdated",
  [AuditAction.RUNNER_PROFILE_DELETED]: "enum.auditAction.runnerProfileDeleted",
  [AuditAction.REQUEST_CANCELED]: "enum.auditAction.requestCanceled",
  [AuditAction.RUNNER_DELETED]: "enum.auditAction.runnerDeleted",
  [AuditAction.ORGANIZATION_SETTINGS_CHANGED]:
    "enum.auditAction.organizationSettingsChanged",
  [AuditAction.API_KEY_CREATED]: "enum.auditAction.apiKeyCreated",
  [AuditAction.API_KEY_REVOKED]: "enum.auditAction.apiKeyRevoked",
  [AuditAction.DEV_SESSION_CREATED]: "enum.auditAction.devSessionCreated",
  [AuditAction.DEV_SESSION_DELETED]: "enum.auditAction.devSessionDeleted",
  [AuditAction.DEV_SESSION_PAUSED]: "enum.auditAction.devSessionPaused",
  [AuditAction.DEV_SESSION_RESUMED]: "enum.auditAction.devSessionResumed",
};

export function auditActionMessageKey(action: AuditAction): MessageKey {
  return auditActionKeys[action] ?? "enum.unknown";
}
