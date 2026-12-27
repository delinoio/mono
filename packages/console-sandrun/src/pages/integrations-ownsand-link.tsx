// SPDX-License-Identifier: Apache-2.0
import {
  callUnaryMethod,
  createQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { PasswordInput } from "delino-ui/password-input";
import { TextField } from "delino-ui/text-field";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import {
  type GetOwnSandLinkResponse,
  type OwnSandLink,
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkRemovalInProgressSchema,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { useState } from "react";
import { invalidateServices, resetOrganizationWorkLists } from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  FormDialog,
  QueryBoundary,
  StateBadge,
} from "../components/ui.tsx";
import { ownsandDevicesUrl } from "../config.ts";
import { credentialText, enumLabel, labels } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";

/**
 * The OwnSand key dialog. The last three kinds are read-only outcomes of a
 * conflict: the key is cleared, the form is disabled and the dialog explains
 * why, while the link query refreshes behind it.
 */
type OwnSandLinkDialog =
  | {
      kind: "link" | "stale-replacement" | "removal-blocked" | "existing-link";
    }
  | { kind: "replace"; target: OwnSandLinkIdentity };

type OwnSandLinkIdentity = Pick<
  OwnSandLink,
  "organizationId" | "ownsandOrganizationId" | "ownsandLinkId"
>;

function isSameOwnSandLink(
  target: OwnSandLinkIdentity | undefined,
  current: OwnSandLink | undefined,
): boolean {
  return (
    target !== undefined &&
    current !== undefined &&
    target.organizationId === current.organizationId &&
    target.ownsandOrganizationId === current.ownsandOrganizationId &&
    target.ownsandLinkId === current.ownsandLinkId
  );
}

export function OwnSandLinkSection({ admin }: { admin: boolean }) {
  const i18n = useI18n();
  const { t } = i18n;
  const { organizationId } = useOrg();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const refreshAfterLinkChange = async (
    _response: unknown,
    { organizationId }: { organizationId?: string },
    issuingTransport: typeof transport,
  ) => {
    const resets: Promise<unknown>[] = [];
    if (organizationId !== undefined) {
      const { queryKey } = createQueryOptions(
        WorkService.method.getCapacity,
        { organizationId },
        { transport: issuingTransport },
      );
      // Reset drops the former pool and cancels any in-flight capacity request.
      resets.push(queryClient.resetQueries({ queryKey, exact: true }));
    }
    await Promise.all([
      ...resets,
      invalidateServices(queryClient, OwnSandLinkService),
    ]);
  };
  const getLink = OwnSandLinkService.method.getOwnSandLink;
  const link = useQuery(getLink, { organizationId });
  const removeLink = useMutation(OwnSandLinkService.method.removeOwnSandLink, {
    onMutate: () => transport,
    onSuccess: async (response, variables, issuingTransport) => {
      // Clear rows that can still offer actions for work the removal ended.
      const reset = variables.organizationId
        ? resetOrganizationWorkLists(
            queryClient,
            variables.organizationId,
            issuingTransport,
          )
        : undefined;
      await Promise.all([
        reset,
        refreshAfterLinkChange(response, variables, issuingTransport),
      ]);
    },
  });
  const [dialog, setDialog] = useState<OwnSandLinkDialog>();
  const [ownsandOrg, setOwnsandOrg] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [errors, setErrors] = useState<{
    org?: MessageKey;
    key?: MessageKey;
  }>({});
  const [removalTarget, setRemovalTarget] = useState<string>();
  const { queryKey: linkQueryKey } = createQueryOptions(
    getLink,
    { organizationId },
    { transport },
  );
  const getCachedLink = () =>
    queryClient.getQueryData<GetOwnSandLinkResponse>(linkQueryKey)?.link;
  const showConflict = (
    kind: "stale-replacement" | "removal-blocked" | "existing-link",
  ) => {
    setDialog({ kind });
    setApiKey("");
    setErrors({});
  };
  const markReplacementStale = () => showConflict("stale-replacement");
  const close = () => {
    setDialog(undefined);
    // Credential inputs are cleared, so the value exists only until it is sent.
    setApiKey("");
    setOwnsandOrg("");
    setErrors({});
  };
  const current = link.data?.link;
  if (
    removalTarget !== undefined &&
    (!admin ||
      (link.data !== undefined && removalTarget !== current?.ownsandLinkId))
  ) {
    setRemovalTarget(undefined);
  }
  if (!admin && dialog !== undefined) {
    close();
  } else if (
    // Only a returned link result can invalidate a replacement target.
    dialog?.kind === "replace" &&
    link.data !== undefined &&
    !isSameOwnSandLink(dialog.target, current)
  ) {
    markReplacementStale();
  }
  const conflictNotice: MessageKey | undefined =
    dialog?.kind === "stale-replacement"
      ? "integrations.ownSand.dialog.stale"
      : dialog?.kind === "removal-blocked"
        ? "integrations.ownSand.dialog.removalBlocked"
        : dialog?.kind === "existing-link"
          ? "integrations.ownSand.dialog.linkExists"
          : undefined;
  const replacementUnavailable = conflictNotice !== undefined;
  const replacing =
    dialog?.kind === "replace" ||
    dialog?.kind === "stale-replacement" ||
    dialog?.kind === "removal-blocked";

  return (
    <section className="section" aria-labelledby="ownsand-title">
      <div className="section-header">
        <h2 id="ownsand-title">{t("integrations.ownSand.title")}</h2>
      </div>
      <QueryBoundary query={link} loading={t("integrations.ownSand.loading")}>
        {() =>
          current === undefined ? (
            <div className="empty">
              <p className="empty-title">
                {t("integrations.ownSand.empty.title")}
              </p>
              <p className="muted">
                {t("integrations.ownSand.empty.description")}
              </p>
              {admin ? (
                <Button onClick={() => setDialog({ kind: "link" })}>
                  {t("integrations.ownSand.link")}
                </Button>
              ) : (
                <p className="muted">
                  {t("integrations.ownSand.empty.member")}
                </p>
              )}
            </div>
          ) : (
            <>
              <dl className="details details-flat">
                <Detail term={t("integrations.ownSand.organization")}>
                  <code>{current.ownsandOrganizationId}</code>
                </Detail>
                <Detail term={t("common.column.state")}>
                  <StateBadge
                    text={t(enumLabel(labels.ownSandLinkState, current.state))}
                    tone={
                      current.state === OwnSandLinkState.INVALID
                        ? BadgeVariant.DangerSubtle
                        : BadgeVariant.Success
                    }
                  />
                </Detail>
                <Detail term={t("enum.auditTargetKind.apiKey")}>
                  {credentialText(
                    current.credentialSet,
                    current.credentialSetAt,
                    i18n,
                  )}
                </Detail>
                <Detail term={t("overview.devices.table")}>
                  <a
                    href={ownsandDevicesUrl(current.ownsandOrganizationId)}
                    target="_blank"
                    rel="noreferrer"
                  >
                    {t("integrations.ownSand.manageDevices")}
                  </a>
                </Detail>
              </dl>
              {admin ? (
                <div className="actions">
                  <Button
                    variant={ButtonVariant.Secondary}
                    disabled={current.ownsandLinkId === ""}
                    onClick={() =>
                      setDialog({
                        kind: "replace",
                        target: current,
                      })
                    }
                  >
                    {t("integrations.ownSand.replaceKey")}
                  </Button>
                  <Button
                    variant={ButtonVariant.Danger}
                    disabled={current.ownsandLinkId === ""}
                    onClick={() => setRemovalTarget(current.ownsandLinkId)}
                  >
                    {t("integrations.ownSand.removeLink")}
                  </Button>
                </div>
              ) : null}
            </>
          )
        }
      </QueryBoundary>
      <FormDialog
        open={admin && dialog !== undefined}
        onOpenChange={(open) => !open && close()}
        title={
          replacing
            ? t("integrations.ownSand.dialog.replaceTitle")
            : t("integrations.ownSand.link")
        }
        description={t("integrations.ownSand.dialog.description")}
        submitLabel={
          replacing
            ? t("integrations.ownSand.dialog.replaceSubmit")
            : t("integrations.ownSand.dialog.linkSubmit")
        }
        submitDisabled={replacementUnavailable}
        onSubmit={async (opening) => {
          if (!admin || dialog === undefined || replacementUnavailable) return;
          // A refresh may update the cache before React displays the result.
          if (
            dialog.kind === "replace" &&
            !isSameOwnSandLink(dialog.target, getCachedLink())
          ) {
            markReplacementStale();
            return;
          }
          const org =
            dialog.kind === "replace"
              ? dialog.target.ownsandOrganizationId
              : ownsandOrg.trim();
          const found: typeof errors = {};
          if (org === "") found.org = "integrations.ownSand.dialog.orgRequired";
          if (apiKey === "")
            found.key = "integrations.ownSand.dialog.keyRequired";
          if (found.org || found.key) {
            setErrors(found);
            return;
          }
          const key = apiKey;
          setApiKey("");
          try {
            // Send the key outside TanStack Query: a mutation keeps its
            // variables in the shared mutation cache after it settles, and
            // the console never stores the key secret.
            const issuingTransport = transport;
            const response = await callUnaryMethod(
              issuingTransport,
              OwnSandLinkService.method.setOwnSandLink,
              {
                organizationId,
                ownsandOrganizationId: org,
                ownsandApiKey: key,
                expectedOwnsandLinkId:
                  dialog.kind === "replace"
                    ? dialog.target.ownsandLinkId
                    : undefined,
                // The first link must not replace a link that another admin
                // committed after this form opened. An older server ignores
                // the field and keeps its create-or-replace behavior.
                createOnly: dialog.kind === "link",
              },
            );
            await refreshAfterLinkChange(
              response,
              { organizationId },
              issuingTransport,
            );
          } catch (err) {
            const failure = ConnectError.from(err);
            if (failure.code !== Code.FailedPrecondition) throw err;
            let conflict:
              | "stale-replacement"
              | "removal-blocked"
              | "existing-link"
              | undefined;
            if (dialog.kind === "replace") {
              // Only the typed detail separates a removal in progress from a
              // missing or different link; both use failed_precondition.
              conflict =
                failure.findDetails(OwnSandLinkRemovalInProgressSchema).length >
                0
                  ? "removal-blocked"
                  : "stale-replacement";
            } else if (
              dialog.kind === "link" &&
              failure.findDetails(OwnSandLinkAlreadyExistsSchema).length > 0
            ) {
              conflict = "existing-link";
            }
            if (conflict === undefined) throw err;
            if (opening.isCurrent()) showConflict(conflict);
            await queryClient.invalidateQueries({
              queryKey: linkQueryKey,
              exact: true,
            });
            return;
          }
          if (opening.isCurrent()) close();
        }}
      >
        {conflictNotice !== undefined ? (
          <div className="notice notice-error" role="alert">
            <p>{t(conflictNotice)}</p>
          </div>
        ) : null}
        {dialog?.kind === "link" ? (
          <TextField
            label={t("integrations.ownSand.dialog.orgLabel")}
            value={ownsandOrg}
            onValueChange={(v) => {
              setOwnsandOrg(v);
              setErrors((e) => ({ ...e, org: undefined }));
            }}
            error={errors.org && t(errors.org)}
            autoFocus
            autoComplete="off"
          />
        ) : null}
        <PasswordInput
          label={t("integrations.ownSand.dialog.keyLabel")}
          toggleLabel={t("integrations.showApiKey")}
          value={apiKey}
          onValueChange={(v: string) => {
            setApiKey(v);
            setErrors((e) => ({ ...e, key: undefined }));
          }}
          error={errors.key && t(errors.key)}
          disabled={replacementUnavailable}
          autoFocus={dialog?.kind === "replace"}
          autoComplete="off"
        />
      </FormDialog>
      <ConfirmDialog
        open={admin && removalTarget !== undefined}
        onOpenChange={(open) => {
          if (!open) setRemovalTarget(undefined);
        }}
        title={t("integrations.ownSand.removeDialog.title")}
        description={t("integrations.ownSand.removeDialog.description")}
        confirmLabel={t("integrations.ownSand.removeLink")}
        onConfirm={async () => {
          if (!admin || removalTarget === undefined) return;
          // A refresh may update the cache before React displays the result.
          if (removalTarget !== getCachedLink()?.ownsandLinkId) {
            setRemovalTarget(undefined);
            return;
          }
          await removeLink.mutateAsync({
            organizationId,
            expectedOwnsandLinkId: removalTarget,
          });
        }}
      />
    </section>
  );
}
