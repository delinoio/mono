// SPDX-License-Identifier: Apache-2.0
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useLayoutEffect, useRef, useState } from "react";
import {
  ConfirmDialog,
  ErrorNotice,
  FormDialog,
  formInvalid,
  formSubmitted,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../../components/ui.tsx";
import { isHoldingFocus } from "../../focus.ts";
import { formatIsoDate } from "../../format.ts";
import { checkAccountName } from "../../forms.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  AccountCenterPath,
  LogtoAccountApiError,
  type LogtoPasskey,
  PasskeyKind,
  passkeyDisplayName,
  useLogtoAccountClient,
} from "../../logto-account.tsx";
import { AccountSection, RouteId, routePath } from "../../router.tsx";

const SECURITY_QUERY_KEY = ["logto-account", "security"] as const;

function PasskeyIcon({ kind }: { kind: PasskeyKind }) {
  if (kind === PasskeyKind.SecurityKey) {
    return (
      <span className="service-card-icon" aria-hidden="true">
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <rect x="6" y="3" width="8" height="10" rx="2" />
          <path d="M8 13v4h4v-4M10 6.5v2" />
        </svg>
      </span>
    );
  }
  return (
    <span className="service-card-icon icon-tile-accent" aria-hidden="true">
      <svg
        viewBox="0 0 20 20"
        width="18"
        height="18"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.7"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <circle cx="8" cy="8" r="3.2" />
        <path d="m10.5 10.5 6 6M14 14l2-2M12.5 12.5l1.5-1.5" />
      </svg>
    </span>
  );
}

export function SecuritySection() {
  const client = useLogtoAccountClient();
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { lang, t } = i18n;
  const returnPath = routePath({
    id: RouteId.Account,
    section: AccountSection.Security,
  });

  const query = useQuery({
    queryKey: SECURITY_QUERY_KEY,
    queryFn: () => client.getSecurity(),
  });

  const [renaming, setRenaming] = useState<LogtoPasskey>();
  const [renameDraft, setRenameDraft] = useState("");
  const [renameError, setRenameError] = useState<string>();
  const [removing, setRemoving] = useState<LogtoPasskey>();
  const [disablingTotp, setDisablingTotp] = useState(false);
  const passkeysHeadingRef = useRef<HTMLHeadingElement>(null);
  const previousApiAvailableRef = useRef<boolean | undefined>(undefined);
  const fallbackFocusLostRef = useRef(false);
  const [securityUpdateVersion, setSecurityUpdateVersion] = useState(0);

  const openCenter = (path: AccountCenterPath) => {
    const url = client.accountCenterUrl(path, { returnPath, lang });
    if (url) {
      client.openAccountCenter(url);
    }
  };

  const data = query.data;
  const passkeys = data?.passkeys ?? [];
  const totalSignInMethods =
    passkeys.length +
    (data?.hasPassword ? 1 : 0) +
    (data?.connectedProviderCount ?? 0);
  const canRemovePasskey = totalSignInMethods > 1;
  const hasMfa = Boolean(data?.mfaEnabled);

  // When the Account API fallback notice clears, announce the restored
  // security settings and move focus to the first heading if the notice
  // action had focus.
  useLayoutEffect(() => {
    if (data === undefined) {
      previousApiAvailableRef.current = undefined;
      return;
    }
    const wasFallback = previousApiAvailableRef.current === false;
    previousApiAvailableRef.current = data.apiAvailable;
    if (!data.apiAvailable) {
      setSecurityUpdateVersion((version) => (version === 0 ? version : 0));
      return;
    }
    if (!wasFallback) return;
    setSecurityUpdateVersion((version) => version + 1);
    const lostFocus = fallbackFocusLostRef.current;
    fallbackFocusLostRef.current = false;
    if (lostFocus && !isHoldingFocus(document.activeElement)) {
      passkeysHeadingRef.current?.focus({ preventScroll: true });
    }
  }, [data]);

  return (
    <>
      <PageHeader
        title={t("account.security.title")}
        description={t("account.security.description")}
      />
      <RefetchNotice
        error={query.isRefetchError ? query.error : undefined}
        onRetry={() => query.refetch()}
      />
      <p className="visually-hidden" role="status" aria-live="polite">
        {securityUpdateVersion > 0 ? (
          <span key={securityUpdateVersion}>
            {t("account.security.updated")}
          </span>
        ) : null}
      </p>
      {query.isPending ? (
        <Loading label={t("account.security.loading")} />
      ) : query.error && data === undefined ? (
        <ErrorNotice error={query.error} onRetry={() => query.refetch()} />
      ) : data && !data.apiAvailable ? (
        <div className="notice" role="status">
          <p>{t("account.security.fallbackNotice")}</p>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onFocus={() => {
              fallbackFocusLostRef.current = true;
            }}
            onClick={() => openCenter(AccountCenterPath.Security)}
          >
            {t("account.security.openSignInSettings")}
          </Button>
        </div>
      ) : (
        <div className="stack">
          <section
            className="section"
            aria-labelledby="security-passkeys-title"
          >
            <div className="section-header">
              <div className="list-title-row">
                <h2
                  id="security-passkeys-title"
                  ref={passkeysHeadingRef}
                  tabIndex={-1}
                >
                  {t("account.security.passkeys.title")}
                </h2>
                <Badge variant={BadgeVariant.AccentSubtle}>
                  {t("account.security.passkeys.recommended")}
                </Badge>
              </div>
              <div className="section-header-actions">
                <Button
                  size={ButtonSize.Small}
                  onClick={() => openCenter(AccountCenterPath.PasskeyAdd)}
                >
                  {t("account.security.passkeys.add")}
                </Button>
              </div>
            </div>
            <p className="muted">
              {t("account.security.passkeys.description")}
            </p>

            {passkeys.length === 0 ? (
              <div className="empty">
                <p className="empty-title">
                  {t("account.security.passkeys.emptyTitle")}
                </p>
                <p className="muted">
                  {t("account.security.passkeys.emptyDescription")}
                </p>
                <div className="actions actions-center">
                  <Button
                    size={ButtonSize.Small}
                    onClick={() => openCenter(AccountCenterPath.PasskeyAdd)}
                  >
                    {t("account.security.passkeys.addFirst")}
                  </Button>
                </div>
              </div>
            ) : (
              <>
                <ul
                  className="list"
                  role="list"
                  aria-label={t("account.security.passkeys.list")}
                >
                  {passkeys.map((passkey) => {
                    const added = formatIsoDate(passkey.createdAt, lang);
                    const used = formatIsoDate(passkey.lastUsedAt, lang);
                    return (
                      <li key={passkey.id} className="list-row">
                        <div className="list-row-lead">
                          <PasskeyIcon kind={passkey.kind} />
                          <div className="list-main">
                            <div className="list-title-row">
                              <span className="list-title">
                                {passkeyDisplayName(passkey, i18n)}
                              </span>
                              <Badge variant={BadgeVariant.Neutral}>
                                {passkey.kind === PasskeyKind.SecurityKey
                                  ? t(
                                      "account.security.passkeys.kindSecurityKey",
                                    )
                                  : t("account.security.passkeys.kindSynced")}
                              </Badge>
                            </div>
                            {added ? (
                              <span className="muted">
                                {used
                                  ? t(
                                      "account.security.passkeys.addedAndUsed",
                                      { added, used },
                                    )
                                  : t("account.security.passkeys.added", {
                                      date: added,
                                    })}
                              </span>
                            ) : null}
                          </div>
                        </div>
                        <div className="list-actions">
                          <Button
                            variant={ButtonVariant.Secondary}
                            size={ButtonSize.Small}
                            onClick={() => {
                              setRenaming(passkey);
                              setRenameDraft(passkeyDisplayName(passkey, i18n));
                              setRenameError(undefined);
                            }}
                          >
                            {t("account.security.passkeys.rename")}
                          </Button>
                          <Button
                            variant={ButtonVariant.Secondary}
                            size={ButtonSize.Small}
                            disabled={!canRemovePasskey}
                            onClick={() => setRemoving(passkey)}
                          >
                            {t("account.security.passkeys.remove")}
                          </Button>
                        </div>
                      </li>
                    );
                  })}
                </ul>
                {!canRemovePasskey ? (
                  <p className="muted section-footnote">
                    {t("account.security.passkeys.lastMethodGuard")}
                  </p>
                ) : null}
              </>
            )}
          </section>

          <section
            className="section"
            aria-labelledby="security-password-title"
          >
            <h2 id="security-password-title">
              {t("account.security.password.title")}
            </h2>
            <div className="danger-zone-row">
              <div className="danger-zone-copy">
                <span className="list-title">
                  {t("account.security.password.label")}
                </span>
                <p className="muted">
                  {data?.hasPassword
                    ? t("account.security.password.optionalHint")
                    : t("account.security.password.notSetHint")}
                </p>
              </div>
              <Button
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={() => openCenter(AccountCenterPath.Password)}
              >
                {data?.hasPassword
                  ? t("account.security.password.change")
                  : t("account.security.password.set")}
              </Button>
            </div>
          </section>

          <section className="section" aria-labelledby="security-mfa-title">
            <div className="section-header">
              <div className="list-title-row">
                <h2 id="security-mfa-title">
                  {t("account.security.mfa.title")}
                </h2>
                <Badge
                  variant={hasMfa ? BadgeVariant.Success : BadgeVariant.Neutral}
                >
                  {hasMfa
                    ? t("account.security.mfa.enabled")
                    : t("account.security.mfa.notEnabled")}
                </Badge>
              </div>
            </div>
            <p className="muted">{t("account.security.mfa.description")}</p>
            <ul
              className="list"
              role="list"
              aria-label={t("account.security.mfa.list")}
            >
              <li className="list-row">
                <div className="list-main">
                  <div className="list-title-row">
                    <span className="list-title">
                      {t("account.security.mfa.totpTitle")}
                    </span>
                    <Badge
                      variant={
                        data?.totp ? BadgeVariant.Success : BadgeVariant.Neutral
                      }
                    >
                      {data?.totp
                        ? t("account.security.mfa.configured")
                        : t("account.security.mfa.notConfigured")}
                    </Badge>
                  </div>
                  <span className="muted">
                    {data?.totp?.createdAt
                      ? t("account.security.passkeys.added", {
                          date: formatIsoDate(data.totp.createdAt, lang),
                        })
                      : t("account.security.mfa.totpEmptyHint")}
                  </span>
                </div>
                <div className="list-actions">
                  {data?.totp ? (
                    <>
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() =>
                          openCenter(AccountCenterPath.AuthenticatorAppReplace)
                        }
                      >
                        {t("account.security.mfa.replace")}
                      </Button>
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() => setDisablingTotp(true)}
                      >
                        {t("account.security.mfa.disable")}
                      </Button>
                    </>
                  ) : (
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      onClick={() =>
                        openCenter(AccountCenterPath.AuthenticatorApp)
                      }
                    >
                      {t("account.security.mfa.setup")}
                    </Button>
                  )}
                </div>
              </li>

              <li className="list-row">
                <div className="list-main">
                  <div className="list-title-row">
                    <span className="list-title">
                      {t("account.security.mfa.recoveryTitle")}
                    </span>
                    {data?.backupCodes ? (
                      <Badge variant={BadgeVariant.Neutral}>
                        {t("account.security.mfa.recoveryRemaining", {
                          remaining: String(data.backupCodes.remaining),
                          total: String(data.backupCodes.total),
                        })}
                      </Badge>
                    ) : null}
                  </div>
                  <span className="muted">
                    {t("account.security.mfa.recoveryDescription")}
                  </span>
                </div>
                <div className="list-actions">
                  {data?.backupCodes ? (
                    <>
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() =>
                          openCenter(AccountCenterPath.BackupCodesManage)
                        }
                      >
                        {t("account.security.mfa.viewCodes")}
                      </Button>
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() =>
                          openCenter(AccountCenterPath.BackupCodesRegenerate)
                        }
                      >
                        {t("account.security.mfa.regenerate")}
                      </Button>
                    </>
                  ) : (
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      onClick={() =>
                        openCenter(AccountCenterPath.BackupCodesGenerate)
                      }
                    >
                      {t("account.security.mfa.generate")}
                    </Button>
                  )}
                </div>
              </li>
            </ul>
          </section>
        </div>
      )}

      <FormDialog
        open={renaming !== undefined}
        onOpenChange={(open) => {
          if (!open) setRenaming(undefined);
        }}
        title={t("account.security.passkeys.renameTitle")}
        submitLabel={t("account.security.passkeys.renameSubmit")}
        onSubmit={async () => {
          if (!renaming) return formInvalid();
          const checked = checkAccountName(renameDraft, i18n);
          if (!checked.ok) {
            setRenameError(checked.error);
            return formInvalid();
          }
          setRenameError(undefined);
          try {
            await client.renamePasskey(renaming.id, checked.value);
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openCenter(AccountCenterPath.PasskeyManage);
              return formSubmitted(() => setRenaming(undefined));
            }
            throw error;
          }
          await queryClient.invalidateQueries({ queryKey: SECURITY_QUERY_KEY });
          return formSubmitted(() => {
            setRenaming(undefined);
            toast.success(
              currentI18n.current.t("account.security.passkeys.renamed"),
            );
          });
        }}
      >
        <TextField
          label={t("account.security.passkeys.renameLabel")}
          value={renameDraft}
          error={renameError}
          autoFocus
          onChange={(event) => {
            setRenameDraft(event.target.value);
            if (renameError) setRenameError(undefined);
          }}
        />
      </FormDialog>

      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => {
          if (!open) setRemoving(undefined);
        }}
        target={removing?.id}
        title={t("account.security.passkeys.removeTitle", {
          name: removing ? passkeyDisplayName(removing, i18n) : "",
        })}
        description={t("account.security.passkeys.removeDescription")}
        confirmLabel={t("account.security.passkeys.removeConfirm")}
        onConfirm={async () => {
          if (!removing) return;
          try {
            await client.removePasskey(removing.id);
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openCenter(AccountCenterPath.PasskeyManage);
              return;
            }
            throw error;
          }
          await queryClient.invalidateQueries({ queryKey: SECURITY_QUERY_KEY });
          toast.success(
            currentI18n.current.t("account.security.passkeys.removed"),
          );
        }}
      />

      <ConfirmDialog
        open={disablingTotp}
        onOpenChange={setDisablingTotp}
        target={data?.totp?.id}
        title={t("account.security.mfa.disableTitle")}
        description={t("account.security.mfa.disableDescription")}
        confirmLabel={t("account.security.mfa.disableConfirm")}
        onConfirm={async () => {
          if (!data?.totp) return;
          try {
            await client.disableTotp(data.totp.id);
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openCenter(AccountCenterPath.Security);
              return;
            }
            throw error;
          }
          await queryClient.invalidateQueries({ queryKey: SECURITY_QUERY_KEY });
          toast.success(currentI18n.current.t("account.security.mfa.disabled"));
        }}
      />
    </>
  );
}
