// SPDX-License-Identifier: Apache-2.0
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { toast } from "delino-ui/toast";
import { useId, useState } from "react";
import {
  ConfirmDialog,
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../../components/ui.tsx";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  AccountCenterPath,
  LogtoAccountApiError,
  type LogtoConnectedAccount,
  useLogtoAccountClient,
} from "../../logto-account.tsx";
import { AccountSection, RouteId, routePath } from "../../router.tsx";

const CONNECTIONS_QUERY_KEY = ["logto-account", "connections"] as const;

function ProviderIcon({ target }: { target: string }) {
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
        {target === "github" ? (
          <path d="M7.5 16c-3 1-3-1.5-4.5-2m9 3v-2.6a2.3 2.3 0 0 0-.6-1.7c2.1-.2 4.3-1 4.3-4.7a3.6 3.6 0 0 0-1-2.5 3.3 3.3 0 0 0-.1-2.5s-.8-.3-2.6 1a9 9 0 0 0-4.7 0c-1.8-1.3-2.6-1-2.6-1a3.3 3.3 0 0 0-.1 2.5 3.6 3.6 0 0 0-1 2.5c0 3.7 2.2 4.5 4.3 4.7a2.3 2.3 0 0 0-.6 1.7V17" />
        ) : (
          <>
            <path d="M8.5 11.5 11.5 8.5" />
            <path d="M7.5 8.5 6 10a2.8 2.8 0 0 0 4 4l1.5-1.5" />
            <path d="M12.5 11.5 14 10a2.8 2.8 0 0 0-4-4L8.5 7.5" />
          </>
        )}
      </svg>
    </span>
  );
}

export function ConnectionsSection() {
  const rowPrefix = useId();
  const client = useLogtoAccountClient();
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { lang, t } = i18n;
  const returnPath = routePath({
    id: RouteId.Account,
    section: AccountSection.Connections,
  });

  const query = useQuery({
    queryKey: CONNECTIONS_QUERY_KEY,
    queryFn: () => client.getConnections(),
  });

  const [disconnecting, setDisconnecting] = useState<LogtoConnectedAccount>();

  const openSecurityCenter = () => {
    const url = client.accountCenterUrl(AccountCenterPath.Security, {
      returnPath,
      lang,
    });
    if (url) client.openAccountCenter(url);
  };

  const data = query.data;
  const providers = data?.providers ?? [];
  const connectedCount = providers.filter((p) => p.connected).length;
  const totalMethods = connectedCount + (data?.otherSignInMethodCount ?? 0);
  const canDisconnectAny = totalMethods > 1;

  return (
    <>
      <PageHeader
        title={t("account.connections.title")}
        description={t("account.connections.description")}
      />
      <RefetchNotice
        error={query.isRefetchError ? query.error : undefined}
        onRetry={() => query.refetch()}
      />
      {query.isPending ? (
        <Loading label={t("account.connections.loading")} />
      ) : query.error && data === undefined ? (
        <ErrorNotice error={query.error} onRetry={() => query.refetch()} />
      ) : data && !data.apiAvailable ? (
        <div className="notice" role="status">
          <p>{t("account.connections.fallbackNotice")}</p>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={openSecurityCenter}
          >
            {t("account.security.openSignInSettings")}
          </Button>
        </div>
      ) : (
        <div className="stack">
          <section
            className="section"
            aria-labelledby="connections-providers-title"
          >
            <h2 id="connections-providers-title">
              {t("account.connections.providersTitle")}
            </h2>
            <p className="muted">
              {t("account.connections.providersDescription")}
            </p>
            <ul
              className="list"
              role="list"
              aria-label={t("account.connections.providersList")}
            >
              {providers.map((provider, index) => {
                const titleId = `${rowPrefix}-provider-${index}-name`;
                const actionId = `${rowPrefix}-provider-${index}-action`;
                const blockedLastMethod =
                  provider.connected && !canDisconnectAny;
                return (
                  <li key={provider.target} className="list-row">
                    <div className="list-row-lead">
                      <ProviderIcon target={provider.target} />
                      <div className="list-main">
                        <div className="list-title-row">
                          <span className="list-title" id={titleId}>
                            {provider.name}
                          </span>
                          <Badge
                            variant={
                              provider.connected
                                ? BadgeVariant.Success
                                : BadgeVariant.Neutral
                            }
                          >
                            {provider.connected
                              ? t("account.connections.connected")
                              : t("account.connections.notConnected")}
                          </Badge>
                        </div>
                        {provider.connected ? (
                          provider.identityLabel ? (
                            <span className="muted">
                              {provider.identityLabel}
                            </span>
                          ) : null
                        ) : (
                          <span className="muted">
                            {t("account.connections.connectHint", {
                              provider: provider.name,
                            })}
                          </span>
                        )}
                        {blockedLastMethod ? (
                          <span className="muted">
                            {t("account.connections.lastMethodGuard", {
                              provider: provider.name,
                            })}
                          </span>
                        ) : null}
                      </div>
                    </div>
                    <div className="list-actions">
                      {provider.connected ? (
                        <Button
                          id={actionId}
                          aria-labelledby={`${actionId} ${titleId}`}
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          disabled={blockedLastMethod}
                          onClick={() => setDisconnecting(provider)}
                        >
                          {t("account.connections.disconnect")}
                        </Button>
                      ) : (
                        <Button
                          id={actionId}
                          aria-labelledby={`${actionId} ${titleId}`}
                          size={ButtonSize.Small}
                          onClick={openSecurityCenter}
                        >
                          {t("account.connections.connect")}
                        </Button>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          </section>

          <div className="info-callout" role="note">
            <span className="info-callout-icon" aria-hidden="true">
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
                <circle cx="10" cy="10" r="7.5" />
                <path d="M10 9v4.5M10 6.5h.01" />
              </svg>
            </span>
            <div>
              <p className="info-callout-title">
                {t("account.connections.sandrunCalloutTitle")}
              </p>
              <p className="muted">
                {t("account.connections.sandrunCalloutDescription")}
              </p>
            </div>
          </div>
        </div>
      )}

      <ConfirmDialog
        open={disconnecting !== undefined}
        onOpenChange={(open) => {
          if (!open) setDisconnecting(undefined);
        }}
        target={disconnecting?.target}
        title={t("account.connections.disconnectTitle", {
          provider: disconnecting?.name ?? "",
        })}
        description={t("account.connections.disconnectDescription", {
          provider: disconnecting?.name ?? "",
        })}
        confirmLabel={t("account.connections.disconnectConfirm")}
        onConfirm={async () => {
          if (!disconnecting) return;
          const providerName = disconnecting.name;
          try {
            await client.disconnectProvider(disconnecting.target);
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openSecurityCenter();
              return;
            }
            throw error;
          }
          await queryClient.invalidateQueries({
            queryKey: CONNECTIONS_QUERY_KEY,
          });
          toast.success(
            currentI18n.current.t("account.connections.disconnected", {
              provider: providerName,
            }),
          );
        }}
      />
    </>
  );
}
