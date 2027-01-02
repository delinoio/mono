// SPDX-License-Identifier: Apache-2.0
import { useMutation, useTransport } from "@connectrpc/connect-query";
import {
  type AgentVendor,
  CredentialScope,
  CredentialUpdateSource,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  type VendorCredential,
} from "@delino/sandcrew-protos/v1/credential_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { PasswordInput } from "delino-ui/password-input";
import { Select, SelectOption } from "delino-ui/select";
import { useId, useRef, useState } from "react";
import { allPagesKey, invalidateServices, updateCachedList } from "../api.ts";
import {
  formatTime,
  allowsCredentialKind,
  labels,
  VENDOR_CREDENTIAL_KINDS,
  VENDORS,
  vendorName,
} from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { useVendorCredentials } from "../queries.ts";
import { shouldAutoFocus } from "../viewport.ts";
import { useOrg } from "./shell.tsx";
import {
  ConfirmDialog,
  FormDialog,
  QueryBoundary,
  showsFullError,
} from "./ui.tsx";

/** The largest Codex auth.json that the control plane accepts. */
export const MAX_AUTH_JSON_BYTES = 64 * 1024;

/** Catalog keys of the help text of each credential kind. */
const KIND_HELP: Partial<Record<VendorCredentialKind, MessageKey>> = {
  [VendorCredentialKind.API_KEY]: "credentials.help.apiKey",
  [VendorCredentialKind.CLAUDE_OAUTH_TOKEN]:
    "credentials.help.claudeOauthToken",
  [VendorCredentialKind.CODEX_AUTH_JSON]: "credentials.help.codexAuthJson",
};

/**
 * Checks a Codex auth.json file for a UTF-8 JSON object of at most 64 KiB
 * that does not start with a byte order mark. Returns the catalog key of an
 * error message, or undefined when the file is valid.
 */
export function authJsonError(bytes: Uint8Array): MessageKey | undefined {
  if (bytes.byteLength > MAX_AUTH_JSON_BYTES) {
    return "credentials.error.fileTooLarge";
  }
  try {
    // ignoreBOM keeps a leading UTF-8 byte order mark in the decoded text so
    // JSON.parse rejects it. The default would strip the mark, but the console
    // sends the original bytes, so the check must see the mark.
    const value: unknown = JSON.parse(
      new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes),
    );
    if (typeof value !== "object" || value === null || Array.isArray(value)) {
      return "credentials.error.notObject";
    }
  } catch {
    return "credentials.error.notJson";
  }
  return undefined;
}

/** The credential of a scope and vendor, if any. */
export function credentialFor(
  credentials: readonly VendorCredential[],
  scope: CredentialScope,
  vendor: AgentVendor,
  userId: string | undefined,
): VendorCredential | undefined {
  return credentials.find(
    (c) =>
      c.scope === scope &&
      c.vendor === vendor &&
      allowsCredentialKind(c) &&
      (scope === CredentialScope.ORGANIZATION || c.ownerUserId === userId),
  );
}

/**
 * Tails of the pending vendor credential writes by organization, scope, owner
 * and vendor. A dismissed dialog keeps its save in flight, while a reopened
 * dialog may submit a newer save for the same credential. The newer save
 * waits for the older one so the control plane cannot apply the older
 * replacement after the newer one and undo it.
 */
const credentialWriteTails = new Map<string, Promise<void>>();

function credentialWriteKey(
  organizationId: string,
  scope: CredentialScope,
  vendor: AgentVendor,
  userId: string | undefined,
): string {
  const owner = scope === CredentialScope.USER ? (userId ?? "") : "";
  return `${organizationId}\u0000${scope}\u0000${vendor}\u0000${owner}`;
}

function serializeCredentialWrite<T>(
  key: string,
  write: () => Promise<T>,
): Promise<T> {
  const previous = credentialWriteTails.get(key) ?? Promise.resolve();
  const result = previous.then(write);
  const tail = result.then(
    () => undefined,
    () => undefined,
  );
  credentialWriteTails.set(key, tail);
  void tail.then(() => {
    if (credentialWriteTails.get(key) === tail)
      credentialWriteTails.delete(key);
  });
  return result;
}

type EditingCredential = {
  vendor: AgentVendor;
  kind: VendorCredentialKind | undefined;
};

/**
 * The vendor credentials of one scope: the user's own credentials or the
 * organization credentials. Values are write-only: the section shows only
 * the kind and the times.
 */
export function VendorCredentialSection({ scope }: { scope: CredentialScope }) {
  const { organizationId, userId } = useOrg();
  const { t, lang } = useI18n();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const credentials = useVendorCredentials(organizationId);
  const listKey = allPagesKey(
    CredentialService.method.listVendorCredentials,
    { organizationId },
    transport,
  );
  const refresh = () => invalidateServices(queryClient, CredentialService);
  const remove = useMutation(CredentialService.method.deleteVendorCredential, {
    onSuccess: (_response, { vendorCredentialId }) => {
      updateCachedList<VendorCredential>(queryClient, listKey, (list) => {
        const next = list.filter(
          (credential) => credential.vendorCredentialId !== vendorCredentialId,
        );
        return next.length === list.length ? list : next;
      });
      return refresh();
    },
  });
  const applySaved = (credential: VendorCredential | undefined) => {
    if (credential !== undefined) {
      updateCachedList<VendorCredential>(queryClient, listKey, (list) => {
        const index = list.findIndex(
          (item) =>
            item.scope === credential.scope &&
            item.vendor === credential.vendor &&
            item.ownerUserId === credential.ownerUserId,
        );
        if (index < 0) return [...list, credential];
        const next = list.slice();
        next[index] = credential;
        return next;
      });
    }
    return refresh();
  };
  const [editing, setEditing] = useState<EditingCredential>();
  const [deleting, setDeleting] = useState<VendorCredential>();
  const organizationScope = scope === CredentialScope.ORGANIZATION;
  // Follow the selected credential in the current list. QueryBoundary
  // replaces the list with a full error notice in this state, and a
  // successful refresh can remove the credential. The confirmation must not
  // stay open over either list or delete a row the list no longer shows.
  // Clearing the target also stops a later successful refetch from reopening
  // the dialog: the user clicks Delete again.
  const listUnavailable = showsFullError(credentials);
  const deletingEntry =
    deleting === undefined || listUnavailable
      ? undefined
      : credentials.data?.find(
          (credential) =>
            credential.vendorCredentialId === deleting.vendorCredentialId,
        );
  if (deleting !== undefined && deletingEntry === undefined) {
    setDeleting(undefined);
  }

  return (
    <>
      <QueryBoundary
        query={credentials}
        loading={t("credentials.loading")}
        organizationScoped
      >
        {(list) => (
          <ul
            className="list"
            aria-label={
              organizationScope
                ? t("credentials.organizationList")
                : t("credentials.userList")
            }
          >
            {VENDORS.map((vendor) => {
              const own = credentialFor(list, scope, vendor, userId);
              const organization = organizationScope
                ? undefined
                : credentialFor(
                    list,
                    CredentialScope.ORGANIZATION,
                    vendor,
                    userId,
                  );
              const missingStatus = organizationScope
                ? "credentials.notSet.organization"
                : organization === undefined
                  ? "credentials.notSet.none"
                  : "credentials.notSet.usesOrganization";
              return (
                <li key={vendor} className="list-row">
                  <div className="list-main">
                    <span className="list-title">{vendorName(vendor, t)}</span>
                    <span className="muted">
                      {own === undefined
                        ? t(missingStatus)
                        : t(
                            own.updatedBy ===
                              CredentialUpdateSource.AGENT_REFRESH
                              ? "credentials.setByAgentRefresh"
                              : "credentials.set",
                            {
                              kind: t(
                                labels.credentialKind[own.kind] ??
                                  "enum.unknown",
                              ),
                              time: formatTime(own.valueSetAt, lang),
                            },
                          )}
                    </span>
                  </div>
                  <div className="row-actions">
                    <Button
                      size={ButtonSize.Small}
                      variant={ButtonVariant.Secondary}
                      onClick={() => setEditing({ vendor, kind: own?.kind })}
                      aria-label={t(
                        own === undefined
                          ? "credentials.setLabel"
                          : "credentials.replaceLabel",
                        { vendor: vendorName(vendor, t) },
                      )}
                    >
                      {own === undefined
                        ? t("credentials.setButton")
                        : t("credentials.replaceButton")}
                    </Button>
                    {own !== undefined ? (
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        onClick={() => setDeleting(own)}
                        aria-label={t("credentials.deleteLabel", {
                          vendor: vendorName(vendor, t),
                        })}
                      >
                        {t("credentials.deleteButton")}
                      </Button>
                    ) : null}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </QueryBoundary>
      <CredentialDialog
        scope={scope}
        vendor={editing?.vendor}
        initialKind={editing?.kind}
        onClose={() => setEditing(undefined)}
        onSaved={applySaved}
      />
      <ConfirmDialog
        open={deletingEntry !== undefined}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title={t("credentials.deleteTitle", {
          vendor:
            deletingEntry === undefined
              ? ""
              : vendorName(deletingEntry.vendor, t),
        })}
        description={
          organizationScope
            ? t("credentials.deleteOrganizationDescription")
            : t("credentials.deleteUserDescription")
        }
        confirmLabel={t("credentials.deleteConfirm")}
        onConfirm={async () => {
          if (deletingEntry === undefined || showsFullError(credentials)) {
            setDeleting(undefined);
            return;
          }
          await remove.mutateAsync({
            organizationId,
            vendorCredentialId: deletingEntry.vendorCredentialId,
          });
        }}
      />
    </>
  );
}

type CredentialFile =
  | { status: "pending"; name: string }
  | { status: "failed"; error: MessageKey }
  | { status: "ready"; name: string; bytes: Uint8Array };

function CredentialDialog({
  scope,
  vendor,
  initialKind,
  onClose,
  onSaved,
}: {
  scope: CredentialScope;
  vendor: AgentVendor | undefined;
  initialKind: VendorCredentialKind | undefined;
  onClose: () => void;
  onSaved: (credential: VendorCredential | undefined) => unknown;
}) {
  const { organizationId, userId } = useOrg();
  const { t } = useI18n();
  const set = useMutation(CredentialService.method.setVendorCredential, {
    onSuccess: ({ credential }) => onSaved(credential),
  });
  const kinds =
    vendor === undefined
      ? []
      : VENDOR_CREDENTIAL_KINDS[vendor].filter((kind) =>
          allowsCredentialKind({ scope, kind }),
        );
  const [kind, setKind] = useState<VendorCredentialKind>();
  const [value, setValue] = useState("");
  const [file, setFile] = useState<CredentialFile>();
  const [error, setError] = useState<MessageKey>();
  const selectedFileId = useId();
  const fileErrorId = useId();
  // Counts file selections and resets. A file read applies only when no
  // newer selection, kind change or dismissal happened while it ran.
  const fileReads = useRef(0);
  const defaultKind =
    initialKind !== undefined && kinds.includes(initialKind)
      ? initialKind
      : kinds[0];
  const selected =
    kind !== undefined && kinds.includes(kind) ? kind : defaultKind;
  const isFile = selected === VendorCredentialKind.CODEX_AUTH_JSON;
  const readingFile = isFile && file?.status === "pending";
  const fileError = file?.status === "failed" ? file.error : error;
  const fileDescriptionIds = [
    ...(file?.status === "ready" ? [selectedFileId] : []),
    ...(fileError === undefined ? [] : [fileErrorId]),
  ];

  const reset = () => {
    fileReads.current++;
    setKind(undefined);
    setValue("");
    setFile(undefined);
    setError(undefined);
  };

  return (
    <FormDialog
      open={vendor !== undefined}
      onOpenChange={(open) => {
        if (!open) {
          reset();
          onClose();
        }
      }}
      title={t(
        scope === CredentialScope.ORGANIZATION
          ? "credentials.dialogTitle.organization"
          : "credentials.dialogTitle.user",
        { vendor: vendor === undefined ? "" : vendorName(vendor, t) },
      )}
      description={t("credentials.dialogDescription")}
      submitLabel={t("credentials.save")}
      submitDisabled={readingFile}
      errorResetKey={selected === undefined ? undefined : String(selected)}
      onSubmit={async (opening) => {
        if (vendor === undefined || selected === undefined) return;
        let bytes: Uint8Array;
        if (isFile) {
          if (file?.status === "pending" || file?.status === "failed") return;
          if (file?.status !== "ready") {
            setError("credentials.error.chooseFile");
            return;
          }
          const validationError = authJsonError(file.bytes);
          if (validationError !== undefined) {
            setError(validationError);
            return;
          }
          bytes = file.bytes;
        } else {
          const trimmed = value.trim();
          if (trimmed === "") {
            setError("credentials.error.enterValue");
            return;
          }
          bytes = new TextEncoder().encode(trimmed);
        }
        await serializeCredentialWrite(
          credentialWriteKey(organizationId, scope, vendor, userId),
          () =>
            set.mutateAsync({
              organizationId,
              scope,
              vendor,
              kind: selected,
              value: bytes,
            }),
        );
        // The value never stays in the form after it is saved. A dismissal
        // already cleared it, and a later opening keeps its own draft.
        if (opening.isCurrent()) {
          reset();
          onClose();
        }
      }}
    >
      {kinds.length > 1 ? (
        <Select
          label={t("credentials.kind")}
          description={
            selected === undefined || KIND_HELP[selected] === undefined
              ? undefined
              : t(KIND_HELP[selected])
          }
          value={selected === undefined ? null : String(selected)}
          onValueChange={(v) => {
            if (v === null) return;
            setKind(Number(v) as VendorCredentialKind);
            setValue("");
            fileReads.current++;
            setFile(undefined);
            setError(undefined);
          }}
        >
          {kinds.map((k) => (
            <SelectOption key={k} value={String(k)}>
              {t(labels.credentialKind[k])}
            </SelectOption>
          ))}
        </Select>
      ) : null}
      {isFile ? (
        <div className="file-field">
          <label htmlFor="codex-auth-json">
            {t("credentials.authJsonFile")}
          </label>
          <input
            id="codex-auth-json"
            type="file"
            accept="application/json,.json"
            aria-invalid={fileError === undefined ? undefined : true}
            aria-describedby={
              fileDescriptionIds.length === 0
                ? undefined
                : fileDescriptionIds.join(" ")
            }
            // Takes focus when this field replaces the kind select's focus
            // after a kind change. Focusing a file input never opens the
            // native picker.
            autoFocus
            onChange={async (event) => {
              const chosen = event.currentTarget.files?.[0];
              const read = ++fileReads.current;
              // Clear the input so the browser keeps no reference.
              event.currentTarget.value = "";
              setError(undefined);
              if (chosen === undefined) {
                setFile(undefined);
                return;
              }
              if (chosen.size > MAX_AUTH_JSON_BYTES) {
                setFile({
                  status: "failed",
                  error: "credentials.error.fileTooLarge",
                });
                return;
              }
              setFile({ status: "pending", name: chosen.name });
              try {
                const buffer = await chosen.arrayBuffer();
                if (fileReads.current !== read) return;
                setFile({
                  status: "ready",
                  name: chosen.name,
                  bytes: new Uint8Array(buffer),
                });
                setError(undefined);
              } catch {
                if (fileReads.current !== read) return;
                setFile({
                  status: "failed",
                  error: "credentials.error.fileReadFailed",
                });
              }
            }}
          />
          {file?.status === "pending" ? (
            <p className="muted" role="status">
              {t("credentials.readingFile", { name: file.name })}
            </p>
          ) : null}
          {file?.status === "ready" ? (
            <p id={selectedFileId} className="muted" role="status">
              {t("credentials.selectedFile", { name: file.name })}
            </p>
          ) : null}
          {fileError !== undefined ? (
            <p id={fileErrorId} className="field-error" role="alert">
              {t(fileError)}
            </p>
          ) : null}
        </div>
      ) : (
        <PasswordInput
          label={
            selected === undefined
              ? t("credentials.value")
              : t(labels.credentialKind[selected])
          }
          toggleLabel={t("credentials.showValue")}
          value={value}
          onValueChange={(v: string) => {
            setValue(v);
            setError(undefined);
          }}
          error={error === undefined ? undefined : t(error)}
          autoComplete="off"
          autoFocus={shouldAutoFocus()}
        />
      )}
    </FormDialog>
  );
}
