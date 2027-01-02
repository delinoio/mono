// SPDX-License-Identifier: Apache-2.0
import { useMutation, useQuery } from "@connectrpc/connect-query";
import { AccountService } from "@delino/accounts-protos/v1/account_pb";
import { useMutationState, useQueryClient } from "@tanstack/react-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useEffect, useId, useRef, useState } from "react";
import {
  billingAccountLabel,
  sharedNameAccountIds,
} from "../../account-names.ts";
import { invalidateServices } from "../../api.ts";
import { useAuth } from "../../auth.tsx";
import {
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
  useDialogSubmission,
} from "../../components/ui.tsx";
import { suiteAppUrls } from "../../config.ts";
import { errorMessage, formatCount, formatDate } from "../../format.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import { BillingSection, Link, RouteId, routePath } from "../../router.tsx";

const DELETE_CONFIRMATION_WORD = "DELETE";
const requestExportMutationKey = ["accounts", "requestDataExport"] as const;

export function DangerSection() {
  const auth = useAuth();
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { lang, t } = i18n;

  const query = useQuery(AccountService.method.getAccountDeletionStatus, {});
  const requestExport = useMutation(AccountService.method.requestDataExport, {
    mutationKey: requestExportMutationKey,
  });
  const deleteAccount = useMutation(AccountService.method.deleteAccount);

  const [exportError, setExportError] = useState<unknown>();
  const [requestingExport, setRequestingExport] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [confirmInput, setConfirmInput] = useState("");
  const [confirmInputError, setConfirmInputError] = useState<string>();
  const deletion = useDialogSubmission(confirmOpen, {
    keepPendingOnClose: true,
  });
  const deleteHintId = useId();
  const deleteButtonRef = useRef<HTMLButtonElement>(null);
  const checklistRef = useRef<HTMLUListElement>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // The export request outlives this section when the user changes sections,
  // so its pending state is kept outside component state.
  const pendingExports = useMutationState({
    filters: {
      mutationKey: requestExportMutationKey,
      exact: true,
      status: "pending",
    },
    select: (mutation) => mutation.state.status,
  });
  const exporting =
    requestingExport ||
    pendingExports.length > 0 ||
    queryClient.isMutating({
      mutationKey: requestExportMutationKey,
      exact: true,
    }) > 0;

  const status = query.data;
  const blockers = status?.blockingBillingAccounts ?? [];
  const sharedNameIds = sharedNameAccountIds(blockers);
  const blockerCount = formatCount(BigInt(blockers.length), lang);
  const personalLinked = status?.personalBillingLinked ?? false;
  const canDelete =
    Boolean(status?.canDelete) && blockers.length === 0 && !personalLinked;
  // Team ownership is the remaining reason when the server lists no other blocker.
  const ownsTeam =
    status !== undefined &&
    !status.canDelete &&
    blockers.length === 0 &&
    !personalLinked;
  const latestExport = status?.latestExport;
  const deleteHint = canDelete
    ? undefined
    : personalLinked && blockers.length === 0
      ? t("account.danger.resolvePersonalBillingHint")
      : ownsTeam
        ? t("account.danger.resolveTeamBlockerHint")
        : blockers.length > 1
          ? t("account.danger.resolveBlockersPluralHint")
          : t("account.danger.resolveBlockersHint");
  const confirmDialogOpen = confirmOpen && canDelete;

  useEffect(() => {
    if (!confirmOpen || canDelete) return;
    // A successful refresh added a blocker. Close the confirmation and clear
    // the typed confirmation word so reopening later starts a fresh decision.
    setConfirmOpen(false);
    setConfirmInput("");
    setConfirmInputError(undefined);
    deletion.clearError();
  }, [canDelete, confirmOpen, deletion.clearError]);

  const onRequestExport = async () => {
    if (
      exporting ||
      queryClient.isMutating({
        mutationKey: requestExportMutationKey,
        exact: true,
      }) > 0
    ) {
      return;
    }
    setRequestingExport(true);
    setExportError(undefined);
    try {
      await requestExport.mutateAsync({});
      await invalidateServices(queryClient, AccountService);
      toast.success(currentI18n.current.t("account.danger.exportRequested"));
    } catch (error) {
      if (mounted.current) {
        setExportError(error);
      } else {
        // The section is gone, so its inline notice cannot show the failure.
        toast.error(errorMessage(error, currentI18n.current));
      }
    } finally {
      setRequestingExport(false);
    }
  };

  const onConfirmDelete = async () => {
    if (!canDelete) return;
    if (confirmInput.trim() !== DELETE_CONFIRMATION_WORD) {
      setConfirmInputError(t("account.danger.confirmInputMismatch"));
      return;
    }
    setConfirmInputError(undefined);
    await deletion.submit(
      async () => {
        await deleteAccount.mutateAsync({});
        // Sign out unconditionally once deletion succeeds, even if the dialog
        // was dismissed or the route unmounted while the request was pending.
        void auth.signOut();
      },
      () => {
        setConfirmOpen(false);
        toast.success(currentI18n.current.t("account.danger.deleted"));
      },
    );
  };

  return (
    <>
      <PageHeader
        title={t("account.danger.title")}
        description={t("account.danger.description")}
      />
      <RefetchNotice
        error={query.isRefetchError ? query.error : undefined}
        onRetry={() => query.refetch()}
      />
      {query.isPending ? (
        <Loading label={t("account.danger.loading")} />
      ) : query.error && status === undefined ? (
        <ErrorNotice error={query.error} onRetry={() => query.refetch()} />
      ) : (
        <div className="stack">
          <section className="section" aria-labelledby="danger-export-title">
            <h2 id="danger-export-title">{t("account.danger.exportTitle")}</h2>
            <p className="muted">{t("account.danger.exportDescription")}</p>
            {exportError !== undefined ? (
              <ErrorNotice error={exportError} />
            ) : null}
            <div className="danger-zone-row">
              <span className="muted">
                {latestExport?.createTime !== undefined
                  ? t("account.danger.lastExportDate", {
                      date: formatDate(latestExport.createTime, lang),
                    })
                  : t("account.danger.lastExportNever")}
              </span>
              <Button
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                disabled={exporting}
                pendingAnnouncement={t("common.loading")}
                onClick={onRequestExport}
              >
                {t("account.danger.requestExport")}
              </Button>
            </div>
          </section>

          <section
            className="section danger-zone"
            aria-labelledby="danger-delete-title"
          >
            <h2 id="danger-delete-title">{t("account.danger.deleteTitle")}</h2>
            <p className="muted">{t("account.danger.deleteDescription")}</p>

            <div className="deletion-checklist">
              <p className="deletion-checklist-title">
                {t("account.danger.checklistTitle")}
              </p>
              <ul
                className="list"
                role="list"
                aria-label={t("account.danger.checklistLabel")}
                ref={checklistRef}
                tabIndex={-1}
              >
                {blockers.length > 0 ? (
                  blockers.map((blocker, idx) => {
                    const label = billingAccountLabel(blocker);
                    const accountLabel = sharedNameIds.has(
                      blocker.billingAccountId,
                    )
                      ? `${label} (${t("billingAccounts.accountId", {
                          id: blocker.billingAccountId,
                        })})`
                      : label;
                    return (
                      <li
                        key={blocker.billingAccountId}
                        className="list-row checklist-row-blocked"
                      >
                        <div className="list-row-lead">
                          <span
                            className="checklist-icon checklist-icon-warning"
                            aria-hidden="true"
                          >
                            !
                          </span>
                          <div className="list-main">
                            <div className="list-title-row">
                              <span className="list-title">
                                {t("account.danger.ownershipTitle")}
                              </span>
                              {idx === 0 ? (
                                <Badge variant={BadgeVariant.Warning}>
                                  {blockers.length === 1
                                    ? t(
                                        "account.danger.ownershipBlockerCount",
                                        {
                                          count: blockerCount,
                                        },
                                      )
                                    : t(
                                        "account.danger.ownershipBlockerCountPlural",
                                        { count: blockerCount },
                                      )}
                                </Badge>
                              ) : null}
                            </div>
                            <span className="muted">
                              {t("account.danger.ownershipBlocked", {
                                name: accountLabel,
                              })}
                            </span>
                          </div>
                        </div>
                        <Link
                          to={routePath({
                            id: RouteId.BillingAccount,
                            billingAccountId: blocker.billingAccountId,
                            section: BillingSection.Settings,
                          })}
                          className="service-card-link"
                        >
                          {t("account.danger.openBillingAccount", {
                            name: accountLabel,
                          })}{" "}
                          →
                        </Link>
                      </li>
                    );
                  })
                ) : ownsTeam || personalLinked ? (
                  <li className="list-row checklist-row-blocked">
                    <div className="list-row-lead">
                      <span
                        className="checklist-icon checklist-icon-warning"
                        aria-hidden="true"
                      >
                        !
                      </span>
                      <div className="list-main">
                        <span className="list-title">
                          {personalLinked
                            ? t("account.danger.personalBillingTitle")
                            : t("account.danger.teamOwnershipTitle")}
                        </span>
                        <span className="muted">
                          {personalLinked
                            ? t("account.danger.personalBillingBlocked")
                            : t("account.danger.teamOwnershipBlocked")}
                        </span>
                      </div>
                    </div>
                    {ownsTeam && (
                      <a
                        href={suiteAppUrls().console}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="service-card-link"
                      >
                        {t("account.danger.openConsole")} →
                      </a>
                    )}
                  </li>
                ) : (
                  <li className="list-row">
                    <div className="list-row-lead">
                      <span
                        className="checklist-icon checklist-icon-ready"
                        aria-hidden="true"
                      >
                        ✓
                      </span>
                      <div className="list-main">
                        <span className="list-title">
                          {t("account.danger.ownershipTitle")}
                        </span>
                        <span className="muted">
                          {t("account.danger.ownershipReady")}
                        </span>
                      </div>
                    </div>
                  </li>
                )}

                <li className="list-row">
                  <div className="list-row-lead">
                    <span
                      className="checklist-icon checklist-icon-ready"
                      aria-hidden="true"
                    >
                      ✓
                    </span>
                    <div className="list-main">
                      <span className="list-title">
                        {t("account.danger.transfersTitle")}
                      </span>
                      <span className="muted">
                        {t("account.danger.transfersReady")}
                      </span>
                    </div>
                  </div>
                </li>

                <li className="list-row">
                  <div className="list-row-lead">
                    <span
                      className="checklist-icon checklist-icon-ready"
                      aria-hidden="true"
                    >
                      ✓
                    </span>
                    <div className="list-main">
                      <span className="list-title">
                        {t("account.danger.servicesTitle")}
                      </span>
                      <span className="muted">
                        {t("account.danger.servicesReady")}
                      </span>
                    </div>
                  </div>
                </li>
              </ul>
            </div>

            <div className="actions">
              <Button
                ref={deleteButtonRef}
                variant={ButtonVariant.Danger}
                disabled={!canDelete}
                aria-describedby={deleteHint ? deleteHintId : undefined}
                onClick={() => {
                  setConfirmInput("");
                  setConfirmInputError(undefined);
                  setConfirmOpen(true);
                }}
              >
                {t("account.danger.deleteAction")}
              </Button>
              {deleteHint ? (
                <span id={deleteHintId} className="muted">
                  {deleteHint}
                </span>
              ) : null}
            </div>
          </section>
        </div>
      )}

      <AlertDialog
        open={confirmDialogOpen}
        onOpenChange={(next) => {
          if (!next) {
            deletion.clearError();
            setConfirmInputError(undefined);
            setConfirmInput("");
          }
          setConfirmOpen(next);
        }}
      >
        <AlertDialogContent
          finalFocus={() => {
            const trigger = deleteButtonRef.current;
            if (trigger?.isConnected && !trigger.disabled) return trigger;
            return checklistRef.current ?? undefined;
          }}
        >
          <AlertDialogTitle>{t("account.danger.dialogTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("account.danger.dialogDescription")}
          </AlertDialogDescription>
          <div className="form">
            <TextField
              label={t("account.danger.confirmInputLabel")}
              value={confirmInput}
              error={confirmInputError}
              autoFocus
              onChange={(event) => {
                setConfirmInput(event.target.value);
                if (confirmInputError) setConfirmInputError(undefined);
              }}
            />
            {deletion.error !== undefined ? (
              <ErrorNotice error={deletion.error} />
            ) : null}
          </div>
          <AlertDialogActions>
            <AlertDialogClose>{t("common.cancel")}</AlertDialogClose>
            <Button
              variant={ButtonVariant.Danger}
              disabled={deletion.pending}
              pendingAnnouncement={t("common.loading")}
              onClick={onConfirmDelete}
            >
              {t("account.danger.dialogConfirm")}
            </Button>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
