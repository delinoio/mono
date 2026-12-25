// SPDX-License-Identifier: Apache-2.0
import type { MessageKey, Translate } from "./i18n.ts";
import { type CommandFailure, ErrorCode, failureOf } from "./ipc.ts";

const texts: Partial<Record<string, MessageKey>> = {
  [ErrorCode.InsecureHttpNotAccepted]: "error.insecureHttp",
  [ErrorCode.CredentialRequired]: "error.credentialRequired",
  [ErrorCode.ConnectionNotFound]: "error.connectionNotFound",
  [ErrorCode.VaultDamaged]: "vault.damaged",
  [ErrorCode.VaultKeyMissing]: "vault.keyMissing",
  [ErrorCode.VaultUnsupportedVersion]: "vault.unsupportedVersion",
  [ErrorCode.SecureStorageUnavailable]: "vault.secureStorageUnavailable",
  [ErrorCode.StorageFailed]: "vault.storageFailed",
  [ErrorCode.CredentialMissing]: "error.credentialMissing",
  [ErrorCode.CredentialExpired]: "error.credentialExpired",
  [ErrorCode.SignInUnavailable]: "error.signInUnavailable",
  [ErrorCode.SignInNotFound]: "error.signInEnded",
  [ErrorCode.SignInDenied]: "error.signInDenied",
  [ErrorCode.SignInExpired]: "error.signInExpired",
  [ErrorCode.SignInCanceled]: "error.signInEnded",
  [ErrorCode.SignInFailed]: "error.signInFailed",
  [ErrorCode.BrowserUnavailable]: "error.browserUnavailable",
  [ErrorCode.PermissionDenied]: "error.permissionDenied",
  [ErrorCode.ResourceNotFound]: "error.resourceNotFound",
  [ErrorCode.ResourceChanged]: "error.resourceChanged",
  [ErrorCode.RateLimited]: "error.rateLimited",
  [ErrorCode.RequestRejected]: "error.requestRejected",
  [ErrorCode.ServiceFailed]: "error.serviceFailed",
  [ErrorCode.Unreachable]: "error.unreachable",
  [ErrorCode.TlsFailed]: "error.tlsFailed",
  [ErrorCode.TimedOut]: "error.timedOut",
  [ErrorCode.RedirectRefused]: "error.redirectRefused",
  [ErrorCode.ResponseTooLarge]: "error.responseTooLarge",
  [ErrorCode.UnreadableResponse]: "error.unreadableResponse",
  [ErrorCode.RelayUnreachable]: "error.relayUnreachable",
  [ErrorCode.RelayLimited]: "error.relayLimited",
  [ErrorCode.RelayFailed]: "error.relayFailed",
  [ErrorCode.NotificationsExist]: "error.notificationsExist",
  [ErrorCode.RegistrationUnavailable]: "error.registrationUnavailable",
  [ErrorCode.ResourceInUse]: "error.resourceInUse",
  [ErrorCode.SyncCopyExists]: "error.syncCopyExists",
  [ErrorCode.SyncCopyMissing]: "error.syncCopyMissing",
  [ErrorCode.SyncCopyUnreadable]: "error.syncCopyUnreadable",
  [ErrorCode.SyncCopyTooLarge]: "error.syncCopyTooLarge",
  [ErrorCode.SyncUnsupportedVersion]: "error.syncUnsupportedVersion",
  [ErrorCode.SyncPassphraseWrong]: "error.syncPassphraseWrong",
  [ErrorCode.SyncConflict]: "error.syncConflict",
};

const fieldTexts: Partial<Record<string, MessageKey>> = {
  displayName: "error.field.displayName",
  server: "error.field.server",
  credential: "error.field.credential",
  duration: "error.field.duration",
  comment: "error.field.comment",
  record: "error.field.record",
  urls: "error.field.urls",
  passphrase: "error.field.passphrase",
};

/** Explains a failure. `service` is the name of the service or connection. */
export function failureText(
  failure: CommandFailure,
  t: Translate,
  service: string,
): string {
  if (failure.code === ErrorCode.InvalidArgument) {
    return t(fieldTexts[failure.field ?? ""] ?? "error.internal", { service });
  }
  if (failure.code === ErrorCode.RateLimited && failure.retryAfterMs) {
    const seconds = Math.ceil(failure.retryAfterMs / 1000);
    return t("error.rateLimitedFor", { service, seconds });
  }
  return t(texts[failure.code] ?? "error.internal", { service });
}

export function errorText(error: unknown, t: Translate, service: string) {
  return failureText(failureOf(error), t, service);
}

/** The user must change the credential before another request can succeed. */
export function needsNewCredential(failure: CommandFailure | null): boolean {
  return (
    failure?.code === ErrorCode.CredentialExpired ||
    failure?.code === ErrorCode.CredentialMissing
  );
}
